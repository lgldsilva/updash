package tui

import (
	"fmt"
	"sort"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/lgldsilva/updash/internal/model"
)

// itemTabSpec parameterizes the shared update/cleanup row builder.
type itemTabSpec struct {
	summaries   []*model.SourceSummary
	scanEmpty   bool
	opActive    bool
	opVerb      string
	opTotal     int
	opDone      int
	hasItems    func(*model.SourceSummary) bool
	emptyText   string
	header      func(*model.SourceSummary) string
	itemRows    func(*model.SourceSummary, int) ([]row, int)
	compactOnly func(*model.SourceSummary) string
}

func (s *State) itemTabRows(spec itemTabSpec) []row {
	var rows []row
	add := func(text string) { rows = append(rows, row{text: text}) }

	if s.Scanning && spec.scanEmpty {
		add(SpinnerStyle.Render(fmt.Sprintf(" %s Waiting for scan results...", s.spinnerGlyph())))
		add("")
	}
	if spec.opActive {
		add(truncateStyled(s.opProgressLine(spec.opVerb, spec.opTotal, spec.opDone), s.contentWidth()))
		add("")
	}

	flat := 0
	first := true
	for _, summary := range spec.summaries {
		if summary == nil || len(summary.Items) == 0 {
			continue
		}
		if spec.hasItems != nil && !spec.hasItems(summary) {
			continue
		}
		compact := ""
		if spec.compactOnly != nil {
			compact = spec.compactOnly(summary)
		}
		itemRows, next := spec.itemRows(summary, flat)
		// The applied filter hides rows from navigation, so it must hide them
		// from the paint too — otherwise the cursor highlights a row it is not
		// actually on. Sources left with nothing visible are dropped whole.
		if len(itemRows) == 0 && compact == "" {
			continue
		}
		if !first {
			add("")
		}
		first = false
		add(spec.header(summary))
		rows = append(rows, itemRows...)
		flat = next
		if compact != "" {
			add(compact)
		}
	}

	switch {
	case s.AppliedFilter != "" && len(rows) == 0:
		add("")
		add(" " + VerCurrentStyle.Render(fmt.Sprintf("No items match /%s", s.AppliedFilter)))
	case s.AppliedFilter == "" && spec.emptyText != "":
		// Truthfulness copy (up to date / inconclusive / informational) is
		// shown alongside the rows: an info-only scan renders its rows and
		// still explains that nothing is actionable.
		add("")
		add(" " + spec.emptyText)
	}
	return rows
}

func (s *State) opProgressLine(verb string, total, done int) string {
	label := ""
	if s.OperationLabel != "" {
		label = tuiSpace + s.OperationLabel
	}
	return joinRow(
		SpinnerStyle.Render(s.spinnerGlyph()+tuiSpace+verb+label),
		lipgloss.NewStyle().Render(tuiIndent),
		s.renderProgressBar(total, done),
		lipgloss.NewStyle().Render(fmt.Sprintf(fmtProgressCount, done, total)),
	)
}

func (s *State) updateRows() []row {
	updateProblems := scanProblemCount(s.Summaries)
	updateNonAffirmative := scanNonAffirmativeCount(s.Summaries)
	empty := ""
	switch {
	case s.TotalOutdated() == 0 && updateProblems > 0:
		empty = ItemErrorStyle.Render("⚠ No outdated packages — source state is inconclusive (see Logs tab)")
	case s.TotalOutdated() == 0 && updateNonAffirmative > 0:
		empty = VerCurrentStyle.Render("ⓘ No outdated packages — source state is informational, not verified")
	case s.TotalOutdated() == 0 && s.TotalHeld() > 0 && !s.Scanning:
		empty = VerCurrentStyle.Render(fmt.Sprintf("ⓘ Nothing to update — %d held", s.TotalHeld()))
	case s.TotalOutdated() == 0 && updateNonAffirmative == 0 && !s.Scanning:
		empty = ItemOKStyle.Render("✓ All packages are up to date")
	}
	return s.itemTabRows(itemTabSpec{
		summaries: orderForDisplay(s.Summaries),
		scanEmpty: len(s.Summaries) == 0,
		opActive:  s.Updating && s.UpdateTotal > 0,
		opVerb:    "Updating",
		opTotal:   s.UpdateTotal,
		opDone:    s.UpdateDone,
		emptyText: empty,
		header:    s.renderCategoryHeader,
		itemRows:  s.updateItemRows,
		compactOnly: func(summary *model.SourceSummary) string {
			if hasUpdateItems(summary) {
				return ""
			}
			return s.agentUpToDateLine(summary)
		},
	})
}

