package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/lgldsilva/updash/internal/model"
)

const (
	fmtProgressCount = "  %d/%d"
	hintRefresh      = "[R] refresh"
	hintRetry        = "[F5] re-check source"
)

func (s *State) pageTitle() string {
	ver := s.Version
	if ver == "" {
		ver = "dev"
	}
	title := fmt.Sprintf(" updash %s · %s", ver, s.platformName())
	if s.LatestTag != "" {
		title += fmt.Sprintf(" · latest %s", s.LatestTag)
	}
	return TitleStyle.Render(truncateStyled(title, s.contentWidth()))
}

func (s *State) platformName() string {
	switch s.Platform.OS {
	case "darwin":
		return "macOS"
	case "windows":
		return "Windows"
	default:
		if s.Platform.Distro == "" {
			return "Linux"
		}
		return strings.ToUpper(s.Platform.Distro)
	}
}

// Render paints the whole screen. The frame is always exactly bodyHeight()
// content lines tall, so the bottom border can never be pushed off-screen.
func (s *State) Render() string {
	switch {
	case s.ShowPassword:
		return s.frame(s.joinOverlay(s.passwordOverlay()))
	case s.ShowConfirm:
		return s.frame(s.joinOverlay(s.confirmOverlay()))
	case s.ShowHelp:
		return s.frame(s.joinOverlay(s.helpOverlay()))
	case s.ShowDetail:
		return s.frame(s.joinOverlay(s.detailOverlay()))
	}

	head, listH, tail := s.sections()
	lines := make([]string, 0, len(head)+listH+len(tail))
	lines = append(lines, head...)
	lines = append(lines, s.contentWindow(listH)...)
	lines = append(lines, tail...)
	return s.frame(strings.Join(s.fitBody(lines), tuiNewline))
}

// sections lays out fixed chrome (title, tabs, filter, status, footer) and
// reports how many lines are left for the scrollable body. Chrome is dropped
// from the least important end first when the terminal is too short.
func (s *State) sections() (head []string, listH int, tail []string) {
	body := s.bodyHeight()
	// One usable line: the list row matters more than the title, and keeping
	// head would make fitBody truncate the only row the user can act on.
	if body == 1 {
		return nil, 1, nil
	}

	head = []string{s.pageTitle(), s.renderTabs()}
	if s.ShowFilter {
		head = append(head, s.renderFilter())
	}

	var status []string
	if line := s.renderStatusLine(); line != "" {
		status = []string{line}
	}
	footer := strings.Split(s.renderFooter(), tuiNewline)

	avail := body - len(head) - len(status) - len(footer)
	if avail < 1 {
		footer = nil
		avail = body - len(head) - len(status)
	}
	if avail < 1 {
		status = nil
		avail = body - len(head)
	}
	for avail < 1 && len(head) > 1 {
		head = head[:len(head)-1]
		avail = body - len(head)
	}
	if avail < 1 {
		avail = 1
	}
	tail = append(status, footer...)
	return head, avail, tail
}

// fitBody trims or pads a line slice to exactly bodyHeight lines, so every
// frame has a stable height and no stale rows are left on the alt-screen.
func (s *State) fitBody(lines []string) []string {
	body := s.bodyHeight()
	if len(lines) > body {
		lines = lines[:body]
	}
	for len(lines) < body {
		lines = append(lines, "")
	}
	return lines
}

// fitOverlay lays out a dialog: the body is clipped to what remains after the
// pinned lines (input field, buttons) and the one-line footer, which are always
// kept. Blank separator lines inside the pinned block are the first thing to
// go on a very short terminal.
func (s *State) fitOverlay(body, pinned []string, footer string) []string {
	// Blank separators inside the pinned block are the first thing to give up:
	// the input field, the buttons and the footer outrank the spacing.
	for s.bodyHeight()-len(pinned)-1 < 1 {
		next := withoutFirstBlank(pinned)
		if next == nil {
			break
		}
		pinned = next
	}
	budget := s.bodyHeight() - len(pinned) - 1
	if budget < 0 {
		budget = 0
	}
	if len(body) > budget {
		body = body[:budget]
	}
	out := make([]string, 0, s.bodyHeight())
	out = append(out, body...)
	out = append(out, pinned...)
	out = append(out, footer)
	return s.fitBody(out)
}

// withoutFirstBlank returns pinned without its first blank line, or nil when
// there is no blank left to drop.
func withoutFirstBlank(pinned []string) []string {
	for i, line := range pinned {
		if line == "" {
			out := make([]string, 0, len(pinned)-1)
			out = append(out, pinned[:i]...)
			out = append(out, pinned[i+1:]...)
			return out
		}
	}
	return nil
}

// joinOverlay renders a fitted overlay as a newline-joined block.
func (s *State) joinOverlay(lines []string) string {
	return strings.Join(lines, tuiNewline)
}

// splitBody is strings.Split with trailing empty lines removed, so a builder
// that ends with a newline does not reserve a blank row.
func splitBody(text string) []string {
	lines := strings.Split(strings.TrimRight(text, tuiNewline), tuiNewline)
	if len(lines) == 1 && lines[0] == "" {
		return nil
	}
	return lines
}

