package main

import (
	"context"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/lgldsilva/updash/internal/model"
	"github.com/lgldsilva/updash/internal/scanner"
	"github.com/lgldsilva/updash/internal/tui"
)

const retryNpmLabel = "npm (global)"

type retryHarness struct {
	m     *bubbleModel
	state *tui.State
	msgs  chanSender
}

func newRetryHarness(t *testing.T, fresh func() *model.SourceSummary) *retryHarness {
	t.Helper()
	h := &retryHarness{msgs: make(chanSender, 64)}
	cur := tui.CurrentSeams()
	cur.EnabledSources = func(model.PlatformInfo, bool) []scanner.Source { return []scanner.Source{&scanner.NpmSource{}} }
	cur.ScanSource = func(context.Context, scanner.Source, model.PlatformInfo) *model.SourceSummary { return fresh() }
	t.Cleanup(tui.SetSeams(cur))

	h.state = tui.NewWithVersion("", "")
	h.state.Program = h.msgs
	h.state.Width, h.state.Height = 100, 30
	h.state.Summaries = []*model.SourceSummary{
		{Category: model.CatApt, Label: "apt", Items: []*model.Item{
			{Name: "curl", Category: model.CatApt, Status: model.StatusOutdated, Selected: true},
		}},
		{Category: model.CatNpm, Label: retryNpmLabel, Items: []*model.Item{
			{Name: "cli", Prefix: "", Category: model.CatNpm, Status: model.StatusOutdated, Selected: true},
			{Name: "npm prefix /home/u/.npm-global", Category: model.CatNpm, Status: model.StatusUnverified, CurrentVer: "npm outdated timed out"},
		}},
	}
	// Rows: apt's curl, npm's cli, the unverified prefix. F5 is pressed there.
	h.state.Cursor = 2
	h.m = &bubbleModel{state: h.state, program: h.msgs}
	return h
}

func (h *retryHarness) pressF5() tea.Cmd {
	_, cmd := h.m.Update(tea.KeyMsg{Type: tea.KeyF5})
	return cmd
}

func (h *retryHarness) pump(t *testing.T) {
	t.Helper()
	for h.state.Scanning {
		h.m.Update(h.response(t))
	}
}

func (h *retryHarness) response(t *testing.T) tea.Msg {
	t.Helper()
	select {
	case msg := <-h.msgs:
		return msg
	case <-time.After(5 * time.Second):
		t.Fatal("no response")
		return nil
	}
}

func npmSummary(items ...*model.Item) *model.SourceSummary {
	return &model.SourceSummary{Category: model.CatNpm, Label: retryNpmLabel, Icon: "⬡", Items: items}
}

func TestRetrySource_ThroughUpdateKeepsSelectionsAndCursor(t *testing.T) {
	active := &model.Item{Name: "cli", Prefix: "", Category: model.CatNpm, Status: model.StatusOutdated, CurrentVer: "1.0.0", AvailableVer: "2.0.0"}
	legacy := &model.Item{Name: "cli", Prefix: "/home/u/.npm-global", Category: model.CatNpm, Status: model.StatusOutdated, CurrentVer: "1.0.0", AvailableVer: "2.0.0"}
	h := newRetryHarness(t, func() *model.SourceSummary { return npmSummary(active, legacy) })
	curl := h.state.Summaries[0].Items[0]
	curl.Selected = false
	for _, key := range []tea.KeyType{tea.KeyHome, tea.KeySpace, tea.KeyEnd} {
		h.m.Update(tea.KeyMsg{Type: key})
	}

	if cmd := h.pressF5(); cmd == nil {
		t.Fatal("F5 must schedule the spinner")
	}
	if !h.state.Scanning || h.state.OperationLabel != retryNpmLabel || h.state.ScanTotal != 1 {
		t.Fatalf("re-check not in flight: scanning=%v label=%q total=%d", h.state.Scanning, h.state.OperationLabel, h.state.ScanTotal)
	}
	if !strings.Contains(h.state.Render(), "curl") || !strings.Contains(h.state.Render(), "apt") {
		t.Fatal("the other sources must stay visible while one is re-checked")
	}
	h.pump(t)

	h.assertRetryResult(t, active, legacy, curl)
}

