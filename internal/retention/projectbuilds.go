package retention

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// projectBuildDirNames are per-project build artifact directories. Whether
// one is actually removed is decided by projectguard.go, not by the name.
var projectBuildDirNames = map[string]struct{}{
	"target": {}, "build": {}, "dist": {}, ".next": {}, "out": {},
	".turbo": {}, ".pytest_cache": {}, "__pycache__": {},
}

// Preserved is a path a collector saw and deliberately kept, with the reason.
type Preserved struct {
	Path   string
	Reason string
}

// ProjectBuildReport is the outcome of CollectProjectBuildReport.
type ProjectBuildReport struct {
	// Candidates are build dirs proven disposable; remove only these.
	Candidates []PathCandidate
	Total      int64
	// Partial lists unreadable paths that were skipped (fail-safe).
	Partial []string
	// Preserved lists build dirs seen and kept, each with its reason.
	Preserved []Preserved
}

// CollectProjectBuildPaths keeps its historical signature; it returns the
// candidates of CollectProjectBuildReport without the preserved list.
func CollectProjectBuildPaths(ctx context.Context, projectsDir string, maxDays int, now time.Time) ([]PathCandidate, int64, []string, error) {
	rep, err := CollectProjectBuildReport(ctx, projectsDir, maxDays, now)
	return rep.Candidates, rep.Total, rep.Partial, err
}

// CollectProjectBuildReport walks projectsDir (one project per first-level
// directory) and classifies build artifact directories. Build dirs are
// collected only when projectguard.go proves them disposable; node_modules
// only when the project shows no recent activity.
//
// Safety properties:
//   - ctx cancellation aborts the walk and is returned as the error;
//   - symlinks are never followed and symlinked project entries are skipped;
//   - candidates are built from the canonicalized root and validated to stay
//     beneath it; the projectsDir itself is never collected;
//   - per-project walk/stat failures are reported in Partial (a project whose
//     recency cannot be determined keeps its node_modules).
func CollectProjectBuildReport(ctx context.Context, projectsDir string, maxDays int, now time.Time) (ProjectBuildReport, error) {
	var rep ProjectBuildReport
	if err := ctx.Err(); err != nil {
		return rep, err
	}
	entries, root, err := readProjectsRoot(projectsDir)
	if err != nil || entries == nil {
		return rep, err
	}
	c := &projectCollector{root: root, maxDays: maxDays, now: now, rep: &rep, git: newGitCache()}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return rep, err
		}
		if !isProjectEntry(entry) {
			continue
		}
		if err := c.collectProject(ctx, entry.Name()); err != nil {
			return rep, err
		}
	}
	return rep, nil
}

// projectCollector accumulates one CollectProjectBuildReport run.
type projectCollector struct {
	root    string
	maxDays int
	now     time.Time
	rep     *ProjectBuildReport
	git     *gitCache // git answers for this run only
}

// collectProject walks one project directory. A non-nil error is returned
// only on context cancellation; walk failures go to rep.Partial.
func (c *projectCollector) collectProject(ctx context.Context, name string) error {
	projPath := filepath.Join(c.root, name)
	stale := projectStale(projPath, c.maxDays, c.now, &c.rep.Partial)
	return filepath.WalkDir(projPath, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			c.rep.Partial = append(c.rep.Partial, path+": "+err.Error())
			return nil
		}
		if cerr := ctx.Err(); cerr != nil {
			return cerr
		}
		if !d.IsDir() || path == projPath {
			return nil
		}
		switch projectDirAction(d.Name(), stale) {
		case dirSkip:
			return filepath.SkipDir
		case dirCollect:
			return c.collectBuildDir(ctx, path)
		default:
			return nil
		}
	})
}

// projectStale reports whether a project shows no activity newer than
// maxDays. When recency cannot be determined it fails safe: the project is
// treated as active and a partial error is recorded.
func projectStale(projPath string, maxDays int, now time.Time, partial *[]string) bool {
	latest, err := latestProjectMtime(projPath, partial)
	if err != nil {
		*partial = append(*partial, projPath+": "+err.Error())
		return false
	}
	return IsOlderThan(latest, maxDays, now)
}

// collectBuildDir classifies one build directory, then stops the descent.
func (c *projectCollector) collectBuildDir(ctx context.Context, path string) error {
	if !strings.HasPrefix(path, c.root+string(os.PathSeparator)) {
		c.rep.Partial = append(c.rep.Partial, path+": escapes projects root")
		return filepath.SkipDir
	}
	reason, err := buildDirPreserveReason(ctx, c.root, path, c.git)
	if err != nil {
		return err
	}
	if reason != "" {
		c.rep.Preserved = append(c.rep.Preserved, Preserved{Path: path, Reason: reason})
		return filepath.SkipDir
	}
	sz, err := dirSizeCtx(ctx, path)
	if err != nil {
		return err
	}
	if sz > 0 {
		c.rep.Candidates = append(c.rep.Candidates, PathCandidate{Path: path, Size: sz})
		c.rep.Total += sz
	}
	return filepath.SkipDir
}

type dirAction int

const (
	dirDescend dirAction = iota
	dirSkip
	dirCollect
)

// projectDirAction decides what the project walk does with a directory:
// VCS metadata and an active project's node_modules are skipped, build dirs
// (and a stale project's node_modules) are classified, anything else descends.
func projectDirAction(name string, projIsStale bool) dirAction {
	switch {
	case name == ".git" || name == ".svn":
		return dirSkip
	case name == "node_modules" && !projIsStale:
		return dirSkip
	case name == "node_modules" || isProjectBuildDir(name):
		return dirCollect
	}
	return dirDescend
}

func isProjectBuildDir(name string) bool {
	_, ok := projectBuildDirNames[name]
	return ok
}

// dirSizeCtx sizes a potentially huge build tree, honouring cancellation.
// Unreadable descendants are skipped (best effort).
func dirSizeCtx(ctx context.Context, root string) (int64, error) {
	var total int64
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if cerr := ctx.Err(); cerr != nil {
			return cerr
		}
		if d.IsDir() {
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return nil
		}
		total += fi.Size()
		return nil
	})
	return total, err
}
