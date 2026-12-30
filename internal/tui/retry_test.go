package tui

import (
	"context"
	"strings"
	"testing"
	"testing/quick"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/lgldsilva/updash/internal/model"
	"github.com/lgldsilva/updash/internal/scanner"
)

type retrySender chan tea.Msg

func (c retrySender) Send(msg tea.Msg) { c <- msg }

const npmLabel = "npm (global)"

// npmErrorState: npm (global) failed; Homebrew has a selected outdated
// package the user wants to keep marked while only npm is re-checked.
func npmErrorState() *State {
	s := NewWithVersion("", "")
	s.Summaries = []*model.SourceSummary{
		{Category: model.CatBrew, Label: "Homebrew", Items: []*model.Item{
			{Name: "btop", Category: model.CatBrew, Status: model.StatusOutdated, Selected: true},
		}},
		{Category: model.CatNpm, Label: npmLabel, Items: []*model.Item{
			{Name: npmLabel, Category: model.CatNpm, Status: model.StatusError, CurrentVer: "scan timed out"},
		}},
	}
	// Outdated rows rank first, so the npm error row is the second one.
	s.Cursor = 1
	return s
}

func TestHandleKey_F5IsGatedToItemTabs(t *testing.T) {
	cases := []struct {
		tab  model.TabID
		want KeyAction
	}{
		{model.TabUpdates, KeyRetrySource},
		{model.TabCleanup, KeyRetrySource},
		{model.TabLogs, KeyNone},
	}
	for _, tc := range cases {
		s := NewWithVersion("", "")
		s.ActiveTab = tc.tab
		if got := s.HandleKey("f5"); got != tc.want {
			t.Errorf("HandleKey(f5) on %v = %v, want %v", tc.tab, got, tc.want)
		}
	}
}

// F5 is for a source whose check failed: a conclusive one has nothing to
// repeat, a busy dashboard refuses, and an empty list has no row to act on.
func TestRunRetrySource_RefusesOutsideItsPurpose(t *testing.T) {
	t.Run("conclusive source", func(t *testing.T) {
		s := NewWithVersion("", "")
		s.Summaries = []*model.SourceSummary{{Category: model.CatBrew, Label: "Homebrew", Items: []*model.Item{
			{Name: "btop", Category: model.CatBrew, Status: model.StatusOutdated},
		}}}
		if cmd := s.HandleAction(KeyRetrySource); cmd != nil || s.Scanning {
			t.Fatal("a healthy source must not be re-probed")
		}
		if !strings.Contains(s.LastSummary, "Nothing to re-check") || !strings.Contains(s.LastSummary, "Homebrew") || strings.Contains(s.LastSummary, "failed") {
			t.Fatalf("silent dead key: summary = %q", s.LastSummary)
		}
	})
	t.Run("empty list", func(t *testing.T) {
		s := NewWithVersion("", "")
		if cmd := s.HandleAction(KeyRetrySource); cmd != nil || s.Scanning {
			t.Fatal("nothing under the cursor must start no scan")
		}
		if !strings.Contains(s.LastSummary, "Nothing to re-check") {
			t.Fatalf("summary = %q", s.LastSummary)
		}
	})
	t.Run("operation in progress", func(t *testing.T) {
		s := npmErrorState()
		s.Updating = true
		if cmd := s.HandleAction(KeyRetrySource); cmd != nil || s.retry != nil {
			t.Fatal("F5 must not start a re-check while updating")
		}
		if !strings.Contains(s.LastSummary, "Operation in progress") {
			t.Fatalf("summary = %q", s.LastSummary)
		}
	})
}

// The footer advertises F5 only where it does something: an item tab, no
// operation running, and a failed source under the cursor.
func TestRetryHintAndHelp(t *testing.T) {
	s := npmErrorState()
	if footer := s.renderFooter(); !strings.Contains(footer, "[F5]") {
		t.Fatalf("failed source under the cursor must advertise F5: %q", footer)
	}
	s.Cursor = 0 // Homebrew's conclusive row
	if footer := s.renderFooter(); strings.Contains(footer, "[F5]") {
		t.Fatalf("conclusive source must not advertise F5: %q", footer)
	}
	s.Cursor = 1
	s.ShowFilter = true
	if strings.Contains(s.Render(), "[F5]") {
		t.Fatal("filter input must not offer F5")
	}
	s.ShowFilter = false
	s.Scanning = true
	if footer := s.renderFooter(); strings.Contains(footer, "[F5]") {
		t.Fatalf("a busy dashboard must not advertise F5: %q", footer)
	}
	s.Scanning = false
	s.ActiveTab = model.TabLogs
	if footer := s.renderFooter(); strings.Contains(footer, "[F5]") {
		t.Fatalf("Logs tab must not advertise F5: %q", footer)
	}

	s.ActiveTab = model.TabUpdates
	s.ShowHelp = true
	if out := s.Render(); !strings.Contains(out, "F5") {
		t.Fatalf("help must list F5:\n%s", out)
	}
}

