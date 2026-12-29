package scanner

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/lgldsilva/updash/internal/model"
	"github.com/lgldsilva/updash/internal/retention"
)

// mockCommands stores canned responses for execCommand.

type mockResult struct {
	stdout []byte
	err    error
}

// mockKey builds a key from the command arguments.
func mockKey(name string, args []string) string {
	return name + " " + strings.Join(args, " ")
}

// setMock registers a canned response for a command.

var (
	mockMu   sync.Mutex
	mockData = struct {
		data map[string]mockResult
	}{data: make(map[string]mockResult)}
)

func setMock(name string, args []string, stdout string, err error) {
	mockMu.Lock()
	defer mockMu.Unlock()
	mockData.data[mockKey(name, args)] = mockResult{[]byte(stdout), err}
}

// clearMocks removes all canned responses.

// mockExecCommand is the test replacement for execCommand.
func mockExecCommand(ctx context.Context, name string, args ...string) ([]byte, error) {
	mockMu.Lock()
	res, ok := mockData.data[mockKey(name, args)]
	mockMu.Unlock()
	if ok {
		return res.stdout, res.err
	}
	return nil, fmt.Errorf("unmocked command: %s %v: %w", name, args, exec.ErrNotFound)
}

// defaultExecCommand is the real os/exec implementation, saved at init.
var (
	defaultExecCommand    func(ctx context.Context, name string, args ...string) ([]byte, error)
	defaultExecCombined   func(ctx context.Context, name string, args ...string) ([]byte, error)
	defaultExecCommandEnv func(ctx context.Context, env []string, name string, args ...string) ([]byte, error)
)

// realExec* keep the production runner; only withRealExec hands it out.
var (
	realExecCommand    func(ctx context.Context, name string, args ...string) ([]byte, error)
	realExecCombined   func(ctx context.Context, name string, args ...string) ([]byte, error)
	realExecCommandEnv func(ctx context.Context, env []string, name string, args ...string) ([]byte, error)
)

// defaultAURHTTPGet/Head hold the AUR HTTP seam values captured at init;
// TestMain replaces them with the strict mocks (never real exec, never
// real HTTP in unit tests).
var (
	defaultAURHTTPGet  func(ctx context.Context, url string, limit int64) ([]byte, error)
	defaultAURHTTPHead func(ctx context.Context, url string) (string, int, error)
)

func init() {
	realExecCommand, realExecCombined, realExecCommandEnv = execCommand, execCombined, execCommandEnv
	defaultExecCommand = execCommand
	defaultExecCombined = execCombined
	defaultExecCommandEnv = execCommandEnv
	defaultAURHTTPGet = aurHTTPGet
	defaultAURHTTPHead = aurHTTPHead
}

// withRealExec opts one test into the production runner. Use it only with a
// PATH/fixture the test fully controls (runner semantics, fake binaries).
func withRealExec(t *testing.T) {
	t.Helper()
	execCommand, execCombined, execCommandEnv = realExecCommand, realExecCombined, realExecCommandEnv
	t.Cleanup(enableMocks)
}

// mockAURHTTPGet/mockAURHTTPHead are the strict test replacements for the
// AUR HTTP seams: any unmocked call fails, so no unit test reaches the
// network (same discipline as the exec seams).
func mockAURHTTPGet(_ context.Context, url string, _ int64) ([]byte, error) {
	return nil, fmt.Errorf("unmocked AUR HTTP GET: %s", url)
}

func mockAURHTTPHead(_ context.Context, url string) (string, int, error) {
	return "", 0, fmt.Errorf("unmocked AUR HTTP HEAD: %s", url)
}

// enableMocks replaces execCommand with the mock.
func enableMocks() {
	execCommand = mockExecCommand
	execCombined = mockExecCommand
	execCommandEnv = func(ctx context.Context, _ []string, name string, args ...string) ([]byte, error) {
		return mockExecCommand(ctx, name, args...)
	}
	aurHTTPGet = mockAURHTTPGet
	aurHTTPHead = mockAURHTTPHead
}

// disableMocks restores the real implementation.
func disableMocks() {
	execCommand = defaultExecCommand
	execCombined = defaultExecCombined
	execCommandEnv = defaultExecCommandEnv
	aurHTTPGet = defaultAURHTTPGet
	aurHTTPHead = defaultAURHTTPHead
}

// TestMain makes the package hermetic: scanners only read, but a test that
// reached the real host would depend on whatever is installed there and on
// the npm registry (slow, flaky, host-specific). Every exec seam starts on the
// strict mock; disableMocks restores the strict mock too, never real exec.
// Tests that exercise the real runner call spawn/run helpers directly.
func TestMain(m *testing.M) {
	_ = os.Unsetenv("UPDASH_HOLD") // the host may hold packages; tests set their own
	defaultExecCommand = mockExecCommand
	defaultExecCombined = mockExecCommand
	defaultExecCommandEnv = func(ctx context.Context, _ []string, name string, args ...string) ([]byte, error) {
		return mockExecCommand(ctx, name, args...)
	}
	defaultAURHTTPGet = mockAURHTTPGet
	defaultAURHTTPHead = mockAURHTTPHead
	enableMocks()
	// Project classification runs git through retention; keep it strict here.
	retention.GitCommand = func(_ context.Context, dir string, args ...string) ([]byte, error) {
		return nil, fmt.Errorf("unmocked git in %s %v: %w", dir, args, exec.ErrNotFound)
	}
	os.Exit(m.Run())
}

// --- Brew Scanner ---

const sampleBrewOutdated = `{
	"formulae": [
		{"name": "btop", "installed_versions": ["1.3.0"], "current_version": "1.5.0", "pinned": false}
	],
	"casks": [
		{"name": "vlc", "installed_versions": ["3.0.18"], "current_version": "3.0.23", "pinned": false}
	]
}`

