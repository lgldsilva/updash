package scanner

import (
	"context"
	"time"

	"github.com/lgldsilva/updash/internal/model"
)

const (
	defaultSourceTimeout = 45 * time.Second
	brewSourceTimeout    = 90 * time.Second
	// apt list --upgradable -q can take >20s on busy hosts or large package caches.
	aptSourceTimeout = 45 * time.Second
	// AI Agents (~10 CLI probes, several Node.js cold-starts) and OpenCode
	// Plugins (full npm dependency-tree registry check) are cheap on an
	// idle machine but RunAll fires every source concurrently — on a
	// busy multi-service host (e.g. a homelab box also running backups,
	// a media server, queue workers) that contention alone can push a
	// normally-sub-5s probe well past 45s.
	agentSourceTimeout = 90 * time.Second
	// npm global now covers the ambient prefix plus discovered non-default
	// prefixes — several npm cold-starts and registry round-trips that share
	// the same RunAll contention as the agents above.
	npmSourceTimeout = 90 * time.Second
)

// EnabledSources returns scanners for the current platform (exported for TUI orchestration).
func EnabledSources(plat model.PlatformInfo, includeCleanup bool) []Source {
	return enabledSources(plat, includeCleanup)
}

// IsCleanupCategory reports whether a category belongs on the Cleanup tab.
func IsCleanupCategory(cat model.Category) bool {
	switch cat {
	case model.CatCache, model.CatSDKMAN, model.CatSDKClean,
		model.CatDockerClean, model.CatVSCodeClean, model.CatHomelabClean:
		return true
	default:
		return false
	}
}

// SourceTimeout returns a per-source scan budget.
func SourceTimeout(cat model.Category) time.Duration {
	switch cat {
	case model.CatBrew:
		return brewSourceTimeout
	case model.CatApt:
		return aptSourceTimeout
	case model.CatAgent, model.CatOpenCodePlugins:
		return agentSourceTimeout
	case model.CatNpm:
		return npmSourceTimeout
	default:
		return defaultSourceTimeout
	}
}

// ScanSource runs one source with timeout and builds its summary.
func ScanSource(ctx context.Context, src Source, plat model.PlatformInfo) *model.SourceSummary {
	timeout := SourceTimeout(src.Category())
	scanCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	type scanResult struct {
		items []*model.Item
		err   error
	}
	ch := make(chan scanResult, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		items, err := src.Scan(scanCtx, plat)
		select {
		case ch <- scanResult{items: items, err: err}:
		case <-scanCtx.Done():
		}
	}()

	select {
	case r := <-ch:
		if err := applyHolds(src.Category(), r.items); err != nil {
			return buildSummary(src, []*model.Item{errItem(src.Label(), src.Category(), err)}, err)
		}
		return buildSummary(src, r.items, r.err)
	case <-scanCtx.Done():
		// Cancel the context and wait a short grace period so the worker
		// goroutine observes cancellation before the next test swaps the
		// global exec mocks. This avoids data-race reports in tests that
		// exercise ScanSource with tight budgets.
		cancel()
		const grace = 250 * time.Millisecond
		graceCtx, graceCancel := context.WithTimeout(ctx, grace)
		defer graceCancel()
		select {
		case <-done:
		case <-graceCtx.Done():
		}
		return buildSummary(src, []*model.Item{{
			Name:       src.Label(),
			Category:   src.Category(),
			Status:     model.StatusError,
			CurrentVer: "scan timed out",
			Error:      errCause(scanCtx.Err()),
		}}, scanCtx.Err())
	}
}

func buildSummary(src Source, items []*model.Item, err error) *model.SourceSummary {
	summary := &model.SourceSummary{
		Category: src.Category(),
		Label:    src.Label(),
		Icon:     src.Icon(),
		Items:    items,
	}
	// A source error is represented by an error item when possible. Count the
	// source-level error only when no item already communicates it.
	hasItemError := false
	for _, it := range items {
		summary.Total++
		switch it.Status {
		case model.StatusOutdated, model.StatusCleanCandidate:
			summary.Outdated++
		case model.StatusOK:
			summary.OK++
		case model.StatusError:
			hasItemError = true
			summary.ErrorCount++
		case model.StatusUnverified:
			summary.Unverified++
		case model.StatusInfo:
			summary.Info++
		case model.StatusHeld:
			summary.Held++
		}
		if it.Reclaimable != "" && it.Reclaimable != "0 versions" {
			if summary.Reclaimable != "" {
				summary.Reclaimable += " + " + it.Reclaimable
			} else {
				summary.Reclaimable = it.Reclaimable
			}
		}
	}
	if err != nil && !hasItemError {
		summary.ErrorCount++
	}
	return summary
}
