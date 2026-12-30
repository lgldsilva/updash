package tui

import (
	"fmt"
	"slices"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/lgldsilva/updash/internal/model"
	"github.com/lgldsilva/updash/internal/scanner"
)

func (s *State) cursorItem() *model.Item {
	items := s.CurrentItems()
	if s.Cursor < 0 || s.Cursor >= len(items) {
		return nil
	}
	return items[s.Cursor]
}

// CurrentItems contains live pointers, even when sorted and filtered. The
// owning source can have a different category from the item itself.
func (s *State) sourceAtCursor() *model.SourceSummary {
	list := s.Summaries
	switch s.ActiveTab {
	case model.TabCleanup:
		list = s.CleanItems
	case model.TabUpdates:
	default:
		return nil
	}
	item := s.cursorItem()
	if item == nil {
		return nil
	}
	var found *model.SourceSummary
	for _, sum := range list {
		if slices.Contains(sum.Items, item) {
			if found != nil || sum.Category == "" || sum.Label == "" {
				return nil
			}
			found = sum
		}
	}
	return found
}

func retryable(sum *model.SourceSummary) bool {
	return sum != nil && sourceIsInconclusive([]*model.SourceSummary{sum}, SourceIdentity{sum.Category, sum.Label})
}

func (s *State) retryHintShown() bool {
	return !s.busy() && s.ConfirmCmd == nil && !s.ShowFilter && retryable(s.sourceAtCursor())
}

func (s *State) runRetrySource() tea.Cmd {
	// After Y, the dialog closes before the async elevation probe returns.
	// Starting a scan here would invalidate the confirmed action's generation.
	if s.ConfirmCmd != nil || s.refuseBusy("Re-check") {
		return nil
	}
	sum := s.sourceAtCursor()
	switch {
	case sum == nil:
		s.LastSummary = "ⓘ Nothing to re-check — no source under the cursor"
	case !retryable(sum):
		s.LastSummary = fmt.Sprintf("ⓘ Nothing to re-check — %s has no errors or unverified checks", sum.Label)
	case s.Program != nil:
		s.retry = sum
		s.Scanning = true
		s.ScanTotal, s.ScanDone = 1, 0
		s.LastSummary, s.OperationLabel = "", sum.Label
		s.nextGeneration()
		env, program := s.snapshotEnv(), s.Program
		source := SourceIdentity{sum.Category, sum.Label}
		go func() {
			program.Send(SourceRetryDoneMsg{Generation: env.generation, Summary: env.retrySource(source)})
		}()
		return s.EnsureTick()
	}
	return nil
}

// FinishSourceRetry applies a single result on the event loop. Read the
// current selection, filter and focus here: the user can keep navigating.
func (s *State) FinishSourceRetry(msg SourceRetryDoneMsg) {
	if !s.IsCurrentGeneration(msg.Generation) || s.retry == nil || s.Ctx.Err() != nil {
		return
	}
	old, fresh := s.retry, msg.Summary
	s.retry = nil
	s.Scanning = false
	s.OperationLabel = ""
	s.ScanDone = 1
	if fresh == nil || fresh.Category != old.Category || fresh.Label != old.Label ||
		(len(fresh.Items) == 0 && retryable(fresh)) {
		s.LastSummary = fmt.Sprintf("⚠ Re-check failed for %s — no data, keeping previous results", old.Label)
		s.AddLog(s.LastSummary, false)
		return
	}

	cursor := s.cursorItem()
	focus, lost := s.carryRetrySelections(old, fresh, cursor)
	// Enter can open the focused row while the probe is running. The
	// overlay owns input until closed, so its cursor cannot move away.
	if s.ShowDetail && slices.Contains(old.Items, s.DetailItem) {
		s.DetailItem = focus
		s.ShowDetail = focus != nil
		s.DetailScroll = 0
	}
	if lost > 0 {
		s.AddLog(fmt.Sprintf("%d selection(s) dropped after re-checking %s: missing, ambiguous or no longer selectable", lost, old.Label), false)
	}
	if scanner.IsCleanupCategory(old.Category) {
		s.CleanItems = MergeSummary(s.CleanItems, fresh)
		s.logPreservedItems(fresh.Items)
	} else {
		s.Summaries = MergeSummary(s.Summaries, fresh)
	}
	s.restoreRetryCursor(cursor, focus, fresh)
	s.reportRetryOutcome(fresh)
}

func (s *State) restoreRetryCursor(cursor, focus *model.Item, fresh *model.SourceSummary) {
	if s.ActiveTab == model.TabLogs {
		return
	}
	items := s.CurrentItems()
	// An unaffected row retains its pointer even if another source changed rank.
	if i := slices.Index(items, cursor); i >= 0 {
		s.Cursor = i
		return
	}
	if i := slices.Index(items, focus); i >= 0 {
		s.Cursor = i
		return
	}
	// The error may have turned into packages, or disappeared entirely.
	for _, it := range fresh.Items {
		if itemMatchesFilter(it, s.AppliedFilter) && (isUpdateNavigable(it.Status) || isCleanupNavigable(it.Status)) {
			if i := slices.Index(items, it); i >= 0 {
				s.Cursor = i
				return
			}
		}
	}
	s.ClampCursor()
}

func (s *State) reportRetryOutcome(sum *model.SourceSummary) {
	switch {
	case retryable(sum):
		s.LastSummary = fmt.Sprintf("⚠ Re-check failed for %s — still inconclusive, see Logs tab", sum.Label)
	case countOpenInfo([]*model.SourceSummary{sum}) > 0:
		s.LastSummary = fmt.Sprintf("ⓘ Re-checked %s — informational, not verified", sum.Label)
	default:
		s.LastSummary = fmt.Sprintf("✓ Re-checked %s — conclusive", sum.Label)
		s.AddLog(fmt.Sprintf("Re-checked %s: %d outdated, %d cleanable", sum.Label,
			countStatus(sum.Items, model.StatusOutdated), countStatus(sum.Items, model.StatusCleanCandidate)), true)
		return
	}
	s.AddLog(s.LastSummary, false)
	for _, it := range sum.Items {
		if it.Status != model.StatusError && it.Status != model.StatusUnverified {
			continue
		}
		detail := it.Error
		if detail == "" {
			detail = it.CurrentVer
		}
		if detail == "" {
			detail = "no details available"
		}
		s.AddLog(fmt.Sprintf("%s — %s: %s", sum.Label, it.Name, detail), false)
	}
}