func TestBrewScan_Outdated(t *testing.T) {
	enableMocks()
	defer disableMocks()

	setMock("brew", []string{"outdated", "--greedy", "--json=v2"}, sampleBrewOutdated, nil)

	src := &BrewSource{}
	items, err := src.Scan(context.Background(), model.PlatformInfo{})
	if err != nil {
		t.Fatalf("Scan failed: %v", err)
	}

	if len(items) != 2 {
		t.Fatalf("expected 2 items, got %d", len(items))
	}
	if items[0].Name != "btop" || items[0].Status != model.StatusOutdated {
		t.Errorf("item[0] = %+v", items[0])
	}
	if items[1].Name != "vlc" || items[1].Status != model.StatusOutdated {
		t.Errorf("item[1] = %+v", items[1])
	}
}

func TestBrewScan_Empty(t *testing.T) {
	enableMocks()
	defer disableMocks()

	setMock("brew", []string{"outdated", "--greedy", "--json=v2"}, `{"formulae":[],"casks":[]}`, nil)

	src := &BrewSource{}
	items, err := src.Scan(context.Background(), model.PlatformInfo{})
	if err != nil {
		t.Fatalf("Scan failed: %v", err)
	}
	if len(items) != 1 || items[0].Status != model.StatusOK {
		t.Errorf("expected 1 OK item, got %+v", items)
	}
}

func TestBrewScan_Error(t *testing.T) {
	enableMocks()
	defer disableMocks()

	setMock("brew", []string{"outdated", "--greedy", "--json=v2"}, "", errors.New("brew not found"))

	src := &BrewSource{}
	items, err := src.Scan(context.Background(), model.PlatformInfo{})
	if err != nil {
		t.Fatalf("Scan should handle error internally, got: %v", err)
	}
	if len(items) != 1 || items[0].Status != model.StatusError {
		t.Errorf("expected 1 error item, got %+v", items)
	}
}

// --- MAS Scanner ---

const masOutdatedOutput = `1234567890  Xcode (16.0 -> 16.1)
497799835  Pixelmator Pro (3.5.0 -> 3.6.0)`

func TestMASScan_Outdated(t *testing.T) {
	enableMocks()
	defer disableMocks()

	setMock("mas", []string{"outdated"}, masOutdatedOutput, nil)

	src := &MASource{}
	items, err := src.Scan(context.Background(), model.PlatformInfo{})
	if err != nil {
		t.Fatalf("Scan failed: %v", err)
	}

	if len(items) != 2 {
		t.Fatalf("expected 2 items, got %d", len(items))
	}
	if items[0].Name != "Xcode" || items[0].AvailableVer != "16.1" {
		t.Errorf("item[0] = %+v", items[0])
	}
	if items[0].PackageID != "1234567890" {
		t.Errorf("item[0].PackageID = %q, want 1234567890", items[0].PackageID)
	}
}

func TestMASScan_Empty(t *testing.T) {
	enableMocks()
	defer disableMocks()

	setMock("mas", []string{"outdated"}, "", nil)

	src := &MASource{}
	items, _ := src.Scan(context.Background(), model.PlatformInfo{})
	if len(items) != 1 || items[0].Status != model.StatusOK {
		t.Errorf("expected OK, got %+v", items)
	}
}

// --- NPM Scanner ---

const npmOutdatedJSON = `{
	"left-pad": {"current": "1.0.0", "wanted": "1.3.0", "latest": "1.3.0"},
	"npm": {"current": "11.17.0", "wanted": "12.0.1", "latest": "12.0.1"}
}`

func TestNpmScan_Outdated(t *testing.T) {
	enableMocks()
	defer disableMocks()
	withoutLegacyNpmPrefixes(t)

	setMock("npm", []string{"ls", "-g", "--json", "--depth=0"},
		`{"dependencies":{"left-pad":{"version":"1.0.0"},"npm":{"version":"11.17.0"}}}`, nil)
	setMock("npm", []string{"outdated", "-g", "--json", "left-pad", "npm"}, npmOutdatedJSON, nil)

	src := &NpmSource{}
	items, err := src.Scan(context.Background(), model.PlatformInfo{})
	if err != nil {
		t.Fatalf("Scan failed: %v", err)
	}

	if len(items) != 2 {
		t.Fatalf("expected 2 items, got %d", len(items))
	}
	// Map iteration order is random — look up by name
	for _, it := range items {
		switch it.Name {
		case "left-pad":
			if it.AvailableVer != "1.3.0" {
				t.Errorf("left-pad version = %q, want %q", it.AvailableVer, "1.3.0")
			}
		case "npm":
			if it.AvailableVer != "12.0.1" {
				t.Errorf("npm version = %q, want %q", it.AvailableVer, "12.0.1")
			}
		default:
			t.Errorf("unexpected item: %s", it.Name)
		}
	}
}

func TestNpmScan_Empty(t *testing.T) {
	enableMocks()
	defer disableMocks()
	withoutLegacyNpmPrefixes(t)

	setMock("npm", []string{"ls", "-g", "--json", "--depth=0"}, `{"dependencies":{}}`, nil)

	src := &NpmSource{}
	items, _ := src.Scan(context.Background(), model.PlatformInfo{})
	if len(items) != 1 || items[0].Status != model.StatusOK {
		t.Errorf("expected OK, got %+v", items)
	}
}

// --- Winget Scanner ---

const wingetOutdatedJSON = `{"upgrades": [
	{"name": "7zip", "id": "7zip.7zip", "version": "23.01", "newVersion": "24.01"},
	{"name": "Git", "id": "Git.Git", "version": "2.42.0", "newVersion": "2.45.0"}
]}`

