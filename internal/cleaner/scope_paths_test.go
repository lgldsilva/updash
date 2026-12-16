package cleaner

// scope_paths_test.go — C2: a cleanup that chooses what to delete recomputes
// the candidates and removes only their intersection with item.Paths. Paths
// that were never scanned (installed or written after the scan) and an empty
// Paths list remove nothing. Regression tests for the data-loss audit.

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lgldsilva/updash/internal/model"
)

// setAge sets the mtime of p and everything below it to days ago.
func setAge(t *testing.T, p string, days int) {
	t.Helper()
	when := time.Now().AddDate(0, 0, -days)
	err := filepath.WalkDir(p, func(path string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		return os.Chtimes(path, when, when)
	})
	if err != nil {
		t.Fatal(err)
	}
}

// mkTree creates dir/<name>/payload with a stale mtime and returns the dir.
func mkTree(t *testing.T, dir, name string, days int) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(p, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p, "payload"), []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	setAge(t, p, days)
	return p
}

// canonicalTempDir is t.TempDir with symlinks resolved. The collectors return
// canonical paths and approved Paths must match them exactly; on macOS /var is
// a link to /private/var.
func canonicalTempDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

// mkFile writes a file at p with a stale mtime.
func mkFile(t *testing.T, p string, days int) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	setAge(t, p, days)
	return p
}

func mustExist(t *testing.T, p string) {
	t.Helper()
	if _, err := os.Lstat(p); err != nil {
		t.Fatalf("%s must survive: %v", p, err)
	}
}

func mustGone(t *testing.T, p string) {
	t.Helper()
	if _, err := os.Lstat(p); !os.IsNotExist(err) {
		t.Fatalf("%s should be removed (err=%v)", p, err)
	}
}

func TestAgePaths_RemovesOnlyScannedPaths(t *testing.T) {
	root := t.TempDir()
	scanned := mkTree(t, root, "scanned", 40)
	later := mkTree(t, root, "written-after-scan", 40)
	it := &model.Item{Name: "dev-cache:maven", Category: model.CatHomelabClean, PackageID: root, Paths: []string{scanned}}
	if res := cleanAgePaths(context.Background(), it, 14); !res.Success {
		t.Fatalf("res=%+v", res)
	}
	mustGone(t, scanned)
	mustExist(t, later)
}

func TestAgePaths_EmptyPathsRemovesNothing(t *testing.T) {
	root := t.TempDir()
	stale := mkTree(t, root, "stale", 40)
	it := &model.Item{Name: "dev-cache:maven", Category: model.CatHomelabClean, PackageID: root}
	if res := cleanAgePaths(context.Background(), it, 14); !res.Success {
		t.Fatalf("res=%+v", res)
	}
	mustExist(t, stale)
}

// Regression: host-logs used to delete every old entry under ~/.local/state,
// including application state and crash dumps. Only rotated *.log files may go.
func TestHostLogs_RemovesOnlyRotatedLogFiles(t *testing.T) {
	home := canonicalTempDir(t)
	t.Setenv("HOME", home)
	state := filepath.Join(home, ".local", "state")
	rotated := mkFile(t, filepath.Join(state, "app", "daemon.log.1"), 40)
	stateJSON := mkFile(t, filepath.Join(state, "app", "state.json"), 40)
	dump := mkFile(t, filepath.Join(state, "app", "crash.dump"), 40)
	wal := mkFile(t, filepath.Join(state, "db", "000003.log"), 40)
	it := &model.Item{
		Name:      "host-logs:local-state",
		Category:  model.CatHomelabClean,
		PackageID: state,
		// Even a Paths entry naming state is not enough: the recomputed set
		// decides, and state is never a rotated log.
		Paths: []string{rotated, stateJSON, wal},
	}
	if res := cleanOne(context.Background(), it, SilentOptions()); !res.Success {
		t.Fatalf("res=%+v", res)
	}
	mustGone(t, rotated)
	mustExist(t, stateJSON)
	mustExist(t, dump)
	mustExist(t, wal)
}

// Regression: an entry installed after the scan is a superseded release for
// the recomputation but was never scanned, so it must stay.
func TestSupersededReleases_RemovesOnlyScannedReleases(t *testing.T) {
	root := t.TempDir()
	releases := filepath.Join(root, "releases")
	inUse := mkTree(t, releases, "cur", 1)
	scanned := mkTree(t, releases, "old", 1)
	later := mkTree(t, releases, "new-after-scan", 1)
	if err := os.Symlink(inUse, filepath.Join(root, "current")); err != nil {
		t.Fatal(err)
	}
	it := &model.Item{Name: "ai-releases:codex", Category: model.CatHomelabClean, PackageID: releases, Paths: []string{scanned}}
	if res := cleanOne(context.Background(), it, SilentOptions()); !res.Success {
		t.Fatalf("res=%+v", res)
	}
	mustGone(t, scanned)
	mustExist(t, later)
	mustExist(t, inUse)
}

