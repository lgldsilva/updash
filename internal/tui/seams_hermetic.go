package tui

import (
	"context"
	"fmt"

	"github.com/lgldsilva/updash/internal/cleaner"
	"github.com/lgldsilva/updash/internal/elevate"
	"github.com/lgldsilva/updash/internal/model"
	"github.com/lgldsilva/updash/internal/scanner"
	"github.com/lgldsilva/updash/internal/updater"
)

// UnmockedSeams returns seams that panic when reached. Test packages install
// them in TestMain (see SetSeams) so that a test which forgets to mock a
// cleaner, scanner, updater or sudo call fails loudly instead of touching
// the host. Tests that need a call replace only that field.
func UnmockedSeams() Seams {
	return Seams{
		CleanItem: func(context.Context, *model.Item, cleaner.Options) []*cleaner.Result {
			panic(unmocked("CleanItem"))
		},
		ScanSource: func(context.Context, scanner.Source, model.PlatformInfo) *model.SourceSummary {
			panic(unmocked("ScanSource"))
		},
		EnabledSources: func(model.PlatformInfo, bool) []scanner.Source {
			panic(unmocked("EnabledSources"))
		},
		PrepareUpdateBatch: func(context.Context, model.Category, []*model.Item) (preparedUpdateBatch, error) {
			panic(unmocked("PrepareUpdateBatch"))
		},
		ExecutePreparedBatch: func(context.Context, preparedUpdateBatch, updater.Options) []*updater.Result {
			panic(unmocked("ExecutePreparedBatch"))
		},
		PlansRequireElevation: func([]updater.CommandPlan) bool {
			panic(unmocked("PlansRequireElevation"))
		},
		ValidateSudo: func(context.Context, string) (*elevate.Session, error) {
			panic(unmocked("ValidateSudo"))
		},
		CanElevateWithoutPassword: func(context.Context) bool {
			panic(unmocked("CanElevateWithoutPassword"))
		},
	}
}

func unmocked(name string) string {
	return fmt.Sprintf("tui test reached unmocked seam %s: mock it with tui.SetSeams", name)
}
