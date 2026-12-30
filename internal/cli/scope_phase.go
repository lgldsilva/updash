package cli

import (
	"context"
	"fmt"
	"time"

	"github.com/lgldsilva/updash/internal/model"
	"github.com/lgldsilva/updash/internal/scanner"
)

// updatePass carries what the update phase and its post-update verification
// need: the platform, the resolved source selection and the command config.
type updatePass struct {
	plat model.PlatformInfo
	sel  scanner.Selection
	cfg  Config
	// item is the catalog name --item targets ("" = every conclusive row).
	// The post-update verification looks at that row only.
	item string
}

// resolvePhase resolves --only for one command scope. An unset --only (empty)
// is the full selection; a set one, even made of spaces, must name a source of
// that scope, otherwise the command exits 2 before any scan runs.
func resolvePhase(plat model.PlatformInfo, scope scanner.Scope, only string) (scanner.Selection, error) {
	if only == "" {
		return scanner.FullSelection(plat, scope), nil
	}
	sel, err := scanner.ResolveOnly(plat, scope, only)
	if err != nil {
		return scanner.Selection{}, &ExitError{Code: 2, Err: err}
	}
	return sel, nil
}

// resolveAllPhases resolves --only once for --all, which runs an update phase
// and then a clean phase. Only a value that matches neither phase is invalid.
func resolveAllPhases(plat model.PlatformInfo, only string) (update, clean scanner.Selection, err error) {
	if only == "" {
		return scanner.FullSelection(plat, scanner.ScopeUpdate), scanner.FullSelection(plat, scanner.ScopeClean), nil
	}
	update, clean, err = scanner.ResolveOnlyAll(plat, only)
	if err != nil {
		return scanner.Selection{}, scanner.Selection{}, &ExitError{Code: 2, Err: err}
	}
	return update, clean, nil
}

// scopedConfig points the summary filter at the category the selection
// resolved to, so an alias such as "docker" filters as docker-clean does.
func scopedConfig(cfg Config, sel scanner.Selection) Config {
	if sel.Only() != "" {
		cfg.Only = filterToken(sel)
	}
	return cfg
}

func filterToken(sel scanner.Selection) string {
	if cats := sel.Categories(); len(cats) == 1 {
		return string(cats[0])
	}
	return sel.Only()
}

// scanPhase runs exactly the sources of sel and splits the summaries by kind.
// An empty selection scans nothing: a phase without sources never falls back
// to a full scan.
func scanPhase(ctx context.Context, plat model.PlatformInfo, sel scanner.Selection) (updates, cleanup []*model.SourceSummary, elapsed time.Duration) {
	if sel.Empty() {
		return nil, nil, 0
	}
	start := time.Now()
	for _, s := range runSelection(ctx, plat, sel) {
		if scanner.IsCleanupCategory(s.Category) {
			cleanup = append(cleanup, s)
		} else {
			updates = append(updates, s)
		}
	}
	return updates, cleanup, time.Since(start).Round(time.Millisecond)
}

// runAllUpdate is the update phase of --all. An empty phase is skipped, never
// widened to a full scan.
func runAllUpdate(ctx context.Context, cfg Config, plat model.PlatformInfo, sel scanner.Selection) (ok, fail int, updates []*model.SourceSummary, err error) {
	if sel.Empty() {
		return 0, 0, nil, nil
	}
	fmt.Printf(msgScanning, platformLabel(plat))
	updates, _, _ = scanPhase(ctx, plat, sel)
	ok, fail, err = runUpdateFromScan(ctx, updatePass{plat: plat, sel: sel, cfg: scopedConfig(cfg, sel)}, updates)
	return ok, fail, updates, err
}

// runAllClean is the clean phase of --all. An empty phase is skipped.
func runAllClean(ctx context.Context, cfg Config, plat model.PlatformInfo, sel scanner.Selection) (ok, fail int, cleanup []*model.SourceSummary, omitted int, err error) {
	if sel.Empty() {
		return 0, 0, nil, 0, nil
	}
	return runCleanPhase(ctx, scopedConfig(cfg, sel), plat, sel)
}
