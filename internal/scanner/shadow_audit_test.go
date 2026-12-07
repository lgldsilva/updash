package scanner

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lgldsilva/updash/internal/model"
)

// --- fixtures ---------------------------------------------------------------

// shadowFixture builds a fake system under t.TempDir(): refDir plays
// /usr/bin (through the shadowAuditSystemBin seam), shimDir and lateDir are
// PATH entries that precede it. The real /usr/bin is never touched.
func shadowFixture(t *testing.T) (refDir, shimDir, lateDir string) {
	t.Helper()
	root := t.TempDir()
	refDir = filepath.Join(root, "usr-bin")
	shimDir = filepath.Join(root, "shim")
	lateDir = filepath.Join(root, "late")
	for _, dir := range []string{refDir, shimDir, lateDir} {
		if err := os.MkdirAll(dir, 0o750); err != nil {
			t.Fatal(err)
		}
	}
	withShadowRefBin(t, refDir)
	return refDir, shimDir, lateDir
}

// withShadowRefBin points the audit's reference dir at a fixture and
// restores the real /usr/bin default when the test ends.
func withShadowRefBin(t *testing.T, dir string) {
	t.Helper()
	orig := shadowAuditSystemBin
	shadowAuditSystemBin = dir
	t.Cleanup(func() { shadowAuditSystemBin = orig })
}

func shadowWriteFile(t *testing.T, path string, exec bool) {
	t.Helper()
	mode := os.FileMode(0o644)
	if exec {
		mode = 0o755
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 0\n"), mode); err != nil {
		t.Fatal(err)
	}
}

// withShadowExec swaps execCommandEnv for a recording closure. It answers
// `pacman -Qo` from ownedPaths (path -> "pkg version") and records every
// call; the returned slice holds one entry per call.
func withShadowExec(t *testing.T, owned map[string][2]string) *[]shadowExecCall {
	t.Helper()
	var calls []shadowExecCall
	orig := execCommandEnv
	execCommandEnv = func(_ context.Context, env []string, name string, args ...string) ([]byte, error) {
		calls = append(calls, shadowExecCall{name: name, args: args, env: env})
		if name != binPacman || len(args) < 2 || args[0] != "-Qo" || args[1] != "--" {
			return nil, fmt.Errorf("unexpected command: %s %v", name, args)
		}
		var b strings.Builder
		unowned := false
		for _, path := range args[2:] {
			owner, ok := owned[path]
			if !ok {
				unowned = true
				continue
			}
			fmt.Fprintf(&b, "%s is owned by %s %s\n", path, owner[0], owner[1])
		}
		if unowned {
			return []byte(b.String()), errors.New("exit status 1")
		}
		return []byte(b.String()), nil
	}
	t.Cleanup(func() { execCommandEnv = orig })
	return &calls
}

type shadowExecCall struct {
	name string
	args []string
	env  []string
}

// withShadowExecRealpath is withShadowExec with pacman's realpath behaviour:
// the owned line for a queried path is printed under the queried path's
// canonical form (EvalSymlinks), exactly like the real pacman -Qo.
func withShadowExecRealpath(t *testing.T, owned map[string][2]string) *[]shadowExecCall {
	t.Helper()
	var calls []shadowExecCall
	orig := execCommandEnv
	execCommandEnv = func(_ context.Context, env []string, name string, args ...string) ([]byte, error) {
		calls = append(calls, shadowExecCall{name: name, args: args, env: env})
		if name != binPacman || len(args) < 3 || args[0] != "-Qo" || args[1] != "--" {
			return nil, fmt.Errorf("unexpected command: %s %v", name, args)
		}
		var b strings.Builder
		unowned := false
		for _, path := range args[2:] {
			key := path
			if real, err := filepath.EvalSymlinks(path); err == nil {
				key = real
			}
			owner, ok := owned[key]
			if !ok {
				unowned = true
				continue
			}
			fmt.Fprintf(&b, "%s is owned by %s %s\n", key, owner[0], owner[1])
		}
		if unowned {
			return []byte(b.String()), errors.New("exit status 1")
		}
		return []byte(b.String()), nil
	}
	t.Cleanup(func() { execCommandEnv = orig })
	return &calls
}

func assertLCallC(t *testing.T, env []string) {
	t.Helper()
	for _, kv := range env {
		if kv == "LC_ALL=C" {
			return
		}
	}
	t.Fatalf("pacman -Qo must run with LC_ALL=C, env: %v", env)
}

