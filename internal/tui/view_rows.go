package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/lgldsilva/updash/internal/model"
	"github.com/lgldsilva/updash/internal/scanner"
)

func (s *State) updateItemRows(summary *model.SourceSummary, flatIdx int) ([]row, int) {
	return s.itemRows(summary, flatIdx, isUpdateNavigable, s.updateCheckbox, s.renderItemStyled)
}

func (s *State) cleanupItemRows(summary *model.SourceSummary, flatIdx int) ([]row, int) {
	return s.itemRows(summary, flatIdx, isCleanupNavigable, s.cleanupCheckbox, s.renderCleanupItemStyled)
}

func (s *State) itemRows(
	summary *model.SourceSummary,
	flatIdx int,
	isNavigable func(model.Status) bool,
	checkbox func(*model.Item) string,
	renderItem func(*model.Item) string,
) ([]row, int) {
	rows := make([]row, 0, len(summary.Items))
	for _, item := range summary.Items {
		if item == nil || !isNavigable(item.Status) {
			continue
		}
		if !itemMatchesFilter(item, s.AppliedFilter) {
			continue
		}
		gutter := fmt.Sprintf("%s %s ", s.rowCursor(flatIdx), checkbox(item))
		text := s.formatRow(joinRow(lipgloss.NewStyle().Render(gutter), renderItem(item)), flatIdx)
		rows = append(rows, row{text: text, cursor: flatIdx == s.Cursor})
		flatIdx++
	}
	return rows, flatIdx
}

func checkboxSymbol(selected, selectable bool) string {
	switch {
	case selected:
		return CheckboxStyle.Render("◉")
	case selectable:
		return "○"
	default:
		return tuiSpace
	}
}

func (s *State) updateCheckbox(item *model.Item) string {
	if s.ActiveTab != model.TabUpdates {
		return tuiSpace
	}
	return checkboxSymbol(item.Selected, item.Status == model.StatusOutdated)
}

func (s *State) rowCursor(flatIdx int) string {
	if flatIdx == s.Cursor {
		return "▸"
	}
	return tuiSpace
}

func (s *State) cleanupCheckbox(item *model.Item) string {
	return checkboxSymbol(item.Selected, item.Status == model.StatusCleanCandidate)
}

// categoryProgress holds live counts computed from item statuses.
type categoryProgress struct {
	ok, outdated, updating, done, errors int
}

// computeCategoryProgress scans items and returns live counts.
func computeCategoryProgress(items []*model.Item) categoryProgress {
	var p categoryProgress
	for _, it := range items {
		switch it.Status {
		case model.StatusOK:
			p.ok++
		case model.StatusOutdated:
			p.outdated++
		case model.StatusUpdating:
			p.updating++
		case model.StatusDone:
			p.done++
		case model.StatusError:
			p.errors++
		}
	}
	return p
}

// formatRow clamps/pads a row to the full content width and applies cursor highlight.
// Always returns a string of exactly contentWidth cells so the manual frame stays square.
func (s *State) formatRow(row string, idx int) string {
	max := s.contentWidth()
	row = fitLine(row, max)
	if idx == s.Cursor {
		// Re-fit after background style — some terminals measure bold/bg differently
		row = lipgloss.NewStyle().Background(lipgloss.Color("#2a2a2a")).Render(row)
		row = fitLine(row, max)
	}
	return row
}