func TestWingetScan_Outdated(t *testing.T) {
	enableMocks()
	defer disableMocks()

	setMock("winget", []string{"upgrade", "--json"}, wingetOutdatedJSON, nil)

	src := &WingetSource{}
	items, err := src.Scan(context.Background(), model.PlatformInfo{})
	if err != nil {
		t.Fatalf("Scan failed: %v", err)
	}

	if len(items) != 2 {
		t.Fatalf("expected 2 items, got %d", len(items))
	}
	if items[0].Name != "7zip" || items[0].AvailableVer != "24.01" {
		t.Errorf("item[0] = %+v", items[0])
	}
	if items[0].PackageID != "7zip.7zip" {
		t.Errorf("PackageID = %q", items[0].PackageID)
	}
}

// --- Choco Scanner ---

const chocoOutdatedOutput = `chocolatey|1.2.0|2.0.0|false
git|2.42.0|2.45.0|false`

func TestChocoScan_Outdated(t *testing.T) {
	enableMocks()
	defer disableMocks()

	setMock("choco", []string{"outdated", "--no-color", "--limit-output"}, chocoOutdatedOutput, nil)

	src := &ChocoSource{}
	items, err := src.Scan(context.Background(), model.PlatformInfo{})
	if err != nil {
		t.Fatalf("Scan failed: %v", err)
	}

	if len(items) != 2 {
		t.Fatalf("expected 2 items, got %d", len(items))
	}
	if items[0].Name != "chocolatey" || items[0].CurrentVer != "1.2.0" {
		t.Errorf("item[0] = %+v", items[0])
	}
}

func TestChocoScan_Empty(t *testing.T) {
	enableMocks()
	defer disableMocks()

	setMock("choco", []string{"outdated", "--no-color", "--limit-output"}, "", nil)

	src := &ChocoSource{}
	items, _ := src.Scan(context.Background(), model.PlatformInfo{})
	if len(items) != 1 || items[0].Status != model.StatusOK {
		t.Errorf("expected OK, got %+v", items)
	}
}

// --- Scoop Scanner ---

const scoopOutdatedOutput = `WARN  Scoop is out of date.
Updates are available for the following packages:
    aria2: 1.36.0-1 (latest: 1.37.0-1)
    git: 2.42.0.windows.1 (latest: 2.45.0.windows.1)`

func TestScoopScan_Outdated(t *testing.T) {
	enableMocks()
	defer disableMocks()

	setMock("scoop", []string{"status"}, scoopOutdatedOutput, nil)

	src := &ScoopSource{}
	items, err := src.Scan(context.Background(), model.PlatformInfo{})
	if err != nil {
		t.Fatalf("Scan failed: %v", err)
	}

	if len(items) != 2 {
		t.Fatalf("expected 2 items, got %d", len(items))
	}
	if items[0].Name != "aria2" || items[0].AvailableVer != "1.37.0-1" {
		t.Errorf("item[0] = %+v", items[0])
	}
}

func TestScoopScan_Empty(t *testing.T) {
	enableMocks()
	defer disableMocks()

	setMock("scoop", []string{"status"}, "Everything is ok!", nil)

	src := &ScoopSource{}
	items, _ := src.Scan(context.Background(), model.PlatformInfo{})
	if len(items) != 1 || items[0].Status != model.StatusOK {
		t.Errorf("expected OK, got %+v", items)
	}
}

// --- Apt Scanner ---

const aptOutdatedOutput = `Listing...
libssl3/stable 3.1.0 amd64 [upgradable from: 3.0.13]
git/stable 2.45.0 amd64 [upgradable from: 2.43.0]`

func TestAptScan_Outdated(t *testing.T) {
	enableMocks()
	defer disableMocks()

	setMock("sudo", []string{"apt-get", "update"}, "", nil)
	setMock("apt", []string{"list", "--upgradable", "-q"}, aptOutdatedOutput, nil)

	src := &AptSource{}
	items, err := src.Scan(context.Background(), model.PlatformInfo{})
	if err != nil {
		t.Fatalf("Scan failed: %v", err)
	}

	if len(items) != 2 {
		t.Fatalf("expected 2 items, got %d", len(items))
	}
	if items[0].Name != "libssl3" || items[0].AvailableVer != "3.1.0" {
		t.Errorf("item[0] = %+v", items[0])
	}
	if items[1].Name != "git" || items[1].CurrentVer != "2.43.0" {
		t.Errorf("item[1] = %+v", items[1])
	}
}

func TestAptScan_Empty(t *testing.T) {
	enableMocks()
	defer disableMocks()

	setMock("sudo", []string{"apt-get", "update"}, "", nil)
	setMock("apt", []string{"list", "--upgradable", "-q"}, "Listing...\n", nil)

	src := &AptSource{}
	items, _ := src.Scan(context.Background(), model.PlatformInfo{})
	if len(items) != 1 || items[0].Status != model.StatusOK {
		t.Errorf("expected OK, got %+v", items)
	}
}

// --- Snap Scanner ---

func TestSnapScan_Outdated(t *testing.T) {
	enableMocks()
	defer disableMocks()

	out := `Name    Version   Rev   Tracking  Publisher  Notes
core22  2024-01   1234  latest/stable  canonical✓  -
firefox 123.0    5678  latest/stable  mozilla✓    -`

	setMock("snap", []string{"refresh", "--list"}, out, nil)

	src := &SnapSource{}
	items, err := src.Scan(context.Background(), model.PlatformInfo{})
	if err != nil {
		t.Fatalf("Scan failed: %v", err)
	}

	if len(items) != 2 {
		t.Fatalf("expected 2 items, got %d", len(items))
	}
	if items[0].Name != "core22" || items[0].AvailableVer != "2024-01" {
		t.Errorf("item[0] = %+v", items[0])
	}
}

// --- Flatpak Scanner ---