// --- env switch -------------------------------------------------------------

// The audit is opt-in (default off): only 1|true|on|yes enables it, matching
// the positive-switch precedent DevProjectsCleanEnabled (case-insensitive).
func TestShadowAuditEnabled(t *testing.T) {
	cases := []struct {
		env  string
		want bool
	}{
		{"", false},
		{"0", false},
		{"off", false},
		{"false", false},
		{"no", false},
		{"garbage", false},
		{"1", true},
		{"true", true},
		{"on", true},
		{"yes", true},
		{"TRUE", true},
		{"Yes", true},
	}
	for _, tc := range cases {
		t.Run(fmt.Sprintf("env=%q", tc.env), func(t *testing.T) {
			if tc.env == "" {
				t.Setenv(envShadowAudit, "")
			} else {
				t.Setenv(envShadowAudit, tc.env)
			}
			if got := shadowAuditEnabled(); got != tc.want {
				t.Errorf("shadowAuditEnabled(%q) = %v, want %v", tc.env, got, tc.want)
			}
		})
	}
}

// --- PATH ordering ----------------------------------------------------------

func TestShadowAuditDirs(t *testing.T) {
	refDir, _, _ := shadowFixture(t)
	clean := func(paths ...string) string { return strings.Join(paths, string(os.PathListSeparator)) }

	t.Run("only dirs before the reference dir, in PATH order", func(t *testing.T) {
		a := filepath.Join(filepath.Dir(refDir), "a")
		b := filepath.Join(filepath.Dir(refDir), "b") + string(filepath.Separator)
		after := filepath.Join(filepath.Dir(refDir), "after")
		t.Setenv("PATH", clean(a, b, refDir, after))
		got := shadowAuditDirs()
		if len(got) != 2 || got[0] != a || got[1] != filepath.Clean(b) {
			t.Fatalf("shadowAuditDirs() = %v, want [%s %s]", got, a, filepath.Clean(b))
		}
	})

	t.Run("reference dir absent from PATH", func(t *testing.T) {
		t.Setenv("PATH", clean("/x", "/y"))
		if got := shadowAuditDirs(); len(got) != 0 {
			t.Fatalf("expected no audit without /usr/bin on PATH, got %v", got)
		}
	})

	t.Run("reference dir first", func(t *testing.T) {
		t.Setenv("PATH", clean(refDir, "/x"))
		if got := shadowAuditDirs(); len(got) != 0 {
			t.Fatalf("expected no audit when /usr/bin is first, got %v", got)
		}
	})

	t.Run("empty PATH", func(t *testing.T) {
		t.Setenv("PATH", "")
		if got := shadowAuditDirs(); len(got) != 0 {
			t.Fatalf("expected no audit on empty PATH, got %v", got)
		}
	})

	// Relative PATH entries are not made absolute: pacman -Qo on a
	// cwd-relative path would query whatever the run's cwd happens to be,
	// so the audit simply skips them.
	t.Run("relative entries skipped", func(t *testing.T) {
		abs := filepath.Join(filepath.Dir(refDir), "abs")
		t.Setenv("PATH", clean(".", "bin", "../rel", abs, refDir))
		got := shadowAuditDirs()
		if len(got) != 1 || got[0] != abs {
			t.Fatalf("shadowAuditDirs() = %v, want [%s] (relative entries skipped)", got, abs)
		}
	})

	t.Run("all relative before the reference dir", func(t *testing.T) {
		t.Setenv("PATH", clean(".", "bin", refDir))
		if got := shadowAuditDirs(); len(got) != 0 {
			t.Fatalf("relative entries must be skipped, got %v", got)
		}
	})
}

// --- candidate selection ----------------------------------------------------

