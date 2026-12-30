package scanner

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lgldsilva/updash/internal/model"
)

// shadowExecErr is the strict-mock failure for any command the shadow tests
// did not expect, mirroring mock_test.go's discipline.
func shadowExecErr(name string, args []string) error {
	return fmt.Errorf("unmocked command: %s %v: %w", name, args, exec.ErrNotFound)
}

// shadowLayout builds a temp OpenCode install layout: binDir/opencode (the
// PATH entry) and home/.opencode/bin/opencode (the canonical curl-installer
// file), each a #!/bin/sh script echoing the given version line. Either
// version may be "" to skip creating that file (a missing canonical file).
func shadowLayout(t *testing.T, entryVersion, canonicalVersion string) (entry, canonical string) {
	t.Helper()
	binDir := t.TempDir()
	home := t.TempDir()
	entry = filepath.Join(binDir, binOpenCode)
	canonical = filepath.Join(home, ".opencode", "bin", "opencode")
	if entryVersion != "" {
		writeShadowScript(t, entry, entryVersion)
	}
	if canonicalVersion != "" {
		writeShadowScript(t, canonical, canonicalVersion)
	}
	return entry, canonical
}

func writeShadowScript(t *testing.T, path, versionLine string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\n"
	if versionLine != "" {
		script += "echo " + versionLine + "\n"
	}
	if err := os.WriteFile(path, []byte(script), 0o750); err != nil {
		t.Fatal(err)
	}
}

// shadowCanonicalProbeErr, when set, makes the canonical --version probe
// fail with that error instead of answering canonicalVersion — for tests
// that need a failing canonical (the recorder still counts the call).
// Always nil outside a test that sets it (reset by shadowSeams' cleanup).
var shadowCanonicalProbeErr error

// shadowSeams points the OpenCode I/O seams at a temp layout and swaps the
// exec seam for a counting strict mock that answers the canonical --version
// probe with canonicalVersion. The returned func lists every exec'd command
// ("name args"), so tests can assert the probe ran (or never ran).
func shadowSeams(t *testing.T, entry, home, canonicalVersion string) func() []string {
	t.Helper()
	var calls []string
	prevLook, prevHome, prevEval, prevStat, prevExec :=
		openCodeLookPath, openCodeUserHome, openCodeEvalSymlinks, openCodeStat, execCommand
	shadowCanonicalProbeErr = nil
	t.Cleanup(func() { shadowCanonicalProbeErr = nil })
	openCodeLookPath = func(string) (string, error) { return entry, nil }
	openCodeUserHome = func() (string, error) { return home, nil }
	openCodeEvalSymlinks = filepath.EvalSymlinks
	openCodeStat = os.Stat
	canonical := filepath.Join(home, ".opencode", "bin", "opencode")
	execCommand = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		calls = append(calls, name+" "+strings.Join(args, " "))
		// Answer the canonical probe under both spellings (Windows may pick
		// the .exe file as canonical); shadowCanonicalProbeErr injects the
		// failing-CLI shape.
		if (name == canonical || name == canonical+".exe") && strings.Join(args, " ") == flagVersion {
			if shadowCanonicalProbeErr != nil {
				return nil, shadowCanonicalProbeErr
			}
			return []byte(canonicalVersion), nil
		}
		return nil, shadowExecErr(name, args)
	}
	t.Cleanup(func() {
		openCodeLookPath, openCodeUserHome = prevLook, prevHome
		openCodeEvalSymlinks, openCodeStat, execCommand = prevEval, prevStat, prevExec
	})
	return func() []string { return append([]string(nil), calls...) }
}

func shadowItem(status model.Status, current string) *model.Item {
	return &model.Item{
		Name: "OpenCode", Category: model.CatAgent, Status: status,
		CurrentVer: current, PackageID: OpenCodePackageV1,
	}
}

func shadowLog(entry string) string {
	return "shadowed: " + entry + " (v1.19.6) on PATH hides the newer v2.4.2 at ~/.opencode/bin/opencode"
}

func TestOpenCodeShadow_NewerCanonicalGetsRow(t *testing.T) {
	entry, canonical := shadowLayout(t, "opencode 1.19.6", "opencode 2.4.2")
	// Derive the home from the canonical path: strip /.opencode/bin/opencode.
	home := filepath.Dir(filepath.Dir(filepath.Dir(canonical)))
	execCalls := shadowSeams(t, entry, home, "opencode 2.4.2")

	it := shadowItem(model.StatusOK, "1.19.6")
	applyOpenCodeShadow(t.Context(), []*model.Item{it})

	if it.Status != model.StatusInfo {
		t.Fatalf("status = %v, want info", it.Status)
	}
	if it.Log != shadowLog(entry) {
		t.Fatalf("log = %q", it.Log)
	}
	got := execCalls()
	if len(got) != 1 || !strings.HasSuffix(got[0], " --version") {
		t.Fatalf("expected exactly the canonical --version probe, got %v", got)
	}
}

