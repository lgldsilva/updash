package cleaner

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/lgldsilva/updash/internal/config"
	"github.com/lgldsilva/updash/internal/model"
	"github.com/lgldsilva/updash/internal/retention"
)

// itemGrokSessions is the ai-output item for ~/.grok/sessions (conversation
// history), which only cleans with an explicit opt-in.
const itemGrokSessions = "ai-output:grok"

// retentionReport words the outcome of a retention cleanup.
type retentionReport struct {
	empty      string   // output when no candidate is left
	removedFmt string   // formats the number of paths removed
	warnings   []string // scan notes; any warning fails the item
}

var (
	agePathReport       = retentionReport{empty: "nothing older than retention", removedFmt: "removed %d path(s)\n"}
	releaseReport       = retentionReport{empty: "only the release in use remains", removedFmt: "removed %d old release(s)\n"}
	projectBuildsReport = retentionReport{empty: "nothing older than retention", removedFmt: "removed %d project build path(s)\n"}
)

// cleanHomelab applies retention policies for logs, caches, AI outputs, and disk pressure.
func cleanHomelab(ctx context.Context, item *model.Item, opts Options) *Result {
	switch {
	case item.Name == "dev-cache:projects-builds":
		return cleanProjectBuildsPaths(ctx, item, config.DevCacheMaxDays())
	case item.Name == itemGrokSessions:
		return cleanGrokSessions(ctx, item)
	case strings.HasPrefix(item.Name, "dev-cache:"), strings.HasPrefix(item.Name, "ai-output:"):
		return cleanAgePaths(ctx, item, ageDaysForHomelab(item.Name))
	case strings.HasPrefix(item.Name, "host-logs:"):
		return cleanHostLogs(ctx, item)
	case strings.HasPrefix(item.Name, "ai-releases:"):
		return cleanSupersededReleases(ctx, item)
	case item.Name == "container-logs":
		return cleanContainerLogs(ctx, item, opts)
	case item.Name == "disk-pressure":
		return cleanDiskPressure(ctx, item, opts)
	default:
		return &Result{Item: item, Success: true, Output: item.Name + ": nothing to do"}
	}
}

// cleanGrokSessions refuses ~/.grok/sessions unless UPDASH_GROK_SESSIONS_CLEAN
// opts in: the sessions are conversation history.
func cleanGrokSessions(ctx context.Context, item *model.Item) *Result {
	if !config.GrokSessionsCleanEnabled() {
		item.Status = model.StatusInfo
		return &Result{Item: item, Success: true, Output: "grok sessions cleanup disabled (set UPDASH_GROK_SESSIONS_CLEAN=1 to opt in)"}
	}
	return cleanAgePaths(ctx, item, config.AIOutputMaxDays())
}

func cleanProjectBuildsPaths(ctx context.Context, item *model.Item, maxDays int) *Result {
	if !config.DevProjectsCleanEnabled() {
		// Defense in depth: never remove project build paths without opt-in,
		// even if a crafted item reaches the cleaner. Non-affirmative status:
		// nothing was cleaned, this is policy information only.
		item.Status = model.StatusInfo
		return &Result{Item: item, Success: true, Output: "projects-builds cleanup disabled (set UPDASH_DEV_PROJECTS_CLEAN=1 to opt in)"}
	}
	root := item.PackageID
	if root == "" {
		item.Status = model.StatusError
		return &Result{Item: item, Success: false, Error: "missing projects path"}
	}
	cands, _, partialErrs, err := retention.CollectProjectBuildPaths(ctx, root, maxDays, time.Now())
	if err != nil {
		item.Status = model.StatusError
		return &Result{Item: item, Success: false, Error: err.Error()}
	}
	// Zero candidates plus unreadable projects is not a clean no-op: the scan
	// cannot prove those trees were empty.
	if len(cands) == 0 && len(partialErrs) > 0 {
		item.Status = model.StatusError
		return &Result{Item: item, Success: false, Error: "cleanup scan incomplete", Output: strings.Join(partialErrs, "\n")}
	}
	rep := projectBuildsReport
	rep.warnings = partialErrs
	return removeRetentionPaths(ctx, item, scopeCandidates(cands, item.Paths), rep)
}