// Without a valid current link nothing is known to be in use, so nothing is
// removed even when Paths names releases (guard; already true before C2).
func TestSupersededReleases_NoCurrentLinkRemovesNothing(t *testing.T) {
	root := t.TempDir()
	releases := filepath.Join(root, "releases")
	a := mkTree(t, releases, "a", 1)
	b := mkTree(t, releases, "b", 1)
	it := &model.Item{Name: "ai-releases:codex", Category: model.CatHomelabClean, PackageID: releases, Paths: []string{a, b}}
	if res := cleanOne(context.Background(), it, SilentOptions()); !res.Success {
		t.Fatalf("res=%+v", res)
	}
	mustExist(t, a)
	mustExist(t, b)
}

// Regression: a version installed after the scan was uninstalled because the
// cleaner recomputed the whole major. Only scanned versions may be removed.
func TestCleanSDKMAN_RemovesOnlyScannedVersions(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	mkSDKCandidate(t, home, "java", "21.0.1-tem", "21.0.1-tem", "21.0.2-tem", "21.0.3-tem", "21.0.4-tem", "21.0.5-tem")
	log := recordExec(t)

	item := &model.Item{
		Name: "java 21", Category: model.CatSDKMAN, CurrentVer: "21.0.5-tem",
		Paths: []string{filepath.Join(home, ".sdkman", "candidates", "java", "21.0.2-tem")},
	}
	if r := cleanSDKMAN(context.Background(), item, SilentOptions()); !r.Success {
		t.Fatalf("res=%+v", r)
	}
	got := log.joined()
	if !strings.Contains(got, "sdk uninstall java 21.0.2-tem") {
		t.Fatalf("scanned 21.0.2-tem must be uninstalled, calls=%q", got)
	}
	for _, kept := range []string{"21.0.1-tem", "21.0.3-tem", "21.0.4-tem", "21.0.5-tem"} {
		if strings.Contains(got, "uninstall java "+kept) {
			t.Fatalf("must keep %s (unscanned or default/latest), calls=%q", kept, got)
		}
	}
}

func TestCleanSDKMAN_EmptyPathsUninstallsNothing(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	mkSDKCandidate(t, home, "java", "21.0.1-tem", "21.0.1-tem", "21.0.2-tem", "21.0.3-tem")
	log := recordExec(t)

	item := &model.Item{Name: "java 21", Category: model.CatSDKMAN, CurrentVer: "21.0.3-tem"}
	if r := cleanSDKMAN(context.Background(), item, SilentOptions()); !r.Success {
		t.Fatalf("res=%+v", r)
	}
	if got := log.joined(); strings.Contains(got, "uninstall") {
		t.Fatalf("no scanned Paths means no uninstall, calls=%q", got)
	}
}

// Regression: an extension version installed after the scan was pruned.
func TestCleanVSCodeExt_RemovesOnlyScannedDirs(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	extRoot := filepath.Join(tmp, ".antigravity", "extensions")
	scanned := mkTree(t, extRoot, "ms-python.python-2026.1.0-universal", 1)
	later := mkTree(t, extRoot, "ms-python.python-2026.2.0-universal", 1)
	mkTree(t, extRoot, "ms-python.python-2026.3.0-universal", 1)
	item := &model.Item{
		Name: "ext: ms-python.python", Category: model.CatVSCodeClean,
		Paths: []string{scanned},
	}
	if r := cleanVSCodeExt(context.Background(), item, SilentOptions()); !r.Success {
		t.Fatalf("res=%+v", r)
	}
	mustGone(t, scanned)
	mustExist(t, later)
}

func TestCleanVSCodeExt_EmptyPathsRemovesNothing(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	extRoot := filepath.Join(tmp, ".antigravity", "extensions")
	old := mkTree(t, extRoot, "ms-python.python-2026.1.0-universal", 1)
	mkTree(t, extRoot, "ms-python.python-2026.3.0-universal", 1)
	item := &model.Item{Name: "ext: ms-python.python", Category: model.CatVSCodeClean}
	if r := cleanVSCodeExt(context.Background(), item, SilentOptions()); !r.Success {
		t.Fatalf("res=%+v", r)
	}
	mustExist(t, old)
}

// Regression: npm cache clean ran and then every ~/.npm/_npx entry was deleted,
// including fresh ones. Only the scanned stale entries go; the cache clean
// itself still runs, with or without Paths.
func TestNpmCache_RemovesOnlyScannedNpxEntries(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	npx := filepath.Join(home, ".npm", "_npx")
	scanned := mkTree(t, npx, "stale-hash", 400)
	later := mkTree(t, npx, "fresh-hash", 400)
	log := recordExec(t)
	item := &model.Item{Name: "npm cache", Category: model.CatCache, Paths: []string{scanned}}
	if r := cleanOne(context.Background(), item, SilentOptions()); !r.Success {
		t.Fatalf("res=%+v", r)
	}
	if !strings.Contains(log.joined(), "npm cache clean --force") {
		t.Fatalf("npm cache clean must still run, calls=%q", log.joined())
	}
	mustGone(t, scanned)
	mustExist(t, later)
}

