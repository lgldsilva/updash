package retention

import (
	"os"
	"path/filepath"
	"sort"
	"testing"
	"time"
)

// writeAged writes a file under root/rel and sets its mtime to mt.
func writeAged(t *testing.T, root, rel string, mt time.Time) string {
	t.Helper()
	p := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(p, mt, mt); err != nil {
		t.Fatal(err)
	}
	return p
}

// relPaths returns the candidate paths relative to root, sorted.
// canonicalTempDir is t.TempDir with symlinks resolved. Collectors return
// canonical paths, and on macOS /var is a link to /private/var.
func canonicalTempDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func relPaths(t *testing.T, root string, cands []PathCandidate) []string {
	t.Helper()
	out := make([]string, 0, len(cands))
	for _, c := range cands {
		rel, err := filepath.Rel(root, c.Path)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, filepath.ToSlash(rel))
	}
	sort.Strings(out)
	return out
}

// TestCollectHostLogPaths_onlyOldLogFiles is the D1 regression: the old
// collector aged whole directories, so crash reports, LevelDB state and
// anything else under ~/.local/state was a candidate.
func TestCollectHostLogPaths_onlyOldLogFiles(t *testing.T) {
	root := canonicalTempDir(t)
	now := time.Now()
	old := now.AddDate(0, 0, -40)
	recent := now.AddDate(0, 0, -1)

	writeAged(t, root, "app/app.log", old)
	writeAged(t, root, "app/app.log.1", old)
	writeAged(t, root, "app/app.log.2.gz", old)
	writeAged(t, root, "app/app.log.gz", old)
	writeAged(t, root, "app/report.txt", old)
	writeAged(t, root, "app/crash.dump", old)
	writeAged(t, root, "app/state.json", old)
	writeAged(t, root, "app/fresh.log", recent)
	writeAged(t, root, "leveldb/000003.log", old)
	writeAged(t, root, "leveldb/000003.log.1", old)
	writeAged(t, root, "dirname.log/inside.txt", old) // directory named *.log
	if err := os.Chtimes(filepath.Join(root, "dirname.log"), old, old); err != nil {
		t.Fatal(err)
	}

	cands, total, partial, err := CollectHostLogPaths(root, 30, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(partial) != 0 {
		t.Fatalf("unexpected partial: %v", partial)
	}
	want := []string{"app/app.log", "app/app.log.1", "app/app.log.2.gz", "app/app.log.gz"}
	if got := relPaths(t, root, cands); !equalStrings(got, want) {
		t.Fatalf("candidates\n got %v\nwant %v", got, want)
	}
	if total != 4*int64(len("data")) {
		t.Fatalf("total=%d", total)
	}
}

// TestCollectHostLogPaths_symlinksNeverFollowed: a symlinked log, and a
// symlinked directory that holds old logs, must not be collected or followed.
func TestCollectHostLogPaths_symlinksNeverFollowed(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "state")
	outside := filepath.Join(base, "outside")
	old := time.Now().AddDate(0, 0, -40)
	target := writeAged(t, base, "outside/real.log", old)
	writeAged(t, base, "outside/inner/deep.log", old)
	if err := os.MkdirAll(root, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(root, "link.log")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "linkdir")); err != nil {
		t.Fatal(err)
	}

	cands, _, _, err := CollectHostLogPaths(root, 30, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if len(cands) != 0 {
		t.Fatalf("symlinks must not be candidates or followed: %v", collectPaths(cands))
	}
}

// Regression: a root that is itself a symlink (for example ~/.local/state
// pointing at a data disk) was walked as a plain entry, so nothing was
// collected and nothing was reported. The root is resolved first; candidates
// carry the resolved paths.
func TestCollectHostLogPaths_symlinkedRootIsResolved(t *testing.T) {
	base := t.TempDir()
	real := filepath.Join(base, "real-state")
	old := time.Now().AddDate(0, 0, -40)
	target := writeAged(t, real, "app/app.log", old)
	link := filepath.Join(base, "state-link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	resolved, err := filepath.EvalSymlinks(target)
	if err != nil {
		t.Fatal(err)
	}

	cands, total, partial, err := CollectHostLogPaths(link, 30, time.Now())
	if err != nil || len(partial) != 0 {
		t.Fatalf("err=%v partial=%v", err, partial)
	}
	if len(cands) != 1 || cands[0].Path != resolved {
		t.Fatalf("candidates through a symlinked root\n got %v\nwant [%s]", collectPaths(cands), resolved)
	}
	if total != int64(len("data")) {
		t.Fatalf("total=%d", total)
	}
}

func TestCollectHostLogPaths_missingRoot(t *testing.T) {
	cands, total, partial, err := CollectHostLogPaths(filepath.Join(t.TempDir(), "none"), 30, time.Now())
	if err != nil || len(cands) != 0 || total != 0 || len(partial) != 0 {
		t.Fatalf("missing root: %v %d %v %v", cands, total, partial, err)
	}
}

func TestIsHostLogName(t *testing.T) {
	cases := map[string]bool{
		"app.log":       true,
		"app.log.1":     true,
		"app.log.12.gz": true,
		"app.log.gz":    true,
		"x.3.log":       true,
		"000003.log":    false, // LevelDB WAL / numbered table
		"000003.log.1":  false,
		"report.txt":    false,
		"crash.dump":    false,
		".log":          false,
		"app.log.":      false,
		"app.1":         false,
	}
	for name, want := range cases {
		if got := isHostLogName(name); got != want {
			t.Errorf("isHostLogName(%q)=%v want %v", name, got, want)
		}
	}
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
