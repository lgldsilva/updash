package main

import (
	"errors"
	"strings"
	"testing"

	"github.com/charmbracelet/bubbletea"
	"github.com/lgldsilva/updash/internal/cli"
	"github.com/lgldsilva/updash/internal/model"
	"github.com/lgldsilva/updash/internal/tui"
)

func TestBubbleModel_IgnoresStaleAsyncMessages(t *testing.T) {
	state := tui.NewWithVersion("", "")
	state.Generation = 4
	state.Updating = true
	state.LastSummary = "new operation"
	m := &bubbleModel{state: state}

	_, _ = m.onUpdateAllDone(tui.UpdateAllDoneMsg{Generation: 3, Success: 1, Total: 1})
	if !state.Updating || state.LastSummary != "new operation" {
		t.Fatalf("stale completion mutated the live operation: %+v", state)
	}
}

func TestExitOnErr_PreservesCLIExitClass(t *testing.T) {
	err := &cli.ExitError{Code: 2, Err: errors.New("untrusted scan")}
	if got := exitOnErr(err); got != 2 {
		t.Fatalf("exitOnErr() = %d, want 2", got)
	}
	if got := exitOnUpdateClean(0, 0, err); got != 2 {
		t.Fatalf("exitOnUpdateClean() = %d, want 2", got)
	}
}

func TestExitOnUpdateClean_SkippedBeatsFailures(t *testing.T) {
	// fail>0 must not force 1 over an inconclusive (exit 2) outcome.
	partial := &cli.ExitError{Code: 2, Err: errors.New("2 clean(s) failed; 1 problem(s) skipped")}
	if got := exitOnUpdateClean(0, 2, partial); got != 2 {
		t.Fatalf("exitOnUpdateClean(fail=2, skipped) = %d, want 2", got)
	}
	if got := exitOnUpdateClean(0, 2, errors.New("2 clean(s) failed")); got != 1 {
		t.Fatalf("exitOnUpdateClean(fail=2) = %d, want 1", got)
	}
}

func TestParseArgs_UpdateSelf(t *testing.T) {
	for _, args := range [][]string{{"--update-self"}, {"-u"}} {
		mode, cfg, err := parseArgs(args)
		if err != nil {
			t.Fatalf("parseArgs(%v) error = %v", args, err)
		}
		if mode != "update-self" {
			t.Fatalf("parseArgs(%v) mode = %q, want update-self", args, mode)
		}
		if !cfg.Verbose || cfg.DryRun || cfg.Only != "" {
			t.Fatalf("parseArgs(%v) cfg = %+v", args, cfg)
		}
	}
}

func TestParseArgs_UpdateAndCleanIsAll(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		mode    string
		only    string
		dryRun  bool
		verbose bool
	}{
		{name: "update then clean", args: []string{"--update", "--clean"}, mode: "all", verbose: true},
		{name: "clean then update", args: []string{"--clean", "--update"}, mode: "all", verbose: true},
		{name: "update alone", args: []string{"--update"}, mode: "update", verbose: true},
		{name: "clean alone", args: []string{"--clean"}, mode: "clean", verbose: true},
		{name: "later check wins", args: []string{"--update", "--clean", "--check"}, mode: "check", verbose: true},
		{name: "later help wins", args: []string{"--update", "--clean", "--help"}, mode: "help", verbose: true},
		{
			name:    "filters survive",
			args:    []string{"--dry-run", "--only", "npm", "--clean", "--update", "--quiet"},
			mode:    "all",
			only:    "npm",
			dryRun:  true,
			verbose: false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mode, cfg, err := parseArgs(tt.args)
			if err != nil {
				t.Fatalf("parseArgs() error = %v", err)
			}
			if mode != tt.mode {
				t.Fatalf("mode = %q, want %q", mode, tt.mode)
			}
			if cfg.Only != tt.only || cfg.DryRun != tt.dryRun || cfg.Verbose != tt.verbose {
				t.Fatalf("cfg = %+v, want only=%q dry=%v verbose=%v", cfg, tt.only, tt.dryRun, tt.verbose)
			}
		})
	}
}

func TestParseArgs_OnlyRejectsBlankAndNonHeadless(t *testing.T) {
	rejected := [][]string{
		{"--only", ""},
		{"--only", "   "},
		{"--check", "--only", ""},
		{"--update", "--only", "\t"},
		{"--only", "brew"},
		{"--only", "brew", "--upgrade"},
		{"--only", "brew", "--help"},
		{"--only", "brew", "--env-defaults"},
	}
	for _, args := range rejected {
		if _, _, err := parseArgs(args); err == nil {
			t.Errorf("parseArgs(%q) error = nil, want error", args)
		}
	}
}