func TestFlatpakScan_Outdated(t *testing.T) {
	enableMocks()
	defer disableMocks()

	setMock("flatpak", []string{"remote-ls", "--app", "--updates", "--json"},
		`[{"application_id":"org.gnome.Platform","version":"4.0"}]`, nil)
	setMock("flatpak", []string{"list", "--app", "--json"},
		`[{"application_id":"org.gnome.Platform","version":"3.38"}]`, nil)

	src := &FlatpakSource{}
	items, err := src.Scan(context.Background(), model.PlatformInfo{})
	if err != nil {
		t.Fatalf("Scan failed: %v", err)
	}

	if len(items) != 1 || items[0].Status != model.StatusOutdated {
		t.Fatalf("expected outdated, got %+v", items)
	}
	if items[0].AvailableVer != "4.0" {
		t.Errorf("AvailableVer = %q, want 4.0", items[0].AvailableVer)
	}
}

func TestFlatpakScan_Empty(t *testing.T) {
	enableMocks()
	defer disableMocks()

	setMock("flatpak", []string{"remote-ls", "--app", "--updates", "--json"}, "[]", nil)

	src := &FlatpakSource{}
	items, _ := src.Scan(context.Background(), model.PlatformInfo{})
	if len(items) != 1 || items[0].Status != model.StatusOK {
		t.Errorf("expected OK, got %+v", items)
	}
}

// --- Rustup Scanner ---

func TestRustupScan_Outdated(t *testing.T) {
	enableMocks()
	defer disableMocks()

	out := `rustc 1.84.0-x86_64-unknown-linux-gnu is out of date`

	setMock("rustup", []string{"check"}, out, nil)

	src := &RustupSource{}
	// Need HasRustup=true in platform, but the source doesn't check it
	items, err := src.Scan(context.Background(), model.PlatformInfo{})
	if err != nil {
		t.Fatalf("Scan failed: %v", err)
	}

	if len(items) < 1 {
		t.Fatal("expected at least 1 item")
	}
	if items[0].Status != model.StatusOutdated {
		t.Errorf("expected outdated, got %v", items[0].Status)
	}
}

func TestRustupScan_UpToDate(t *testing.T) {
	enableMocks()
	defer disableMocks()

	out := `rustc 1.84.0-x86_64-unknown-linux-gnu is up to date`

	setMock("rustup", []string{"check"}, out, nil)

	src := &RustupSource{}
	items, _ := src.Scan(context.Background(), model.PlatformInfo{})
	if len(items) != 1 || items[0].Status != model.StatusOK {
		t.Errorf("expected OK, got %+v", items)
	}
}

// --- Goup Scanner (Go tools) ---

func TestGoScan_GupOutdated(t *testing.T) {
	enableMocks()
	defer disableMocks()

	setMock("gup", []string{"update", "--dry-run"}, "btop -> 1.5.0\neza -> 0.20.0", nil)

	src := &GoSource{}
	items, err := src.Scan(context.Background(), model.PlatformInfo{HasGup: true})
	if err != nil {
		t.Fatalf("Scan failed: %v", err)
	}

	if len(items) != 2 {
		t.Fatalf("expected 2 items, got %d", len(items))
	}
	if items[0].Name != "btop" || items[0].Status != model.StatusOutdated {
		t.Errorf("item[0] = %+v", items[0])
	}
}

func TestGoScan_GupUpToDate(t *testing.T) {
	enableMocks()
	defer disableMocks()

	setMock("gup", []string{"update", "--dry-run"}, "Nothing to update", nil)

	src := &GoSource{}
	items, _ := src.Scan(context.Background(), model.PlatformInfo{HasGup: true})
	if len(items) != 1 || items[0].Status != model.StatusOK {
		t.Errorf("expected OK, got %+v", items)
	}
}

func TestGoScan_GupFailureIsError(t *testing.T) {
	enableMocks()
	defer disableMocks()
	setMock("gup", []string{"update", "--dry-run"}, "", errors.New("gup unavailable"))
	items, _ := (&GoSource{}).Scan(t.Context(), model.PlatformInfo{HasGup: true})
	if len(items) != 1 || items[0].Status != model.StatusError {
		t.Fatalf("gup failure=%+v", items)
	}
}

// --- Docker Scanner ---

func TestDockerScan_OK(t *testing.T) {
	enableMocks()
	defer disableMocks()

	setMock("docker", []string{"info", "--format", "{{.ServerVersion}}"}, "24.0.7", nil)

	dfOut := `TYPE            TOTAL     ACTIVE    SIZE      RECLAIMABLE
Images          19        1         5.5GB     4.4GB (79%)
Containers      2         0         32kB      32kB (100%)
Local Volumes   7         2         607MB     472MB (77%)
Build Cache     145       0         16GB      15GB`
	setMock("docker", []string{"system", "df"}, dfOut, nil)

	src := &DockerSource{}
	items, err := src.Scan(context.Background(), model.PlatformInfo{})
	if err != nil {
		t.Fatalf("Scan failed: %v", err)
	}

	if len(items) < 1 {
		t.Fatal("expected at least 1 item")
	}
}

func TestDockerScan_DaemonNotRunning(t *testing.T) {
	enableMocks()
	defer disableMocks()

	setMock("docker", []string{"info", "--format", "{{.ServerVersion}}"}, "", errors.New("daemon not running"))

	src := &DockerSource{}
	items, _ := src.Scan(context.Background(), model.PlatformInfo{})
	if len(items) != 1 || !strings.Contains(items[0].CurrentVer, "not running") {
		t.Errorf("expected daemon-not-running, got %+v", items)
	}
	if items[0].Status != model.StatusInfo {
		t.Errorf("daemon availability is informational, got %s", items[0].Status)
	}
}