func (s *State) renderTabs() string {
	tabs := []model.TabID{model.TabUpdates, model.TabCleanup, model.TabLogs}
	parts := make([]string, 0, len(tabs))
	for _, tab := range tabs {
		label := tab.String()
		var count int
		switch tab {
		case model.TabUpdates:
			count = s.TotalOutdated()
		case model.TabCleanup:
			count = s.TotalCleanable()
		}
		if count > 0 {
			label = fmt.Sprintf("%s (%d)", label, count)
		}
		if tab == s.ActiveTab {
			parts = append(parts, ActiveTabStyle.Render(label))
		} else {
			parts = append(parts, InactiveTabStyle.Render(label))
		}
	}
	return lipgloss.JoinHorizontal(lipgloss.Top, interleaveSpaces(parts)...)
}

func interleaveSpaces(parts []string) []string {
	if len(parts) <= 1 {
		return parts
	}
	out := make([]string, 0, len(parts)*2-1)
	for i, p := range parts {
		if i > 0 {
			out = append(out, tuiSpace)
		}
		out = append(out, p)
	}
	return out
}

// contentWindow returns at most height lines for the active tab.
func (s *State) contentWindow(height int) []string {
	switch s.ActiveTab {
	case model.TabUpdates:
		return s.windowRows(s.updateRows(), height)
	case model.TabCleanup:
		return s.windowRows(s.cleanupRows(), height)
	case model.TabLogs:
		return s.logWindow(height)
	default:
		return []string{"unknown tab"}
	}
}

func (s *State) renderFooter() string {
	var hints []string

	switch s.ActiveTab {
	case model.TabUpdates:
		hints = []string{
			"[↑↓] move",
			"[Space] toggle",
			"[U] update",
			"[A] all",
		}
	case model.TabCleanup:
		hints = []string{
			"[↑↓] move",
			"[Space] toggle",
			"[C] clean",
			"[A] all",
		}
	case model.TabLogs:
		hints = []string{
			"[↑↓] scroll",
		}
	}
	// F5 is offered next to R only while it has something to repeat.
	if s.retryHintShown() {
		hints = append(hints, hintRetry)
	}
	hints = append(hints, hintRefresh)

	if sel := s.SelectedCount(); sel > 0 && (s.ActiveTab == model.TabUpdates || s.ActiveTab == model.TabCleanup) {
		hints = append(hints, fmt.Sprintf("[%d selected]", sel))
	}

	if s.AppliedFilter != "" {
		hints = append(hints, fmt.Sprintf("[filter: %s]", s.AppliedFilter))
	}

	hints = append(hints, "[?] help", "[Q] quit")
	return wrapFooter(hints, s.contentWidth())
}

// renderStatusLine shows a one-line status of the current async operation.
func (s *State) renderStatusLine() string {
	switch {
	case s.Scanning:
		label := s.OperationLabel
		if label == "" {
			label = "system"
		}
		prog := ""
		if s.ScanTotal > 0 {
			prog = fmt.Sprintf("  %s  %d/%d sources",
				s.renderProgressBar(s.ScanTotal, s.ScanDone),
				s.ScanDone, s.ScanTotal)
		}
		return truncateStyled(SpinnerStyle.Render(fmt.Sprintf(" %s Scanning %s%s", s.spinnerGlyph(), label, prog)), s.contentWidth())
	case s.Updating:
		label := s.OperationLabel
		if label == "" {
			label = "packages"
		}
		prog := joinRow(
			SpinnerStyle.Render(s.spinnerGlyph()+" Updating "+label),
			lipgloss.NewStyle().Render(tuiIndent),
			s.renderProgressBar(s.UpdateTotal, s.UpdateDone),
			lipgloss.NewStyle().Render(fmt.Sprintf(fmtProgressCount, s.UpdateDone, s.UpdateTotal)),
		)
		return truncateStyled(prog, s.contentWidth())
	case s.Cleaning && s.cleanCancelRequested:
		return truncateStyled(SpinnerStyle.Render(" "+s.spinnerGlyph()+" "+s.cancelNotice()), s.contentWidth())
	case s.Cleaning:
		label := s.OperationLabel
		if label == "" {
			label = "items"
		}
		prog := joinRow(
			SpinnerStyle.Render(s.spinnerGlyph()+" Cleaning "+label),
			lipgloss.NewStyle().Render(tuiIndent),
			s.renderProgressBar(s.CleanTotal, s.CleanDone),
			lipgloss.NewStyle().Render(fmt.Sprintf(fmtProgressCount, s.CleanDone, s.CleanTotal)),
		)
		return truncateStyled(prog, s.contentWidth())
	case s.LastSummary != "":
		style := ItemOKStyle
		if strings.Contains(s.LastSummary, "failed") {
			style = ItemErrorStyle
		}
		// The leading space is added below, so the text budget is one cell
		// smaller — otherwise the ellipsis lands outside the frame.
		msg := truncatePlain(s.LastSummary+"  ·  [3] Logs  ·  [R] rescan", s.contentWidth()-1)
		return style.Render(tuiSpace + msg)
	}
	return ""
}
