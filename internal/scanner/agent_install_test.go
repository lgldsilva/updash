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

// npmLinkedBinary lays out an npm global installation under prefix the way
// npm does on Unix: <prefix>/lib/node_modules/<pkg>/bin/<name>.js behind the
// <prefix>/bin/<name> symlink, and returns the symlink (the PATH entry).
func npmLinkedBinary(t *testing.T, prefix, pkg, name string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("unix npm layout fixture")
	}
	target := filepath.Join(prefix, "lib", "node_modules", pkg, "bin", name+".js")
	if err := os.MkdirAll(filepath.Dir(target), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("#!/bin/sh\necho 1.2.0\n"), 0o750); err != nil {
		t.Fatal(err)
	}
	binDir := filepath.Join(prefix, "bin")
	if err := os.MkdirAll(binDir, 0o750); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(binDir, name)
	if err := os.Symlink(filepath.Join("..", "lib", "node_modules", pkg, "bin", name+".js"), link); err != nil {
		t.Fatal(err)
	}
	return link
}

// plainBinary writes a stand-alone executable (no package manager layout).
func plainBinary(t *testing.T, dir, name string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell script fixture")
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("#!/bin/sh\necho 1.2.0\n"), 0o750); err != nil {
		t.Fatal(err)
	}
	return path
}

// recordingExec wraps the strict mock and lists every command it was asked
// for, so a test can assert that a probe did or did not run.
func recordingExec(t *testing.T) *[]string {
	t.Helper()
	calls := &[]string{}
	prev := execCommand
	execCommand = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		*calls = append(*calls, mockKey(name, args))
		return prev(ctx, name, args...)
	}
	t.Cleanup(func() { execCommand = prev })
	return calls
}

func realDir(t *testing.T, dir string) string {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	return resolved
}

func codexScanItem(t *testing.T, plat model.PlatformInfo) *model.Item {
	t.Helper()
	items, err := (&AgentSource{}).Scan(t.Context(), plat)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if len(items) != 1 || items[0].Name != "Codex" {
		t.Fatalf("expected exactly the Codex item, got %+v", items)
	}
	return items[0]
}

// A Codex on PATH that lives in a legacy npm prefix is NOT vouched for by a
// current copy of @openai/codex in the active prefix: the PATH copy is what
// runs, so the registry decides, and the item names the prefix it lives in
// so the updater targets that copy.
func TestAgentScan_legacyPrefixCopyIsJudgedByRegistry(t *testing.T) {
	enableMocks()
	defer disableMocks()
	legacy := t.TempDir()
	active := t.TempDir()
	codex := npmLinkedBinary(t, legacy, "@openai/codex", "codex")
	t.Setenv("PATH", filepath.Dir(codex))
	calls := recordingExec(t)

	setMock("codex", []string{flagVersion}, "1.2.0\n", nil)
	setMock(binNpm, []string{"ls", flagGlobal, flagJSON, "--depth=0"},
		`{"dependencies":{"@openai/codex":{"version":"1.3.0"}}}`, nil)
	setMock(binNpm, []string{"outdated", flagGlobal, flagJSON, "@openai/codex"}, "{}", nil)
	setMock(binNpm, []string{"config", "get", "prefix"}, active+"\n", nil)
	setMock(binNpm, []string{"view", "@openai/codex", "version"}, "1.3.0\n", nil)

	it := codexScanItem(t, model.PlatformInfo{HasNpm: true})
	if it.Status != model.StatusOutdated || it.CurrentVer != "1.2.0" || it.AvailableVer != "1.3.0" {
		t.Fatalf("the active-prefix copy must not vouch for the stale PATH copy: %+v", it)
	}
	if !sameDir(it.Prefix, legacy) {
		t.Fatalf("Prefix = %q, want the legacy prefix %q", it.Prefix, legacy)
	}
	if !containsCall(*calls, "npm view @openai/codex version") {
		t.Fatalf("registry was not consulted:\n%s", strings.Join(*calls, "\n"))
	}
}

// A non-npm binary (Homebrew, a standalone download) is never described by
// the active npm prefix either, even when the package is installed there.
func TestAgentScan_nonNpmBinaryIsJudgedByRegistry(t *testing.T) {
	enableMocks()
	defer disableMocks()
	bin := plainBinary(t, filepath.Join(t.TempDir(), "bin"), "codex")
	t.Setenv("PATH", filepath.Dir(bin))
	calls := recordingExec(t)

	setMock("codex", []string{flagVersion}, "1.2.0\n", nil)
	setMock(binNpm, []string{"ls", flagGlobal, flagJSON, "--depth=0"},
		`{"dependencies":{"@openai/codex":{"version":"1.3.0"}}}`, nil)
	setMock(binNpm, []string{"outdated", flagGlobal, flagJSON, "@openai/codex"}, "{}", nil)
	setMock(binNpm, []string{"view", "@openai/codex", "version"}, "1.3.0\n", nil)

	it := codexScanItem(t, model.PlatformInfo{HasNpm: true})
	if it.Status != model.StatusOutdated || it.AvailableVer != "1.3.0" {
		t.Fatalf("a non-npm copy must be judged by the registry: %+v", it)
	}
	if it.Prefix != "" {
		t.Fatalf("a non-npm binary has no prefix to record: %q", it.Prefix)
	}
	if containsCall(*calls, "npm config get prefix") {
		t.Fatalf("no binary is npm-managed: the active prefix must not be probed:\n%s", strings.Join(*calls, "\n"))
	}
}

