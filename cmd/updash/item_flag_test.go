package main

import (
	"bytes"
	"io"
	"os"
	"strings"
	"testing"
)

func TestParseArgs_ItemAcceptedWithPlainUpdate(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		item string
		dry  bool
	}{
		{name: "lower case", args: []string{"--update", "--item", "codex"}, item: "codex"},
		{name: "upper case name kept as typed", args: []string{"--update", "--item", "CLAUDE CODE"}, item: "CLAUDE CODE"},
		{name: "dry-run before", args: []string{"--dry-run", "--update", "--item", "opencode"}, item: "opencode", dry: true},
		{name: "dry-run after", args: []string{"--update", "--item", "codex", "--dry-run"}, item: "codex", dry: true},
		{name: "quiet", args: []string{"--update", "-q", "--item", "agy"}, item: "agy"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mode, cfg, err := parseArgs(tc.args)
			if err != nil {
				t.Fatalf("parseArgs(%q) error = %v", tc.args, err)
			}
			if mode != "update" || cfg.Item != tc.item || cfg.DryRun != tc.dry || cfg.Only != "" {
				t.Fatalf("mode = %q cfg = %+v", mode, cfg)
			}
		})
	}
}

func TestParseArgs_ItemRejected(t *testing.T) {
	rejected := [][]string{
		{"--item", "codex"},                              // TUI
		{"--update", "--item"},                           // missing value
		{"--update", "--item", ""},                       // blank
		{"--update", "--item", "   "},                    // blank
		{"--check", "--item", "codex"},                   // nothing to update
		{"--update", "--check", "--item", "codex"},       // later --check wins
		{"--clean", "--item", "codex"},                   // not an update
		{"--all", "-a", "--item", "codex"},               // --all is wider than one agent
		{"--update", "--clean", "--item", "codex"},       // becomes --all
		{"--update", "--only", "npm", "--item", "codex"}, // two narrowings
		{"--update", "--item", "codex", "--json"},        // --json is --check only
		{"--upgrade", "--item", "codex"},                 // self-update, not agents
		{"--update", "--items", "codex"},                 // typo stays an unknown argument
	}
	for _, args := range rejected {
		_, _, err := parseArgs(args)
		if err == nil {
			t.Errorf("parseArgs(%q) error = nil, want error", args)
			continue
		}
		if strings.Contains(err.Error(), "unknown argument") && strings.Contains(strings.Join(args, " "), "--item ") {
			t.Errorf("parseArgs(%q): the refusal must name --item, got %q", args, err)
		}
		// A plain --update --item combination is refused by the --item rule itself
		// (the --json case is refused by the --json rule, which is fine).
		if len(args) > 2 && args[0] == "--update" && args[1] == "--item" && !strings.Contains(strings.Join(args, " "), "--json") {
			if !strings.Contains(err.Error(), "--item") {
				t.Errorf("parseArgs(%q) = %q, want the message to mention --item", args, err)
			}
		}
	}
}

func TestPrintHelp_MentionsItem(t *testing.T) {
	out := captureMainStdout(t, printHelp)
	for _, want := range []string{"--update --item <agent>", "--item <agent>", "Accepted --item names", "Codex", "exit 2", "UPDASH_HOLD", "Manual agents"} {
		if !strings.Contains(out, want) {
			t.Errorf("help missing %q", want)
		}
	}
}

func captureMainStdout(t *testing.T, fn func()) string {
	t.Helper()
	old := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	fn()
	_ = w.Close()
	os.Stdout = old
	var buf bytes.Buffer
	if _, err := io.Copy(&buf, r); err != nil {
		t.Fatal(err)
	}
	_ = r.Close()
	return buf.String()
}

func TestItemRejectsEveryConflictingModeInEitherOrder(t *testing.T) {
	for flag, mode := range modeFlags {
		if mode == "update" {
			continue
		}
		for _, args := range [][]string{{flag, "--update", "--item", "codex"}, {"--update", "--item", "codex", flag}} {
			if _, _, err := parseArgs(args); err == nil {
				t.Errorf("accepted %q", args)
			}
		}
	}
	for _, args := range [][]string{{"--update", "--item", "codex", "--item", "agy"}, {"--update", "--item", "--check"}, {"--update", "--item", "-q"}} {
		if _, _, err := parseArgs(args); err == nil {
			t.Errorf("accepted %q", args)
		}
	}
}
