package scanner

import (
	"context"
	"fmt"
	"time"

	"github.com/lgldsilva/updash/internal/model"
	"github.com/lgldsilva/updash/internal/retention"
	"github.com/lgldsilva/updash/internal/sizefmt"
)

const policyKeepRelease = "keep the release in use (valid current link only; no link keeps all)"

// scanHostLogDir lists rotated text logs (*.log, *.log.N, *.log.gz) older than
// maxDays under dir. Directories, symlinks and non-log files are never items.
func scanHostLogDir(name, dir string, maxDays int, now time.Time) []*model.Item {
	policy := fmt.Sprintf("*.log, *.log.N, *.log.gz older than %dd", maxDays)
	cands, total, partial, err := retention.CollectHostLogPaths(dir, maxDays, now)
	if err != nil {
		return []*model.Item{scanFailedItem(name, dir, policy, err.Error())}
	}
	if len(cands) == 0 || total <= 0 {
		return unreadableOnlyItems(name, dir, policy, partial)
	}
	it := pathCandidateItem(name, dir, cands, total, policy)
	if len(partial) > 0 {
		it.KeepPolicy += fmt.Sprintf("; %d unreadable path(s) skipped", len(partial))
	}
	return []*model.Item{it}
}

// scanAgeDir lists entries of dir whose newest mtime is older than maxDays.
func scanAgeDir(name, dir string, maxDays int, now time.Time, policy string) []*model.Item {
	cands, total, err := retention.CollectOldPaths(dir, maxDays, 1, now)
	if err != nil {
		return []*model.Item{scanFailedItem(name, dir, policy, err.Error())}
	}
	if len(cands) == 0 || total <= 0 {
		return nil
	}
	return []*model.Item{pathCandidateItem(name, dir, cands, total, policy)}
}

// scanSupersededReleases lists the releases of dir other than the one a valid
// current link names. Without that link every release is kept and reported.
func scanSupersededReleases(name, dir string) []*model.Item {
	cands, total, err := retention.SupersededReleases(dir)
	if err != nil {
		return []*model.Item{scanFailedItem(name, dir, policyKeepRelease, err.Error())}
	}
	if len(cands) == 0 {
		return keptWithoutCurrentItems(name, dir)
	}
	it := pathCandidateItem(name, dir, cands, total, policyKeepRelease)
	it.AvailableVer = fmt.Sprintf("%d old release(s)", len(cands))
	return []*model.Item{it}
}

// keptWithoutCurrentItems reports the releases kept only because no valid
// current link names one of them.
func keptWithoutCurrentItems(name, dir string) []*model.Item {
	kept, err := retention.PreservedWithoutCurrent(dir)
	if err != nil {
		return []*model.Item{scanFailedItem(name, dir, policyKeepRelease, err.Error())}
	}
	if kept == 0 {
		return nil
	}
	reason := fmt.Sprintf("no current link: keeping all %d release(s)", kept)
	return []*model.Item{{
		Name:       name,
		Category:   model.CatHomelabClean,
		PackageID:  dir,
		CurrentVer: fmt.Sprintf("%d kept", kept),
		Status:     model.StatusInfo,
		KeepPolicy: policyKeepRelease,
		Preserved:  []model.Preserved{{Path: dir, Reason: reason}},
		Log:        reason + "; nothing removed",
	}}
}

// scanProjectBuilds lists build directories of the projects root that the
// collector proved disposable. Kept build dirs are reported with reasons.
func scanProjectBuilds(ctx context.Context, projectsDir string, maxDays int, now time.Time) []*model.Item {
	if projectsDir == "" {
		return nil
	}
	const name = "dev-cache:projects-builds"
	policy := fmt.Sprintf("build dirs proven disposable; node_modules idle > %dd", maxDays)
	rep, err := retention.CollectProjectBuildReport(ctx, projectsDir, maxDays, now)
	if err != nil {
		return []*model.Item{scanFailedItem(name, projectsDir, policy, err.Error())}
	}
	if len(rep.Partial) > 0 {
		policy += fmt.Sprintf("; %d unreadable path(s) skipped", len(rep.Partial))
	}
	if len(rep.Candidates) == 0 || rep.Total <= 0 {
		return projectBuildsWithoutCandidates(projectsDir, policy, rep)
	}
	it := pathCandidateItem(name, projectsDir, rep.Candidates, rep.Total, policy)
	it.Preserved = toModelPreserved(rep.Preserved)
	return []*model.Item{it}
}

func projectBuildsWithoutCandidates(dir, policy string, rep retention.ProjectBuildReport) []*model.Item {
	const name = "dev-cache:projects-builds"
	kept := toModelPreserved(rep.Preserved)
	switch {
	case len(rep.Partial) > 0:
		return []*model.Item{{
			Name:       name,
			Category:   model.CatHomelabClean,
			PackageID:  dir,
			Status:     model.StatusUnverified,
			CurrentVer: "no candidates; some projects unreadable",
			KeepPolicy: policy,
			Preserved:  kept,
		}}
	case len(kept) > 0:
		return []*model.Item{{
			Name:       name,
			Category:   model.CatHomelabClean,
			PackageID:  dir,
			Status:     model.StatusInfo,
			CurrentVer: fmt.Sprintf("%d kept", len(kept)),
			KeepPolicy: policy,
			Preserved:  kept,
			Log:        fmt.Sprintf("kept %d build dir(s); none proven disposable; nothing removed", len(kept)),
		}}
	}
	return nil
}

// pathCandidateItem is a clean candidate whose Paths are exactly the collected
// candidates: the cleaner may remove nothing else.
func pathCandidateItem(name, dir string, cands []retention.PathCandidate, total int64, policy string) *model.Item {
	size := sizefmt.Format(total)
	paths := make([]string, 0, len(cands))
	for _, c := range cands {
		paths = append(paths, c.Path)
	}
	return &model.Item{
		Name:         name,
		Category:     model.CatHomelabClean,
		PackageID:    dir,
		CurrentVer:   size,
		Status:       model.StatusCleanCandidate,
		Reclaimable:  size,
		RemoveCount:  len(cands),
		KeepPolicy:   policy,
		AvailableVer: fmt.Sprintf("%d path(s)", len(cands)),
		Paths:        paths,
	}
}

func scanFailedItem(name, dir, policy, msg string) *model.Item {
	return &model.Item{
		Name:       name,
		Category:   model.CatHomelabClean,
		PackageID:  dir,
		CurrentVer: scanFailedPrefix + msg,
		Status:     model.StatusUnverified,
		KeepPolicy: policy,
	}
}

// unreadableOnlyItems reports an unverified item when unreadable paths hid
// everything; with nothing unreadable and nothing old there is no item.
func unreadableOnlyItems(name, dir, policy string, partial []string) []*model.Item {
	if len(partial) == 0 {
		return nil
	}
	return []*model.Item{{
		Name:       name,
		Category:   model.CatHomelabClean,
		PackageID:  dir,
		CurrentVer: fmt.Sprintf("no candidates; %d unreadable path(s)", len(partial)),
		Status:     model.StatusUnverified,
		KeepPolicy: policy,
	}}
}

func toModelPreserved(in []retention.Preserved) []model.Preserved {
	if len(in) == 0 {
		return nil
	}
	out := make([]model.Preserved, 0, len(in))
	for _, p := range in {
		out = append(out, model.Preserved{Path: p.Path, Reason: p.Reason})
	}
	return out
}
