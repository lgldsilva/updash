package scanner

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/lgldsilva/updash/internal/model"
)

// TestScanHostLogDir_onlyLogFilesAreCandidates is the D1 scanner regression.
func TestScanHostLogDir_onlyLogFilesAreCandidates(t *testing.T) {
	home := stubHomelabHome(t)
	dir := filepath.Join(home, ".local", "state")
	old := time.Now().AddDate(0, 0, -60)
	for _, rel := range []string{"app/run.log", "app/crash.dump", "wal/000003.log"} {
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("data"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, old, old); err != nil {
			t.Fatal(err)
		}
	}

	items := scanHostLogDir("host-logs:user-state", dir, 30, time.Now())
	if len(items) != 1 {
		t.Fatalf("items=%+v", items)
	}
	it := items[0]
	if it.Status != model.StatusCleanCandidate || len(it.Paths) != 1 || filepath.Base(it.Paths[0]) != "run.log" {
		t.Fatalf("paths=%v status=%v", it.Paths, it.Status)
	}
}

// TestScanSupersededReleases_withoutCurrentPreservesAll is the D7 regression.
func TestScanSupersededReleases_withoutCurrentPreservesAll(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "releases")
	for _, name := range []string{"1.0.1", "1.0.2"} {
		if err := os.MkdirAll(filepath.Join(dir, name), 0o750); err != nil {
			t.Fatal(err)
		}
	}
	items := scanSupersededReleases("ai-releases:x", dir)
	if len(items) != 1 {
		t.Fatalf("items=%+v", items)
	}
	it := items[0]
	if it.Status != model.StatusInfo || len(it.Paths) != 0 || len(it.Preserved) != 1 {
		t.Fatalf("status=%v paths=%v preserved=%v", it.Status, it.Paths, it.Preserved)
	}
}

func TestScanProjectBuilds_onlyPreservedIsInfo(t *testing.T) {
	stubHomelabHome(t)
	root := filepath.Join(t.TempDir(), "Projetos")
	mkProjTree(t, root, "app", map[string]string{"target/app.bin": "x"})

	items := scanProjectBuilds(context.Background(), root, 90, time.Now())
	if len(items) != 1 {
		t.Fatalf("items=%+v", items)
	}
	it := items[0]
	if it.Status != model.StatusInfo || it.Log == "" || len(it.Preserved) != 1 || len(it.Paths) != 0 {
		t.Fatalf("status=%v log=%q preserved=%v paths=%v", it.Status, it.Log, it.Preserved, it.Paths)
	}
}

// canonicalTempDir is t.TempDir with symlinks resolved: collectors return
// canonical paths, and on macOS /var is a link to /private/var.
func canonicalTempDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestScanProjectBuilds_candidatesCarryPaths(t *testing.T) {
	stubHomelabHome(t)
	root := filepath.Join(canonicalTempDir(t), "Projetos")
	proj := mkProjTree(t, root, "app", map[string]string{
		"target/CACHEDIR.TAG": "Signature: 8a477f597d28d172789f06886806bc55\n",
		"target/app.bin":      "x",
	})
	ageProjTree(t, root, time.Now().AddDate(0, 0, -200))

	items := scanProjectBuilds(context.Background(), root, 90, time.Now())
	if len(items) != 1 || items[0].Status != model.StatusCleanCandidate {
		t.Fatalf("items=%+v", items)
	}
	if len(items[0].Paths) != 1 || items[0].Paths[0] != filepath.Join(proj, "target") {
		t.Fatalf("paths=%v", items[0].Paths)
	}
}

// TestAIOutputTargets_grokSessionsOptIn is the D6 scanner regression.
func TestAIOutputTargets_grokSessionsOptIn(t *testing.T) {
	home := "/fake/home"
	sessions := filepath.Join(home, ".grok", "sessions")
	hasSessions := func() bool {
		for _, p := range aiOutputTargets(home) {
			if p.path == sessions {
				return true
			}
		}
		return false
	}
	t.Setenv("UPDASH_GROK_SESSIONS_CLEAN", "")
	if hasSessions() {
		t.Fatal("grok sessions must not be a default ai-output target")
	}
	t.Setenv("UPDASH_GROK_SESSIONS_CLEAN", "1")
	if !hasSessions() {
		t.Fatal("grok sessions must be a target with UPDASH_GROK_SESSIONS_CLEAN=1")
	}
}