func TestBunScan_EmptyIsInformational(t *testing.T) {
	enableMocks()
	defer disableMocks()
	setMock("bun", []string{"pm", "ls", "-g"}, "", nil)

	items, _ := (&BunSource{}).Scan(t.Context(), model.PlatformInfo{})
	if len(items) != 1 || items[0].Status != model.StatusInfo {
		t.Fatalf("expected informational empty inventory, got %+v", items)
	}
}

func TestDockerCleanScan_DaemonNotRunningIsInformational(t *testing.T) {
	enableMocks()
	defer disableMocks()
	setMock("docker", []string{"system", "df", "--format", "{{.Type}}\t{{.Size}}\t{{.Reclaimable}}"}, "Cannot connect to the Docker daemon", errors.New("docker unavailable"))

	items, _ := (&DockerCleanSource{}).Scan(t.Context(), model.PlatformInfo{})
	if len(items) != 1 || items[0].Status != model.StatusInfo {
		t.Fatalf("expected informational Docker cleanup state, got %+v", items)
	}
}

func TestGoCleanScan_ProbeFailureIsInformational(t *testing.T) {
	enableMocks()
	defer disableMocks()
	setMock("go", []string{"env", "GOCACHE"}, "", errors.New("go unavailable"))

	items, _ := (&GoCleanSource{}).Scan(t.Context(), model.PlatformInfo{})
	if len(items) != 1 || items[0].Status != model.StatusInfo {
		t.Fatalf("expected informational Go cache state, got %+v", items)
	}
}

func TestNpmCleanScan_DetailsFailureIsInformational(t *testing.T) {
	enableMocks()
	defer disableMocks()
	home := t.TempDir()
	cacheDir := filepath.Join(home, ".npm")
	if err := os.MkdirAll(cacheDir, 0o750); err != nil {
		t.Fatal(err)
	}
	oldHome := os.Getenv("HOME")
	if err := os.Setenv("HOME", home); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Setenv("HOME", oldHome) })
	setMock("du", []string{"-sh", cacheDir}, "12M\t"+cacheDir, nil)
	setMock("du", []string{"-sk", filepath.Join(cacheDir, "_cacache")}, "", errors.New("permission denied"))
	setMock("du", []string{"-sk", filepath.Join(cacheDir, "_npx")}, "", errors.New("permission denied"))

	items, _ := (&NpmCleanSource{}).Scan(t.Context(), model.PlatformInfo{})
	if len(items) != 1 || items[0].Status != model.StatusInfo {
		t.Fatalf("expected informational npm cache state, got %+v", items)
	}
}

// --- PACMAN Scanner ---

func TestPacmanScan_Outdated(t *testing.T) {
	enableMocks()
	defer disableMocks()

	setMock("checkupdates", nil, "", errors.New("exit status 2 (no updates)"))
	setMock("yay", []string{"-Qua"}, "core/btop 1.3.0 -> 1.5.0\ncore/git 2.42.0 -> 2.45.0", nil)

	src := &PacmanSource{}
	items, err := src.Scan(context.Background(), model.PlatformInfo{HasYay: true})
	if err != nil {
		t.Fatalf("Scan failed: %v", err)
	}

	if len(items) != 2 {
		t.Fatalf("expected 2 items, got %d", len(items))
	}
}

func TestPacmanScan_Empty(t *testing.T) {
	enableMocks()
	defer disableMocks()

	setMock("checkupdates", nil, "", errors.New("exit status 2 (no updates)"))
	setMock("yay", []string{"-Qua"}, "", nil)

	src := &PacmanSource{}
	items, _ := src.Scan(context.Background(), model.PlatformInfo{HasYay: true})
	if len(items) != 1 || items[0].Status != model.StatusOK {
		t.Errorf("expected OK, got %+v", items)
	}
}

// --- PIPX Scanner ---

func TestPipxScan_Success(t *testing.T) {
	enableMocks()
	defer disableMocks()

	out := `{"venvs": {"poetry": {"metadata": {"item_version": "1.8.0"}}}}`
	setMock("pipx", []string{"list", "--json"}, out, nil)

	src := &PipxSource{}
	items, err := src.Scan(context.Background(), model.PlatformInfo{})
	if err != nil {
		t.Fatalf("Scan failed: %v", err)
	}

	if len(items) < 1 {
		t.Fatal("expected at least 1 item")
	}
}

// --- Cleanup Scanners ---

func TestBrewCleanSource(t *testing.T) {
	// Create a temp cache directory
	tmpDir := t.TempDir()
	cacheDir := filepath.Join(tmpDir, "cache")
	_ = os.MkdirAll(cacheDir, 0755)

	// Override HOME to point to our temp dir
	origHome := os.Getenv("HOME")
	_ = os.Setenv("HOME", tmpDir)
	defer func() { _ = os.Setenv("HOME", origHome) }()

	// The scanner looks for ~/Library/Caches/Homebrew on macOS
	// and ~/.cache/Homebrew on Linux
	macCache := filepath.Join(tmpDir, "Library", "Caches", "Homebrew")
	_ = os.MkdirAll(macCache, 0755)

	// Mock du command (and the brew dry-run probe, so no real brew runs)
	enableMocks()
	defer disableMocks()
	setMock("du", []string{"-sh", macCache}, "13G\t"+macCache, nil)
	setMock("brew", []string{"cleanup", "-n", "-s"}, "", nil)

	src := &BrewCleanSource{}
	items, err := src.Scan(context.Background(), model.PlatformInfo{OS: "darwin"})
	if err != nil {
		t.Fatalf("Scan failed: %v", err)
	}

	if len(items) < 1 {
		t.Fatal("expected at least 1 item")
	}
	t.Logf("brew-cache: %s reclaimable=%s", items[0].CurrentVer, items[0].Reclaimable)
}

