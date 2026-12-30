package tui

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/lgldsilva/updash/internal/elevate"
	"github.com/lgldsilva/updash/internal/model"
	"github.com/lgldsilva/updash/internal/scanner"
	"github.com/lgldsilva/updash/internal/updater"
)

func TestNeedsElevationPrompt_DeferredMAS(t *testing.T) {
	s := NewWithVersion("", "")
	s.Platform = model.PlatformInfo{OS: "darwin"}
	s.PendingUpdateItems = []*model.Item{
		{Name: "foo", Category: model.CatBrew, Status: model.StatusOutdated},
		{Name: "WhatsApp", Category: model.CatMAS, Status: model.StatusOutdated},
	}
	if s.needsElevationPrompt() {
		t.Fatal("should not prompt before brew when MAS can defer")
	}
}

func TestGroupOutdatedByCategory(t *testing.T) {
	summaries := []*model.SourceSummary{
		{
			Category: model.CatBrew,
			Label:    "Homebrew",
			Items: []*model.Item{
				{Name: "a", Status: model.StatusOutdated},
				{Name: "b", Status: model.StatusOK},
			},
		},
		{
			Category: model.CatMAS,
			Label:    "Mac App Store",
			Items:    []*model.Item{{Name: "WhatsApp", Status: model.StatusOutdated}},
		},
	}
	selected := []*model.Item{summaries[0].Items[0], summaries[1].Items[0]}
	groups := groupOutdatedByCategory(summaries, selected)
	if len(groups) != 2 {
		t.Fatalf("expected 2 groups, got %d", len(groups))
	}
	if groups[0].category != model.CatBrew || len(groups[0].items) != 1 {
		t.Fatalf("brew group: %+v", groups[0])
	}
	if label := groupOutdatedByCategory(summaries, copyItems(summaries[1].Items))[0].source.Label; label != "Mac App Store" {
		t.Fatalf("label = %q", label)
	}
}

func TestGroupOutdatedByCategory_CopiedItems(t *testing.T) {
	// startUpdateAll gives workers copies so they cannot race the renderer.
	// Grouping those copies by pointer identity against the live summaries used
	// to yield no batches, making Update All silently do nothing.
	summaries := []*model.SourceSummary{{
		Category: model.CatBrew,
		Label:    "Homebrew",
		Items: []*model.Item{{
			Name: "git", Category: model.CatBrew, Status: model.StatusOutdated,
		}},
	}}

	groups := groupOutdatedByCategory(summaries, copyItems(summaries[0].Items))
	if len(groups) != 1 || len(groups[0].items) != 1 {
		t.Fatalf("copied targets must produce one update group, got %+v", groups)
	}
}

func TestGroupOutdatedByCategory_BlocksAmbiguousIdentity(t *testing.T) {
	item := &model.Item{Name: "same", PackageID: "stable-id", Category: model.CatNpm, Status: model.StatusOutdated}
	summaries := []*model.SourceSummary{
		{Category: model.CatNpm, Label: "first", Items: []*model.Item{item}},
		{Category: model.CatNpm, Label: "second", Items: []*model.Item{{Name: "renamed", PackageID: "stable-id", Category: model.CatNpm, Status: model.StatusOutdated}}},
	}
	if groups := groupOutdatedByCategory(summaries, copyItems([]*model.Item{item})); len(groups) != 0 {
		t.Fatalf("ambiguous source identity must be blocked, got %+v", groups)
	}
}

type elevBatchStub struct {
	cat   model.Category
	items []*model.Item
	plans []updater.CommandPlan
}

func (s elevBatchStub) Category() model.Category     { return s.cat }
func (s elevBatchStub) Items() []*model.Item         { return s.items }
func (s elevBatchStub) Plans() []updater.CommandPlan { return s.plans }

func TestResultsAfterElevationDenied_NonNpmFailsAll(t *testing.T) {
	items := []*model.Item{{Name: "git", Status: model.StatusOutdated}}
	group := &preparedUpdateGroup{
		category: model.CatApt,
		batch: elevBatchStub{
			cat:   model.CatApt,
			items: items,
			plans: []updater.CommandPlan{{Name: "apt-get", Scope: updater.CommandScopeExact, Elevated: true}},
		},
	}
	results := resultsAfterElevationDenied(workerEnv{}, group, errTest("cancelled"), nil)
	if len(results) != 1 || results[0].Success || items[0].Status != model.StatusError {
		t.Fatalf("results=%+v status=%v", results[0], items[0].Status)
	}
}