func (s *State) renderItemStyled(item *model.Item) string {
	m := s.metrics()
	namePlain := padRight(item.Name, m.name)
	bold := lipgloss.NewStyle().Bold(item.Selected)

	switch item.Status {
	case model.StatusOK:
		ver := "✓"
		if item.CurrentVer != "" {
			ver = item.CurrentVer
		}
		return joinRow(
			bold.Render(namePlain),
			lipgloss.NewStyle().Render(tuiIndent),
			VerCurrentStyle.Render(padRight(ver, m.ver)),
		)
	case model.StatusOutdated:
		cur := item.CurrentVer
		if cur == "" {
			cur = "?"
		}
		avail := item.AvailableVer
		if avail == "" {
			avail = "newer"
		}
		parts := []string{
			lipgloss.NewStyle().Foreground(ColorYellow).Bold(item.Selected).Render(namePlain),
			lipgloss.NewStyle().Render(tuiIndent),
			VerCurrentStyle.Render(padRight(cur, m.ver)),
			VerArrowStyle.Render(" → "),
			VerNewStyle.Render(padRight(avail, m.ver)),
		}
		if item.KeepPolicy != "" && m.note > 0 {
			parts = append(parts,
				lipgloss.NewStyle().Render(tuiIndent),
				VerCurrentStyle.Render(truncatePlain("("+item.KeepPolicy+")", m.note)),
			)
		}
		return joinRow(parts...)
	case model.StatusHeld:
		return renderHeldRow(item, m)
	case model.StatusError:
		return joinRow(
			bold.Render(namePlain),
			lipgloss.NewStyle().Render(tuiIndent),
			ItemErrorStyle.Render("✘ "+truncatePlain(item.CurrentVer, m.ver*2)),
		)
	case model.StatusUpdating:
		return joinRow(
			bold.Render(namePlain),
			lipgloss.NewStyle().Render(tuiIndent),
			SpinnerStyle.Render(s.spinnerGlyph()+" updating..."),
		)
	case model.StatusDone:
		return joinRow(
			bold.Render(namePlain),
			lipgloss.NewStyle().Render(tuiIndent),
			ItemOKStyle.Render("✓ updated"),
		)
	case model.StatusInfo:
		parts := []string{
			bold.Render(namePlain),
			lipgloss.NewStyle().Render(tuiIndent),
			VerCurrentStyle.Render("ⓘ " + truncatePlain(item.CurrentVer, m.ver*2)),
		}
		// A recorded fact (a shadowed install) leads the note column; only a
		// row without one falls back to the update-check hint.
		note := singleLine(item.Log)
		if note == "" {
			note = scanner.AgentUpdateCheckNote(item.Name)
		}
		if note != "" && m.note > 0 {
			parts = append(parts,
				lipgloss.NewStyle().Render(tuiIndent),
				VerCurrentStyle.Render(truncatePlain(note, m.note)),
			)
		}
		return joinRow(parts...)
	case model.StatusUnverified:
		return joinRow(bold.Render(namePlain), lipgloss.NewStyle().Render(tuiIndent), ItemErrorStyle.Render("⚠ unverified — "+truncatePlain(item.CurrentVer, m.ver*2)))
	default:
		return bold.Render(namePlain)
	}
}

// renderHeldRow shows the version being skipped and what holds the item.
func renderHeldRow(item *model.Item, m layoutMetrics) string {
	state := "held"
	if item.AvailableVer != "" {
		state += " " + item.AvailableVer
	}
	parts := []string{
		VerCurrentStyle.Render(padRight(item.Name, m.name)),
		lipgloss.NewStyle().Render(tuiIndent),
		VerCurrentStyle.Render(padRight(item.CurrentVer, m.ver)),
		VerArrowStyle.Render(" → "),
		VerCurrentStyle.Render(padRight(state, m.ver)),
	}
	if m.note > 0 {
		parts = append(parts,
			lipgloss.NewStyle().Render(tuiIndent),
			VerCurrentStyle.Render(truncatePlain("("+item.HoldReason+")", m.note)),
		)
	}
	return joinRow(parts...)
}

