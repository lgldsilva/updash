package retention

import (
	"context"
	"fmt"
	"os"
)

// RemovePathsContext deletes each path (file or directory) and returns the
// freed bytes best-effort. ctx is checked before every path: once it is done
// the remaining paths are left untouched and one error entry reports how many
// were not removed. Paths already removed stay removed.
func RemovePathsContext(ctx context.Context, paths []string) (freed int64, errs []string) {
	for i, p := range paths {
		if err := ctx.Err(); err != nil {
			errs = append(errs, fmt.Sprintf("stopped before %s (%d path(s) not removed): %v", p, len(paths)-i, err))
			return freed, errs
		}
		sz, err := removeOne(p)
		if err != nil {
			errs = append(errs, p+": "+err.Error())
			continue
		}
		freed += sz
	}
	return freed, errs
}

// removeOne removes p. Lstat is used so dangling symlinks are removed too
// (os.Stat would follow the link and fail first).
func removeOne(p string) (int64, error) {
	fi, err := os.Lstat(p)
	if err != nil {
		return 0, err
	}
	var sz int64
	switch {
	case fi.Mode()&os.ModeSymlink != 0:
		sz = 0
	case fi.IsDir():
		sz = dirSize(p)
	default:
		sz = fi.Size()
	}
	if err := os.RemoveAll(p); err != nil {
		return 0, err
	}
	return sz, nil
}