func TestShadowAuditCandidates(t *testing.T) {
	refDir, shimDir, lateDir := shadowFixture(t)

	shadowWriteFile(t, filepath.Join(refDir, "toolA"), true)
	shadowWriteFile(t, filepath.Join(refDir, "toolB"), true)
	shadowWriteFile(t, filepath.Join(refDir, "toolC"), true)
	shadowWriteFile(t, filepath.Join(refDir, "toolD"), true)
	shadowWriteFile(t, filepath.Join(refDir, "toolE"), true)
	shadowWriteFile(t, filepath.Join(refDir, "toolG"), true)
	shadowWriteFile(t, filepath.Join(refDir, "nestedtool"), true)
	if err := os.MkdirAll(filepath.Join(refDir, "sub"), 0o750); err != nil {
		t.Fatal(err)
	}
	shadowWriteFile(t, filepath.Join(refDir, "sub", "deeper"), true)

	// toolA: a regular executable shadowing the managed binary.
	shadowWriteFile(t, filepath.Join(shimDir, "toolA"), true)
	// toolB: a symlink pointing at the managed binary — one install, no audit.
	if err := os.Symlink(filepath.Join(refDir, "toolB"), filepath.Join(shimDir, "toolB")); err != nil {
		t.Fatal(err)
	}
	// toolC: a regular file without the exec bit — not a runnable shadow.
	shadowWriteFile(t, filepath.Join(shimDir, "toolC"), false)
	// toolD: a directory, never a candidate (no recursion, not a file).
	if err := os.MkdirAll(filepath.Join(shimDir, "toolD"), 0o750); err != nil {
		t.Fatal(err)
	}
	// toolE: a symlink to a different existing file — a real shadow.
	shadowWriteFile(t, filepath.Join(refDir, "other"), true)
	if err := os.Symlink(filepath.Join(refDir, "other"), filepath.Join(shimDir, "toolE")); err != nil {
		t.Fatal(err)
	}
	// toolF: a symlink whose target is a non-executable file — it cannot
	// shadow anything through execve, so it must be dropped without a
	// pacman -Qo call or a row (P4bR1-01).
	shadowWriteFile(t, filepath.Join(refDir, "toolF"), true)
	shadowWriteFile(t, filepath.Join(refDir, "other-noexec"), false)
	if err := os.Symlink(filepath.Join(refDir, "other-noexec"), filepath.Join(shimDir, "toolF")); err != nil {
		t.Fatal(err)
	}
	// toolH: a symlink whose target is a directory — likewise dropped.
	shadowWriteFile(t, filepath.Join(refDir, "toolH"), true)
	if err := os.Symlink(filepath.Join(refDir, "sub"), filepath.Join(shimDir, "toolH")); err != nil {
		t.Fatal(err)
	}
	// noTool: no /usr/bin counterpart — ignored.
	shadowWriteFile(t, filepath.Join(shimDir, "noTool"), true)
	// A tool only nested one level deep is not listed (no recursion).
	if err := os.MkdirAll(filepath.Join(shimDir, "sub"), 0o750); err != nil {
		t.Fatal(err)
	}
	shadowWriteFile(t, filepath.Join(shimDir, "sub", "nestedtool"), true)
	// toolG appears twice before the reference dir: first same-file, then a
	// real shadow in a later dir — the real shadow must still be found.
	if err := os.Symlink(filepath.Join(refDir, "toolG"), filepath.Join(shimDir, "toolG")); err != nil {
		t.Fatal(err)
	}
	shadowWriteFile(t, filepath.Join(lateDir, "toolG"), true)
	// toolI: a hard link of the managed binary — the EvalSymlinks strings
	// differ but os.SameFile is true, so it is one install, not a shadow
	// (P4bR1-02).
	shadowWriteFile(t, filepath.Join(refDir, "toolI"), true)
	if err := os.Link(filepath.Join(refDir, "toolI"), filepath.Join(lateDir, "toolI")); err != nil {
		t.Fatal(err)
	}
	// A PATH dir that does not exist is skipped silently.
	missing := filepath.Join(filepath.Dir(refDir), "missing")

	t.Setenv("PATH", strings.Join([]string{missing, shimDir, lateDir, refDir}, string(os.PathListSeparator)))

	candidates := shadowAuditCandidates(shadowAuditDirs())
	got := make(map[string]string, len(candidates))
	for _, c := range candidates {
		got[c.name] = c.entry
	}
	if len(got) != 3 {
		t.Fatalf("expected exactly 3 candidates, got %+v", candidates)
	}
	if got["toolA"] != filepath.Join(shimDir, "toolA") {
		t.Errorf("toolA entry = %q", got["toolA"])
	}
	if got["toolE"] != filepath.Join(shimDir, "toolE") {
		t.Errorf("toolE entry = %q", got["toolE"])
	}
	if got["toolG"] != filepath.Join(lateDir, "toolG") {
		t.Errorf("toolG must come from the later dir (the shim copy is the same file), got %q", got["toolG"])
	}
}

