package retention

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// countGit wraps the git seam (installed by withRealGit) and returns a pointer
// to the number of git invocations made through it.
func countGit(t *testing.T) *int {
	t.Helper()
	n := new(int)
	inner := GitCommand
	GitCommand = func(ctx context.Context, dir string, args ...string) ([]byte, error) {
		*n++
		return inner(ctx, dir, args...)
	}
	t.Cleanup(func() { GitCommand = inner })
	return n
}

// TestProjectBuilds_gitCallsBoundedPerRepo is a regression for the per-candidate
// git fan-out: each __pycache__ used to cost three git processes, so a repo with
// thousands of them blew the 45s source timeout. One repo needs at most three
// calls (toplevel, cached list, untracked list) however many build dirs it holds.
func TestProjectBuilds_gitCallsBoundedPerRepo(t *testing.T) {
	withRealGit(t)
	root := projectsRoot(t)
	files := map[string]string{".gitignore": "__pycache__/\n", "src/main.go": "package main"}
	for i := range 20 {
		files[fmt.Sprintf("pkg%02d/__pycache__/a.pyc", i)] = "bytecode"
	}
	proj := mkProj(t, root, "app", files)
	gitIn(t, proj, "init", "-q")
	gitIn(t, proj, "add", ".gitignore", "src/main.go")
	calls := countGit(t)

	rep := reportFor(t, root)
	if len(rep.Candidates) != 20 {
		t.Fatalf("want 20 ignored __pycache__ collected, got %d; preserved=%v", len(rep.Candidates), rep.Preserved)
	}
	if *calls > 3 {
		t.Fatalf("git invoked %d times for one repo, want at most 3", *calls)
	}
}

// TestProjectBuilds_mixedRepoClassification pins the per-candidate outcomes
// that the cached listings must still produce: ignored dirs collected, tracked
// or untracked-not-ignored dirs preserved.
func TestProjectBuilds_mixedRepoClassification(t *testing.T) {
	withRealGit(t)
	root := projectsRoot(t)
	proj := mkProj(t, root, "app", map[string]string{
		".gitignore":    "target/\n",
		"target/x.bin":  "ignored",
		"build/bundle":  "tracked",
		"dist/notes.md": "untracked, not ignored",
	})
	gitIn(t, proj, "init", "-q")
	gitIn(t, proj, "add", ".gitignore", "build/bundle")

	rep := reportFor(t, root)
	assertCollected(t, rep, "app/target")
	assertPreserved(t, rep, "app/build", "tracked")
	assertPreserved(t, rep, "app/dist", "untracked")
}

// TestProjectBuilds_bracketsInPathsClassified: paths with glob metacharacters
// must not change the git listing or the classification of their build dirs.
func TestProjectBuilds_bracketsInPathsClassified(t *testing.T) {
	withRealGit(t)
	root := projectsRoot(t)
	proj := mkProj(t, root, "pkg[v2]", map[string]string{
		".gitignore":   "target/\n",
		"target/x.bin": "ignored",
		"build/a.txt":  "tracked",
	})
	gitIn(t, proj, "init", "-q")
	gitIn(t, proj, "add", ".gitignore", "build/a.txt")

	rep := reportFor(t, root)
	assertCollected(t, rep, "pkg[v2]/target")
	assertPreserved(t, rep, "pkg[v2]/build", "tracked")
}

// TestProjectBuilds_trackedCaseMismatchPreserved: the index records Dist/ while
// the disk holds dist/ (a case-insensitive checkout). The build dir is ignored
// by the disk pattern, so only the case-insensitive match keeps it.
func TestProjectBuilds_trackedCaseMismatchPreserved(t *testing.T) {
	withRealGit(t)
	root := projectsRoot(t)
	proj := mkProj(t, root, "app", map[string]string{
		".gitignore":     "dist/\n",
		"Dist/bundle.js": "tracked under another case",
		"src/main.go":    "package main",
	})
	gitIn(t, proj, "init", "-q")
	gitIn(t, proj, "add", ".gitignore", "src/main.go")
	gitIn(t, proj, "add", "-f", "--", "Dist/bundle.js")
	if err := os.Rename(filepath.Join(proj, "Dist"), filepath.Join(proj, "dist")); err != nil {
		t.Fatal(err)
	}

	rep := reportFor(t, root)
	assertPreserved(t, rep, "app/dist", "tracked")
}
