package retention

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// projectsRoot returns a canonical projects root Projetos under a temp HOME.
func projectsRoot(t *testing.T) string {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(base, "Projetos")
	if err := os.MkdirAll(root, 0o750); err != nil {
		t.Fatal(err)
	}
	return root
}

func gitIn(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "core.fsmonitor=false"}, args...)...)
	cmd.Dir = dir
	// The production allowlist drops GIT_DIR and friends, which a git hook
	// exports and which would redirect the fixture to the real repository.
	cmd.Env = gitEnv(os.Environ())
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func reportFor(t *testing.T, root string) ProjectBuildReport {
	t.Helper()
	rep, err := CollectProjectBuildReport(context.Background(), root, 90, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return rep
}

func assertCollected(t *testing.T, rep ProjectBuildReport, suffix string) {
	t.Helper()
	if !hasPathSuffix(collectPaths(rep.Candidates), suffix) {
		t.Fatalf("%s not collected; candidates=%v preserved=%v", suffix, collectPaths(rep.Candidates), rep.Preserved)
	}
}

func assertPreserved(t *testing.T, rep ProjectBuildReport, suffix, reasonPart string) {
	t.Helper()
	for _, p := range rep.Preserved {
		if strings.HasSuffix(filepath.ToSlash(p.Path), suffix) {
			if !strings.Contains(p.Reason, reasonPart) {
				t.Fatalf("%s preserved for %q, want reason containing %q", suffix, p.Reason, reasonPart)
			}
			return
		}
	}
	t.Fatalf("%s not preserved; candidates=%v preserved=%v", suffix, collectPaths(rep.Candidates), rep.Preserved)
}

func TestProjectBuilds_gitIgnoredBuildDirCollected(t *testing.T) {
	withRealGit(t)
	root := projectsRoot(t)
	proj := mkProj(t, root, "app", map[string]string{
		".gitignore":     "target/\n",
		"src/main.go":    "package main",
		"target/app.bin": "bin",
	})
	gitIn(t, proj, "init", "-q")
	gitIn(t, proj, "add", ".gitignore", "src/main.go")

	rep := reportFor(t, root)
	assertCollected(t, rep, "app/target")
}

// TestProjectBuilds_gitTrackedBuildDirPreserved is a D2 regression: the old
// collector removed build dirs regardless of what git tracked in them.
func TestProjectBuilds_gitTrackedBuildDirPreserved(t *testing.T) {
	withRealGit(t)
	root := projectsRoot(t)
	proj := mkProj(t, root, "app", map[string]string{"dist/bundle.js": "tracked"})
	gitIn(t, proj, "init", "-q")
	gitIn(t, proj, "add", "dist/bundle.js")

	rep := reportFor(t, root)
	assertPreserved(t, rep, "app/dist", "tracked")
}

func TestProjectBuilds_gitUntrackedNotIgnoredPreserved(t *testing.T) {
	withRealGit(t)
	root := projectsRoot(t)
	proj := mkProj(t, root, "app", map[string]string{
		"src/main.go":  "package main",
		"out/notes.md": "unignored work",
	})
	gitIn(t, proj, "init", "-q")
	gitIn(t, proj, "add", "src/main.go")

	rep := reportFor(t, root)
	assertPreserved(t, rep, "app/out", "untracked")
}

func TestProjectBuilds_nestedGitPreserved(t *testing.T) {
	withRealGit(t)
	root := projectsRoot(t)
	proj := mkProj(t, root, "app", map[string]string{".gitignore": "target/\n", "target/x.bin": "x"})
	gitIn(t, proj, "init", "-q")
	gitIn(t, proj, "add", ".gitignore")
	if err := os.MkdirAll(filepath.Join(proj, "target", "vendor", ".git"), 0o750); err != nil {
		t.Fatal(err)
	}

	rep := reportFor(t, root)
	assertPreserved(t, rep, "app/target", "nested .git")
}

// TestProjectBuilds_repoAboveRootPreserved covers dotfiles-style repositories
// whose toplevel sits above the projects root (for example a $HOME repo).
func TestProjectBuilds_repoAboveRootPreserved(t *testing.T) {
	withRealGit(t)
	home := filepath.Join(projectsRoot(t), "..")
	root := filepath.Join(home, "Projetos")
	proj := mkProj(t, root, "app", map[string]string{"target/x.bin": "x", ".gitignore": "target/\n"})
	gitIn(t, home, "init", "-q")
	_ = proj

	rep := reportFor(t, root)
	assertPreserved(t, rep, "app/target", "outside projects root")
}

// TestProjectBuilds_toplevelEqualRootCollected: a repository whose toplevel is
// the projects root itself counts as "under the root".
func TestProjectBuilds_toplevelEqualRootCollected(t *testing.T) {
	withRealGit(t)
	root := projectsRoot(t)
	mkProj(t, root, "app", map[string]string{".gitignore": "target/\n", "src/x.go": "x", "target/x.bin": "x"})
	gitIn(t, root, "init", "-q")
	gitIn(t, root, "add", "app/.gitignore", "app/src/x.go")

	rep := reportFor(t, root)
	assertCollected(t, rep, "app/target")
}

// TestProjectBuilds_fsmonitorHookNotRun: git ls-files runs a repository's
// core.fsmonitor hook unless disabled; the collector must never execute it.
func TestProjectBuilds_fsmonitorHookNotRun(t *testing.T) {
	withRealGit(t)
	root := projectsRoot(t)
	proj := mkProj(t, root, "app", map[string]string{"src/x.go": "x", "target/x.bin": "x"})
	gitIn(t, proj, "init", "-q")
	marker := filepath.Join(t.TempDir(), "MARK")
	hook := filepath.Join(t.TempDir(), "hook.sh")
	script := "#!/bin/sh\necho ran >> '" + marker + "'\nexit 0\n"
	if err := os.WriteFile(hook, []byte(script), 0o700); err != nil { //nolint:gosec // test hook
		t.Fatal(err)
	}
	gitIn(t, proj, "config", "core.fsmonitor", hook)

	_ = reportFor(t, root)
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("core.fsmonitor hook from the repository was executed")
	}
}

