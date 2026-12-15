package retention

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// readProjectsRoot validates projectsDir and lists its entries from the
// canonicalized root. A missing or non-directory root yields nil entries and
// no error. Syntactic safety runs before any filesystem access so an unsafe
// root is rejected even when it does not exist.
func readProjectsRoot(projectsDir string) ([]fs.DirEntry, string, error) {
	abs, err := filepath.Abs(projectsDir)
	if err != nil {
		return nil, "", err
	}
	if err := checkProjectsRootSyntax(abs); err != nil {
		return nil, "", err
	}
	info, err := os.Stat(projectsDir)
	if os.IsNotExist(err) {
		return nil, "", nil
	}
	if err != nil || !info.IsDir() {
		return nil, "", err
	}
	root, err := canonicalRoot(projectsDir)
	if err != nil {
		return nil, "", err
	}
	if err := validateProjectsRoot(root); err != nil {
		return nil, "", err
	}
	entries, err := os.ReadDir(root)
	return entries, root, err
}

// isProjectEntry skips symlinks (never follow out of the tree), non-dirs and
// dotfiles.
func isProjectEntry(entry fs.DirEntry) bool {
	return entry.Type()&fs.ModeSymlink == 0 && entry.IsDir() && entry.Name()[0] != '.'
}

// latestProjectMtime returns the newest mtime among the project dir and its
// first-level entries. A failed Stat/ReadDir is a hard error (recency
// unknown); per-entry Info failures are recorded as partial errors and
// skipped.
func latestProjectMtime(projPath string, partial *[]string) (time.Time, error) {
	info, err := os.Stat(projPath)
	if err != nil {
		return time.Time{}, err
	}
	entries, err := os.ReadDir(projPath)
	if err != nil {
		return time.Time{}, err
	}
	latest := info.ModTime()
	for _, e := range entries {
		fi, err := e.Info()
		if err != nil {
			*partial = append(*partial, filepath.Join(projPath, e.Name())+": "+err.Error())
			continue
		}
		if fi.ModTime().After(latest) {
			latest = fi.ModTime()
		}
	}
	return latest, nil
}

// checkProjectsRootSyntax refuses the filesystem root and paths too shallow
// to be a dedicated projects folder.
func checkProjectsRootSyntax(root string) error {
	if filepath.Dir(root) == root {
		return fmt.Errorf("unsafe projects root %q: refusing filesystem root", root)
	}
	parts := strings.FieldsFunc(strings.TrimPrefix(root, filepath.VolumeName(root)),
		func(r rune) bool { return r == os.PathSeparator })
	if len(parts) < 2 {
		return fmt.Errorf("unsafe projects root %q: too shallow to be a dedicated projects directory", root)
	}
	return nil
}

// validateProjectsRoot refuses dangerous projects roots: the syntax checks
// plus the user's home directory. Fail-closed: the collector returns the
// error and collects nothing.
func validateProjectsRoot(root string) error {
	if err := checkProjectsRootSyntax(root); err != nil {
		return err
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		if canonHome, err := canonicalRoot(home); err == nil && canonHome == root {
			return fmt.Errorf("unsafe projects root %q: refusing the user home directory", root)
		}
	}
	return nil
}

// canonicalRoot resolves root to an absolute, symlink-free path.
func canonicalRoot(root string) (string, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(abs)
}

// within reports whether p is root or lies beneath it (both canonical).
func within(p, root string) bool {
	return p == root || strings.HasPrefix(p, root+string(os.PathSeparator))
}
