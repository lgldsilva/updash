package tui

import (
	"context"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/lgldsilva/updash/internal/cleaner"
	"github.com/lgldsilva/updash/internal/elevate"
	"github.com/lgldsilva/updash/internal/model"
	"github.com/lgldsilva/updash/internal/scanner"
	"github.com/lgldsilva/updash/internal/updater"
)

// Sender is how background workers reach the Bubble Tea event loop.
// *tea.Program satisfies it; tests substitute a recorder that the test
// goroutine drains through Update, so no test needs a running program.
type Sender interface {
	Send(msg tea.Msg)
}

// Seams are the side-effecting operations the TUI performs outside its own
// state. Production wires the real implementations (productionSeams); tests
// replace them with SetSeams, and TestMain installs UnmockedSeams so an
// unmocked call panics instead of touching the host.
type Seams struct {
	CleanItem                 func(ctx context.Context, it *model.Item, opts cleaner.Options) []*cleaner.Result
	ScanSource                func(ctx context.Context, src scanner.Source, plat model.PlatformInfo) *model.SourceSummary
	EnabledSources            func(plat model.PlatformInfo, includeCleanup bool) []scanner.Source
	PrepareUpdateBatch        func(ctx context.Context, cat model.Category, items []*model.Item) (preparedUpdateBatch, error)
	ExecutePreparedBatch      func(ctx context.Context, batch preparedUpdateBatch, opts updater.Options) []*updater.Result
	PlansRequireElevation     func(plans []updater.CommandPlan) bool
	ValidateSudo              func(ctx context.Context, password string) (*elevate.Session, error)
	CanElevateWithoutPassword func(ctx context.Context) bool
}

var seams = productionSeams()

func productionSeams() Seams {
	return Seams{
		CleanItem: func(ctx context.Context, it *model.Item, opts cleaner.Options) []*cleaner.Result {
			return cleaner.CleanAllWithOptions(ctx, []*model.Item{it}, opts)
		},
		ScanSource:     scanner.ScanSource,
		EnabledSources: scanner.EnabledSources,
		PrepareUpdateBatch: func(ctx context.Context, cat model.Category, items []*model.Item) (preparedUpdateBatch, error) {
			return updater.PrepareUpdateBatch(ctx, cat, items)
		},
		ExecutePreparedBatch: func(ctx context.Context, batch preparedUpdateBatch, opts updater.Options) []*updater.Result {
			return updater.ExecutePreparedBatch(ctx, batch.(*updater.PreparedUpdateBatch), opts)
		},
		PlansRequireElevation: updater.PlansRequireElevation,
		ValidateSudo: func(ctx context.Context, password string) (*elevate.Session, error) {
			sess := elevate.NewSession()
			if err := sess.Validate(ctx, password); err != nil {
				return nil, err
			}
			return sess, nil
		},
		CanElevateWithoutPassword: elevate.CanElevateWithoutPassword,
	}
}

// CurrentSeams returns the seams in effect, so a test can override one field
// and pass the copy back to SetSeams.
func CurrentSeams() Seams {
	return seams
}

// SetSeams installs s and returns a function that restores the previous set.
func SetSeams(s Seams) (restore func()) {
	prev := seams
	seams = s
	return func() { seams = prev }
}
