package scanner

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/lgldsilva/updash/internal/model"
)

func mkdirAll(t *testing.T, paths ...string) {
	t.Helper()
	for _, p := range paths {
		if err := os.MkdirAll(p, 0o750); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSDKMAN_PathsListOnlyRemovableVersions(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	java := filepath.Join(home, ".sdkman", "candidates", "java")
	mkdirAll(t, filepath.Join(java, "21.0.1-tem"), filepath.Join(java, "21.0.7-tem"))
	if err := os.Symlink(filepath.Join(java, "21.0.7-tem"), filepath.Join(java, "current")); err != nil {
		t.Fatal(err)
	}

	items := scanSDKCandidate(java, "java")
	if len(items) != 1 {
		t.Fatalf("expected one major item, got %+v", items)
	}
	want := []string{filepath.Join(java, "21.0.1-tem")}
	if !reflect.DeepEqual(items[0].Paths, want) {
		t.Fatalf("Paths = %v, want %v", items[0].Paths, want)
	}
}

func TestSDKMAN_UnknownDefaultListsNoPaths(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	java := filepath.Join(home, ".sdkman", "candidates", "java")
	mkdirAll(t, filepath.Join(java, "21.0.1-tem"), filepath.Join(java, "21.0.7-tem"))
	// A regular file named current: the default cannot be identified, so the
	// cleaner refuses and the scan must not offer any path.
	if err := os.WriteFile(filepath.Join(java, "current"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, it := range scanSDKCandidate(java, "java") {
		if len(it.Paths) != 0 {
			t.Fatalf("unknown default must not expose paths: %+v", it)
		}
	}
}

func TestVSCodeExtensions_PathsAreSuperseededDirs(t *testing.T) {
	ext := t.TempDir()
	mkdirAll(t,
		filepath.Join(ext, "ms-python.python-2024.1.0-linux-x64"),
		filepath.Join(ext, "ms-python.python-2024.2.0-linux-x64"),
	)

	items, err := (&VSCodeCleanSource{LabelName: "test", ExtDir: ext}).Scan(t.Context(), model.PlatformInfo{})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].Status != model.StatusCleanCandidate {
		t.Fatalf("expected one duplicate candidate, got %+v", items)
	}
	want := []string{filepath.Join(ext, "ms-python.python-2024.1.0-linux-x64")}
	if !reflect.DeepEqual(items[0].Paths, want) {
		t.Fatalf("Paths = %v, want %v", items[0].Paths, want)
	}
}

func TestNpmNpx_PathsAreOldEntriesOnly(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("UPDASH_DEV_CACHE_MAX_DAYS", "30")
	enableMocks()
	defer disableMocks()

	npm := filepath.Join(home, ".npm")
	oldEntry := filepath.Join(npm, "_npx", "old-hash")
	newEntry := filepath.Join(npm, "_npx", "new-hash")
	mkdirAll(t, filepath.Join(npm, "_cacache"), oldEntry, newEntry)
	past := time.Now().Add(-60 * 24 * time.Hour)
	if err := os.Chtimes(oldEntry, past, past); err != nil {
		t.Fatal(err)
	}
	setMock("du", []string{"-sh", npm}, "12M\t"+npm, nil)
	setMock("du", []string{"-sk", filepath.Join(npm, "_cacache")}, "5000\t"+npm, nil)
	setMock("du", []string{"-sk", filepath.Join(npm, "_npx")}, "100\t"+npm, nil)

	items, _ := (&NpmCleanSource{}).Scan(t.Context(), model.PlatformInfo{})
	if len(items) != 1 || items[0].Name != nameNpmCache {
		t.Fatalf("expected one npm-cache item, got %+v", items)
	}
	want := []string{oldEntry}
	if !reflect.DeepEqual(items[0].Paths, want) {
		t.Fatalf("Paths = %v, want only the stale _npx entry %v", items[0].Paths, want)
	}
}

func TestDockerEphemeral_DetailsNameOnlyMatchingOldContainers(t *testing.T) {
	enableMocks()
	defer disableMocks()
	t.Setenv("UPDASH_DOCKER_VOLUME_PRUNE", "")
	t.Setenv("UPDASH_DOCKER_EPHEMERAL_PATTERNS", "ci-*")
	t.Setenv("UPDASH_DOCKER_EPHEMERAL_MAX_HOURS", "12")
	setMock("docker", dfArgs(), "", nil)
	setMock("docker", []string{"ps", "--filter", "status=running", "--format", "{{.ID}}\t{{.Names}}\t{{.RunningFor}}"},
		"abc\tci-job-1\t2 days\ndef\tprod-api\t5 days\nghi\tci-job-2\t3 hours\n", nil)

	items, _ := (&DockerCleanSource{}).Scan(t.Context(), model.PlatformInfo{})
	reap := findItem(items, "docker ephemeral-reap")
	if reap == nil || reap.Status != model.StatusCleanCandidate {
		t.Fatalf("expected an ephemeral-reap candidate, got %+v", items)
	}
	if want := []string{"ci-job-1 (abc)"}; !reflect.DeepEqual(reap.Details, want) {
		t.Fatalf("Details = %v, want %v", reap.Details, want)
	}
}

func TestDockerEphemeral_NoMatchingContainerHasNoItem(t *testing.T) {
	enableMocks()
	defer disableMocks()
	t.Setenv("UPDASH_DOCKER_VOLUME_PRUNE", "")
	t.Setenv("UPDASH_DOCKER_EPHEMERAL_PATTERNS", "ci-*")
	setMock("docker", dfArgs(), "", nil)
	setMock("docker", []string{"ps", "--filter", "status=running", "--format", "{{.ID}}\t{{.Names}}\t{{.RunningFor}}"},
		"def\tprod-api\t5 days\n", nil)

	items, _ := (&DockerCleanSource{}).Scan(t.Context(), model.PlatformInfo{})
	if it := findItem(items, "docker ephemeral-reap"); it != nil {
		t.Fatalf("no matching container must not produce a candidate: %+v", it)
	}
}

func TestDockerEphemeral_PsFailureIsInformational(t *testing.T) {
	enableMocks()
	defer disableMocks()
	t.Setenv("UPDASH_DOCKER_VOLUME_PRUNE", "")
	t.Setenv("UPDASH_DOCKER_EPHEMERAL_PATTERNS", "ci-*")
	setMock("docker", dfArgs(), "", nil)
	setMock("docker", []string{"ps", "--filter", "status=running", "--format", "{{.ID}}\t{{.Names}}\t{{.RunningFor}}"},
		"", errors.New("cannot connect to daemon"))

	items, _ := (&DockerCleanSource{}).Scan(t.Context(), model.PlatformInfo{})
	reap := findItem(items, "docker ephemeral-reap")
	if reap == nil || reap.Status == model.StatusCleanCandidate || reap.Log == "" {
		t.Fatalf("a failed ps must be informational, never a candidate: %+v", reap)
	}
}