// --- pacman -Qo parsing -----------------------------------------------------

func TestParsePacmanQo(t *testing.T) {
	out := "/usr/bin/ai-jail is owned by ai-jail-bin 3.7.1-1\n" +
		"/usr/bin/man is owned by man-db 2.13.0-1\n" +
		"garbage line\n" +
		"error: No package owns /x\n"
	owners := parsePacmanQo(out)
	if len(owners) != 2 {
		t.Fatalf("expected 2 owned paths, got %+v", owners)
	}
	if o := owners["/usr/bin/ai-jail"]; o.pkg != "ai-jail-bin" || o.version != "3.7.1-1" {
		t.Errorf("ai-jail owner = %+v", o)
	}
	if o := owners["/usr/bin/man"]; o.pkg != "man-db" || o.version != "2.13.0-1" {
		t.Errorf("man owner = %+v", o)
	}
	if got := parsePacmanQo(""); len(got) != 0 {
		t.Fatalf("empty output must parse to no owners, got %+v", got)
	}
}

// No paths means no pacman call at all.
func TestPacmanOwners_noPathsNoCall(t *testing.T) {
	calls := withShadowExec(t, nil)
	if got := pacmanOwners(context.Background(), nil); got != nil {
		t.Fatalf("no paths must mean no pacman call, got %+v", got)
	}
	if len(*calls) != 0 {
		t.Fatalf("no paths must mean no pacman call, saw %v", *calls)
	}
}

// pacman exits 1 when any queried path is unowned but still prints the owned
// lines: stdout is parsed regardless of the exit status.
func TestPacmanOwners_parsesDespiteExit1(t *testing.T) {
	owned := map[string][2]string{
		"/usr/bin/man": {"man-db", "2.13.0-1"},
	}
	calls := withShadowExec(t, owned)

	owners := pacmanOwners(context.Background(), []string{"/usr/bin/man", "/shim/man"})
	if o := owners["/usr/bin/man"]; o.pkg != "man-db" || o.version != "2.13.0-1" {
		t.Fatalf("owner not parsed despite exit 1: %+v", owners)
	}
	if _, managed := owners["/shim/man"]; managed {
		t.Fatalf("unowned path must be absent: %+v", owners)
	}
	if len(*calls) != 1 {
		t.Fatalf("expected 1 batched call, got %d", len(*calls))
	}
	call := (*calls)[0]
	if call.name != binPacman || strings.Join(call.args, " ") != "-Qo -- /usr/bin/man /shim/man" {
		t.Fatalf("wrong batched call: %s %v", call.name, call.args)
	}
	assertLCallC(t, call.env)
}

// --- the audit driver -------------------------------------------------------

// Real pacman prints the realpath of each queried path (its directory part
// canonicalised), while the owner maps are keyed by the raw query paths: a
// PATH dir reached through a symlink makes the owned line arrive under a
// key the raw entry never matches, and an owned entry would be labelled
// "(unmanaged)". The entry-ownership lookup must fall back to the
// EvalSymlinks(dir)+base key; the raw key still wins.
func TestRunShadowAudit_symlinkedPathDir(t *testing.T) {
	refDir, shimDir, _ := shadowFixture(t)
	// The PATH dir is a symlink to the real shim dir.
	linkDir := filepath.Join(filepath.Dir(refDir), "shim-link")
	if err := os.Symlink(shimDir, linkDir); err != nil {
		t.Fatal(err)
	}
	shadowWriteFile(t, filepath.Join(refDir, "tool"), true)
	shadowWriteFile(t, filepath.Join(shimDir, "tool"), true)
	// Emulate pacman: it answers each queried path with its realpath, so an
	// owned line for a queried path through the symlinked dir arrives under
	// the canonical shimDir key.
	owned := map[string][2]string{
		filepath.Join(refDir, "tool"):  {"tool-bin", "1.0-1"},
		filepath.Join(shimDir, "tool"): {"tool-managed", "2.0-1"},
	}
	calls := withShadowExecRealpath(t, owned)
	t.Setenv(envShadowAudit, "1")
	t.Setenv("PATH", linkDir+string(os.PathListSeparator)+refDir)

	rows := runShadowAudit(context.Background())
	// The PATH entry IS managed (its owner answered through the symlinked
	// dir): no row.
	if len(rows) != 0 {
		t.Fatalf("a managed entry behind a symlinked PATH dir must stay silent, got %+v", rows)
	}
	if len(*calls) != 2 {
		t.Fatalf("expected 2 pacman -Qo calls, got %d", len(*calls))
	}
}

