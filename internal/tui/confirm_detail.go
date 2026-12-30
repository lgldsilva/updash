package tui

import (
	"fmt"
	"strings"

	"github.com/mattn/go-runewidth"

	"github.com/lgldsilva/updash/internal/cleaner"
	"github.com/lgldsilva/updash/internal/model"
)

// planContinuation indents the wrapped remainder of a plan line.
const planContinuation = "      "

// confirmButtonLines is the pinned button block under the scrollable body:
// one blank separator plus the Y/N row.
const confirmButtonLines = 2

// itemPlanParts lists what cleaning one item will do: the commands or
// removals cleaner.Describe reports, the entries it acts on, and what the scan
// deliberately kept, with the reason.
func itemPlanParts(it *model.Item) []string {
	parts := make([]string, 0, len(cleaner.Describe(it)))
	for _, line := range cleaner.Describe(it) {
		parts = append(parts, singleLine(line))
	}
	for _, d := range it.Details {
		parts = append(parts, singleLine("details: "+d))
	}
	for _, p := range it.Preserved {
		parts = append(parts, singleLine(fmt.Sprintf("kept: %s — %s", p.Path, p.Reason)))
	}
	return parts
}

// planDialogLines renders every item for the confirmation body. One key
// approves them all and the Logs tab is unreachable while the dialog is up, so
// nothing is left out: the body scrolls, and long lines wrap to width.
func planDialogLines(items []*model.Item, width int) []string {
	var out []string
	for _, it := range items {
		out = append(out, wrapPlain("• "+singleLine(it.Name)+" ("+string(it.Category)+")", width)...)
		for _, part := range itemPlanParts(it) {
			out = append(out, wrapPlain("    "+part, width)...)
		}
	}
	return out
}

// wrapPlain splits unstyled text into lines no wider than width, so a long
// path keeps its end instead of being cut.
func wrapPlain(text string, width int) []string {
	if width <= len(planContinuation)+1 {
		return []string{text}
	}
	var out []string
	var line strings.Builder
	used := 0
	for _, r := range text {
		w := max(runewidth.RuneWidth(r), 0)
		if used+w > width {
			out = append(out, line.String())
			line.Reset()
			line.WriteString(planContinuation)
			used = len(planContinuation)
		}
		line.WriteRune(r)
		used += w
	}
	return append(out, line.String())
}

// logCleanPlan writes one Logs line per item with the complete plan, so the
// dialog's cap never hides anything.
func (s *State) logCleanPlan(items []*model.Item) {
	for _, it := range items {
		parts := itemPlanParts(it)
		if len(parts) == 0 {
			parts = []string{"no removal reported"}
		}
		s.AddLog(fmt.Sprintf("plan %s: %s", singleLine(it.Name), strings.Join(parts, " · ")), false)
	}
}

// LogPreservedReasons records why informational cleanup rows kept entries.
// Those rows carry no action, so the reason must survive in the Logs tab.
func (s *State) LogPreservedReasons() {
	for _, sum := range s.CleanItems {
		if sum != nil {
			s.logPreservedItems(sum.Items)
		}
	}
}

func (s *State) logPreservedItems(items []*model.Item) {
	for _, it := range items {
		if it == nil || it.Status != model.StatusInfo {
			continue
		}
		for _, p := range it.Preserved {
			s.AddLog(singleLine(fmt.Sprintf("ⓘ %s kept %s — %s", it.Name, p.Path, p.Reason)), false)
		}
	}
}

// confirmBudget is how many body lines fit above the pinned buttons.
func (s *State) confirmBudget() int {
	return maxInt(1, s.bodyHeight()-confirmButtonLines-1)
}

// confirmMaxScroll is the last valid ConfirmScroll for the current body.
func (s *State) confirmMaxScroll() int {
	body, _ := s.confirmParts()
	return maxInt(0, len(body)-s.confirmBudget())
}

// confirmPageStep is how far PgUp/PgDn move. A page's first and last rows can
// be "↑/↓ N more" markers that replace a body line, so a step of the whole page
// would skip those lines; two rows less keeps every line visible on some page.
func (s *State) confirmPageStep() int {
	return maxInt(1, s.confirmBudget()-2)
}

// scrollConfirm moves the confirmation body. Keys are consumed by the dialog,
// so the list behind it does not move.
func (s *State) scrollConfirm(key string) {
	switch key {
	case "up", "k":
		s.ConfirmScroll--
	case "down", "j":
		s.ConfirmScroll++
	case "pgup":
		s.ConfirmScroll -= s.confirmPageStep()
	case "pgdown":
		s.ConfirmScroll += s.confirmPageStep()
	case "home":
		s.ConfirmScroll = 0
	case "end":
		s.ConfirmScroll = s.confirmMaxScroll()
	}
	s.ConfirmScroll = clampInt(s.ConfirmScroll, 0, s.confirmMaxScroll())
}