func TestOpenCodeShadow_SameFileViaSymlink_NoRowNoProbe(t *testing.T) {
	// One install: the PATH entry is a symlink switch pointing at the
	// canonical file. No row and no --version exec may happen.
	entry, canonical := shadowLayout(t, "opencode 1.19.6", "opencode 2.4.2")
	home := filepath.Dir(filepath.Dir(filepath.Dir(canonical)))
	if err := os.Remove(entry); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(canonical, entry); err != nil {
		t.Fatal(err)
	}
	execCalls := shadowSeams(t, entry, home, "opencode 2.4.2")

	it := shadowItem(model.StatusOK, "1.19.6")
	applyOpenCodeShadow(t.Context(), []*model.Item{it})

	if it.Status != model.StatusOK || it.Log != "" {
		t.Fatalf("one install must stay untouched: %+v", it)
	}
	if got := execCalls(); len(got) != 0 {
		t.Fatalf("no probe expected, got %v", got)
	}
}

func TestOpenCodeShadow_OlderCanonical_NoRow(t *testing.T) {
	entry, canonical := shadowLayout(t, "opencode 1.19.6", "opencode 1.0.0")
	home := filepath.Dir(filepath.Dir(filepath.Dir(canonical)))
	execCalls := shadowSeams(t, entry, home, "opencode 1.0.0")

	it := shadowItem(model.StatusOK, "1.19.6")
	applyOpenCodeShadow(t.Context(), []*model.Item{it})

	if it.Status != model.StatusOK || it.Log != "" {
		t.Fatalf("older canonical must stay silent: %+v", it)
	}
	if got := execCalls(); len(got) != 1 {
		t.Fatalf("expected one probe (files differ), got %v", got)
	}
}

func TestOpenCodeShadow_EqualVersions_NoRow(t *testing.T) {
	entry, canonical := shadowLayout(t, "opencode 1.19.6", "opencode 1.19.6")
	home := filepath.Dir(filepath.Dir(filepath.Dir(canonical)))
	execCalls := shadowSeams(t, entry, home, "opencode 1.19.6")

	it := shadowItem(model.StatusOK, "1.19.6")
	applyOpenCodeShadow(t.Context(), []*model.Item{it})

	if it.Status != model.StatusOK || it.Log != "" {
		t.Fatalf("equal versions must stay silent: %+v", it)
	}
	if got := execCalls(); len(got) != 1 {
		t.Fatalf("expected one probe (files differ), got %v", got)
	}
}

func TestOpenCodeShadow_UnknownVersions_NoRow(t *testing.T) {
	for _, tc := range []struct{ entryVersion, canonicalVersion string }{
		{"opencode what?", "opencode 2.4.2"},   // unknown on the item side
		{"opencode 1.19.6", "opencode banana"}, // unknown on the canonical side
	} {
		t.Run(tc.canonicalVersion+" vs "+tc.entryVersion, func(t *testing.T) {
			entry, canonical := shadowLayout(t, tc.entryVersion, tc.canonicalVersion)
			home := filepath.Dir(filepath.Dir(filepath.Dir(canonical)))
			execCalls := shadowSeams(t, entry, home, tc.canonicalVersion)

			it := shadowItem(model.StatusOK, "not-a-version")
			if tc.entryVersion == "opencode 1.19.6" {
				it = shadowItem(model.StatusOK, "1.19.6")
			}
			applyOpenCodeShadow(t.Context(), []*model.Item{it})

			if it.Status != model.StatusOK || it.Log != "" {
				t.Fatalf("unknown format on either side must stay silent: %+v", it)
			}
			if got := execCalls(); len(got) != 1 {
				t.Fatalf("expected one probe (files differ), got %v", got)
			}
		})
	}
}

