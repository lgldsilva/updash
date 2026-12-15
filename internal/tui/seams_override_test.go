package tui

import (
	"context"
	"testing"

	"github.com/lgldsilva/updash/internal/model"
	"github.com/lgldsilva/updash/internal/updater"
)

// overrideSeams applies edit to a copy of the current seams for one test and
// restores the previous set when the test ends.
func overrideSeams(t *testing.T, edit func(*Seams)) {
	t.Helper()
	next := CurrentSeams()
	edit(&next)
	t.Cleanup(SetSeams(next))
}

// overrideCategoryGlobalPlanner plans every batch as one category-wide apt
// command, so selection tests exercise the partial-selection guard without
// asking the real planner for a host-specific plan.
func overrideCategoryGlobalPlanner(t *testing.T) {
	t.Helper()
	overrideSeams(t, func(s *Seams) {
		s.PrepareUpdateBatch = func(_ context.Context, cat model.Category, items []*model.Item) (preparedUpdateBatch, error) {
			return &preparedBatchStub{category: cat, items: items, plans: []updater.CommandPlan{{Name: "apt upgrade", Scope: updater.CommandScopeCategoryGlobal}}}, nil
		}
		s.PlansRequireElevation = func([]updater.CommandPlan) bool { return false }
	})
}