func TestNpmCache_EmptyPathsKeepsNpx(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	npx := filepath.Join(home, ".npm", "_npx")
	stale := mkTree(t, npx, "stale-hash", 400)
	log := recordExec(t)
	item := &model.Item{Name: "npm cache", Category: model.CatCache}
	if r := cleanOne(context.Background(), item, SilentOptions()); !r.Success {
		t.Fatalf("res=%+v", r)
	}
	if !strings.Contains(log.joined(), "npm cache clean --force") {
		t.Fatalf("npm cache clean must still run, calls=%q", log.joined())
	}
	mustExist(t, stale)
}

// Regression: ephemeral-reap stopped every matching old container it found at
// clean time. Only the "name (id)" entries captured by the scan may be reaped.
func TestDockerEphemeral_ReapsOnlyScannedContainers(t *testing.T) {
	t.Setenv("UPDASH_DOCKER_EPHEMERAL_PATTERNS", "sweep-*")
	t.Setenv("UPDASH_DOCKER_EPHEMERAL_MAX_HOURS", "12")
	t.Setenv(fakeStdoutEnv, "abc\tsweep-old-1\t2 days\ndef\tsweep-new-2\t2 days\n")
	log := recordExec(t)
	item := &model.Item{
		Name: "docker ephemeral-reap", Category: model.CatDockerClean,
		Details: []string{"sweep-old-1 (abc)"},
	}
	if r := cleanDockerEphemeral(context.Background(), item, SilentOptions()); !r.Success {
		t.Fatalf("res=%+v", r)
	}
	got := log.joined()
	if !strings.Contains(got, "docker stop -t 10 abc") || !strings.Contains(got, "docker rm abc") {
		t.Fatalf("scanned container abc must be reaped, calls=%q", got)
	}
	if strings.Contains(got, "def") {
		t.Fatalf("container def was not in Details and must be spared, calls=%q", got)
	}
}

func TestDockerEphemeral_EmptyDetailsReapsNothing(t *testing.T) {
	t.Setenv("UPDASH_DOCKER_EPHEMERAL_PATTERNS", "sweep-*")
	t.Setenv("UPDASH_DOCKER_EPHEMERAL_MAX_HOURS", "12")
	t.Setenv(fakeStdoutEnv, "abc\tsweep-old-1\t2 days\n")
	log := recordExec(t)
	item := &model.Item{Name: "docker ephemeral-reap", Category: model.CatDockerClean}
	if r := cleanDockerEphemeral(context.Background(), item, SilentOptions()); !r.Success {
		t.Fatalf("res=%+v", r)
	}
	if got := log.joined(); strings.Contains(got, "stop") || strings.Contains(got, "rm ") {
		t.Fatalf("no scanned Details means no stop/rm, calls=%q", got)
	}
}

// Regression: an AI output folder is conversation history for grok sessions.
// Without UPDASH_GROK_SESSIONS_CLEAN the cleaner refuses even if Paths names
// a file.
func TestAIOutput_GrokSessionsRefusedWithoutOptIn(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("UPDASH_GROK_SESSIONS_CLEAN", "")
	sessions := filepath.Join(home, ".grok", "sessions")
	f := mkFile(t, filepath.Join(sessions, "conv", "history.json"), 400)
	item := &model.Item{
		Name: "ai-output:grok", Category: model.CatHomelabClean,
		PackageID: sessions, Paths: []string{f},
	}
	r := cleanOne(context.Background(), item, SilentOptions())
	if !r.Success || item.Status != model.StatusInfo {
		t.Fatalf("grok sessions without opt-in must be an info refusal, res=%+v", r)
	}
	if !strings.Contains(r.Output, "UPDASH_GROK_SESSIONS_CLEAN") {
		t.Fatalf("refusal should name the opt-in: %q", r.Output)
	}
	mustExist(t, f)
}

func TestAIOutput_GrokSessionsCleanedWithOptIn(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("UPDASH_GROK_SESSIONS_CLEAN", "1")
	sessions := filepath.Join(home, ".grok", "sessions")
	conv := mkTree(t, sessions, "conv", 400)
	item := &model.Item{
		Name: "ai-output:grok", Category: model.CatHomelabClean,
		PackageID: sessions, Paths: []string{conv},
	}
	if r := cleanOne(context.Background(), item, SilentOptions()); !r.Success {
		t.Fatalf("res=%+v", r)
	}
	mustGone(t, conv)
}
