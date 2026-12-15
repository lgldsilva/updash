package retention

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// cacheDirSignature is the CACHEDIR.TAG signature line (Cache Directory
// Tagging Specification). A tag whose first line is exactly this marks a
// directory whose content is a regenerable cache.
const cacheDirSignature = "Signature: 8a477f597d28d172789f06886806bc55"

// lockfileNames are package-manager lockfiles that make a node_modules tree
// reinstallable from its project manifest.
var lockfileNames = []string{"package-lock.json", "npm-shrinkwrap.json", "yarn.lock", "pnpm-lock.yaml", "bun.lock", "bun.lockb"}

// buildDirPreserveReason returns "" when the build directory at path is proven
// disposable, otherwise the reason it must be kept. Ambiguity keeps the dir.
//
// Inside a git repository whose toplevel is under root, the directory must
// hold nothing tracked, nothing untracked-and-not-ignored and no nested .git.
// Outside git it must carry a valid CACHEDIR.TAG, or be bytecode-only
// __pycache__, or a node_modules next to its package.json and lockfile.
func buildDirPreserveReason(ctx context.Context, root, path string, g *gitCache) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	key, inRepo, err := nearestGitDir(path)
	if err != nil {
		return "cannot determine whether inside a git repository: " + err.Error(), nil
	}
	if inRepo {
		return gitRepoPreserveReason(ctx, g, root, key, path), nil
	}
	return outsideGitPreserveReason(path), nil
}

// nearestGitDir returns the closest ancestor of path that holds a .git entry.
// An error other than "not found" counts as found (fail-safe).
func nearestGitDir(path string) (string, bool, error) {
	dir := filepath.Dir(path)
	for {
		_, err := os.Lstat(filepath.Join(dir, ".git"))
		if err == nil {
			return dir, true, nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return dir, true, err
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", false, nil
		}
		dir = parent
	}
}

// hasNestedGit reports a .git entry anywhere under path. A walk failure
// counts as found (fail-safe).
func hasNestedGit(path string) bool {
	found := false
	_ = filepath.WalkDir(path, func(_ string, d fs.DirEntry, err error) error {
		if err != nil || d.Name() == ".git" {
			found = true
			return fs.SkipAll
		}
		return nil
	})
	return found
}

// outsideGitPreserveReason applies the non-repository rules.
func outsideGitPreserveReason(path string) string {
	if hasCacheDirTag(path) {
		return ""
	}
	switch filepath.Base(path) {
	case "__pycache__":
		if onlyBytecode(path) {
			return ""
		}
		return "__pycache__ holds non-bytecode files, outside git without CACHEDIR.TAG"
	case "node_modules":
		if hasLockedManifest(filepath.Dir(path)) {
			return ""
		}
		return "node_modules without package.json and lockfile, outside git"
	}
	return "outside git without a valid CACHEDIR.TAG"
}

// hasCacheDirTag reports a regular CACHEDIR.TAG in dir whose first line is
// the standard signature.
func hasCacheDirTag(dir string) bool {
	if !isRegularFile(filepath.Join(dir, "CACHEDIR.TAG")) {
		return false
	}
	f, err := os.OpenInRoot(dir, "CACHEDIR.TAG")
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	head := make([]byte, len(cacheDirSignature)+1)
	n, _ := io.ReadFull(f, head)
	head = head[:n]
	if !strings.HasPrefix(string(head), cacheDirSignature) {
		return false
	}
	rest := head[len(cacheDirSignature):]
	return len(rest) == 0 || rest[0] == '\n' || rest[0] == '\r'
}

// onlyBytecode reports whether every entry under dir is a regular .pyc/.pyo
// file or a directory. Symlinks, other files and walk failures fail the check.
func onlyBytecode(dir string) bool {
	ok := true
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			ok = false
			return fs.SkipAll
		}
		if d.IsDir() {
			return nil
		}
		ext := filepath.Ext(p)
		if !d.Type().IsRegular() || (ext != ".pyc" && ext != ".pyo") {
			ok = false
			return fs.SkipAll
		}
		return nil
	})
	return ok
}

// hasLockedManifest reports a package.json with a lockfile beside it in projDir.
func hasLockedManifest(projDir string) bool {
	if !isRegularFile(filepath.Join(projDir, "package.json")) {
		return false
	}
	for _, name := range lockfileNames {
		if isRegularFile(filepath.Join(projDir, name)) {
			return true
		}
	}
	return false
}

func isRegularFile(p string) bool {
	fi, err := os.Lstat(p)
	return err == nil && fi.Mode().IsRegular()
}