func TestFirstField_EmptyFallback(t *testing.T) {
	if got := firstField([]byte("13G\t/path"), "0B"); got != "13G" {
		t.Errorf("expected first field, got %q", got)
	}
	if got := firstField([]byte("   "), "0B"); got != "0B" {
		t.Errorf("expected fallback on blank output, got %q", got)
	}
	if got := firstField(nil, "0"); got != "0" {
		t.Errorf("expected fallback on nil output, got %q", got)
	}
}

func TestBrewCleanSource_DuFailsOrEmpty_NoPanic(t *testing.T) {
	// du failing (or succeeding with empty stdout) must not panic the scan
	// goroutine — it used to index Fields()[0] blindly.
	tmpDir := t.TempDir()
	origHome := os.Getenv("HOME")
	_ = os.Setenv("HOME", tmpDir)
	defer func() { _ = os.Setenv("HOME", origHome) }()

	macCache := filepath.Join(tmpDir, "Library", "Caches", "Homebrew")
	_ = os.MkdirAll(macCache, 0755)

	src := &BrewCleanSource{}

	t.Run("du error", func(t *testing.T) {
		enableMocks()
		defer disableMocks()
		setMock("du", []string{"-sh", macCache}, "", errors.New("du: permission denied"))
		setMock("brew", []string{"cleanup", "-n", "-s"}, "", errors.New("brew: unavailable"))

		items, err := src.Scan(context.Background(), model.PlatformInfo{OS: "darwin"})
		if err != nil {
			t.Fatalf("Scan failed: %v", err)
		}
		if len(items) != 1 || items[0].CurrentVer != "unable to inspect cache" || items[0].Status != model.StatusInfo {
			t.Fatalf("expected informational brew-cache, got %+v", items)
		}
	})

	t.Run("du empty stdout", func(t *testing.T) {
		enableMocks()
		defer disableMocks()
		setMock("du", []string{"-sh", macCache}, "", nil)
		setMock("brew", []string{"cleanup", "-n", "-s"}, "", nil)

		items, err := src.Scan(context.Background(), model.PlatformInfo{OS: "darwin"})
		if err != nil {
			t.Fatalf("Scan failed: %v", err)
		}
		if len(items) != 1 || items[0].CurrentVer != "unable to inspect cache" || items[0].Status != model.StatusInfo {
			t.Fatalf("expected informational brew-cache, got %+v", items)
		}
	})
}

// --- NVM / OMZ ---

func TestNvmScan(t *testing.T) {
	tmpDir := t.TempDir()
	nvmDir := filepath.Join(tmpDir, ".nvm")
	_ = os.MkdirAll(nvmDir, 0755)

	origHome := os.Getenv("HOME")
	_ = os.Setenv("HOME", tmpDir)
	defer func() { _ = os.Setenv("HOME", origHome) }()

	src := &NvmSource{}
	items, _ := src.Scan(context.Background(), model.PlatformInfo{})
	if len(items) != 1 || items[0].CurrentVer != "installed" {
		t.Errorf("expected installed, got %+v", items)
	}
}

func TestOmzScan(t *testing.T) {
	tmpDir := t.TempDir()
	omzDir := filepath.Join(tmpDir, ".oh-my-zsh")
	_ = os.MkdirAll(omzDir, 0755)

	origHome := os.Getenv("HOME")
	_ = os.Setenv("HOME", tmpDir)
	defer func() { _ = os.Setenv("HOME", origHome) }()

	src := &OmzSource{}
	items, _ := src.Scan(context.Background(), model.PlatformInfo{})
	if len(items) != 1 || items[0].CurrentVer != "installed" {
		t.Errorf("expected installed, got %+v", items)
	}
}

// --- Agent Source (with mock) ---

func TestAgentScan(t *testing.T) {
	enableMocks()
	defer disableMocks()

	// Mock version commands for agents
	setMock("claude", []string{"--version"}, "2.1.209 (Claude Code)", nil)
	setMock("opencode", []string{"--version"}, "1.17.20", nil)
	setMock("gemini", []string{"--version"}, "0.46.0", nil)

	src := &AgentSource{}
	items, err := src.Scan(context.Background(), model.PlatformInfo{})
	if err != nil {
		t.Fatalf("Scan failed: %v", err)
	}

	// Should not be empty (at minimum the "none installed" item)
	if len(items) == 0 {
		t.Fatal("expected at least 1 item")
	}
}

// TestMockIsStrict pins the hermetic contract: an unmocked command never
// reaches the host.
func TestMockIsStrict(t *testing.T) {
	_, err := mockExecCommand(context.Background(), "go", "version")
	if !errors.Is(err, exec.ErrNotFound) {
		t.Fatalf("unmocked command must fail with ErrNotFound, got %v", err)
	}
}

// --- SDKMAN Source with temp dir (without execMock) ---

func TestSDKMANSourceScan_TempDir(t *testing.T) {
	tmpDir := t.TempDir()
	candidatesDir := filepath.Join(tmpDir, ".sdkman", "candidates")
	_ = os.MkdirAll(filepath.Join(candidatesDir, "java"), 0755)
	_ = os.MkdirAll(filepath.Join(candidatesDir, "gradle"), 0755)
	_ = os.Mkdir(filepath.Join(candidatesDir, "java", "11.0.25-tem"), 0755)
	_ = os.Mkdir(filepath.Join(candidatesDir, "java", "21.0.7-tem"), 0755)
	_ = os.Mkdir(filepath.Join(candidatesDir, "java", "21.0.5-tem"), 0755)
	_ = os.Symlink("21.0.7-tem", filepath.Join(candidatesDir, "java", "current"))
	_ = os.Mkdir(filepath.Join(candidatesDir, "gradle", "8.14.4"), 0755)
	_ = os.Mkdir(filepath.Join(candidatesDir, "gradle", "8.14.1"), 0755)
	_ = os.Mkdir(filepath.Join(candidatesDir, "gradle", "9.4.1"), 0755)
	_ = os.Symlink("9.4.1", filepath.Join(candidatesDir, "gradle", "current"))

	origHome := os.Getenv("HOME")
	_ = os.Setenv("HOME", tmpDir)
	defer func() { _ = os.Setenv("HOME", origHome) }()

	src := &SDKMANSource{}
	items, err := src.Scan(context.Background(), model.PlatformInfo{})
	if err != nil {
		t.Fatalf("Scan failed: %v", err)
	}

	if len(items) < 4 {
		t.Fatalf("expected at least 4 items, got %d", len(items))
	}

	// Count cleanup candidates
	cleanCount := 0
	for _, it := range items {
		if it.Status == model.StatusCleanCandidate {
			cleanCount++
		}
	}
	if cleanCount < 2 {
		t.Errorf("expected at least 2 cleanup candidates, got %d", cleanCount)
	}
}