func TestParseArgs_OnlyAcceptedWithHeadlessMode(t *testing.T) {
	accepted := [][]string{
		{"--check", "--only", "brew"},
		{"--update", "--only", "brew"},
		{"--clean", "--only", "docker"},
		{"--all", "--only", "npm"},
	}
	for _, args := range accepted {
		if _, cfg, err := parseArgs(args); err != nil || cfg.Only == "" {
			t.Errorf("parseArgs(%q) = cfg.Only %q, err %v; want accepted", args, cfg.Only, err)
		}
	}
}

func TestBubbleModel_ScanInfoIsNotLoggedAsSuccess(t *testing.T) {
	state := tui.NewWithVersion("", "")
	state.Summaries = []*model.SourceSummary{{Category: model.CatAI, Label: "AI tools", Items: []*model.Item{{Name: "note", Category: model.CatAI, Status: model.StatusInfo}}}}
	m := &bubbleModel{state: state}
	_, _ = m.onScanFinished(tui.ScanFinishedMsg{})
	if len(state.Logs) == 0 || state.Logs[len(state.Logs)-1].Success {
		t.Fatalf("info-only scan must not emit a success log: %+v", state.Logs)
	}
	if !strings.Contains(strings.ToLower(state.LastSummary), "non-affirmative") {
		t.Fatalf("info-only scan summary must be non-affirmative: %q", state.LastSummary)
	}
}

// A paste arrives as one KeyMsg carrying several runes. The filter input must
// receive every character instead of silently dropping the whole batch (this
// also covers Windows conhost and high-latency SSH delivery).
func TestBubbleModel_PasteIntoFilterKeepsEveryRune(t *testing.T) {
	state := tui.NewWithVersion("", "")
	m := &bubbleModel{state: state}

	if _, cmd := m.onKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'/'}}); cmd != nil {
		t.Fatalf("filter toggle should not return a cmd")
	}
	if !state.ShowFilter {
		t.Fatal("filter bar did not open")
	}

	_, _ = m.onKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("code")})
	if state.FilterInput != "code" {
		t.Fatalf("pasted runes dropped: FilterInput = %q, want %q", state.FilterInput, "code")
	}
}

// A multi-rune message must not be mistaken for a named key ("enter", "up").
func TestBubbleModel_PasteDoesNotTriggerNamedKeys(t *testing.T) {
	state := tui.NewWithVersion("", "")
	state.Summaries = []*model.SourceSummary{{
		Category: model.CatBrew, Label: "Homebrew",
		Items: []*model.Item{{Name: "btop", Category: model.CatBrew, Status: model.StatusOutdated}},
	}}
	m := &bubbleModel{state: state}

	// "enter" typed as five separate runes opens the detail only via the real
	// Enter key, never by pasted text.
	_, _ = m.onKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("enter")})
	if state.ShowDetail {
		t.Fatal("pasted text must not open the detail overlay")
	}
}

// Init must not schedule a tick chain: startScan starts it through EnsureTick,
// and two chains double the frame rate for the whole startup scan.
func TestInit_doesNotScheduleASecondTickChain(t *testing.T) {
	state := tui.NewWithVersion("", "")
	m := &bubbleModel{state: state}
	if cmd := m.Init(); cmd != nil {
		t.Fatal("Init returned a cmd without a program; the tick chain belongs to startScan")
	}
}

// onTick stops repainting when nothing is animating and keeps ticking while a
// scan runs.
func TestOnTick_stopsWhenIdle(t *testing.T) {
	state := tui.NewWithVersion("", "")
	state.Ticking = true
	m := &bubbleModel{state: state}
	if _, cmd := m.onTick(); cmd != nil {
		t.Fatal("idle tick must not reschedule itself")
	}
	if state.Ticking {
		t.Fatal("Ticking must be cleared so the next operation restarts the chain")
	}
}

func TestOnTick_keepsTickingDuringScan(t *testing.T) {
	state := tui.NewWithVersion("", "")
	state.Scanning = true
	state.Ticking = true
	m := &bubbleModel{state: state}
	before := state.SpinnerFrame
	if _, cmd := m.onTick(); cmd == nil {
		t.Fatal("active scan needs the next tick")
	}
	if state.SpinnerFrame == before {
		t.Fatal("spinner did not advance")
	}
}

// A paste must keep every command it produces: with the old "last cmd wins"
// accumulation, a paste with two quit runes returned a single QuitMsg instead
// of a batch, and a later refresh cmd could drop the quit entirely.
func TestPasteKeepsEveryCommand(t *testing.T) {
	state := tui.NewWithVersion("", "")
	m := &bubbleModel{state: state}
	_, cmd := m.onKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("qq")})
	if cmd == nil {
		t.Fatal("paste containing q returned no cmd")
	}
	batch, ok := cmd().(tea.BatchMsg)
	if !ok {
		t.Fatalf("pasted runes were not batched: %T", cmd())
	}
	if len(batch) != 2 {
		t.Fatalf("batch has %d cmds, want 2 (one per quit rune)", len(batch))
	}
	for i, c := range batch {
		if _, ok := c().(tea.QuitMsg); !ok {
			t.Fatalf("batch[%d] is not a quit command", i)
		}
	}
}