func TestRunShadowAudit_rows(t *testing.T) {
	refDir, shimDir, _ := shadowFixture(t)
	shadowWriteFile(t, filepath.Join(refDir, "ai-jail"), true)
	shadowWriteFile(t, filepath.Join(refDir, "managed-bin"), true)
	shadowWriteFile(t, filepath.Join(shimDir, "ai-jail"), true)
	// A different file that is itself package-owned: a managed PATH entry
	// never reads as a shadow.
	shadowWriteFile(t, filepath.Join(shimDir, "managed-bin"), true)
	owned := map[string][2]string{
		filepath.Join(refDir, "ai-jail"):      {"ai-jail-bin", "3.7.1-1"},
		filepath.Join(shimDir, "managed-bin"): {"managed-bin", "1.0-1"},
	}
	calls := withShadowExec(t, owned)
	t.Setenv(envShadowAudit, "1")
	t.Setenv("PATH", shimDir+string(os.PathListSeparator)+refDir)

	rows := runShadowAudit(context.Background())
	if len(rows) != 1 {
		t.Fatalf("expected exactly 1 shadow row, got %+v", rows)
	}
	row := rows[0]
	if row.Name != "ai-jail" || row.Category != model.CatPacman || row.Status != model.StatusInfo {
		t.Fatalf("wrong row head: %+v", row)
	}
	if row.CurrentVer != "3.7.1-1" {
		t.Errorf("CurrentVer = %q, want the package version 3.7.1-1", row.CurrentVer)
	}
	wantLog := fmt.Sprintf("shadowed: %s (unmanaged) hides %s from ai-jail-bin 3.7.1-1",
		filepath.Join(shimDir, "ai-jail"), filepath.Join(refDir, "ai-jail"))
	if row.Log != wantLog {
		t.Errorf("Log = %q, want %q", row.Log, wantLog)
	}
	// At most two batched calls: the /usr/bin targets first, then the PATH
	// entries.
	if len(*calls) != 2 {
		t.Fatalf("expected exactly 2 pacman -Qo calls, got %d", len(*calls))
	}
	first, second := (*calls)[0], (*calls)[1]
	if strings.Join(first.args, " ") != "-Qo -- "+filepath.Join(refDir, "ai-jail")+" "+filepath.Join(refDir, "managed-bin") {
		t.Errorf("first call must query the targets, got %v", first.args)
	}
	assertLCallC(t, first.env)
	if strings.Join(second.args, " ") != "-Qo -- "+filepath.Join(shimDir, "ai-jail")+" "+filepath.Join(shimDir, "managed-bin") {
		t.Errorf("second call must query the entries, got %v", second.args)
	}
	assertLCallC(t, second.env)
}

func TestRunShadowAudit_disabled(t *testing.T) {
	_, shimDir, _ := shadowFixture(t)
	shadowWriteFile(t, filepath.Join(shadowAuditSystemBin, "tool"), true)
	shadowWriteFile(t, filepath.Join(shimDir, "tool"), true)
	calls := withShadowExec(t, nil)
	t.Setenv("PATH", shimDir+string(os.PathListSeparator)+shadowAuditSystemBin)

	if rows := runShadowAudit(context.Background()); rows != nil {
		t.Fatalf("default-off must produce no rows, got %+v", rows)
	}
	if len(*calls) != 0 {
		t.Fatalf("disabled audit must not call pacman, got %v", *calls)
	}
}

// Negative case for the !owned branch: an unowned /usr/bin/<name> never
// yields a row — and with the entries call evaluated lazily, no second
// pacman -Qo is spent either.
func TestRunShadowAudit_unownedTargetNoRowNoSecondCall(t *testing.T) {
	refDir, shimDir, _ := shadowFixture(t)
	shadowWriteFile(t, filepath.Join(refDir, "tool"), true)
	shadowWriteFile(t, filepath.Join(shimDir, "tool"), true)
	// No owned paths at all: the /usr/bin/tool target is unowned.
	calls := withShadowExec(t, nil)
	t.Setenv(envShadowAudit, "1")
	t.Setenv("PATH", shimDir+string(os.PathListSeparator)+refDir)

	if rows := runShadowAudit(context.Background()); len(rows) != 0 {
		t.Fatalf("an unowned target must produce no row, got %+v", rows)
	}
	if got := len(*calls); got != 1 {
		t.Fatalf("expected exactly 1 pacman -Qo call (targets only), got %d", got)
	}
	if got := (*calls)[0].args; strings.Join(got, " ") != "-Qo -- "+filepath.Join(refDir, "tool") {
		t.Fatalf("the single call must query the target, got %v", got)
	}
}

