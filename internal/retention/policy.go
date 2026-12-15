package retention

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// IsOlderThan reports whether modTime is older than maxDays relative to now.
// maxDays <= 0 means "never older" (retain everything).
func IsOlderThan(modTime time.Time, maxDays int, now time.Time) bool {
	if maxDays <= 0 {
		return false
	}
	cutoff := now.AddDate(0, 0, -maxDays)
	return modTime.Before(cutoff)
}

// DiskPressureTriggered reports whether used percent is at or above the threshold.
func DiskPressureTriggered(usedPct, threshold int) bool {
	if threshold <= 0 {
		return false
	}
	return usedPct >= threshold
}

// PathCandidate is a file/dir selected for age-based cleanup.
type PathCandidate struct {
	Path string
	Size int64
}

// CollectOldPaths walks root (max depth) and returns entries whose mtime is older
// than maxDays. Skips missing roots. Depth 0 means root itself only; depth 1
// means immediate children (typical for cache dirs).
func CollectOldPaths(root string, maxDays, maxDepth int, now time.Time) ([]PathCandidate, int64, error) {
	_, err := os.Stat(root)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, 0, nil
		}
		return nil, 0, err
	}
	if maxDepth <= 0 {
		return collectLeaf(root, maxDays, now)
	}

	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, 0, err
	}
	var out []PathCandidate
	var total int64
	for _, e := range entries {
		p := filepath.Join(root, e.Name())
		fi, err := e.Info()
		if err != nil {
			continue
		}
		sz := int64(0)
		if e.IsDir() {
			latest, err := latestPathMtime(p)
			if err != nil {
				return nil, 0, fmt.Errorf("inspect %s: %w", p, err)
			}
			if !IsOlderThan(latest, maxDays, now) {
				continue
			}
			sz = dirSize(p)
		} else {
			if !IsOlderThan(fi.ModTime(), maxDays, now) {
				continue
			}
			sz = fi.Size()
		}
		out = append(out, PathCandidate{Path: p, Size: sz})
		total += sz
	}
	return out, total, nil
}

func collectLeaf(root string, maxDays int, now time.Time) ([]PathCandidate, int64, error) {
	latest, err := latestPathMtime(root)
	if err != nil {
		return nil, 0, fmt.Errorf("inspect %s: %w", root, err)
	}
	if !IsOlderThan(latest, maxDays, now) {
		return nil, 0, nil
	}
	sz := dirSize(root)
	return []PathCandidate{{Path: root, Size: sz}}, sz, nil
}

// latestPathMtime returns the newest mtime in a path without following
// symlinked directories. A failure is returned instead of allowing a
// partially inspected tree to become a deletion candidate.
func latestPathMtime(root string) (time.Time, error) {
	info, err := os.Lstat(root)
	if err != nil {
		return time.Time{}, err
	}
	latest := info.ModTime()
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if path == root {
			return nil
		}
		entryInfo, err := d.Info()
		if err != nil {
			return err
		}
		if entryInfo.ModTime().After(latest) {
			latest = entryInfo.ModTime()
		}
		return nil
	})
	if err != nil {
		return time.Time{}, err
	}
	return latest, nil
}

// DirSize returns the apparent size of the regular files under p, without
// following symlinks. Errors count as zero (best-effort measurement).
func DirSize(p string) int64 { return dirSize(p) }

func dirSize(root string) int64 {
	var total int64
	// WalkDir is best effort: unreadable descendants are skipped while sizing.
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return nil
		}
		total += fi.Size()
		return nil
	})
	return total
}

// RemovePaths deletes each path (file or directory). Returns freed bytes best-effort.
func RemovePaths(paths []string) (freed int64, errs []string) {
	return RemovePathsContext(context.Background(), paths)
}

// TruncateFileIfOver writes empty content when size exceeds maxBytes.
// maxBytes <= 0 disables truncation.
func TruncateFileIfOver(path string, maxBytes int64) (truncated bool, before int64, err error) {
	if maxBytes <= 0 {
		return false, 0, nil
	}
	fi, err := os.Stat(path)
	if err != nil {
		return false, 0, err
	}
	if fi.IsDir() {
		return false, 0, nil
	}
	before = fi.Size()
	if before <= maxBytes {
		return false, before, nil
	}
	if err := os.Truncate(path, 0); err != nil {
		return false, before, err
	}
	return true, before, nil
}
