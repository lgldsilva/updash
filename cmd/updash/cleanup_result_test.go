package main

import (
	"context"
	"strings"
	"testing"

	"github.com/lgldsilva/updash/internal/cleaner"
	"github.com/lgldsilva/updash/internal/model"
	"github.com/lgldsilva/updash/internal/tui"
)

func TestDockerCleanupResultsThroughUpdate(t *testing.T) {
	for _, tc := range []struct {
		name          string
		removed       int
		fail, cancel  bool
		withImages    bool
		item, summary string
	}{
		{"removed", 3, false, false, false, "removed 3 containers", "✓ Cleanup complete — removed 3 containers"},
		{"zero", 0, false, false, false, "completed", "✓ Cleanup complete"},
		{"partial", 1, true, false, false, "removed 1 container before failure: rm failed",
			"⚠ Cleanup complete — 1 item(s) failed, removed 1 container, see Logs tab"},
		{"mixed", 2, false, false, true, "removed 2 containers", "✓ Cleanup complete — removed 2 containers, 1KB freed"},
		{"cancelled", 1, true, true, true, "removed 1 container before failure: rm failed",
			"⚠ Cleanup cancelled — removed 1 container, 1 item(s) not started"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newDockerCleanupHarness(t, tc.removed, tc.fail, tc.withImages)
			h.press("a")
			h.press("y")
			if got := h.awaitEntered(t); got != "docker containers" {
				t.Errorf("first item = %q", got)
			}
			if tc.cancel {
				h.escape()
			}
			h.unblock()
			h.awaitIdle(t)
			checkDockerCleanupLogs(t, h.state, tc.item, tc.fail)
			if h.state.LastSummary != tc.summary || !strings.Contains(h.m.View(), tc.summary) {
				t.Errorf("summary = %q, want %q on screen", h.state.LastSummary, tc.summary)
			}
		})
	}
}

func newDockerCleanupHarness(t *testing.T, removed int, fail, withImages bool) *cleanupHarness {
	h := newCleanupHarness(t)
	docker := h.state.CleanItems[0]
	docker.Category, docker.Label = model.CatDockerClean, "Docker"
	docker.Items[0].Name, docker.Items[0].Category = "docker containers", model.CatDockerClean
	docker.Items[1].Name, docker.Items[1].Category = "docker images", model.CatDockerClean
	if !withImages {
		docker.Items = docker.Items[:1]
	}
	s := tui.CurrentSeams()
	clean := s.CleanItem
	s.CleanItem = func(ctx context.Context, it *model.Item, opts cleaner.Options) []*cleaner.Result {
		results := clean(ctx, it, opts)
		if it.Name == "docker containers" {
			results[0] = &cleaner.Result{Item: it, Success: !fail, RemovedContainers: removed}
			if fail {
				results[0].Error = "rm failed"
			}
		}
		return results
	}
	t.Cleanup(tui.SetSeams(s))
	return h
}

func checkDockerCleanupLogs(t *testing.T, s *tui.State, item string, fail bool) {
	t.Helper()
	found := false
	for _, entry := range s.Logs {
		if strings.Contains(entry.Message, "docker containers: "+item) && entry.Success == !fail {
			found = true
		}
		if strings.Contains(entry.Message, "nothing to remove") {
			t.Errorf("misleading log: %q", entry.Message)
		}
	}
	if !found {
		t.Errorf("missing item result %q in %+v", item, s.Logs)
	}
	count, _, _ := strings.Cut(item, " before failure")
	last := s.Logs[len(s.Logs)-1]
	if last.Success == fail || (count != "completed" && !strings.Contains(last.Message, count)) {
		t.Errorf("unexpected final log = %+v", last)
	}
}
