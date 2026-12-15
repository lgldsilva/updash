package main

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func isQuitCmd(cmd tea.Cmd) bool {
	if cmd == nil {
		return false
	}
	_, ok := cmd().(tea.QuitMsg)
	return ok
}

func quitKeys() map[string]tea.KeyMsg {
	return map[string]tea.KeyMsg{
		"q":      {Type: tea.KeyRunes, Runes: []rune("q")},
		"ctrl+c": {Type: tea.KeyCtrlC},
	}
}

func TestQuitOutsideCleanupExitsAtOnce(t *testing.T) {
	for name, key := range quitKeys() {
		t.Run(name, func(t *testing.T) {
			h := newCleanupHarness(t)
			if _, cmd := h.m.Update(key); !isQuitCmd(cmd) {
				t.Fatal("idle program must quit at once")
			}
		})
	}
}

// The first q or Ctrl+C during a cleanup cancels it and waits for the worker's
// final message; the program exits only then.
func TestFirstQuitDuringCleanupWaitsForFinalMessage(t *testing.T) {
	for name, key := range quitKeys() {
		t.Run(name, func(t *testing.T) {
			h := newCleanupHarness(t)
			h.press("a")
			h.press("y")
			h.awaitEntered(t)

			if _, cmd := h.m.Update(key); cmd != nil {
				t.Fatal("first quit during cleanup must not exit yet")
			}
			if !h.state.Cleaning || !h.state.QuitPending {
				t.Fatalf("first quit must keep cleanup running and mark quit pending: cleaning=%v pending=%v", h.state.Cleaning, h.state.QuitPending)
			}
			if !strings.Contains(h.state.LastSummary, "press q again to force quit") {
				t.Fatalf("first quit must warn about the second press, got %q", h.state.LastSummary)
			}

			h.unblock()
			if !isQuitCmd(h.awaitIdle(t)) {
				t.Fatal("program must exit once cleanup reports CleanAllDoneMsg")
			}
		})
	}
}

// A second q or Ctrl+C does not wait: it forces the exit.
func TestSecondQuitDuringCleanupForcesExit(t *testing.T) {
	for name, key := range quitKeys() {
		t.Run(name, func(t *testing.T) {
			h := newCleanupHarness(t)
			h.press("a")
			h.press("y")
			h.awaitEntered(t)
			h.m.Update(key)
			if _, cmd := h.m.Update(key); !isQuitCmd(cmd) {
				t.Fatal("second quit during cleanup must force the exit")
			}
		})
	}
}