func (s *State) renderCleanupItemStyled(item *model.Item) string {
	m := s.metrics()
	namePlain := padRight(item.Name, m.name)

	switch item.Status {
	case model.StatusCleanCandidate:
		parts := []string{lipgloss.NewStyle().Foreground(ColorOrange).Bold(item.Selected).Render(namePlain)}
		if item.CurrentVer != "" {
			parts = append(parts, lipgloss.NewStyle().Render(tuiIndent), VerCurrentStyle.Render(padRight(item.CurrentVer, m.ver)))
		}
		if item.Reclaimable != "" {
			// reclaim takes part of the note budget
			parts = append(parts, lipgloss.NewStyle().Render("  →  "), ReclaimStyle.Render(truncatePlain(item.Reclaimable, maxInt(8, m.note/2))))
		}
		if item.KeepPolicy != "" && m.note > 0 {
			parts = append(parts, lipgloss.NewStyle().Render(tuiIndent), VerCurrentStyle.Render(truncatePlain("("+item.KeepPolicy+")", m.note)))
		}
		return joinRow(parts...)
	case model.StatusCleaning:
		return joinRow(namePlain, lipgloss.NewStyle().Render(tuiIndent), SpinnerStyle.Render(s.spinnerGlyph()+" cleaning..."))
	case model.StatusCleaned:
		msg := "✓ cleaned"
		if item.Freed != "" && item.Freed != "0B" {
			msg = "✓ freed " + item.Freed
		} else if item.Freed == "0B" {
			msg = "✓ nothing removed"
		}
		return joinRow(namePlain, lipgloss.NewStyle().Render(tuiIndent), ItemOKStyle.Render(msg))
	case model.StatusError:
		return joinRow(namePlain, lipgloss.NewStyle().Render(tuiIndent), ItemErrorStyle.Render("✘ failed"))
	case model.StatusInfo:
		return joinRow(namePlain, lipgloss.NewStyle().Render(tuiIndent), VerCurrentStyle.Render("ⓘ "+truncatePlain(item.CurrentVer, m.ver*2)))
	case model.StatusUnverified:
		return joinRow(namePlain, lipgloss.NewStyle().Render(tuiIndent), ItemErrorStyle.Render("⚠ unverified — "+truncatePlain(item.CurrentVer, m.ver*2)))
	default:
		return namePlain
	}
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func (s *State) renderProgressBar(total, done int) string {
	width := s.metrics().bar
	if total <= 0 {
		// Neutral empty bar (unknown total)
		return lipgloss.NewStyle().Foreground(ColorGray).Render("[" + strings.Repeat(tuiHorizontal, width) + "]")
	}

	filled := (done * width) / total
	if filled > width {
		filled = width
	}
	if done > 0 && filled == 0 {
		filled = 1 // show a sliver when progress has started
	}

	// Bracketed bar so empty and full states are equally wide and readable
	open := lipgloss.NewStyle().Foreground(ColorGray).Render("[")
	closeB := lipgloss.NewStyle().Foreground(ColorGray).Render("]")
	var mid string
	switch filled {
	case width:
		mid = lipgloss.NewStyle().Foreground(ColorGreen).Render(strings.Repeat("█", width))
	case 0:
		mid = lipgloss.NewStyle().Foreground(ColorGray).Render(strings.Repeat(tuiHorizontal, width))
	default:
		mid = lipgloss.NewStyle().Foreground(ColorGreen).Render(strings.Repeat("█", filled)) +
			lipgloss.NewStyle().Foreground(ColorGray).Render(strings.Repeat(tuiHorizontal, width-filled))
	}
	return open + mid + closeB
}

// logLines returns every log line, newest first (scrollable in the viewport).
func (s *State) logLines() []string {
	if len(s.Logs) == 0 {
		return []string{VerCurrentStyle.Render("No log entries yet")}
	}
	lines := make([]string, 0, len(s.Logs))
	for i := len(s.Logs) - 1; i >= 0; i-- {
		entry := s.Logs[i]
		icon := "✓"
		style := LogSuccessStyle
		if !entry.Success {
			icon = "✘"
			style = LogErrorStyle
		}
		line := truncatePlain(fmt.Sprintf(" %s %s %s", icon, entry.Timestamp, entry.Message), s.contentWidth())
		lines = append(lines, style.Render(line))
	}
	return lines
}

func (s *State) logWindow(height int) []string {
	// Read-only: View must not mutate State (Bubble Tea may render off the
	// update path). The stored offset is clamped by the key handlers instead.
	lines, _ := s.windowAt(s.logLines(), height, s.LogScroll)
	return lines
}

// logMaxScroll is the last valid Logs offset given the visible viewport.
func (s *State) logMaxScroll() int {
	return maxInt(0, len(s.logLines())-s.logViewportHeight())
}

// logViewportHeight is how many log lines the list area shows.
func (s *State) logViewportHeight() int {
	_, listH, _ := s.sections()
	if listH < 1 {
		return 1
	}
	return listH
}
