package retention

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

// CurrentLink is the sibling symlink that self-updating CLIs (Codex) point at the
// release in use: <dir>/../current -> <dir>/<release>.
const CurrentLink = "current"

// ReleaseInUse returns the basename of the release a valid "current" link
// (<dir>/../current) points at, or "" when there is no such link. Without a
// link nothing is known to be in use, so the caller must keep every release:
// the newest-by-mtime guess could delete the release a CLI is running.
// An unreadable or non-directory dir is an error.
func ReleaseInUse(dir string) (string, error) {
	if keep, ok := currentTarget(dir); ok {
		return keep, nil
	}
	if _, err := os.ReadDir(dir); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	return "", nil
}

// currentTarget resolves <dir>/../current; ok only when it lands directly in dir.
func currentTarget(dir string) (string, bool) {
	link := filepath.Join(filepath.Dir(dir), CurrentLink)
	target, err := filepath.EvalSymlinks(link)
	if err != nil {
		return "", false
	}
	realDir, err := filepath.EvalSymlinks(dir)
	if err != nil || filepath.Dir(target) != realDir {
		return "", false
	}
	return filepath.Base(target), true
}

// SupersededReleases lists every entry of dir except the release a valid
// current link points at (ReleaseInUse). Without a valid link it lists nothing
// (fail-closed, D7). Self-updaters (Codex app-server, Copilot pkg, Grok
// downloads) keep every version they ever installed, a few hundred MB each.
func SupersededReleases(dir string) ([]PathCandidate, int64, error) {
	keep, err := ReleaseInUse(dir)
	if err != nil || keep == "" {
		return nil, 0, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, 0, err
	}
	var out []PathCandidate
	var total int64
	for _, e := range entries {
		if e.Name() == keep {
			continue
		}
		p := filepath.Join(dir, e.Name())
		size := dirSize(p)
		out = append(out, PathCandidate{Path: p, Size: size})
		total += size
	}
	return out, total, nil
}

// PreservedWithoutCurrent returns how many entries of dir are kept only
// because no valid current link names one of them (0 when linked or empty).
func PreservedWithoutCurrent(dir string) (int, error) {
	if _, ok := currentTarget(dir); ok {
		return 0, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return 0, nil
		}
		return 0, err
	}
	return len(entries), nil
}
