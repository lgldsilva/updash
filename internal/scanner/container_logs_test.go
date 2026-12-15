package scanner

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/lgldsilva/updash/internal/model"
)

// containerLogsItem runs the container-logs scan with a 1MB threshold and
// returns the container-logs item (nil when the scan emitted none).
func containerLogsItem(t *testing.T) *model.Item {
	t.Helper()
	t.Setenv("UPDASH_CONTAINER_LOG_MAX_MB", "1")
	for _, it := range scanContainerLogItem(context.Background(), model.PlatformInfo{HasDocker: true}) {
		if it.Name == "container-logs" {
			return it
		}
	}
	return nil
}

// writeLog creates a file of size bytes under dir.
func writeLog(t *testing.T, dir, name string, size int) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, make([]byte, size), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func mockContainerIDs(t *testing.T, ids ...string) {
	t.Helper()
	setMock(binDocker, []string{"ps", "-aq"}, strings.Join(ids, "\n")+"\n", nil)
}

func mockLogPath(id, path string) {
	setMock(binDocker, []string{"inspect", "--format", "{{.LogPath}}", id}, path+"\n", nil)
}

func TestContainerLogs_OnlyOversizedLogsAreCandidatesWithPaths(t *testing.T) {
	enableMocks()
	defer disableMocks()
	dir := t.TempDir()
	big := writeLog(t, dir, "big-json.log", 2*1024*1024)
	small := writeLog(t, dir, "small-json.log", 10)
	mockContainerIDs(t, "abc", "def")
	mockLogPath("abc", big)
	mockLogPath("def", small)

	it := containerLogsItem(t)
	if it == nil {
		t.Fatal("expected a container-logs item for an oversized log")
	}
	if it.Status != model.StatusCleanCandidate {
		t.Fatalf("status = %v, want StatusCleanCandidate", it.Status)
	}
	if len(it.Paths) != 1 || it.Paths[0] != big {
		t.Fatalf("Paths = %v, want only the oversized log %s", it.Paths, big)
	}
	if it.CurrentVer == "" || strings.Contains(it.CurrentVer, "threshold") {
		t.Fatalf("CurrentVer should carry the measured size, got %q", it.CurrentVer)
	}
}

func TestContainerLogs_NothingOverThresholdEmitsNoItem(t *testing.T) {
	enableMocks()
	defer disableMocks()
	dir := t.TempDir()
	mockContainerIDs(t, "abc")
	mockLogPath("abc", writeLog(t, dir, "small-json.log", 10))

	if it := containerLogsItem(t); it != nil {
		t.Fatalf("no log above the threshold must emit no item, got %+v", it)
	}
}

func TestContainerLogs_DaemonDownIsInfoWithReasonAndEmptyLog(t *testing.T) {
	enableMocks()
	defer disableMocks()
	setMock(binDocker, []string{"ps", "-aq"}, "", errors.New("exit status 1"))

	it := containerLogsItem(t)
	if it == nil {
		t.Fatal("daemon failure must surface an info item with the reason")
	}
	if it.Status != model.StatusInfo || it.CurrentVer == "" || it.Log != "" {
		t.Fatalf("want StatusInfo with reason in CurrentVer and empty Log, got %+v", it)
	}
}

func TestContainerLogs_MissingHostPathIsInfo(t *testing.T) {
	enableMocks()
	defer disableMocks()
	mockContainerIDs(t, "abc")
	mockLogPath("abc", filepath.Join(t.TempDir(), "gone", "json.log"))

	it := containerLogsItem(t)
	if it == nil {
		t.Fatal("a missing host log path must surface an info item")
	}
	if it.Status != model.StatusInfo || it.CurrentVer == "" || it.Log != "" || len(it.Paths) != 0 {
		t.Fatalf("want StatusInfo, reason, empty Log, no Paths, got %+v", it)
	}
}

func TestContainerLogs_UnreadableLogPathIsInfo(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("chmod-based permission wall is unix-only")
	}
	if os.Geteuid() == 0 {
		t.Skip("root reads through permission bits")
	}
	enableMocks()
	defer disableMocks()
	dir := filepath.Join(t.TempDir(), "locked")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	log := writeLog(t, dir, "json.log", 2*1024*1024)
	if err := os.Chmod(dir, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	mockContainerIDs(t, "abc")
	mockLogPath("abc", log)

	it := containerLogsItem(t)
	if it == nil || it.Status != model.StatusInfo || it.Log != "" {
		t.Fatalf("unreadable log must be an info item with empty Log, got %+v", it)
	}
}

func TestContainerLogs_NoDockerNoItem(t *testing.T) {
	if got := scanContainerLogItem(context.Background(), model.PlatformInfo{}); len(got) != 0 {
		t.Fatalf("without docker there is no container-logs item, got %+v", got)
	}
}