func TestMasElevFailResults(t *testing.T) {
	items := []*model.Item{{Name: "WhatsApp"}}
	results := masElevFailResults(items, errTest("sudo expired"))
	if len(results) != 1 || results[0].Success || results[0].Error == "" {
		t.Fatalf("unexpected results: %+v", results)
	}
}

func TestHandlePasswordOK_MidOperation(t *testing.T) {
	s := NewWithVersion("", "")
	wait := make(chan *elevate.Session, 1)
	s.ElevWait = wait
	sess := elevate.NewSession()
	sess.SetPasswordless()

	done := make(chan struct{})
	go func() {
		got := <-wait
		if got != sess {
			t.Errorf("unexpected session delivered: %v", got)
		}
		close(done)
	}()

	s.HandlePasswordOK(sess, nil)
	<-done
	if s.ElevSession == nil || !s.ElevSession.Ready() {
		t.Fatal("session not stored")
	}
	if s.ElevWait != nil {
		t.Fatal("ElevWait should be cleared after delivery")
	}
}

func TestCancelPassword_UnblocksWaitingWorkerWithNil(t *testing.T) {
	s := NewWithVersion("", "")
	wait := make(chan *elevate.Session, 1)
	s.ElevWait = wait
	s.ConfirmCmd = func(p Sender) tea.Cmd { return nil }

	got := make(chan *elevate.Session, 1)
	go func() { got <- <-wait }()

	s.CancelPassword()
	select {
	case sess := <-got:
		if sess != nil {
			t.Fatalf("cancel must deliver nil, got %v", sess)
		}
	case <-time.After(time.Second):
		t.Fatal("worker was not unblocked by cancel")
	}
	if s.ElevWait != nil {
		t.Fatal("ElevWait should be cleared after cancel")
	}
}

type errTest string

func (e errTest) Error() string { return string(e) }

func TestMixedAgentsDeferElevationToWorker(t *testing.T) {
	t.Run("apt and mixed agents", func(t *testing.T) { checkDeferredAgentElevation(t, true) })
	t.Run("apt and Agy", func(t *testing.T) { checkDeferredAgentElevation(t, false) })
}

func checkDeferredAgentElevation(t *testing.T, mixed bool) {
	prev := seams.PlansRequireElevation
	seams.PlansRequireElevation = updater.PlansRequireElevation
	t.Cleanup(func() { seams.PlansRequireElevation = prev })
	group := &preparedUpdateGroup{category: model.CatAgent, batch: elevBatchStub{cat: model.CatAgent,
		items: []*model.Item{{Name: "Codex"}, {Name: "Agy"}},
		plans: []updater.CommandPlan{{Name: "npm", Elevated: true, Scope: updater.CommandScopeExact}, {Name: "agy", Scope: updater.CommandScopeExact}}}}
	if !mixed {
		group.batch = elevBatchStub{cat: model.CatAgent, items: group.batch.Items()[1:], plans: group.batch.Plans()[1:]}
	}
	s := NewWithVersion("", "")
	apt := &preparedUpdateGroup{category: model.CatApt, batch: elevBatchStub{cat: model.CatApt,
		plans: []updater.CommandPlan{{Name: "apt", Elevated: true}}}}
	s.PendingUpdateBatches = []*preparedUpdateGroup{apt, group}
	s.PendingUpdateItems = group.batch.Items()
	s.PendingUpdateRequiresElevation = preparedGroupsRequireElevation(s.PendingUpdateBatches)
	started := false
	s.ConfirmCmd = func(Sender) tea.Cmd { started = true; return nil }
	if !s.needsElevationPrompt() {
		t.Fatal("passwordless check must still run")
	}
	s.HandlePasswordless(false, nil)
	if !started || s.ShowPassword {
		t.Fatal("cancelling preflight would discard Agy")
	}
	s.Updating = true
	for _, prompt := range []string{"apt", "agents"} {
		s.ShowPassword = true
		wait := make(chan *elevate.Session, 1)
		s.ElevWait = wait
		s.HandleAction(s.HandleKey("esc"))
		if !s.Updating || len(wait) != 1 || <-wait != nil {
			t.Fatalf("declining %s password cancelled Agy", prompt)
		}
	}
}

