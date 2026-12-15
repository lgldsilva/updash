package scanner

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/lgldsilva/updash/internal/model"
)

// Scope is the command that consumes an --only selection. Each scope has its
// own source pool: a category valid for --update may be invalid for --clean.
type Scope string

const (
	ScopeCheck  Scope = "check"
	ScopeUpdate Scope = "update"
	ScopeClean  Scope = "clean"
)

// ErrInvalidOnly marks an --only value that is blank or matches no source of
// the requested scope on this host.
var ErrInvalidOnly = errors.New("invalid --only selection")

// Selection is a resolved source set for one scope.
type Selection struct {
	scope   Scope
	only    string
	sources []Source
}

// Scope returns the scope the selection was resolved for.
func (s Selection) Scope() Scope { return s.scope }

// Only returns the normalized --only value, the filter callers apply to
// results ("" for a full selection).
func (s Selection) Only() string { return s.only }

// Sources returns a copy of the selected sources.
func (s Selection) Sources() []Source {
	out := make([]Source, len(s.sources))
	copy(out, s.sources)
	return out
}

// Empty reports whether the selection contains no source. A phase of --all
// that is empty is skipped rather than treated as an error.
func (s Selection) Empty() bool { return len(s.sources) == 0 }

// Categories returns the distinct source categories, sorted. The --only
// filter itself is Only(): gh-ext, for example, rides on the ai source.
func (s Selection) Categories() []model.Category {
	seen := make(map[model.Category]bool, len(s.sources))
	var out []model.Category
	for _, src := range s.sources {
		if c := src.Category(); !seen[c] {
			seen[c] = true
			out = append(out, c)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// ResolveOnly resolves a --only value for one scope. Blank values, and values
// that match no source of that scope on this host, return ErrInvalidOnly.
func ResolveOnly(plat model.PlatformInfo, scope Scope, raw string) (Selection, error) {
	name, err := normalizeOnly(raw)
	if err != nil {
		return Selection{}, err
	}
	srcs := matchSources(poolFor(plat, scope), scope, name)
	if len(srcs) == 0 {
		return Selection{}, fmt.Errorf("%w: %q has no %s source on this host", ErrInvalidOnly, raw, scope)
	}
	return Selection{scope: scope, only: name, sources: srcs}, nil
}

// ResolveOnlyAll resolves --only for --all, which runs an update phase and then
// a clean phase. The value is invalid only when both phases are empty; a phase
// with no match comes back empty so the caller skips it.
func ResolveOnlyAll(plat model.PlatformInfo, raw string) (update, clean Selection, err error) {
	name, err := normalizeOnly(raw)
	if err != nil {
		return Selection{}, Selection{}, err
	}
	update = Selection{scope: ScopeUpdate, only: name, sources: matchSources(poolFor(plat, ScopeUpdate), ScopeUpdate, name)}
	clean = Selection{scope: ScopeClean, only: name, sources: matchSources(poolFor(plat, ScopeClean), ScopeClean, name)}
	if update.Empty() && clean.Empty() {
		return update, clean, fmt.Errorf("%w: %q matches no update or cleanup source on this host", ErrInvalidOnly, raw)
	}
	return update, clean, nil
}

// FullSelection is the unfiltered selection for a scope: every source that
// scope may scan, and nothing from another scope.
func FullSelection(plat model.PlatformInfo, scope Scope) Selection {
	return Selection{scope: scope, sources: poolFor(plat, scope)}
}

// RunSelection scans exactly the sources of sel, in parallel, and returns the
// summaries sorted by category.
func RunSelection(ctx context.Context, plat model.PlatformInfo, sel Selection) []*model.SourceSummary {
	return scanSources(ctx, plat, sel.sources)
}

func normalizeOnly(raw string) (string, error) {
	name := strings.ToLower(strings.TrimSpace(raw))
	if name == "" {
		return "", fmt.Errorf("%w: --only is blank", ErrInvalidOnly)
	}
	return name, nil
}

// poolFor lists the sources a scope may use. Check sees everything, update
// sees the update side, and clean sees only the cleanup sources.
func poolFor(plat model.PlatformInfo, scope Scope) []Source {
	switch scope {
	case ScopeCheck:
		return enabledSources(plat, true)
	case ScopeUpdate:
		return enabledSources(plat, false)
	case ScopeClean:
		return appendCleanupSources(nil, plat)
	default:
		return nil
	}
}

func matchSources(pool []Source, scope Scope, name string) []Source {
	var out []Source
	for _, src := range pool {
		if s, ok := matchSource(src, scope, name); ok {
			out = append(out, s)
		}
	}
	return out
}

// matchSource reports whether src serves the --only name in scope. The gh-ext
// alias narrows the AI infra source to the gh probe, so it does not run the
// other AI tool probes.
func matchSource(src Source, scope Scope, name string) (Source, bool) {
	if scope == ScopeClean {
		return src, cleanNameMatches(src, name)
	}
	if strings.EqualFold(string(src.Category()), name) {
		return src, true
	}
	if _, isAI := src.(*AIInfraSource); isAI && name == string(model.CatGHExt) {
		return &AIInfraSource{Only: model.CatGHExt}, true
	}
	return src, false
}

// cleanNameMatches accepts the cleanup category and the logical aliases of
// the cleanup sources: brew -> brew cache, docker and docker-clean -> the
// docker cleanup, which both produce the same plan.
func cleanNameMatches(src Source, name string) bool {
	switch src.(type) {
	case *BrewCleanSource:
		if name == string(model.CatBrew) {
			return true
		}
	case *DockerCleanSource:
		if name == string(model.CatDocker) || name == string(model.CatDockerClean) {
			return true
		}
	}
	return strings.EqualFold(string(src.Category()), name)
}
