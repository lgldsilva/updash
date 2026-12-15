package cleaner

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/lgldsilva/updash/internal/model"
)

// clContainerLogFile writes a log of size bytes under dir and returns its path.
func clContainerLogFile(t *testing.T, dir, name string, size int) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, make([]byte, size), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func clFileSize(t *testing.T, p string) int64 {
	t.Helper()
	fi, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	return fi.Size()
}

// The cleaner truncates only the log paths the scan listed in item.Paths; an
// oversized log that was not listed is never touched.
func TestCleanContainerLogs_TruncatesOnlyListedPaths(t *testing.T) {
	t.Setenv("UPDASH_CONTAINER_LOG_MAX_MB", "1")
	dir := t.TempDir()
	listed := clContainerLogFile(t, dir, "listed-json.log", 2*1024*1024)
	unlisted := clContainerLogFile(t, dir, "unlisted-json.log", 2*1024*1024)

	it := &model.Item{Name: "container-logs", Category: model.CatHomelabClean, Paths: []string{listed}}
	res := cleanContainerLogs(context.Background(), it, SilentOptions())
	if !res.Success {
		t.Fatalf("cleanup failed: %+v", res)
	}
	if got := clFileSize(t, listed); got != 0 {
		t.Fatalf("listed oversized log must be truncated, size=%d", got)
	}
	if got := clFileSize(t, unlisted); got != 2*1024*1024 {
		t.Fatalf("unlisted log must be untouched, size=%d", got)
	}
}

// Paths empty means nothing is approved: no log is truncated.
func TestCleanContainerLogs_EmptyPathsTruncatesNothing(t *testing.T) {
	t.Setenv("UPDASH_CONTAINER_LOG_MAX_MB", "1")
	dir := t.TempDir()
	big := clContainerLogFile(t, dir, "json.log", 2*1024*1024)

	it := &model.Item{Name: "container-logs", Category: model.CatHomelabClean}
	res := cleanContainerLogs(context.Background(), it, SilentOptions())
	if !res.Success {
		t.Fatalf("empty Paths is a successful no-op, got %+v", res)
	}
	if got := clFileSize(t, big); got != 2*1024*1024 {
		t.Fatalf("no approved path, yet log was truncated: size=%d", got)
	}
}

// A cancelled run stops before the next listed log.
func TestCleanContainerLogs_CancelledTruncatesNothing(t *testing.T) {
	t.Setenv("UPDASH_CONTAINER_LOG_MAX_MB", "1")
	dir := t.TempDir()
	a := clContainerLogFile(t, dir, "a-json.log", 2*1024*1024)
	b := clContainerLogFile(t, dir, "b-json.log", 2*1024*1024)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	it := &model.Item{Name: "container-logs", Category: model.CatHomelabClean, Paths: []string{a, b}}
	_ = cleanContainerLogs(ctx, it, SilentOptions())
	if clFileSize(t, a) == 0 || clFileSize(t, b) == 0 {
		t.Fatal("a cancelled run must not truncate any listed log")
	}
}

func TestDescribe_ContainerLogsListsTruncatePerListedPath(t *testing.T) {
	item := &model.Item{
		Name:     "container-logs",
		Category: model.CatHomelabClean,
		Paths:    []string{"/var/lib/docker/containers/a/a-json.log", "/var/lib/docker/containers/b/b-json.log"},
	}
	want := []string{
		"truncate /var/lib/docker/containers/a/a-json.log",
		"truncate /var/lib/docker/containers/b/b-json.log",
	}
	if got := Describe(item); !reflect.DeepEqual(got, want) {
		t.Fatalf("Describe = %q, want %q", got, want)
	}
}

func TestDescribe_ContainerLogsWithoutPathsRunsNothing(t *testing.T) {
	item := &model.Item{Name: "container-logs", Category: model.CatHomelabClean}
	if got := Describe(item); len(got) != 0 {
		t.Fatalf("no listed path means no command, got %q", got)
	}
}
