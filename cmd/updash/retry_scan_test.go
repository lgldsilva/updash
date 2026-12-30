package main

import (
	"context"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/lgldsilva/updash/internal/model"
	"github.com/lgldsilva/updash/internal/tui"
)

func TestRetrySource_RefreshDuringPendingElevation(t *testing.T) {
	fresh := npmSummary()
	h := newRetryHarness(t, func() *model.SourceSummary { return fresh })
	cur := tui.CurrentSeams()
	cur.CanElevateWithoutPassword = func(context.Context) bool { return true }
	t.Cleanup(tui.SetSeams(cur))
	s := h.state
	s.ShowConfirm = true
	s.PendingUpdateItems = s.Summaries[0].Items
	s.PendingUpdateRequiresElevation = true
	runs := 0
	s.ConfirmCmd = func(tui.Sender) tea.Cmd {
		runs++
		return nil
	}

	_, probe := h.m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("Y")})
	if probe == nil || s.ShowConfirm || s.ConfirmCmd == nil || runs != 0 {
		t.Fatal("expected a pending elevation probe after Y")
	}
	gen := s.Generation
	h.m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("R")})
	if s.Scanning || s.Generation != gen {
		h.pump(t) // drain any unexpected scan before restoring the test seams
		t.Fatalf("R started a scan during elevation: generation %d -> %d", gen, s.Generation)
	}
	if !strings.Contains(h.m.View(), "Refresh skipped — confirmed action pending") {
		t.Errorf("missing refresh warning: %q", s.LastSummary)
	}
	h.m.Update(probe())
	if runs != 1 || s.ConfirmCmd != nil {
		t.Fatal("the elevation result did not complete the confirmed action exactly once")
	}
	h.pressF5()
	h.pump(t)
	if s.Summaries[1] != fresh {
		t.Fatal("F5 remained blocked after the action completed")
	}
}

func TestRetrySource_FullScanAfterCancelledRetryCompletesAsFullScan(t *testing.T) {
	stale := npmSummary(&model.Item{Name: "stale", Category: model.CatNpm, Status: model.StatusOutdated})
	fresh := npmSummary(&model.Item{Name: "fresh", Category: model.CatNpm, Status: model.StatusOutdated})
	result := stale
	h := newRetryHarness(t, func() *model.SourceSummary { return result })
	s := h.state
	old := s.Summaries[1]
	h.pressF5()
	late := h.response(t).(tui.SourceRetryDoneMsg)
	h.m.Update(tea.KeyMsg{Type: tea.KeyEsc})

	result = fresh
	h.m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("R")})
	defer h.pump(t) // also drain the scan if a progress assertion fails
	gen := s.Generation
	if !s.Scanning || gen == late.Generation || late.Summary != stale || s.ScanTotal != 1 || s.ScanDone != 0 {
		t.Fatal("expected a new full scan with a stale F5 reply still in flight")
	}
	h.m.Update(late)
	if !s.Scanning || s.Generation != gen || s.ScanTotal != 1 || s.ScanDone != 0 || s.Summaries[1] != old {
		t.Fatal("the cancelled F5 reply changed the full scan or its results")
	}
	h.pump(t)
	if s.Generation != gen || s.ScanDone != 1 || s.ScanTotal != 1 || s.Summaries[1] != fresh {
		t.Fatal("the full scan did not finish with its own progress and result")
	}
	if last := s.Logs[len(s.Logs)-1]; !strings.Contains(last.Message, "Scan complete") {
		t.Fatalf("the full scan did not report as a full scan: %+v", last)
	}
}