func TestRetrySource_OnlyOneCache(t *testing.T) {
	goCache := &scanner.GoCleanSource{}
	npmCache := &scanner.NpmCleanSource{}
	old := &model.SourceSummary{Category: model.CatCache, Label: goCache.Label(), Items: []*model.Item{
		{Name: "cache", Status: model.StatusError},
	}}
	other := &model.SourceSummary{Category: model.CatCache, Label: npmCache.Label(), Items: []*model.Item{
		{Name: "cache", Status: model.StatusError},
		{Name: "other", Status: model.StatusInfo, Preserved: []model.Preserved{{Path: "/other", Reason: "unrelated"}}},
	}}
	fresh := &model.SourceSummary{Category: model.CatCache, Label: goCache.Label(), Items: []*model.Item{
		{Name: "cache", Status: model.StatusCleanCandidate},
		{Name: "retained", Status: model.StatusInfo, Preserved: []model.Preserved{{Path: "/keep", Reason: "in use"}}},
	}}
	var probed []string
	overrideSeams(t, func(mock *Seams) {
		mock.EnabledSources = func(_ model.PlatformInfo, cleanup bool) []scanner.Source {
			if !cleanup {
				t.Error("cleanup sources omitted")
			}
			return []scanner.Source{npmCache, goCache}
		}
		mock.ScanSource = func(_ context.Context, src scanner.Source, _ model.PlatformInfo) *model.SourceSummary {
			probed = append(probed, src.Label())
			return fresh
		}
	})
	s := NewWithVersion("", "")
	s.ActiveTab = model.TabCleanup
	s.CleanItems = []*model.SourceSummary{old, other}
	retryAndWait(t, s)
	if !logContains(s, "/keep — in use") || logContains(s, "/other") {
		t.Errorf("expected preserved reasons only from the retry: %+v", s.Logs)
	}
	if len(probed) != 1 || probed[0] != goCache.Label() || s.CleanItems[0] != fresh || s.CleanItems[1] != other || len(s.Summaries) != 0 {
		t.Fatalf("wrong cache replaced: probes=%v rows=%v", probed, s.CleanItems)
	}
}

func retryAndWait(t *testing.T, s *State) {
	t.Helper()
	msgs := make(retrySender, 1)
	s.Program = msgs
	s.HandleAction(s.HandleKey("f5"))
	select {
	case msg := <-msgs:
		s.FinishSourceRetry(msg.(SourceRetryDoneMsg))
	case <-time.After(5 * time.Second):
		t.Fatal("missing retry response")
	}
}

func TestRetrySource_UnknownOrAmbiguousSource(t *testing.T) {
	for _, sources := range [][]scanner.Source{nil, {&scanner.NpmSource{}, &scanner.NpmSource{}}} {
		overrideSeams(t, func(mock *Seams) {
			mock.EnabledSources = func(model.PlatformInfo, bool) []scanner.Source { return sources }
		})
		s := npmErrorState()
		old := s.Summaries[1]
		retryAndWait(t, s)
		if s.Scanning || s.Summaries[1] != old || !strings.Contains(s.LastSummary, "no data") || !strings.Contains(s.LastSummary, "failed") {
			t.Fatal("missing source must leave the previous results visible")
		}
	}
}

func TestRetrySource_OverlayAndBusy(t *testing.T) {
	s := npmErrorState()
	s.Program = make(retrySender, 1)
	for _, flag := range []*bool{&s.ShowHelp, &s.ShowDetail, &s.ShowConfirm, &s.ShowFilter, &s.ShowPassword, &s.Updating, &s.Cleaning, &s.Scanning} {
		*flag = true
		s.HandleAction(s.HandleKey("f5"))
		if s.retry != nil || s.Generation != 0 {
			t.Fatal("F5 started while input was blocked")
		}
		*flag = false
	}
}

