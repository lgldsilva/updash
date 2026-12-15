package main

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/lgldsilva/updash/internal/cleaner"
	"github.com/lgldsilva/updash/internal/model"
	"github.com/lgldsilva/updash/internal/scanner"
	"github.com/lgldsilva/updash/internal/tui"
)

// chanSender stands in for *tea.Program: worker messages queue up and the
// test goroutine feeds them to bubbleModel.Update, so no state is shared.
type chanSender chan tea.Msg

func (c chanSender) Send(msg tea.Msg) { c <- msg }

// cleanupHarness drives the real bubbleModel through key presses while a fake
// cleaner blocks, so the cancel path runs exactly as in the terminal.
type cleanupHarness struct {
	m        *bubbleModel
	state    *tui.State
	msgs     chanSender
	entered  chan string
	release  chan struct{}
	freeOnce sync.Once
	rescans  int32
}

// unblock lets the fake cleaner return; safe to call more than once, so a
// failing test cannot leak a blocked worker.
func (h *cleanupHarness) unblock() {
	h.freeOnce.Do(func() { close(h.release) })
}

func newCleanupHarness(t *testing.T) *cleanupHarness {
	t.Helper()
	h := &cleanupHarness{
		msgs:    make(chanSender, 1024),
		entered: make(chan string, 8),
		release: make(chan struct{}),
	}
	cur := tui.CurrentSeams()
	cur.CleanItem = func(_ context.Context, it *model.Item, _ cleaner.Options) []*cleaner.Result {
		h.entered <- it.Name
		<-h.release
		return []*cleaner.Result{{Item: it, Success: true, BytesFreed: 1024}}
	}
	cur.EnabledSources = func(model.PlatformInfo, bool) []scanner.Source {
		atomic.AddInt32(&h.rescans, 1)
		return nil
	}
	t.Cleanup(tui.SetSeams(cur))
	t.Cleanup(h.unblock)

	h.state = tui.NewWithVersion("", "")
	h.state.Program = h.msgs
	h.state.Width, h.state.Height = 100, 30
	h.state.ActiveTab = model.TabCleanup
	h.state.CleanItems = []*model.SourceSummary{{
		Category: model.CatCache, Label: "Cache",
		Items: []*model.Item{
			{Name: "alpha-cache", Category: model.CatCache, Status: model.StatusCleanCandidate},
			{Name: "beta-cache", Category: model.CatCache, Status: model.StatusCleanCandidate},
		},
	}}
	h.m = &bubbleModel{state: h.state, program: h.msgs}
	return h
}

func (h *cleanupHarness) press(key string) {
	h.m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(key)})
}

func (h *cleanupHarness) escape() {
	h.m.Update(tea.KeyMsg{Type: tea.KeyEsc})
}

// awaitEntered pumps worker messages until the fake cleaner is running.
func (h *cleanupHarness) awaitEntered(t *testing.T) string {
	t.Helper()
	for {
		select {
		case name := <-h.entered:
			return name
		case msg := <-h.msgs:
			h.m.Update(msg)
		case <-time.After(5 * time.Second):
			t.Fatal("cleaner was never entered")
		}
	}
}

// awaitIdle pumps worker messages until the cleanup finishes on the event loop
// and returns the command produced by the update that finished it.
func (h *cleanupHarness) awaitIdle(t *testing.T) tea.Cmd {
	t.Helper()
	var last tea.Cmd
	for h.state.Cleaning {
		select {
		case msg := <-h.msgs:
			_, last = h.m.Update(msg)
		case <-time.After(5 * time.Second):
			t.Fatal("cleanup never reported CleanAllDoneMsg")
		}
	}
	return last
}

func TestCleanupEscStopsAfterCurrentItemThroughUpdate(t *testing.T) {
	h := newCleanupHarness(t)
	h.press("a") // Clean all on the Cleanup tab: opens the confirmation
	h.press("y") // confirm: starts the worker
	if !h.state.Cleaning {
		t.Fatalf("confirmation did not start cleanup: %+v", h.state.LastSummary)
	}
	started := h.state.Generation
	if got := h.awaitEntered(t); got != "alpha-cache" {
		t.Fatalf("first dispatched item = %q, want alpha-cache", got)
	}

	h.escape()
	if !h.state.Cleaning {
		t.Fatal("Esc must keep Cleaning set until the worker reports CleanAllDoneMsg")
	}
	if !strings.Contains(h.state.LastSummary, "Cancelling… waiting for the running step") {
		t.Fatalf("Esc must announce the pending cancel, got %q", h.state.LastSummary)
	}
	if h.state.Generation != started {
		t.Fatalf("Esc must not advance the generation of the running worker: %d -> %d", started, h.state.Generation)
	}

	h.press("a") // a second clean is refused while the worker is still alive
	h.press("r") // so is a refresh
	if h.state.Generation != started || !h.state.Cleaning {
		t.Fatalf("operations started during cleanup must be refused: gen %d->%d cleaning=%v", started, h.state.Generation, h.state.Cleaning)
	}

	h.unblock()
	h.awaitIdle(t)

	if got := atomic.LoadInt32(&h.rescans); got != 0 {
		t.Fatalf("cancelled cleanup must not rescan, got %d rescan(s)", got)
	}
	if got := len(h.entered); got != 0 {
		t.Fatalf("cancelled cleanup dispatched %d extra item(s)", got)
	}
	if status := h.state.CleanItems[0].Items[1].Status; status != model.StatusCleanCandidate {
		t.Fatalf("beta-cache must not start after cancel, status=%v", status)
	}
	if h.state.Ctx.Err() != nil {
		t.Fatal("context must be recreated once cleanup has finished")
	}
}