// Regression: the copy in the active prefix keeps the cheap path — npm's
// silence after a successful `npm outdated` is the evidence, the registry is
// not asked, and no prefix is recorded.
func TestAgentScan_activePrefixNpmCopyTrustedByNpmSilence(t *testing.T) {
	enableMocks()
	defer disableMocks()
	active := t.TempDir()
	codex := npmLinkedBinary(t, active, "@openai/codex", "codex")
	t.Setenv("PATH", filepath.Dir(codex))
	calls := recordingExec(t)

	setMock("codex", []string{flagVersion}, "1.3.0\n", nil)
	setMock(binNpm, []string{"ls", flagGlobal, flagJSON, "--depth=0"},
		`{"dependencies":{"@openai/codex":{"version":"1.3.0"}}}`, nil)
	setMock(binNpm, []string{"outdated", flagGlobal, flagJSON, "@openai/codex"}, "{}", nil)
	setMock(binNpm, []string{"config", "get", "prefix"}, active+"\n", nil)

	it := codexScanItem(t, model.PlatformInfo{HasNpm: true})
	if it.Status != model.StatusOK || it.Prefix != "" {
		t.Fatalf("active-prefix copy must be fresh from npm's own verdict: %+v", it)
	}
	if containsCall(*calls, "npm view") {
		t.Fatalf("registry must not be consulted for an npm-trusted copy:\n%s", strings.Join(*calls, "\n"))
	}
}

// A failing `npm outdated` must not mark a legacy-prefix copy unverified:
// that probe never described it. The registry still decides.
func TestAgentScan_npmOutdatedFailureLeavesOtherPrefixToRegistry(t *testing.T) {
	enableMocks()
	defer disableMocks()
	legacy := t.TempDir()
	codex := npmLinkedBinary(t, legacy, "@openai/codex", "codex")
	t.Setenv("PATH", filepath.Dir(codex))

	setMock("codex", []string{flagVersion}, "1.2.0\n", nil)
	setMock(binNpm, []string{"ls", flagGlobal, flagJSON, "--depth=0"},
		`{"dependencies":{"@openai/codex":{"version":"1.3.0"}}}`, nil)
	setMock(binNpm, []string{"outdated", flagGlobal, flagJSON, "@openai/codex"}, "", errors.New("npm failed"))
	setMock(binNpm, []string{"config", "get", "prefix"}, filepath.Join(t.TempDir(), "active")+"\n", nil)
	setMock(binNpm, []string{"view", "@openai/codex", "version"}, "1.3.0\n", nil)

	it := codexScanItem(t, model.PlatformInfo{HasNpm: true})
	if it.Status != model.StatusOutdated || it.AvailableVer != "1.3.0" {
		t.Fatalf("legacy copy must be decided by the registry, not by the failed npm probe: %+v", it)
	}
}

func containsCall(calls []string, fragment string) bool {
	for _, c := range calls {
		if strings.Contains(c, fragment) {
			return true
		}
	}
	return false
}

func TestIdentifyAgentInstall(t *testing.T) {
	legacy := t.TempDir()
	codex := npmLinkedBinary(t, legacy, "@openai/codex", "codex")
	plain := plainBinary(t, filepath.Join(t.TempDir(), "bin"), "codex")
	other := realDir(t, t.TempDir())
	// Windows-style layout: the package sits directly under <prefix>/node_modules.
	winish := filepath.Join(other, "node_modules", "@openai", "codex", "bin", "codex.js")

	cases := []struct {
		name   string
		path   string
		active string
		want   AgentInstallMethod
		prefix string
	}{
		{name: "no path", path: "", active: legacy, want: AgentInstallUnknown, prefix: ""},
		{name: "standalone binary", path: plain, active: legacy, want: AgentInstallOther, prefix: ""},
		{name: "active npm prefix", path: codex, active: legacy, want: AgentInstallNpmActive, prefix: realDir(t, legacy)},
		{name: "other npm prefix", path: codex, active: other, want: AgentInstallNpmOther, prefix: realDir(t, legacy)},
		{name: "active prefix unknown", path: codex, active: "", want: AgentInstallNpmOther, prefix: realDir(t, legacy)},
		{name: "node_modules without lib", path: winish, active: "", want: AgentInstallNpmOther, prefix: other},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := IdentifyAgentInstall(tc.path, tc.active)
			if got.Method != tc.want || got.Prefix != tc.prefix || got.BinPath != tc.path {
				t.Fatalf("IdentifyAgentInstall(%q, %q) = %+v, want method %v prefix %q", tc.path, tc.active, got, tc.want, tc.prefix)
			}
			if tc.path != "" && got.Resolved == "" {
				t.Fatalf("resolved path missing: %+v", got)
			}
		})
	}
	if got := IdentifyAgentInstall(codex, realDir(t, legacy)); got.Resolved == codex {
		t.Fatalf("symlink must be resolved to the package file: %+v", got)
	}
}