func TestRunShadowAudit_silentOnFailure(t *testing.T) {
	refDir, shimDir, _ := shadowFixture(t)
	shadowWriteFile(t, filepath.Join(refDir, "tool"), true)
	shadowWriteFile(t, filepath.Join(shimDir, "tool"), true)
	t.Setenv(envShadowAudit, "1")
	t.Setenv("PATH", shimDir+string(os.PathListSeparator)+refDir)

	t.Run("missing pacman", func(t *testing.T) {
		calls := withShadowExec(t, nil)
		orig := execCommandEnv
		execCommandEnv = func(_ context.Context, _ []string, name string, args ...string) ([]byte, error) {
			*calls = append(*calls, shadowExecCall{name: name, args: args})
			return nil, errors.New("exec: " + name + ": executable file not found")
		}
		t.Cleanup(func() { execCommandEnv = orig })

		if rows := runShadowAudit(context.Background()); len(rows) != 0 {
			t.Fatalf("a missing pacman must skip the audit silently, got %+v", rows)
		}
	})

	t.Run("no candidates", func(t *testing.T) {
		calls := withShadowExec(t, nil)
		t.Setenv("PATH", refDir)
		if rows := runShadowAudit(context.Background()); len(rows) != 0 {
			t.Fatalf("no candidates must mean no rows, got %+v", rows)
		}
		if len(*calls) != 0 {
			t.Fatalf("no candidates must mean no pacman calls, got %v", *calls)
		}
	})
}

// Untrusted strings from pacman output (<pkg>, <ver>-<rel>) must match
// ^[A-Za-z0-9._+-]+$ or the row is dropped — no control character or shell
// metacharacter reaches the terminal.
func TestRunShadowAudit_sanitisation(t *testing.T) {
	refDir, shimDir, _ := shadowFixture(t)
	shadowWriteFile(t, filepath.Join(refDir, "tool"), true)
	shadowWriteFile(t, filepath.Join(shimDir, "tool"), true)
	t.Setenv(envShadowAudit, "1")
	t.Setenv("PATH", shimDir+string(os.PathListSeparator)+refDir)

	cases := []struct {
		name  string
		pkg   string
		ver   string
		owned bool
	}{
		{"hostile pkg", "bad$(id)", "1.0-1", true},
		{"hostile version", "ok-pkg", "1.0;rm", true},
		{"backtick pkg", "bad`id`", "1.0-1", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			owned := map[string][2]string{
				filepath.Join(refDir, "tool"): {tc.pkg, tc.ver},
			}
			withShadowExec(t, owned)
			if rows := runShadowAudit(context.Background()); len(rows) != 0 {
				t.Fatalf("unsafe pacman strings must drop the row, got %+v", rows)
			}
		})
	}
}

// --- integration through combineYayScan -------------------------------------