// fakeGit answers rev-parse with top and fails every other git call with
// listErr: a deterministic seam test for the classification branches.
func fakeGit(top string, listErr error) func(context.Context, string, ...string) ([]byte, error) {
	return func(_ context.Context, _ string, args ...string) ([]byte, error) {
		if len(args) > 0 && args[0] == "rev-parse" {
			return []byte(top + "\n"), nil
		}
		return nil, listErr
	}
}

func withFakeGit(t *testing.T, fn func(context.Context, string, ...string) ([]byte, error)) {
	t.Helper()
	old := GitCommand
	GitCommand = fn
	t.Cleanup(func() { GitCommand = old })
}

func TestProjectBuilds_gitUnavailableInsideRepoPreserved(t *testing.T) {
	root := projectsRoot(t)
	mkProj(t, root, "app", map[string]string{"target/x.bin": "x"})
	if err := os.MkdirAll(filepath.Join(root, "app", ".git"), 0o750); err != nil {
		t.Fatal(err)
	}
	// Default mock: git is missing. A .git ancestor means "inside a repository".
	rep := reportFor(t, root)
	assertPreserved(t, rep, "app/target", "git")
}

func TestProjectBuilds_gitListingFailurePreserved(t *testing.T) {
	root := projectsRoot(t)
	mkProj(t, root, "app", map[string]string{"target/x.bin": "x"})
	if err := os.MkdirAll(filepath.Join(root, "app", ".git"), 0o750); err != nil {
		t.Fatal(err)
	}
	withFakeGit(t, fakeGit(filepath.Join(root, "app"), errors.New("index locked")))

	rep := reportFor(t, root)
	assertPreserved(t, rep, "app/target", "git")
}

func TestProjectBuilds_fakeToplevelAboveRootPreserved(t *testing.T) {
	root := projectsRoot(t)
	mkProj(t, root, "app", map[string]string{"target/x.bin": "x"})
	if err := os.MkdirAll(filepath.Join(root, "app", ".git"), 0o750); err != nil {
		t.Fatal(err)
	}
	withFakeGit(t, fakeGit(filepath.Dir(root), nil))

	rep := reportFor(t, root)
	assertPreserved(t, rep, "app/target", "outside projects root")
}

// TestProjectBuilds_outsideGitMarkers covers the non-repository rules: a valid
// CACHEDIR.TAG, bytecode-only __pycache__, and a locked node_modules of a
// stopped project. Anything else outside git is preserved.
func TestProjectBuilds_outsideGitMarkers(t *testing.T) {
	root := projectsRoot(t)
	const sig = "Signature: 8a477f597d28d172789f06886806bc55\n"
	mkProj(t, root, "tagged", map[string]string{"target/CACHEDIR.TAG": sig, "target/x.bin": "x"})
	mkProj(t, root, "badtag", map[string]string{"build/CACHEDIR.TAG": "Signature: nope\n", "build/x.bin": "x"})
	mkProj(t, root, "notag", map[string]string{"target/x.bin": "x"})
	mkProj(t, root, "bytecode", map[string]string{"pkg/__pycache__/a.pyc": "x", "pkg/__pycache__/b.pyo": "x"})
	mkProj(t, root, "source", map[string]string{"lib/__pycache__/a.pyc": "x", "lib/__pycache__/b.py": "x"})
	mkProj(t, root, "locked", map[string]string{
		"package.json": "{}", "package-lock.json": "{}", "node_modules/dep/index.js": "x",
	})
	mkProj(t, root, "nolock", map[string]string{"package.json": "{}", "node_modules/dep/index.js": "x"})
	ageTree(t, root, time.Now().AddDate(0, 0, -200))

	rep := reportFor(t, root)
	assertCollected(t, rep, "tagged/target")
	assertCollected(t, rep, "bytecode/pkg/__pycache__")
	assertCollected(t, rep, "locked/node_modules")
	assertPreserved(t, rep, "badtag/build", "outside git")
	assertPreserved(t, rep, "notag/target", "outside git")
	assertPreserved(t, rep, "source/lib/__pycache__", "__pycache__")
	assertPreserved(t, rep, "nolock/node_modules", "node_modules")
}

func TestProjectBuilds_onlyPreservedYieldsReport(t *testing.T) {
	root := projectsRoot(t)
	mkProj(t, root, "app", map[string]string{"target/x.bin": "x"})
	rep := reportFor(t, root)
	if len(rep.Candidates) != 0 || len(rep.Preserved) != 1 {
		t.Fatalf("candidates=%v preserved=%v", collectPaths(rep.Candidates), rep.Preserved)
	}
}