func TestOpenCodeShadow_CanonicalMissing_NoRowNoProbe(t *testing.T) {
	entry, canonical := shadowLayout(t, "opencode 1.19.6", "")
	home := filepath.Dir(filepath.Dir(filepath.Dir(canonical)))
	execCalls := shadowSeams(t, entry, home, "")

	it := shadowItem(model.StatusOK, "1.19.6")
	applyOpenCodeShadow(t.Context(), []*model.Item{it})

	if it.Status != model.StatusOK || it.Log != "" {
		t.Fatalf("missing canonical file must stay silent: %+v", it)
	}
	if got := execCalls(); len(got) != 0 {
		t.Fatalf("no probe expected, got %v", got)
	}
}

func TestOpenCodeShadow_PathEntryMissing_NoRowNoProbe(t *testing.T) {
	_, canonical := shadowLayout(t, "", "opencode 2.4.2")
	home := filepath.Dir(filepath.Dir(filepath.Dir(canonical)))
	missing := filepath.Join(t.TempDir(), "opencode")
	execCalls := shadowSeams(t, missing, home, "opencode 2.4.2")

	it := shadowItem(model.StatusOK, "1.19.6")
	applyOpenCodeShadow(t.Context(), []*model.Item{it})

	if it.Status != model.StatusOK || it.Log != "" {
		t.Fatalf("missing PATH entry must stay silent: %+v", it)
	}
	if got := execCalls(); len(got) != 0 {
		t.Fatalf("no probe expected, got %v", got)
	}
}

func TestOpenCodeShadow_WinningStatusesUntouchedUnprobed(t *testing.T) {
	entry, canonical := shadowLayout(t, "opencode 1.19.6", "opencode 2.4.2")
	home := filepath.Dir(filepath.Dir(filepath.Dir(canonical)))
	execCalls := shadowSeams(t, entry, home, "opencode 2.4.2")

	for _, tc := range []struct {
		status model.Status
		want   model.Status
	}{

		{model.StatusError, model.StatusError},
		{model.StatusUnverified, model.StatusUnverified},
	} {
		it := shadowItem(tc.status, "1.19.6")
		applyOpenCodeShadow(t.Context(), []*model.Item{it})
		if it.Status != tc.want || it.Log != "" {
			t.Fatalf("status %v must win untouched, got %+v", tc.status, it)
		}
	}
	if got := execCalls(); len(got) != 0 {
		t.Fatalf("winning statuses must never be probed, got %v", got)
	}
}

func TestOpenCodeShadow_NoOpenCodeItemIsNoop(t *testing.T) {
	entry, canonical := shadowLayout(t, "opencode 1.19.6", "opencode 2.4.2")
	home := filepath.Dir(filepath.Dir(filepath.Dir(canonical)))
	execCalls := shadowSeams(t, entry, home, "opencode 2.4.2")

	other := shadowItem(model.StatusOK, "1.19.6")
	other.Name = "Claude Code"
	applyOpenCodeShadow(t.Context(), []*model.Item{other, nil})

	if other.Status != model.StatusOK {
		t.Fatalf("other agents untouched: %+v", other)
	}
	if got := execCalls(); len(got) != 0 {
		t.Fatalf("no probe expected, got %v", got)
	}
}

// The post-pass target is the catalog entry whose binary is opencode, not a
// literal display name: the item name is taken from the catalog here, so a
// catalog rename cannot silently disable the pass (and this test keeps
// passing).
func TestOpenCodeShadow_TargetFollowsCatalogEntry(t *testing.T) {
	var catalogName string
	for _, a := range agentCatalog() {
		if a.binary == binOpenCode {
			catalogName = a.name
		}
	}
	if catalogName == "" {
		t.Fatal("no catalog entry with the opencode binary")
	}

	entry, canonical := shadowLayout(t, "opencode 1.19.6", "opencode 2.4.2")
	home := filepath.Dir(filepath.Dir(filepath.Dir(canonical)))
	execCalls := shadowSeams(t, entry, home, "opencode 2.4.2")

	it := shadowItem(model.StatusOK, "1.19.6")
	it.Name = catalogName
	applyOpenCodeShadow(t.Context(), []*model.Item{it})

	if it.Status != model.StatusInfo || it.Log != shadowLog(entry) {
		t.Fatalf("the catalog item must still be shadowed: %+v", it)
	}
	if got := execCalls(); len(got) != 1 {
		t.Fatalf("expected one probe, got %v", got)
	}
}

// onWindows swaps the GOOS seam for windows for one test.
func onWindows(t *testing.T) {
	t.Helper()
	orig := runtimeGOOS
	runtimeGOOS = "windows"
	t.Cleanup(func() { runtimeGOOS = orig })
}