func (s *State) cleanupRows() []row {
	cleanupProblems := scanProblemCount(s.CleanItems)
	cleanupNonAffirmative := scanNonAffirmativeCount(s.CleanItems)
	empty := ""
	switch {
	case s.TotalCleanable() == 0 && cleanupProblems > 0:
		empty = ItemErrorStyle.Render("⚠ Nothing to clean — source state is inconclusive (see Logs tab)")
	case s.TotalCleanable() == 0 && cleanupNonAffirmative > 0:
		empty = VerCurrentStyle.Render("ⓘ No cleanup candidates — source inventory is informational, not verified")
	case s.TotalCleanable() == 0 && !s.Scanning:
		empty = ItemOKStyle.Render("✓ Nothing to clean")
	}
	return s.itemTabRows(itemTabSpec{
		summaries: orderForDisplay(s.CleanItems),
		scanEmpty: len(s.CleanItems) == 0,
		opActive:  s.Cleaning && s.CleanTotal > 0,
		opVerb:    "Cleaning",
		opTotal:   s.CleanTotal,
		opDone:    s.CleanDone,
		hasItems:  hasCleanupItems,
		emptyText: empty,
		header:    s.renderCleanupCategoryHeader,
		itemRows:  s.cleanupItemRows,
	})
}

// renderUpdatesTab is the full Updates tab content (no viewport clipping).
func (s *State) renderUpdatesTab() string { return rowsString(s.updateRows()) }

// renderCleanupTab is the full Cleanup tab content (no viewport clipping).
func (s *State) renderCleanupTab() string { return rowsString(s.cleanupRows()) }

func scanProblemCount(summaries []*model.SourceSummary) int {
	var problems int
	for _, summary := range summaries {
		problems += countStatus(summary.Items, model.StatusError)
		problems += countStatus(summary.Items, model.StatusUnverified)
	}
	return problems
}

func scanNonAffirmativeCount(summaries []*model.SourceSummary) int {
	return scanProblemCount(summaries) + countOpenInfo(summaries)
}

// displayRank orders sources by how much they need attention: actionable
// rows first, then problems, then informational/healthy inventory. Without
// it, a 25-package apt source sorted alphabetically hid the two real updates
// below the fold.
//
// The in-flight states (updating/cleaning) and the finished ones (done/cleaned)
// share the top rank with outdated/cleanable: a source must not move while its
// batch runs, or the cursor would slide onto a different package mid-selection.
func displayRank(summary *model.SourceSummary) int {
	for _, it := range summary.Items {
		if it == nil {
			continue
		}
		switch it.Status {
		case model.StatusOutdated, model.StatusCleanCandidate,
			model.StatusUpdating, model.StatusCleaning,
			model.StatusDone, model.StatusCleaned:
			return 0
		}
	}
	for _, it := range summary.Items {
		if it == nil {
			continue
		}
		if it.Status == model.StatusError || it.Status == model.StatusUnverified {
			return 1
		}
	}
	return 2
}

// orderForDisplay returns a copy of summaries sorted by displayRank, keeping
// the state's canonical order untouched (stable within a rank).
func orderForDisplay(summaries []*model.SourceSummary) []*model.SourceSummary {
	if len(summaries) < 2 {
		return summaries
	}
	out := make([]*model.SourceSummary, len(summaries))
	copy(out, summaries)
	sort.SliceStable(out, func(i, j int) bool {
		ri, rj := displayRank(out[i]), displayRank(out[j])
		if ri != rj {
			return ri < rj
		}
		if out[i].Category != out[j].Category {
			return out[i].Category < out[j].Category
		}
		return out[i].Label < out[j].Label
	})
	return out
}