// The shadow rows append after dedupePacmanItems and the probe/error items,
// skipping names already present — including the pacman/checkupdates probe
// items, which are themselves audit candidates in a shim dir (R5-17).
func TestCombineYayScan_shadowRowsSkipExistingNames(t *testing.T) {
	refDir, shimDir, _ := shadowFixture(t)
	// "pacman" itself is a candidate: the shim dir shadows /usr/bin/pacman.
	shadowWriteFile(t, filepath.Join(refDir, "pacman"), true)
	shadowWriteFile(t, filepath.Join(shimDir, "pacman"), true)
	// "fresh-tool" has no other row — its shadow row must survive.
	shadowWriteFile(t, filepath.Join(refDir, "fresh-tool"), true)
	shadowWriteFile(t, filepath.Join(shimDir, "fresh-tool"), true)
	// "taken-tool" is already an outdated row — its shadow row is skipped.
	shadowWriteFile(t, filepath.Join(refDir, "taken-tool"), true)
	shadowWriteFile(t, filepath.Join(shimDir, "taken-tool"), true)

	owned := map[string][2]string{
		filepath.Join(refDir, "pacman"):     {"pacman", "7.0-1"},
		filepath.Join(refDir, "fresh-tool"): {"fresh-tool-bin", "2.0-1"},
		filepath.Join(refDir, "taken-tool"): {"taken-bin", "3.0-1"},
	}
	withShadowExec(t, owned)
	t.Setenv(envShadowAudit, "1")
	t.Setenv("PATH", shimDir+string(os.PathListSeparator)+refDir)

	official := []*model.Item{{Name: "taken-tool", Category: model.CatPacman, Status: model.StatusOutdated}}
	probe := errItem(binPacman, model.CatPacman, errors.New("exit status 1"))
	items := combineYayScan(context.Background(), official, probe, []byte(""), nil, nil)

	byName := map[string]*model.Item{}
	for _, it := range items {
		if _, dup := byName[it.Name]; dup {
			t.Fatalf("duplicate item %q: %+v", it.Name, items)
		}
		byName[it.Name] = it
	}
	if len(items) != 3 {
		t.Fatalf("expected outdated + probe + fresh-tool shadow row, got %+v", items)
	}
	if it := byName["pacman"]; it != probe {
		t.Errorf("the probe item named pacman must win over the shadow row, got %+v", it)
	}
	if it := byName["taken-tool"]; it.Status != model.StatusOutdated {
		t.Errorf("the outdated row must win over the shadow row, got %+v", it)
	}
	if it := byName["fresh-tool"]; it == nil || it.Status != model.StatusInfo {
		t.Errorf("the fresh-tool shadow row is missing: %+v", items)
	}
}

// A lone shadow row replaces the yay StatusOK item (same renderer path as
// P2/P3): the append happens before okOrOutdated.
func TestCombineYayScan_loneShadowRowSuppressesOK(t *testing.T) {
	refDir, shimDir, _ := shadowFixture(t)
	shadowWriteFile(t, filepath.Join(refDir, "tool"), true)
	shadowWriteFile(t, filepath.Join(shimDir, "tool"), true)
	owned := map[string][2]string{
		filepath.Join(refDir, "tool"): {"tool-bin", "1.0-1"},
	}
	withShadowExec(t, owned)
	t.Setenv(envShadowAudit, "1")
	t.Setenv("PATH", shimDir+string(os.PathListSeparator)+refDir)

	items := combineYayScan(context.Background(), nil, nil, []byte(""), nil, nil)
	if len(items) != 1 || items[0].Status != model.StatusInfo || items[0].Name != "tool" {
		t.Fatalf("expected only the shadow info row, got %+v", items)
	}
}

// --- the no-exec canary -----------------------------------------------------

// The audit never executes a shadowing file: --version on arbitrary tools
// can launch GUIs. The canary would create a marker file if it ever ran; the
// exec mock must see pacman -Qo calls only and the marker must not exist.
func TestRunShadowAudit_neverExecutesCandidates(t *testing.T) {
	refDir, shimDir, _ := shadowFixture(t)
	canary := filepath.Join(shimDir, "man")
	if err := os.WriteFile(canary, []byte("#!/bin/sh\ntouch "+shimDir+"/man-ran\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	shadowWriteFile(t, filepath.Join(refDir, "man"), true)
	owned := map[string][2]string{
		filepath.Join(refDir, "man"): {binPacman, "2.13.0-1"},
	}
	calls := withShadowExec(t, owned)
	t.Setenv(envShadowAudit, "1")
	t.Setenv("PATH", shimDir+string(os.PathListSeparator)+refDir)

	rows := runShadowAudit(context.Background())
	if len(rows) != 1 {
		t.Fatalf("expected the shadow row for the canary, got %+v", rows)
	}
	for _, call := range *calls {
		if call.name != binPacman {
			t.Fatalf("only pacman may run, saw %s %v", call.name, call.args)
		}
		if len(call.args) < 2 || call.args[0] != "-Qo" || call.args[1] != "--" {
			t.Fatalf("only `pacman -Qo --` may run, saw %v", call.args)
		}
	}
	if _, err := os.Stat(filepath.Join(shimDir, "man-ran")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the canary must never be executed, marker err: %v", err)
	}
}