// --- RunAll with real detection ---

func TestRunAll_DoesNotPanic(t *testing.T) {
	// Ensure RunAll doesn't panic with any platform config
	platforms := []model.PlatformInfo{
		{OS: "linux"},
		{OS: "darwin"},
		{OS: "windows"},
		{OS: "linux", HasApt: true, HasSnap: true, HasDocker: true, HasNpm: true},
	}

	for _, p := range platforms {
		results := RunAll(context.Background(), p, false)
		_ = results // should not panic
	}
}

// --- GoSource without gup (ls GOPATH/bin) ---

func TestGoScan_NoGup(t *testing.T) {
	enableMocks()
	defer disableMocks()

	dir := t.TempDir()
	binDir := filepath.Join(dir, "bin")
	if err := os.MkdirAll(binDir, 0755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"gopls", "gocognit", "lefthook"} {
		if err := os.WriteFile(filepath.Join(binDir, name), []byte(""), 0755); err != nil {
			t.Fatal(err)
		}
	}
	// Mock go env GOPATH
	setMock("go", []string{"env", "GOPATH"}, dir, nil)

	src := &GoSource{}
	items, err := src.Scan(context.Background(), model.PlatformInfo{HasGo: true, HasGup: false})
	if err != nil {
		t.Fatalf("Scan failed: %v", err)
	}

	if len(items) != 3 {
		t.Fatalf("expected 3 items, got %d", len(items))
	}
}

func TestGoScan_NoGup_Empty(t *testing.T) {
	enableMocks()
	defer disableMocks()

	dir := t.TempDir()
	binDir := filepath.Join(dir, "bin")
	if err := os.MkdirAll(binDir, 0755); err != nil {
		t.Fatal(err)
	}
	setMock("go", []string{"env", "GOPATH"}, dir, nil)

	src := &GoSource{}
	items, _ := src.Scan(context.Background(), model.PlatformInfo{HasGo: true, HasGup: false})
	if len(items) != 1 || items[0].Status != model.StatusInfo {
		t.Errorf("expected informational inventory, got %+v", items)
	}
}

// --- Pacman without yay ---

func TestPacmanScan_NoYay(t *testing.T) {
	enableMocks()
	defer disableMocks()

	setMock("pacman", []string{"-Qu"}, "btop 1.3.0 -> 1.5.0\ngit 2.42.0 -> 2.45.0", nil)

	src := &PacmanSource{}
	items, err := src.Scan(context.Background(), model.PlatformInfo{HasPacman: true, HasYay: false})
	if err != nil {
		t.Fatalf("Scan failed: %v", err)
	}

	if len(items) != 2 {
		t.Fatalf("expected 2 items, got %d", len(items))
	}
	if items[0].Name != "btop" || items[0].Status != model.StatusOutdated {
		t.Errorf("item[0] = %+v", items[0])
	}
}

func TestPacmanScan_NoYay_Empty(t *testing.T) {
	enableMocks()
	defer disableMocks()

	setMock("pacman", []string{"-Qu"}, "", nil)

	src := &PacmanSource{}
	items, _ := src.Scan(context.Background(), model.PlatformInfo{HasPacman: true, HasYay: false})
	if len(items) != 1 || items[0].Status != model.StatusOK {
		t.Errorf("expected OK, got %+v", items)
	}
}

// --- Flatpak fallback ---

func TestFlatpakScan_Fallback(t *testing.T) {
	enableMocks()
	defer disableMocks()

	setMock("flatpak", []string{"remote-ls", "--app", "--updates", "--json"}, "", errors.New("remote-ls failed"))
	setMock("flatpak", []string{"update", "--dry-run"}, "Updates available.\n  1. org.some.App 1.0 2.0 stable\n", nil)

	src := &FlatpakSource{}
	items, _ := src.Scan(context.Background(), model.PlatformInfo{})
	if len(items) < 1 {
		t.Fatal("expected at least 1 item")
	}
}

// --- Agent Source ---

func TestAgentScan_SomeInstalled(t *testing.T) {
	enableMocks()
	defer disableMocks()

	// Only mock a subset of agents — others won't be found via LookPath
	// which falls through to real exec, so they'll be skipped
	setMock("claude", []string{"--version"}, "2.1.209 (Claude Code)", nil)
	setMock("opencode", []string{"--version"}, "1.17.20", nil)

	src := &AgentSource{}
	items, err := src.Scan(context.Background(), model.PlatformInfo{})
	if err != nil {
		t.Fatalf("Scan failed: %v", err)
	}

	// Should work (won't crash)
	_ = items
}

// --- Cargo Source ---

func TestCargoScan_NoCargoInstallUpdate(t *testing.T) {
	src := &CargoSource{}
	items, err := src.Scan(context.Background(), model.PlatformInfo{HasCargo: true})
	if err != nil {
		t.Fatalf("Scan failed: %v", err)
	}
	if len(items) < 1 {
		t.Fatal("expected at least 1 item")
	}
}