func TestAgentInstallOf(t *testing.T) {
	legacy := t.TempDir()
	codex := npmLinkedBinary(t, legacy, "@openai/codex", "codex")
	t.Setenv("PATH", filepath.Dir(codex))

	got := AgentInstallOf("Codex", filepath.Join(t.TempDir(), "active"))
	if got.Method != AgentInstallNpmOther || !sameDir(got.Prefix, legacy) {
		t.Fatalf("AgentInstallOf(Codex) = %+v, want the legacy npm prefix", got)
	}
	if got := AgentInstallOf("no-such-agent", ""); got.Method != AgentInstallUnknown || got.BinPath != "" {
		t.Fatalf("unknown agent must be unknown: %+v", got)
	}
	if got := AgentInstallOf("Grok", ""); got.Method != AgentInstallUnknown {
		t.Fatalf("agent without a PATH entry must be unknown: %+v", got)
	}
}

func TestNpmTrustedAgentItems_NoNpmBinaryMeansNoActivePrefixProbe(t *testing.T) {
	enableMocks()
	defer disableMocks()
	calls := recordingExec(t)
	plain := plainBinary(t, filepath.Join(t.TempDir(), "bin"), "codex")
	items := []*model.Item{
		nil,
		{Name: "Codex", Category: model.CatAgent, PackageID: "@openai/codex"},
		{Name: "Grok", Category: model.CatAgent},
		{Name: "Codex", Category: model.CatAgent, PackageID: "@openai/codex"},
	}
	trusted := npmTrustedAgentItems(context.Background(), items, map[string]string{"Codex": plain})
	if len(trusted) != 0 || items[1].Prefix != "" || items[3].Prefix != "" {
		t.Fatalf("nothing may be trusted or annotated: %v %+v", trusted, items[1])
	}
	if len(*calls) != 0 {
		t.Fatalf("no probe may run without an npm-managed binary: %v", *calls)
	}
}

func TestResolveAgentName(t *testing.T) {
	for _, tc := range []struct{ raw, want string }{
		{"codex", "Codex"},
		{"  CODEX ", "Codex"},
		{"claude code", "Claude Code"},
		{"Pi", "pi"},
		{"qwen code", "Qwen Code"},
	} {
		got, err := ResolveAgentName(tc.raw)
		if err != nil || got != tc.want {
			t.Errorf("ResolveAgentName(%q) = %q, %v; want %q", tc.raw, got, err, tc.want)
		}
	}
	for _, raw := range []string{"", "   ", "cod", "claude", "kpi", "@openai/codex"} {
		got, err := ResolveAgentName(raw)
		if !errors.Is(err, ErrUnknownAgent) || got != "" {
			t.Errorf("ResolveAgentName(%q) = %q, %v; want ErrUnknownAgent", raw, got, err)
		}
	}
	if names := AgentCatalogNames(); len(names) == 0 || !sortStringsAreSorted(names) {
		t.Fatalf("AgentCatalogNames() = %v, want the sorted catalog", names)
	}
}

func sortStringsAreSorted(names []string) bool {
	for i := 1; i < len(names); i++ {
		if names[i-1] >= names[i] {
			return false
		}
	}
	return true
}

func TestAgentNpmInstallTarget(t *testing.T) {
	for _, name := range []string{"Codex", "Copilot CLI", "pi", "Qwen Code", "Crush"} {
		pkg, ok := AgentNpmInstallTarget(name)
		if !ok || pkg == "" {
			t.Errorf("%s: want the generic npm install channel, got %q %v", name, pkg, ok)
		}
	}
	// An agent with an updater of its own is updated by that updater, never
	// by a generic npm install — and a manual agent by nobody.
	for _, name := range []string{"Claude Code", "OpenCode", "Grok", "Agy", "MimoCode", "Gemini CLI", "Cursor", "no-such"} {
		if pkg, ok := AgentNpmInstallTarget(name); ok {
			t.Errorf("%s: must not be an npm-install target, got %q", name, pkg)
		}
	}
	if AgentBinary("Codex") != "codex" || AgentBinary("no-such") != "" {
		t.Fatal("AgentBinary must map catalog name to binary")
	}
}
