package tui

import (
	"context"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/lgldsilva/updash/internal/cleaner"
	"github.com/lgldsilva/updash/internal/model"
	"github.com/lgldsilva/updash/internal/scanner"
)

func TestMergeSummary_InsertAndReplace(t *testing.T) {
	brew := &model.SourceSummary{Category: model.CatBrew, Label: "Homebrew", Total: 1}
	list := MergeSummary(nil, brew)
	if len(list) != 1 {
		t.Fatalf("len = %d", len(list))
	}

	updated := &model.SourceSummary{Category: model.CatBrew, Label: "Homebrew", Total: 5}
	list = MergeSummary(list, updated)
	if len(list) != 1 || list[0].Total != 5 {
		t.Fatalf("replace failed: %+v", list)
	}

	mas := &model.SourceSummary{Category: model.CatMAS, Label: "Mac App Store", Total: 2}
	list = MergeSummary(list, mas)
	if len(list) != 2 {
		t.Fatalf("insert failed: len=%d", len(list))
	}
}

func TestRescanCategory_nilProgram(t *testing.T) {
	s := NewWithVersion("", "")
	// must not panic when program is nil
	rescanCategory(context.Background(), s.Platform, nil, 0, model.CatBrew, false)
}

// recordSender collects what a worker sends, in order.
type recordSender struct{ msgs []tea.Msg }

func (r *recordSender) Send(m tea.Msg) { r.msgs = append(r.msgs, m) }

// fakeSource is a scanner.Source with no probes; the seams return it.
type fakeSource struct{ cat model.Category }

func (f fakeSource) Category() model.Category { return f.cat }
func (f fakeSource) Label() string            { return "fake" }
func (f fakeSource) Icon() string             { return "f" }
func (f fakeSource) Scan(context.Context, model.PlatformInfo) ([]*model.Item, error) {
	return nil, nil
}

func sentSummaries(msgs []tea.Msg) int {
	n := 0
	for _, m := range msgs {
		if _, ok := m.(ScanSourceDoneMsg); ok {
			n++
		}
	}
	return n
}

// Regression: a probe that runs after Esc sees a dead context and reports
// "daemon not running", which then replaces the real row. A cancelled rescan
// must send no summary and start no further probe of the category.
func TestRescanCategory_CancelledSendsNothingAndStopsProbes(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	probes := 0
	defer SetSeams(func() Seams {
		s := CurrentSeams()
		s.EnabledSources = func(model.PlatformInfo, bool) []scanner.Source {
			return []scanner.Source{fakeSource{model.CatBrew}, fakeSource{model.CatBrew}}
		}
		s.ScanSource = func(context.Context, scanner.Source, model.PlatformInfo) *model.SourceSummary {
			probes++
			cancel()
			return &model.SourceSummary{Category: model.CatBrew, Label: "Homebrew", Total: 0}
		}
		return s
	}())()

	rec := &recordSender{}
	rescanCategory(ctx, model.PlatformInfo{}, rec, 7, model.CatBrew, false)
	if probes != 1 {
		t.Fatalf("probes=%d, want 1: no rescan may start after cancellation", probes)
	}
	if n := sentSummaries(rec.msgs); n != 0 {
		t.Fatalf("cancelled rescan sent %d summary message(s), want 0", n)
	}
}

// The worker path: Esc during the post-item rescan must end the batch as
// cancelled, with no summary from that rescan.
func TestCleanWorker_EscDuringRescanSendsNoSummary(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rescanProbes := 0
	defer SetSeams(func() Seams {
		s := CurrentSeams()
		s.CleanItem = func(context.Context, *model.Item, cleaner.Options) []*cleaner.Result {
			return []*cleaner.Result{{Success: true, BytesFreed: 1}}
		}
		s.EnabledSources = func(model.PlatformInfo, bool) []scanner.Source {
			return []scanner.Source{fakeSource{model.CatCache}}
		}
		s.ScanSource = func(context.Context, scanner.Source, model.PlatformInfo) *model.SourceSummary {
			rescanProbes++
			cancel()
			return &model.SourceSummary{Category: model.CatCache, Label: "Caches"}
		}
		return s
	}())()

	rec := &recordSender{}
	env := workerEnv{ctx: ctx, generation: 3}
	targets := []cleanTarget{{item: &model.Item{Name: "old", Category: model.CatCache}}, {item: &model.Item{Name: "next", Category: model.CatCache}}}
	runCleanWorker(env, targets, rec)

	if n := sentSummaries(rec.msgs); n != 0 {
		t.Fatalf("Esc during rescan sent %d summary message(s), want 0", n)
	}
	if rescanProbes != 1 {
		t.Fatalf("rescan probes=%d, want 1: the worker must not rescan again after Esc", rescanProbes)
	}
}

func TestStartScan_Idempotent(t *testing.T) {
	s := NewWithVersion("", "")
	if s.startScan() != nil {
		t.Fatal("startScan without program should return nil")
	}
	s.Program = nil
	s.Scanning = true
	if s.startScan() != nil {
		t.Fatal("startScan while scanning should return nil")
	}
}