// On Windows the canonical file may be spelled opencode.exe: the probe must
// target the first spelling that exists, and the row wording stays the same.
func TestOpenCodeShadow_WindowsCanonicalExe(t *testing.T) {
	entry, canonical := shadowLayout(t, "opencode 1.19.6", "opencode 2.4.2")
	home := filepath.Dir(filepath.Dir(filepath.Dir(canonical)))
	// Windows layout: only the .exe spelling exists.
	if err := os.Rename(canonical, canonical+".exe"); err != nil {
		t.Fatal(err)
	}
	execCalls := shadowSeams(t, entry, home, "opencode 2.4.2")
	onWindows(t)

	it := shadowItem(model.StatusOK, "1.19.6")
	applyOpenCodeShadow(t.Context(), []*model.Item{it})

	if it.Status != model.StatusInfo || it.Log != shadowLog(entry) {
		t.Fatalf("the .exe canonical must still shadow: %+v", it)
	}
	calls := execCalls()
	if len(calls) != 1 || !strings.HasSuffix(calls[0], canonical+".exe --version") {
		t.Fatalf("the probe must target the .exe file, got %v", calls)
	}
}

// With both spellings present, the plain opencode file wins (mirrors
// OpenCodeCanonicalCurl, which accepts both and lets the installer decide).
func TestOpenCodeShadow_WindowsPlainFileWins(t *testing.T) {
	entry, canonical := shadowLayout(t, "opencode 1.19.6", "opencode 1.0.0")
	home := filepath.Dir(filepath.Dir(filepath.Dir(canonical)))
	// A stale .exe next to a present plain file: the plain one is canonical.
	if err := os.WriteFile(canonical+".exe", []byte("#!/bin/sh\n"), 0o750); err != nil {
		t.Fatal(err)
	}
	execCalls := shadowSeams(t, entry, home, "opencode 1.0.0")
	onWindows(t)

	it := shadowItem(model.StatusOK, "1.19.6")
	applyOpenCodeShadow(t.Context(), []*model.Item{it})

	if it.Status != model.StatusOK || it.Log != "" {
		t.Fatalf("the plain file (older) must win and stay silent: %+v", it)
	}
	calls := execCalls()
	if len(calls) != 1 || !strings.HasSuffix(calls[0], canonical+" --version") {
		t.Fatalf("the probe must target the plain file, got %v", calls)
	}
}

// A canonical that fails to start (non-zero exit, even with version-shaped
// stderr) is "unknown": no row. The classification must use the rc-0-only
// probe, not the lenient catalog probe that accepts version-shaped stderr.
func TestOpenCodeShadow_CanonicalFailsToStart_NoRow(t *testing.T) {
	entry, canonical := shadowLayout(t, "opencode 1.19.6", "opencode 2.4.2")
	home := filepath.Dir(filepath.Dir(filepath.Dir(canonical)))
	execCalls := shadowSeams(t, entry, home, "opencode 2.4.2")
	// The canonical probe exits 3 with the version on stderr — the shape
	// probeAgentVersionOK would wrongly accept.
	shadowCanonicalProbeErr = exitErrorWithStderr(t, "opencode 2.4.2")

	it := shadowItem(model.StatusOK, "1.19.6")
	applyOpenCodeShadow(t.Context(), []*model.Item{it})

	if it.Status != model.StatusOK || it.Log != "" {
		t.Fatalf("a canonical that fails to start must stay silent: %+v", it)
	}
	if got := execCalls(); len(got) != 1 {
		t.Fatalf("expected one probe (files differ), got %v", got)
	}
}

// exitErrorWithStderr builds a real *exec.ExitError carrying the given
// stderr, the shape a failing CLI produces under execCommandBudget.
func exitErrorWithStderr(t *testing.T, stderr string) error {
	t.Helper()
	cmd := exec.Command("/bin/sh", "-c", "printf '%s' '"+stderr+"' >&2; exit 3")
	_, err := cmd.Output()
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		t.Fatalf("expected an ExitError, got %v", err)
	}
	return exitErr
}

