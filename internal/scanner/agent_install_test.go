package scanner

import (
	"context"
	"errors"
	"os"
	"os/exec"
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
	if err := os.WriteFile(filepath.Join(prefix, "lib/node_modules", pkg, "package.json"), []byte(`{"name":"`+pkg+`"}`), 0600); err != nil {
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
	if !sameDir(it.AgentInstall.Prefix, legacy) {
		t.Fatalf("Prefix = %q, want the legacy prefix %q", it.AgentInstall.Prefix, legacy)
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
	if it.Status != model.StatusUnverified || it.AvailableVer != "1.3.0" || !strings.Contains(it.Error, "not managed by npm") {
		t.Fatalf("a non-npm copy must be judged by the registry: %+v", it)
	}
	if it.AgentInstall.Prefix != "" {
		t.Fatalf("a non-npm binary has no prefix to record: %q", it.AgentInstall.Prefix)
	}
	if containsCall(*calls, "npm config get prefix") {
		t.Fatalf("no binary is npm-managed: the active prefix must not be probed:\n%s", strings.Join(*calls, "\n"))
	}
}

// Regression: the copy in the active prefix keeps the cheap path — npm's
// silence after a successful `npm outdated` is the evidence, the registry is
// not asked, and the owning prefix is retained for execution.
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
	if it.Status != model.StatusOK || it.AgentInstall.Method != model.AgentInstallNpmActive || !sameDir(it.AgentInstall.Prefix, active) {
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
	prefix := t.TempDir()
	path := npmLinkedBinary(t, prefix, "@openai/codex", "codex")
	t.Setenv("PATH", filepath.Dir(path))
	it := &model.Item{Name: "Codex", PackageID: "@openai/codex"}
	inst := AgentInstallOf(it)
	if inst.Method != model.AgentInstallNpmOther || inst.BinPath != path || inst.Resolved == path || !sameDir(inst.Prefix, prefix) {
		t.Fatalf("npm link: %+v", inst)
	}
	it.PackageID = "@other/codex"
	if got := AgentInstallOf(it); got.Method != model.AgentInstallOther || got.Prefix != "" {
		t.Fatalf("wrong package: %+v", got)
	}
	if got := AgentInstallOf(&model.Item{Name: "Grok"}); got.Method != model.AgentInstallUnknown {
		t.Fatalf("missing: %+v", got)
	}
	if err := os.Remove(filepath.Join(prefix, "lib/node_modules/@openai/codex/package.json")); err != nil {
		t.Fatal(err)
	}
	it.PackageID = "@openai/codex"
	if got := AgentInstallOf(it); got.Prefix != "" {
		t.Fatalf("missing manifest: %+v", got)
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

func TestAgentScanInventoryMissingUsesRegistry(t *testing.T) {
	enableMocks()
	defer disableMocks()
	active := t.TempDir()
	t.Setenv("PATH", filepath.Dir(npmLinkedBinary(t, active, "@openai/codex", "codex")))
	setMock("codex", []string{flagVersion}, "1.2.0", nil)
	setMock("npm", []string{"config", "get", "prefix"}, active, nil)
	setMock("npm", []string{"ls", "-g", "--json", "--depth=0"}, "", errors.New("unavailable"))
	setMock("npm", []string{"view", "@openai/codex", "version"}, "1.3.0", nil)
	if it := codexScanItem(t, model.PlatformInfo{HasNpm: true}); it.Status != model.StatusOutdated || it.AvailableVer != "1.3.0" {
		t.Fatalf("missing fallback: %+v", it)
	}
}

func TestAgentInstallRejectsForeignLayouts(t *testing.T) {
	for _, dir := range []string{"project/node_modules", ".bun/install/global/node_modules", "pnpm/global/lib/node_modules", ".volta/tools/lib/node_modules", "lib/node_modules"} {
		path := plainBinary(t, filepath.Join(t.TempDir(), dir, "@openai", "codex", "bin"), "codex")
		manifest := filepath.Join(filepath.Dir(filepath.Dir(path)), "package.json")
		name := "@openai/codex"
		if dir == "lib/node_modules" {
			name = "other"
		}
		if err := os.WriteFile(manifest, []byte(`{"name":"`+name+`"}`), 0600); err != nil {
			t.Fatal(err)
		}
		if got := IdentifyAgentInstall(&model.Item{Name: "Codex", PackageID: "@openai/codex"}, path); got.Prefix != "" {
			t.Errorf("unsafe %s: %+v", dir, got)
		}
	}
}

func TestWindowsNpmLauncher(t *testing.T) {
	old := runtimeGOOS
	runtimeGOOS = "windows"
	t.Cleanup(func() { runtimeGOOS = old })
	prefix := realDir(t, t.TempDir())
	path := filepath.Join(prefix, "codex.cmd")
	pkg := filepath.Join(prefix, "node_modules", "@openai", "codex")
	if err := os.MkdirAll(filepath.Join(pkg, "bin"), 0750); err != nil {
		t.Fatal(err)
	}
	write := func(file, body string) {
		t.Helper()
		if err := os.WriteFile(file, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(path, `@"%dp0%\node.exe" "%dp0%\node_modules\@openai\codex\bin\codex.js" %*`)
	write(filepath.Join(pkg, "bin", "codex.js"), "// stub")
	write(filepath.Join(pkg, "package.json"), `{"name":"@openai/codex"}`)
	if got := IdentifyAgentInstall(&model.Item{Name: "Codex", PackageID: "@openai/codex"}, path); got.Prefix != prefix {
		t.Fatalf("npm .cmd not recognized: %+v", got)
	}
	write(path, `endLocal & goto #_undefined_# 2>NUL || title %COMSPEC% & "%_prog%"  "%dp0%\node_modules\@openai\codex\bin\codex.js" %*`+"\r\n")
	if got, _ := windowsNpmPrefix(path, "@openai/codex"); got != prefix {
		t.Fatalf("npm cmd-shim prefix = %q", got)
	}
	item := &model.Item{Name: "Codex", PackageID: "@openai/codex"}
	before := IdentifyAgentInstall(item, path)
	write(filepath.Join(pkg, "bin", "other.js"), "// second target")
	write(path, `@"%dp0%\node.exe" "%dp0%\node_modules\@openai\codex\bin\other.js" %*`)
	if SameAgentInstall(before, IdentifyAgentInstall(item, path)) {
		t.Error("changed .cmd target considered the original launch script")
	}
	nested := filepath.Join(pkg, "node_modules", "other")
	if err := os.MkdirAll(nested, 0750); err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(nested, "bin.js"), "// nested dependency")
	for _, body := range []string{
		`@"%dp0%\node.exe" "%dp0%\node_modules\@openai\codex\node_modules\other\bin.js" %*`,
		`@"other.exe" %*`,
		`REM "%dp0%\node_modules\@openai\codex\bin\codex.js"
 @"other.exe" %*`,
		`@"%dp0%\node.exe" "%dp0%\node_modules\@openai\codex\bin" %*`,
	} {
		write(path, body)
		if got := IdentifyAgentInstall(&model.Item{Name: "Codex", PackageID: "@openai/codex"}, path); got.Prefix != "" {
			t.Errorf("unrelated launcher accepted: %+v", got)
		}
	}
}

func TestAgentVersionRequiresReadableVersion(t *testing.T) {
	enableMocks()
	defer disableMocks()
	def, _ := lookupAgentDef("Codex")
	for _, tc := range []struct {
		out string
		err error
		ok  bool
	}{
		{"", &exec.ExitError{Stderr: []byte("native binary not installed")}, false},
		{"unavailable", nil, false},
		{"", &exec.ExitError{Stderr: []byte("codex 1.2.3")}, true},
	} {
		setMock("codex", []string{flagVersion}, tc.out, tc.err)
		it := probeAgentItem(t.Context(), model.PlatformInfo{}, def)
		ApplyAgentOutdated(it, "1.3.0")
		if (it.Status == model.StatusOutdated) != tc.ok {
			t.Errorf("bad version accepted or valid version refused: %+v", it)
		}
	}
}

func TestNpmErrorCannotConfirmAgent(t *testing.T) {
	enableMocks()
	defer disableMocks()
	exit1 := exitStatusErr(t, "1")
	for _, tc := range []struct {
		body string
		err  error
	}{
		{`{"error":{"code":"EAI_AGAIN"}}`, nil}, {"null", nil}, {"{}", exit1},
		{`{"@github/copilot":{"latest":"unknown"}}`, exit1},
		{`{"@github/copilot":{"latest":"1.0.99"}}`, exitStatusErr(t, "2")},
	} {
		setMock("npm", []string{"outdated", "-g", "--json", "@github/copilot"}, tc.body, tc.err)
		it := copilotInfoItem()
		resolveAgentFreshness(t.Context(), []*model.Item{it}, agentCatalog(), map[string]string{it.PackageID: it.CurrentVer})
		if it.Status != model.StatusUnverified {
			t.Errorf("%s => %+v", tc.body, it)
		}
	}
}

func TestAgentScanUnavailableFreshnessExplained(t *testing.T) {
	enableMocks()
	defer disableMocks()
	setMock("npm", []string{"view", "@openai/codex", "version"}, "", errors.New("no registry"))
	t.Setenv("PATH", filepath.Dir(npmLinkedBinary(t, t.TempDir(), "@openai/codex", "codex")))
	setMock("codex", []string{flagVersion}, "1.2.0", nil)
	for _, available := range []bool{false, true} {
		it := codexScanItem(t, model.PlatformInfo{HasNpm: available})
		if it.Status != model.StatusUnverified || it.Error == "" {
			t.Errorf("npm=%t: missing reason %+v", available, it)
		}
	}
}