func (h *retryHarness) assertRetryResult(t *testing.T, active, legacy, curl *model.Item) {
	t.Helper()
	if h.state.Scanning || h.state.ScanDone != 1 {
		t.Fatalf("scan counters after the re-check: scanning=%v done=%d", h.state.Scanning, h.state.ScanDone)
	}
	if !active.Selected {
		t.Fatal("npm's selected package lost its checkbox")
	}
	if legacy.Selected {
		t.Fatal("the namesake in another prefix inherited the checkbox")
	}
	if !curl.Selected || h.state.Summaries[0].Items[0] != curl {
		t.Fatal("the selection on apt changed")
	}
	items := h.state.CurrentItems()
	if len(items) != 3 || items[1] != active || items[2] != legacy {
		t.Fatalf("rows after the re-check = %v", items)
	}
	if h.state.Cursor != 1 {
		t.Fatalf("cursor=%d, want npm's first row (the unverified row is gone)", h.state.Cursor)
	}
	if out := h.state.Render(); strings.Contains(out, "timed out") {
		t.Fatalf("the old error row is still rendered:\n%s", out)
	}
	if h.state.LastSummary != "✓ Re-checked "+retryNpmLabel+" — conclusive" {
		t.Fatalf("summary = %q", h.state.LastSummary)
	}
	if last := h.state.Logs[len(h.state.Logs)-1]; !last.Success || !strings.Contains(last.Message, "Re-checked "+retryNpmLabel+": 2 outdated, 0 cleanable") {
		t.Fatalf("log = %+v", last)
	}
}

// A late answer from a cancelled re-check must not replace a row.
func TestRetrySource_LateMessagesAfterCancelAreIgnored(t *testing.T) {
	fresh := npmSummary(&model.Item{Name: "cli", Category: model.CatNpm, Status: model.StatusOutdated})
	h := newRetryHarness(t, func() *model.SourceSummary { return fresh })
	oldSum := h.state.Summaries[1]
	oldRow := oldSum.Items[1]

	h.pressF5()
	late := h.response(t)
	oldCtx := h.state.Ctx
	h.m.Update(tea.KeyMsg{Type: tea.KeyEsc}) // the user gives up before the answer arrives
	if oldCtx.Err() == nil || h.state.Scanning || h.state.LastSummary != "Cancelled" {
		t.Fatalf("Esc did not cancel the re-check: scanning=%v summary=%q", h.state.Scanning, h.state.LastSummary)
	}
	h.pressF5()
	h.m.Update(late)
	if !h.state.Scanning || h.state.Summaries[1] != oldSum || oldSum.Items[1] != oldRow {
		t.Fatal("the cancelled worker replaced the rows or completed a newer scan")
	}
	h.pump(t)
	if h.state.Summaries[1] != fresh {
		t.Fatal("the new generation did not complete")
	}
}

func TestRetrySource_FullScanAfterCancelledRetryCompletesAsFullScan(t *testing.T) {
	fresh := npmSummary(&model.Item{Name: "cli", Category: model.CatNpm, Status: model.StatusOutdated})
	h := newRetryHarness(t, func() *model.SourceSummary { return fresh })

	h.pressF5()
	h.m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	h.m.Update(h.response(t))

	h.m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("R")})
	if !h.state.Scanning || h.state.ScanTotal != 1 {
		t.Fatalf("R did not start a full scan: scanning=%v total=%d", h.state.Scanning, h.state.ScanTotal)
	}
	h.pump(t)
	if last := h.state.Logs[len(h.state.Logs)-1]; !strings.Contains(last.Message, "Scan complete") {
		t.Fatalf("the full scan did not report as a full scan: %+v", last)
	}
	if h.state.Summaries[1].Items[0] != fresh.Items[0] {
		t.Fatalf("the full scan did not merge the npm summary: %+v", h.state.Summaries[1].Items)
	}
}

func TestRetrySource_StillFailingReportsIt(t *testing.T) {
	h := newRetryHarness(t, func() *model.SourceSummary {
		return npmSummary(&model.Item{Name: "npm prefix /home/u/.npm-global", Category: model.CatNpm, Status: model.StatusUnverified, CurrentVer: "npm outdated timed out"})
	})
	h.pressF5()
	h.pump(t)
	if !strings.Contains(h.state.LastSummary, "still inconclusive") {
		t.Fatalf("summary = %q", h.state.LastSummary)
	}
	items := h.state.CurrentItems()
	if len(items) != 2 || h.state.Cursor != 1 || !strings.HasPrefix(items[1].Name, "npm prefix ") {
		t.Fatalf("cursor=%d over %v, want the unverified row it was pressed on", h.state.Cursor, items)
	}
	if last := h.state.Logs[len(h.state.Logs)-1].Message; !strings.Contains(last, "timed out") {
		t.Fatalf("the cause must be in the Logs tab, got %q", last)
	}
}

