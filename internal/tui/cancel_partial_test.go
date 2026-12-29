package tui

import (
	"context"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/lgldsilva/updash/internal/cleaner"
	"github.com/lgldsilva/updash/internal/model"
)

type discardSender struct{}

func (discardSender) Send(tea.Msg) {}

// An item stopped between two removals fails, but what it already removed is
// gone: the total must say so.
func TestInterruptedItemStillCountsBytesAlreadyFreed(t *testing.T) {
	s := CurrentSeams()
	s.CleanItem = func(_ context.Context, it *model.Item, _ cleaner.Options) []*cleaner.Result {
		return []*cleaner.Result{{Item: it, Success: false, BytesFreed: 5 << 30}}
	}
	t.Cleanup(SetSeams(s))

	freed, failed, _ := cleanOneItem(workerEnv{ctx: context.Background()},
		&model.Item{Name: "host-logs:x", Category: model.CatHomelabClean},
		SourceIdentity{}, 0, 1, discardSender{})

	if freed != 5<<30 || failed != 1 {
		t.Fatalf("freed=%d failed=%d, want %d and 1", freed, failed, int64(5<<30))
	}
}
