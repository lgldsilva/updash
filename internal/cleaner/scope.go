package cleaner

import (
	"context"
	"os"
	"path/filepath"
	"time"

	"github.com/lgldsilva/updash/internal/config"
	"github.com/lgldsilva/updash/internal/retention"
)

// pathScope is the set of paths a scan approved for removal (item.Paths).
// A cleanup recomputes its candidates at clean time and removes only the
// intersection with this set; an empty scope removes nothing.
type pathScope map[string]bool

func newPathScope(paths []string) pathScope {
	s := make(pathScope, len(paths))
	for _, p := range paths {
		if p != "" {
			s[filepath.Clean(p)] = true
		}
	}
	return s
}

func (s pathScope) has(p string) bool {
	return s[filepath.Clean(p)]
}

// scopeCandidates keeps the recomputed candidates that the scan approved.
func scopeCandidates(cands []retention.PathCandidate, paths []string) []retention.PathCandidate {
	scope := newPathScope(paths)
	var out []retention.PathCandidate
	for _, c := range cands {
		if scope.has(c.Path) {
			out = append(out, c)
		}
	}
	return out
}

// scopedPaths keeps the candidate paths that the scan approved.
func scopedPaths(candidates, approved []string) []string {
	scope := newPathScope(approved)
	var out []string
	for _, c := range candidates {
		if scope.has(c) {
			out = append(out, c)
		}
	}
	return out
}

// scopedVersions keeps the SDKMAN versions whose directory was scanned.
func scopedVersions(verDir string, versions, paths []string) []string {
	scope := newPathScope(paths)
	var out []string
	for _, v := range versions {
		if scope.has(filepath.Join(verDir, v)) {
			out = append(out, v)
		}
	}
	return out
}

// removeScoped removes paths in order. Each removal checks the user's gate
// first, so once the user cancelled the remaining paths are left in place and
// the errors say how many. It returns the number removed, the bytes freed and
// the failures.
func removeScoped(ctx context.Context, paths []string) (removed int, freed int64, errs []string) {
	gate := gateOf(ctx)
	for _, p := range paths {
		n, e := retention.RemovePathsContext(gate, []string{p})
		if len(e) > 0 {
			errs = append(errs, e...)
			continue
		}
		removed++
		freed += n
	}
	return removed, freed, errs
}

// staleNpxDirs lists the npx extraction directories under npxDir that are
// older than the dev-cache retention. It mirrors the scan's selection, so the
// cleaner's candidates are the ones the scan could have shown.
func staleNpxDirs(npxDir string, now time.Time) []string {
	entries, err := os.ReadDir(npxDir)
	if err != nil {
		return nil
	}
	cutoff := now.Add(-time.Duration(config.DevCacheMaxDays()) * 24 * time.Hour)
	var stale []string
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		info, err := entry.Info()
		if err != nil || !info.ModTime().Before(cutoff) {
			continue
		}
		stale = append(stale, filepath.Join(npxDir, entry.Name()))
	}
	return stale
}