// --- SDKMAN edge cases ---

func TestSDKMANScan_NoDirectory(t *testing.T) {
	tmpDir := t.TempDir()

	origHome := os.Getenv("HOME")
	_ = os.Setenv("HOME", tmpDir)
	defer func() { _ = os.Setenv("HOME", origHome) }()

	src := &SDKMANSource{}
	items, _ := src.Scan(context.Background(), model.PlatformInfo{})
	if len(items) != 1 {
		t.Fatalf("expected 1 item (error), got %d", len(items))
	}
}

// --- Npm JSON parse error ---

func TestNpmScan_ParseError(t *testing.T) {
	enableMocks()
	defer disableMocks()
	withoutLegacyNpmPrefixes(t)

	setMock("npm", []string{"ls", "-g", "--json", "--depth=0"}, `{"dependencies":{"left-pad":{"version":"1.0.0"}}}`, nil)
	setMock("npm", []string{"outdated", "-g", "--json", "left-pad"}, "not valid json", nil)

	src := &NpmSource{}
	items, _ := src.Scan(context.Background(), model.PlatformInfo{})
	if len(items) != 1 || items[0].Status != model.StatusError {
		t.Errorf("expected error on parse error, got %+v", items)
	}
}

// --- Winget fallback text parsing ---

func TestWingetScan_TextFallback(t *testing.T) {
	enableMocks()
	defer disableMocks()

	// Return nothing from --json (simulating failure), the text fallback runs
	// But we also register the fallback mock
	// The JSON call should fail
	jsonErr := errors.New("winget json failed")
	setMock("winget", []string{"upgrade", "--json"}, "error", jsonErr)
	// The text fallback
	out := `Name   Id          Version    Available   Source
	7-Zip Utility  7zip.7zip   23.01      24.01       winget
	Git             Git.Git     2.42.0     2.45.0      winget`
	setMock("winget", []string{"upgrade"}, out, nil)

	src := &WingetSource{}
	items, err := src.Scan(context.Background(), model.PlatformInfo{})
	if err != nil {
		t.Fatalf("Scan failed: %v", err)
	}

	if len(items) != 2 {
		t.Fatalf("expected 2 items, got %d", len(items))
	}
	if items[0].Name != "7-Zip Utility" || items[0].PackageID != "7zip.7zip" {
		t.Fatalf("text item lost name/id: %+v", items[0])
	}
}

// --- Docker edge cases ---

func TestDockerScan_Error(t *testing.T) {
	enableMocks()
	defer disableMocks()

	setMock("docker", []string{"info", "--format", "{{.ServerVersion}}"}, "24.0.7", nil)
	setMock("docker", []string{"system", "df"}, "", errors.New("df failed"))

	src := &DockerSource{}
	items, _ := src.Scan(context.Background(), model.PlatformInfo{})
	if len(items) < 1 {
		t.Fatal("expected at least 1 item")
	}
}

// --- EnabledSources with cleanup ---

func TestEnabledSources_WithCleanup(t *testing.T) {
	plat := model.PlatformInfo{
		OS: "darwin", Distro: "macos",
		HasBrew: true, HasMAS: true,
		HasApt: false, HasDocker: true, HasGo: true, HasNpm: true,
		HasSDKMAN: true, HasSnap: false,
	}

	srcs := enabledSources(plat, true)
	// Should include cleanup sources like BrewCleanSource
	foundBrewClean := false
	for _, s := range srcs {
		if _, ok := s.(*BrewCleanSource); ok {
			foundBrewClean = true
		}
	}
	if !foundBrewClean {
		t.Error("expected BrewCleanSource in cleanup sources")
	}
}

// --- RunAll with cleanup ---

func TestRunAll_WithCleanup(t *testing.T) {
	// Limit to one platform to avoid long execution
	plat := model.PlatformInfo{OS: "darwin", HasBrew: true}
	results := RunAll(context.Background(), plat, true)
	// Should return both regular and cleanup sources
	// BrewCleanSource needs du command which may not be mocked — just ensure no panic
	_ = results
}

// Ensure runtime is referenced (for build constraint awareness).
var _ = runtime.GOOS

func TestPacmanScan_YayNonZeroExit(t *testing.T) {
	enableMocks()
	defer disableMocks()
	setMock("checkupdates", nil, "", errors.New("exit status 2 (no updates)"))
	src := &PacmanSource{}

	t.Run("non-zero with updates still parses", func(t *testing.T) {
		setMock("yay", []string{"-Qua"}, "core/btop 1.3.0 -> 1.5.0", errors.New("exit status 1"))
		items, _ := src.Scan(context.Background(), model.PlatformInfo{HasYay: true})
		if len(items) != 1 || items[0].Status != model.StatusOutdated {
			t.Fatalf("expected 1 outdated item despite exit code, got %+v", items)
		}
	})

	t.Run("non-zero with empty output means no updates", func(t *testing.T) {
		setMock("yay", []string{"-Qua"}, "", errors.New("exit status 1"))
		items, _ := src.Scan(context.Background(), model.PlatformInfo{HasYay: true})
		if len(items) != 1 || items[0].Status != model.StatusOK {
			t.Fatalf("expected OK on empty non-zero output, got %+v", items)
		}
	})

	t.Run("non-zero with error text is an error", func(t *testing.T) {
		setMock("yay", []string{"-Qua"}, "error: database is locked", errors.New("exit status 1"))
		items, _ := src.Scan(context.Background(), model.PlatformInfo{HasYay: true})
		if len(items) != 1 || items[0].Status != model.StatusError {
			t.Fatalf("expected error item, got %+v", items)
		}
	})
}