// cleanSupersededReleases recomputes the old releases at clean time (the scan may be
// stale) and never touches the release in use.
func cleanSupersededReleases(ctx context.Context, item *model.Item) *Result {
	dir := item.PackageID
	if dir == "" {
		item.Status = model.StatusError
		return &Result{Item: item, Success: false, Error: "missing releases path"}
	}
	cands, _, err := retention.SupersededReleases(dir)
	if err != nil {
		item.Status = model.StatusError
		return &Result{Item: item, Success: false, Error: err.Error()}
	}
	return removeRetentionPaths(ctx, item, scopeCandidates(cands, item.Paths), releaseReport)
}

// cleanHostLogs removes only rotated text logs (*.log, *.log.N, *.log.gz) older
// than the host-log retention. Application state and crash dumps under the same
// root are never candidates, even when Paths names them.
func cleanHostLogs(ctx context.Context, item *model.Item) *Result {
	root := item.PackageID
	if root == "" {
		item.Status = model.StatusError
		return &Result{Item: item, Success: false, Error: "missing cleanup path"}
	}
	cands, _, _, err := retention.CollectHostLogPaths(root, config.HostLogMaxDays(), time.Now())
	if err != nil {
		item.Status = model.StatusError
		return &Result{Item: item, Success: false, Error: err.Error()}
	}
	return removeRetentionPaths(ctx, item, scopeCandidates(cands, item.Paths), agePathReport)
}

func ageDaysForHomelab(name string) int {
	switch {
	case strings.HasPrefix(name, "dev-cache:"):
		return config.DevCacheMaxDays()
	case strings.HasPrefix(name, "ai-output:"):
		return config.AIOutputMaxDays()
	case strings.HasPrefix(name, "host-logs:"):
		return config.HostLogMaxDays()
	default:
		return 30
	}
}

func cleanAgePaths(ctx context.Context, item *model.Item, maxDays int) *Result {
	root := item.PackageID
	if root == "" {
		item.Status = model.StatusError
		return &Result{Item: item, Success: false, Error: "missing cleanup path"}
	}
	cands, _, err := retention.CollectOldPaths(root, maxDays, 1, time.Now())
	if err != nil {
		item.Status = model.StatusError
		return &Result{Item: item, Success: false, Error: err.Error()}
	}
	return removeRetentionPaths(ctx, item, scopeCandidates(cands, item.Paths), agePathReport)
}

// removeRetentionPaths deletes cands and records the outcome on item.
// An empty list is a successful no-op reported as rep.empty. Any warning or
// removal error fails the item.
func removeRetentionPaths(ctx context.Context, item *model.Item, cands []retention.PathCandidate, rep retentionReport) *Result {
	if len(cands) == 0 {
		item.Status = model.StatusCleaned
		return &Result{Item: item, Success: true, Output: rep.empty}
	}
	paths := make([]string, len(cands))
	for i, c := range cands {
		paths[i] = c.Path
	}
	removed, freed, errs := removeScoped(ctx, paths)
	var b strings.Builder
	fmt.Fprintf(&b, rep.removedFmt, removed)
	for _, w := range rep.warnings {
		fmt.Fprintf(&b, "scan warning: %s\n", w)
	}
	for _, e := range errs {
		fmt.Fprintf(&b, fmtErrLine, e)
	}
	if len(rep.warnings) > 0 || len(errs) > 0 {
		item.Status = model.StatusError
		return &Result{Item: item, Success: false, Error: errCleanupIncomplete, Output: b.String(), BytesFreed: freed}
	}
	item.Status = model.StatusCleaned
	item.Freed = FormatBytes(freed)
	return &Result{Item: item, Success: true, Output: b.String(), BytesFreed: freed}
}
