package retention

import (
	"errors"
	"io/fs"
	"path/filepath"
	"strings"
	"time"
)

// CollectHostLogPaths walks root recursively and returns the log files older
// than maxDays. Only regular files named like rotated logs are candidates:
// app.log, app.log.N, app.log.gz and app.log.N.gz. Directories, symlinks and
// other files (crash dumps, state, reports) are never collected, and a stem
// made only of digits (LevelDB WAL/table files such as 000003.log) is kept.
// Unreadable entries are reported in partial and skipped (fail-safe).
func CollectHostLogPaths(root string, maxDays int, now time.Time) ([]PathCandidate, int64, []string, error) {
	var cands []PathCandidate
	var total int64
	var partial []string
	// WalkDir does not follow a symlink root, so a root such as ~/.local/state
	// that is a link would yield nothing. Resolve the root once; symlinks inside
	// the tree stay unfollowed.
	resolved, err := filepath.EvalSymlinks(root)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, 0, nil, nil
		}
		return nil, 0, []string{root + ": " + err.Error()}, nil
	}
	root = resolved
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if path == root && errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			partial = append(partial, path+": "+err.Error())
			return nil
		}
		if d.IsDir() || !d.Type().IsRegular() || !isHostLogName(d.Name()) {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			partial = append(partial, path+": "+err.Error())
			return nil
		}
		if !IsOlderThan(info.ModTime(), maxDays, now) {
			return nil
		}
		cands = append(cands, PathCandidate{Path: path, Size: info.Size()})
		total += info.Size()
		return nil
	})
	return cands, total, partial, err
}

// isHostLogName reports whether name is a rotated text log: <stem>.log, with
// an optional .N rotation and an optional .gz, and a non-numeric stem.
func isHostLogName(name string) bool {
	base := strings.TrimSuffix(name, ".gz")
	if i := strings.LastIndexByte(base, '.'); i > 0 && isDigits(base[i+1:]) {
		base = base[:i]
	}
	stem, ok := strings.CutSuffix(base, ".log")
	return ok && stem != "" && !isDigits(stem)
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}