func TestDeniedAgentGroupStillDispatchesPlainWork(t *testing.T) {
	prev := seams
	t.Cleanup(func() { seams = prev })
	seams.PlansRequireElevation = updater.PlansRequireElevation
	if runtime.GOOS == "windows" {
		t.Skip("Unix launcher")
	}
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	if err := os.WriteFile(filepath.Join(dir, "agy"), []byte("#!/bin/sh\nexit 9\n"), 0750); err != nil {
		t.Fatal(err)
	}
	agy := &model.Item{Name: "Agy", Category: model.CatAgent, Status: model.StatusInfo}
	agy.AgentInstall = scanner.AgentInstallOf(agy)
	held := &model.Item{Name: "Grok", Category: model.CatAgent, Status: model.StatusHeld}
	batch, err := updater.PrepareUpdateBatch(t.Context(), model.CatAgent, []*model.Item{held, agy})
	if err != nil {
		t.Fatal(err)
	}
	seams.ExecutePreparedBatch = func(_ context.Context, b preparedUpdateBatch, _ updater.Options) []*updater.Result {
		if updater.PlansRequireElevation(b.Plans()) || len(b.Items()) != 1 || b.Items()[0] != agy || b.Plans()[0].Name != "agy" {
			t.Fatalf("unsafe batch %+v", b.Plans())
		}
		return []*updater.Result{{Item: agy, Success: true}}
	}
	group := &preparedUpdateGroup{category: model.CatAgent, batch: batch}
	results := resultsAfterElevationDenied(workerEnv{ctx: t.Context()}, group, errTest("sudo denied"), nil)
	if len(results) != 1 || !results[0].Success {
		t.Fatalf("worker dropped user plan: %+v", results)
	}
}

func TestPasswordEscapeKeepsAgentWorkerAlive(t *testing.T) {
	s := NewWithVersion("", "")
	s.Updating = true
	s.ShowPassword = true
	s.mixedAgentUpdate = true
	wait := make(chan *elevate.Session, 1)
	s.ElevWait = wait
	before := s.Ctx
	s.HandleAction(s.HandleKey("esc"))
	if !s.Updating || before.Err() != nil || s.ShowPassword || len(wait) != 1 || <-wait != nil {
		t.Fatal("password refusal cancelled the entire worker")
	}
}

func TestUpdateWorkerReusesGrantedSession(t *testing.T) {
	prev := seams
	t.Cleanup(func() { seams = prev })
	seams.PlansRequireElevation = updater.PlansRequireElevation
	seams.EnabledSources = func(model.PlatformInfo, bool) []scanner.Source { return nil }
	sess := elevate.NewSession()
	sess.SetPasswordless()
	seams.ExecutePreparedBatch = func(ctx context.Context, b preparedUpdateBatch, _ updater.Options) []*updater.Result {
		if elevate.FromContext(ctx) != sess {
			t.Errorf("%s did not receive the granted session", b.Category())
		}
		return []*updater.Result{{Item: b.Items()[0], Success: true}}
	}
	var groups []*preparedUpdateGroup
	for _, cat := range []model.Category{model.CatApt, model.CatNpm} {
		b := elevBatchStub{cat: cat, items: []*model.Item{{Category: cat}}, plans: []updater.CommandPlan{{Name: string(cat), Elevated: true}}}
		groups = append(groups, &preparedUpdateGroup{category: cat, batch: b})
	}
	msgs := make(retrySender, 10)
	NewWithVersion("", "").startUpdateAll(groups, msgs)
	prompts := 0
	for {
		select {
		case msg := <-msgs:
			switch m := msg.(type) {
			case ElevRequiredMsg:
				prompts++
				m.Wait <- sess
			case UpdateAllDoneMsg:
				if prompts != 1 || m.Success != 2 {
					t.Fatalf("prompts=%d success=%d", prompts, m.Success)
				}
				return
			}
		case <-time.After(3 * time.Second):
			t.Fatal("worker did not finish")
		}
	}
}