func (s *State) agentUpToDateLine(summary *model.SourceSummary) string {
	if summary.Total == 0 || !summaryItemsAffirmativelyOK(summary.Items) {
		return ""
	}
	var msg string
	switch summary.Category {
	case model.CatAgent:
		msg = fmt.Sprintf("✓ %d installed, up to date", summary.Total)
	case model.CatOpenCodePlugins:
		msg = "✓ plugins up to date"
	default:
		return ""
	}
	return joinRow(lipgloss.NewStyle().Render(strings.Repeat(tuiSpace, 4)), ItemOKStyle.Render(msg))
}

func summaryItemsAffirmativelyOK(items []*model.Item) bool {
	if len(items) == 0 {
		return false
	}
	for _, item := range items {
		if item == nil || item.Status != model.StatusOK {
			return false
		}
	}
	return true
}

// renderCategoryHeader builds the progress header for a summary category.
// Always reads live item statuses so counts stay accurate after updates/rescans.
// Layout scales with terminal width via metrics().
func (s *State) renderCategoryHeader(summary *model.SourceSummary) string {
	m := s.metrics()
	prog := computeCategoryProgress(summary.Items)
	total := summary.Total
	if total == 0 {
		total = len(summary.Items)
	}
	done := prog.ok + prog.done
	outdated := prog.outdated
	updating := prog.updating
	errors := prog.errors

	// iconCell keeps emoji at exactly 2 cols so the right border doesn't drift
	label := padRight(iconCell(summary.Icon)+tuiSpace+summary.Label, m.catLabel)
	count := padLeft(fmt.Sprintf("%d/%d", done, total), 5)

	parts := []string{
		CatLabelStyle.Render(label),
		lipgloss.NewStyle().Render(tuiSpace),
		s.renderProgressBar(total, done),
		lipgloss.NewStyle().Foreground(ColorGray).Render(tuiSpace + count),
	}
	if updating > 0 {
		parts = append(parts, lipgloss.NewStyle().Foreground(ColorGray).Render(tuiBulletGap), SpinnerStyle.Render(fmt.Sprintf("%d updating", updating)))
	}
	if outdated > 0 {
		parts = append(parts, lipgloss.NewStyle().Foreground(ColorGray).Render(tuiBulletGap), VerNewStyle.Render(fmt.Sprintf("%d outdated", outdated)))
	}
	if errors > 0 {
		parts = append(parts, lipgloss.NewStyle().Foreground(ColorGray).Render(tuiBulletGap), ItemErrorStyle.Render(fmt.Sprintf("%d errors", errors)))
	}
	return truncateStyled(joinRow(parts...), m.width)
}

func (s *State) renderCleanupCategoryHeader(summary *model.SourceSummary) string {
	label := padRight(iconCell(summary.Icon)+tuiSpace+summary.Label, s.metrics().catLabel)
	header := CatLabelStyle.Render(label)
	if totalReclaim := sumReclaimable(summary); totalReclaim != "" {
		header = joinRow(header, lipgloss.NewStyle().Render(tuiIndent), ReclaimStyle.Render(totalReclaim))
	}
	return truncateStyled(header, s.contentWidth())
}

func sumReclaimable(summary *model.SourceSummary) string {
	var parts []string
	for _, it := range summary.Items {
		if it.Reclaimable != "" && it.Reclaimable != "0 versions" {
			parts = append(parts, it.Reclaimable)
		}
	}
	return strings.Join(parts, " + ")
}

// hasCleanupItems checks if a summary has any cleanup candidates.
// StatusError is included so scan failures stay visible on the Cleanup tab
// (isCleanupNavigable also lists them — the two must stay in sync).
func hasCleanupItems(s *model.SourceSummary) bool {
	for _, it := range s.Items {
		switch it.Status {
		case model.StatusCleanCandidate, model.StatusCleaning, model.StatusCleaned, model.StatusError, model.StatusInfo, model.StatusUnverified:
			return true
		}
	}
	return false
}