func TestRetrySelectionsRejectUnsafeMatches(t *testing.T) {
	old := &model.SourceSummary{Items: []*model.Item{
		{Name: "gone", Selected: true}, {Name: "dup", Selected: true}, {Name: "held", Selected: true},
		{Selected: true}, {Name: "renamed", PackageID: "id", Selected: true},
	}}
	fresh := &model.SourceSummary{Items: []*model.Item{
		{Name: "dup", Status: model.StatusOutdated}, {Name: "dup", Status: model.StatusOutdated},
		{Name: "held", Status: model.StatusHeld}, {Status: model.StatusOutdated},
		{Name: "after", PackageID: "id", Status: model.StatusOutdated},
	}}
	focus, lost := new(State).carryRetrySelections(old, fresh, old.Items[4])
	if lost != 4 || focus != fresh.Items[4] {
		t.Fatalf("lost=%d, focus=%v", lost, focus)
	}
	for _, it := range fresh.Items {
		if it.Selected != (it == focus) {
			t.Fatalf("unexpected selection: %+v", it)
		}
	}
}

func TestRetrySelectionsByPrefix(t *testing.T) {
	check := func(name, prefix string, reverse bool) bool {
		old := &model.SourceSummary{Category: model.CatNpm, Items: []*model.Item{{Name: name, Prefix: prefix, Selected: true}}}
		active := &model.Item{Name: name, Status: model.StatusOutdated}
		legacy := &model.Item{Name: name, Prefix: prefix, Status: model.StatusOutdated}
		fresh := &model.SourceSummary{Category: model.CatNpm, Items: []*model.Item{active, legacy}}
		if reverse {
			fresh.Items[0], fresh.Items[1] = legacy, active
		}
		_, lost := new(State).carryRetrySelections(old, fresh, nil)
		want := name != "" && prefix != ""
		return !active.Selected && legacy.Selected == want && (lost == 0) == want
	}
	if err := quick.Check(check, nil); err != nil {
		t.Fatal(err)
	}
}

func TestRetrySource_PendingConfirmation(t *testing.T) {
	s := npmErrorState()
	s.Program = make(retrySender, 1)
	s.ShowConfirm = true
	s.PendingUpdateItems = s.Summaries[0].Items
	s.PendingUpdateRequiresElevation = true
	s.ConfirmCmd = func(Sender) tea.Cmd { return nil }
	if s.HandleKey("y") != KeyConfirm || s.ConsumeConfirmCmd(s.Program) == nil || s.ShowConfirm {
		t.Fatal("expected a pending elevation check")
	}
	if strings.Contains(s.renderFooter(), "[F5]") {
		t.Error("offered F5 while checking elevation")
	}
	overrideSeams(t, func(mock *Seams) {
		mock.EnabledSources = func(model.PlatformInfo, bool) []scanner.Source { return nil }
	})
	gen := s.Generation
	s.HandleAction(s.HandleKey("f5"))
	if !s.IsCurrentGeneration(gen) {
		<-s.Program.(retrySender)
		t.Fatal("F5 invalidated the pending elevation check")
	}
}

func TestRetrySource_UpdatesOpenDetail(t *testing.T) {
	for _, tc := range []struct {
		name  string
		other bool
		row   *model.Item
	}{
		{"replaced", false, &model.Item{Name: npmLabel, Status: model.StatusError, Error: "new error"}},
		{"gone", false, nil},
		{"unrelated", true, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := npmErrorState()
			s.retry, s.Scanning = s.Summaries[1], true
			fresh := &model.SourceSummary{Category: model.CatNpm, Label: npmLabel}
			want := tc.row
			if tc.row != nil {
				fresh.Items = []*model.Item{tc.row}
			}
			if tc.other {
				s.HandleAction(KeyHome)
				want = s.Summaries[0].Items[0]
			}
			s.HandleAction(s.HandleKey("enter"))
			s.FinishSourceRetry(SourceRetryDoneMsg{Generation: s.Generation, Summary: fresh})
			if s.ShowDetail != (want != nil) || s.DetailItem != want {
				t.Fatalf("detail still references a removed row: %+v", s.DetailItem)
			}
		})
	}
}