func TestRetrySource_AmbiguousBeforeScan(t *testing.T) {
	item := &model.Item{Name: "cli", Status: model.StatusOutdated}
	h := newRetryHarness(t, func() *model.SourceSummary { return npmSummary(item) })
	old := h.state.Summaries[1]
	old.Items = append(old.Items, &model.Item{Name: "cli", Status: model.StatusOutdated})
	h.pressF5()
	h.pump(t)
	if item.Selected {
		t.Fatal("an ambiguous original selection was restored")
	}
}

func TestRetrySource_AtomicCompletion(t *testing.T) {
	h := newRetryHarness(t, func() *model.SourceSummary { return npmSummary() })
	h.pressF5()
	h.m.Update(h.response(t))
	if h.state.Scanning || len(h.state.CurrentItems()) != 1 || h.state.Cursor != 0 {
		t.Fatal("the empty result, cursor and completion must be applied together")
	}
}

func TestRetrySource_MissingEvidence(t *testing.T) {
	for _, tc := range []struct {
		name string
		sum  *model.SourceSummary
	}{
		{"missing", nil},
		{"empty error", &model.SourceSummary{Category: model.CatNpm, Label: retryNpmLabel, ErrorCount: 1}},
		{"open info", npmSummary(&model.Item{Name: "cli", Status: model.StatusInfo})},
		{"wrong source", &model.SourceSummary{Category: model.CatApt, Label: "apt"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newRetryHarness(t, func() *model.SourceSummary { return tc.sum })
			old, apt := h.state.Summaries[1], h.state.Summaries[0]
			h.pressF5()
			h.pump(t)
			if strings.Contains(h.state.LastSummary, "✓") || strings.Contains(h.state.Render(), "All packages are up to date") {
				t.Errorf("reported success without evidence: %q", h.state.LastSummary)
			}
			if h.state.Summaries[0] != apt {
				t.Error("an unrelated source was replaced")
			}
			if (tc.sum == nil || len(tc.sum.Items) == 0) && h.state.Summaries[1] != old {
				t.Error("missing result removed retry target")
			}
		})
	}
}

func TestRetrySource_CursorStaysInSource(t *testing.T) {
	h := newRetryHarness(t, func() *model.SourceSummary {
		return npmSummary(&model.Item{Name: "new", Category: model.CatNpm, Status: model.StatusOutdated})
	})
	other := &model.SourceSummary{Category: model.CatAgent, Label: "other", Items: []*model.Item{
		{Name: "npm prefix /home/u/.npm-global", Category: model.CatNpm, Status: model.StatusInfo},
	}}
	h.state.Summaries = append(h.state.Summaries, other)
	h.pressF5()
	h.pump(t)
	if got := h.state.CurrentItems()[h.state.Cursor].Name; got != "new" {
		t.Fatalf("cursor jumped to another source's namesake: %q", got)
	}
}

func TestRetrySource_NavigationWhileWaiting(t *testing.T) {
	fresh := &model.Item{Name: "cli", Category: model.CatNpm, Status: model.StatusOutdated}
	h := newRetryHarness(t, func() *model.SourceSummary {
		return npmSummary(
			&model.Item{Name: "another", Category: model.CatNpm, Status: model.StatusOutdated}, fresh)
	})
	h.pressF5()
	h.m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/npm")})
	h.m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	h.m.Update(tea.KeyMsg{Type: tea.KeySpace})
	h.pump(t)
	if fresh.Selected || h.state.AppliedFilter != "npm" || h.state.Cursor != 1 || h.state.CurrentItems()[1] != fresh {
		t.Fatalf("lost live navigation: selected=%v filter=%q cursor=%d", fresh.Selected, h.state.AppliedFilter, h.state.Cursor)
	}
}

func TestRetrySource_FilterHidesResult(t *testing.T) {
	h := newRetryHarness(t, func() *model.SourceSummary {
		return npmSummary(&model.Item{Name: "cli", Category: model.CatNpm, Status: model.StatusOK})
	})
	h.m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/prefix")})
	h.m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	h.pressF5()
	h.pump(t)
	if h.state.AppliedFilter != "prefix" || h.state.Cursor != 0 || len(h.state.CurrentItems()) != 0 || !strings.Contains(h.state.Render(), "No items match /prefix") {
		t.Fatal("filter or cursor lost when the only matching row disappeared")
	}
}

func TestRetrySource_QuitInvalidatesReply(t *testing.T) {
	h := newRetryHarness(t, func() *model.SourceSummary { return npmSummary() })
	old := h.state.Summaries[1]
	h.pressF5()
	reply := h.response(t)
	h.m.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
	h.m.Update(reply)
	if h.state.Summaries[1] != old {
		t.Fatal("applied response after quit cancelled the scan")
	}
}