// Scan-level pin of the post-pass position: applyOpenCodeShadow runs last
// in AgentSource.Scan, after the registry pass — that pass turns a
// StatusInfo item back to OK when latest == current, and the shadow row
// must survive it. Everything runs on seams; the PATH fixture file is only
// there for the real exec.LookPath (the exec mock answers the probes).
func TestAgentScan_shadowPostPassSurvivesRegistryOK(t *testing.T) {
	binDir := t.TempDir()
	entry := filepath.Join(binDir, binOpenCode)
	// A real executable file so exec.LookPath finds it; the exec mock, not
	// this file, answers the probes.
	writeShadowScript(t, entry, "")

	// The fake install: the canonical file is newer than the PATH entry.
	// npm view answers latest == current, so the registry pass upgrades the
	// probe-only Info to OK before the shadow post-pass runs.
	entryVersion, canonicalVersion := "opencode 1.19.6", "opencode 2.4.2"
	setMock(binOpenCode, []string{flagVersion}, entryVersion+"\n", nil)
	setMock(binNpm, []string{"ls", flagGlobal, flagJSON, "--depth=0"}, "", errors.New("npm ls failed"))
	setMock(binNpm, []string{"view", OpenCodePackageV1, "version"}, parseAgentVersion(entryVersion)+"\n", nil)

	_, canonical := shadowLayout(t, entryVersion, canonicalVersion)
	home := filepath.Dir(filepath.Dir(filepath.Dir(canonical)))
	execCalls := shadowSeams(t, entry, home, canonicalVersion)
	// The strict shadow mock refuses the PATH entry's own probe and the npm
	// calls; delegate those to the shared mock and keep the canonical probe
	// recorded.
	base := execCommand
	execCommand = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		if name == binNpm || (name == binOpenCode && len(args) == 1 && args[0] == flagVersion) {
			return mockExecCommand(ctx, name, args...)
		}
		return base(ctx, name, args...)
	}
	t.Setenv("PATH", binDir)

	items, err := (&AgentSource{}).Scan(t.Context(), model.PlatformInfo{HasNpm: true})
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("expected exactly the OpenCode item, got %+v", items)
	}
	it := items[0]
	// The registry answered latest == current, so the registry pass turns
	// the probe-only Info into OK; the shadow post-pass must still win.
	if it.Status != model.StatusInfo {
		t.Fatalf("status = %v, want info (the shadow post-pass must run last)", it.Status)
	}
	if it.Log != shadowLog(entry) {
		t.Fatalf("log = %q, want the shadow row", it.Log)
	}
	calls := execCalls()
	if len(calls) != 1 || !strings.HasSuffix(calls[0], " --version") {
		t.Fatalf("expected exactly the canonical probe, got %v", calls)
	}
}

// The hard-link layout: EvalSymlinks strings differ but os.SameFile is
// true, so it is one install — no row, no probe.
func TestOpenCodeShadow_HardLinkIsSameInstall(t *testing.T) {
	entry, canonical := shadowLayout(t, "opencode 1.19.6", "opencode 2.4.2")
	home := filepath.Dir(filepath.Dir(filepath.Dir(canonical)))
	if err := os.Remove(entry); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(canonical, entry); err != nil {
		t.Skipf("hard links unavailable: %v", err)
	}
	// Sanity: the pre-condition this test pins (strings differ, inode equal).
	resEntry, err1 := filepath.EvalSymlinks(entry)
	resCanonical, err2 := filepath.EvalSymlinks(canonical)
	if err1 != nil || err2 != nil || resEntry == resCanonical {
		t.Fatalf("fixture precondition: resolved paths must differ, got %q vs %q", resEntry, resCanonical)
	}
	stEntry, statEntry := os.Stat(entry)
	stCanonical, statCanonical := os.Stat(canonical)
	if statEntry != nil || statCanonical != nil || !os.SameFile(stEntry, stCanonical) {
		t.Fatal("fixture precondition: hard link must stat as the same file")
	}

	execCalls := shadowSeams(t, entry, home, "opencode 2.4.2")

	it := shadowItem(model.StatusOK, "1.19.6")
	applyOpenCodeShadow(t.Context(), []*model.Item{it})

	if it.Status != model.StatusOK || it.Log != "" {
		t.Fatalf("a hard link is one install and must stay silent: %+v", it)
	}
	if got := execCalls(); len(got) != 0 {
		t.Fatalf("no probe expected, got %v", got)
	}
}

func TestOutdatedOpenCodeShadow(t *testing.T) {
	entry, canonical := shadowLayout(t, "1.19.6", "2.4.2")
	shadowSeams(t, entry, filepath.Dir(filepath.Dir(filepath.Dir(canonical))), "2.4.2")
	it := shadowItem(model.StatusOutdated, "1.19.6")
	applyOpenCodeShadow(t.Context(), []*model.Item{it})
	if it.Status != model.StatusUnverified || !strings.Contains(it.Error, "shadowed:") {
		t.Fatalf("unsafe update target: %+v", it)
	}
}
