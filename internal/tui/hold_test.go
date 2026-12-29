package tui

import (
	"context"
	"strings"
	"testing"

	"github.com/lgldsilva/updash/internal/model"
	"github.com/lgldsilva/updash/internal/updater"
)

func heldState() (*State, *model.Item) {
	held := &model.Item{Name: "nvidia-driver", Category: model.CatApt, CurrentVer: "570", AvailableVer: "580", Status: model.StatusHeld, HoldReason: "apt-mark hold"}
	s := NewWithVersion("", "")
	s.Width, s.Height = 160, 40
	s.Summaries = []*model.SourceSummary{{Category: model.CatApt, Label: "apt", Items: []*model.Item{
		{Name: "curl", Category: model.CatApt, CurrentVer: "1", AvailableVer: "2", Status: model.StatusOutdated}, held}}}
	return s, held
}

func TestUpdateAll_LeavesHeldItemsOutOfTheBatch(t *testing.T) {
	overrideSeams(t, func(s *Seams) {
		s.PrepareUpdateBatch = func(ctx context.Context, cat model.Category, items []*model.Item) (preparedUpdateBatch, error) {
			return updater.PrepareUpdateBatch(ctx, cat, items) // pure for apt
		}
		s.PlansRequireElevation = updater.PlansRequireElevation
	})
	s, held := heldState()
	s.setSelectionAll(true)
	if held.Selected {
		t.Fatal("a held row must not be selectable")
	}
	s.runUpdateAll()
	if !s.ShowConfirm || len(s.PendingUpdateItems) != 1 || strings.Contains(s.ConfirmMsg, "nvidia") {
		t.Fatalf("confirm=%v msg=%q summary=%q", s.ShowConfirm, s.ConfirmMsg, s.LastSummary)
	}
	batch := s.PendingUpdateBatches[0].batch
	if len(batch.Items()) != 1 || batch.Items()[0].Name != "curl" {
		t.Fatalf("batch items = %v", batch.Items())
	}
}

func TestHeldRowIsVisible(t *testing.T) {
	s, held := heldState()
	out := s.renderUpdatesTab()
	for _, want := range []string{"nvidia-driver", "held 580", "(apt-mark hold)"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	s.Summaries[0].Items = []*model.Item{held}
	if out = s.renderUpdatesTab(); !strings.Contains(out, "Nothing to update — 1 held") || strings.Contains(out, "All packages are up to date") {
		t.Errorf("only held:\n%s", out)
	}
	s.DetailItem = held
	if detail := strings.Join(s.detailContentLines(), "\n"); !strings.Contains(detail, "Held by: apt-mark hold") {
		t.Errorf("detail:\n%s", detail)
	}
}

func TestHoldBlockedResultIsNotAFailure(t *testing.T) {
	r := &updater.Result{Item: &model.Item{Name: "app"}, Error: "⊘ held: would also change nvidia-driver"}
	if ok, fail := countResults([]*updater.Result{r}); ok != 0 || fail != 0 {
		t.Fatalf("ok=%d fail=%d", ok, fail)
	}
	s := NewWithVersion("", "")
	s.LogUpdateResults([]*updater.Result{r})
	if got := s.Logs[len(s.Logs)-1].Message; !strings.Contains(got, "app — ⊘ held") || strings.Contains(got, "✘") {
		t.Fatalf("log = %q", got)
	}
}
