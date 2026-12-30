package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/lgldsilva/updash/internal/model"
	"github.com/lgldsilva/updash/internal/scanner"
	"github.com/lgldsilva/updash/internal/updater"
)

const (
	itemStampEnv   = "UPDASH_ITEM_STAMP"
	itemActiveEnv  = "UPDASH_ITEM_ACTIVE"
	itemInstallEnv = "UPDASH_ITEM_INSTALL_EXIT"
)

// itemFixture is a PATH directory holding only fake executables: a `codex`
// script behind an npm-style symlink (or a stand-alone file when plain), and
// an `npm` that records every invocation in a stamp file and answers
// `config get prefix` with a fixed active prefix.
type itemFixture struct {
	dir    string // PATH dir
	legacy string // npm prefix owning codex ("" when plain)
	stamp  string
}

func writeItemFixture(t *testing.T, plain bool) itemFixture {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell script fixture")
	}
	root := t.TempDir()
	fx := itemFixture{dir: filepath.Join(root, "bin"), stamp: filepath.Join(root, "stamp")}
	codexBody := "#!/bin/sh\ncase \"$1\" in --version) echo 1.2.0;; *) exit 9;; esac\n"
	if plain {
		if err := os.MkdirAll(fx.dir, 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(fx.dir, "codex"), []byte(codexBody), 0o750); err != nil {
			t.Fatal(err)
		}
	} else {
		fx.legacy = filepath.Join(root, "legacy")
		target := filepath.Join(fx.legacy, "lib", "node_modules", "@openai", "codex", "bin", "codex.js")
		if err := os.MkdirAll(filepath.Dir(target), 0o750); err != nil {
			t.Fatal(err)
		}
		fixtureFile(t, filepath.Join(filepath.Dir(filepath.Dir(target)), "package.json"), `{"name":"@openai/codex"}`)
		if err := os.WriteFile(target, []byte(codexBody), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(fx.legacy, "bin"), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join("..", "lib", "node_modules", "@openai", "codex", "bin", "codex.js"), filepath.Join(fx.legacy, "bin", "codex")); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(fx.dir, 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(fx.legacy, "bin", "codex"), filepath.Join(fx.dir, "codex")); err != nil {
			t.Fatal(err)
		}
	}
	npm := "#!/bin/sh\nset -u\n" +
		"printf '%s\\n' \"$*\" >> \"$" + itemStampEnv + "\"\n" +
		"case \"$1\" in\n" +
		"config) printf '%s\\n' \"$" + itemActiveEnv + "\";;\n" +
		"install) exit \"$" + itemInstallEnv + "\";;\n" +
		"*) echo unexpected >&2; exit 9;;\nesac\n"
	if err := os.WriteFile(filepath.Join(fx.dir, "npm"), []byte(npm), 0o750); err != nil {
		t.Fatal(err)
	}
	t.Setenv(itemStampEnv, fx.stamp)
	t.Setenv(itemInstallEnv, "0")
	t.Setenv(itemActiveEnv, filepath.Join(root, "active"))
	_ = os.Remove(fx.stamp)
	t.Setenv("PATH", fx.dir)
	return fx
}

func (fx itemFixture) activeIs(t *testing.T, prefix string) {
	t.Helper()
	t.Setenv(itemActiveEnv, prefix)
}

func (fx itemFixture) calls(t *testing.T) []string {
	t.Helper()
	raw, err := os.ReadFile(fx.stamp)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(raw)), "\n")
}

func codexRow(status model.Status) *model.Item {
	it := &model.Item{Name: "Codex", Category: model.CatAgent, Status: status, CurrentVer: "1.2.0", PackageID: "@openai/codex"}
	if status == model.StatusOutdated {
		it.AvailableVer = "1.3.0"
	}
	if status == model.StatusHeld {
		it.AvailableVer, it.HoldReason = "1.3.0", "UPDASH_HOLD codex"
	}
	return it
}

func updatedCodexRow() *model.Item {
	it := codexRow(model.StatusOK)
	it.CurrentVer = "1.3.0"
	return it
}

func agentSummary(items ...*model.Item) *model.SourceSummary {
	return &model.SourceSummary{Category: model.CatAgent, Icon: "🤖", Label: "AI Agents", Items: items}
}

// itemScan stubs the agent source with one layout per pass (first the scan,
// then the post-update verification). Every pass hands out fresh copies: a
// real rescan never returns the rows the updater may have annotated.
func itemScan(t *testing.T, passes ...[]*model.Item) {
	t.Helper()
	fakeScan(nil, nil)
	call := 0
	scopedFake(func(context.Context, model.PlatformInfo, bool) []*model.SourceSummary {
		if call < len(passes) {
			call++
		}
		fresh := make([]*model.Item, 0, len(passes[call-1]))
		for _, it := range passes[call-1] {
			copyOf := *it
			if it.Name == "Codex" && os.Getenv(itemStampEnv) != "" {
				copyOf.AgentInstall = scanner.AgentInstallOf(&copyOf)
				if copyOf.AgentInstall.Prefix != "" && copyOf.AgentInstall.Prefix == os.Getenv(itemActiveEnv) {
					copyOf.AgentInstall.Method = model.AgentInstallNpmActive
				}
			}
			fresh = append(fresh, &copyOf)
		}
		return []*model.SourceSummary{agentSummary(fresh...)}
	})
}

func mustNotUpdate(t *testing.T) {
	t.Helper()
	updateCategory = func(context.Context, model.Category, []*model.Item, updater.Options) []*updater.Result {
		t.Fatal("--item executed an update it had to refuse or skip")
		return nil
	}
}

func runItem(t *testing.T, cfg Config) (ok, fail int, code int, out string) {
	t.Helper()
	out = captureStdout(t, func() {
		var err error
		ok, fail, err = RunUpdate(context.Background(), cfg)
		code = ExitCode(err)
		if code == 2 && err == nil {
			t.Fatal("exit 2 without an error")
		}
	})
	return ok, fail, code, out
}

func itemErr(t *testing.T, cfg Config) error {
	t.Helper()
	_, _, err := RunUpdate(context.Background(), cfg)
	return err
}

func TestRunUpdate_Item_UnknownAgentScansNothing(t *testing.T) {
	restoreHooks(t)
	runSelection = func(context.Context, model.PlatformInfo, scanner.Selection) []*model.SourceSummary {
		t.Fatal("an unknown --item name must be refused before any scan")
		return nil
	}
	err := itemErr(t, Config{Item: "codx"})
	if ExitCode(err) != 2 || !strings.Contains(err.Error(), `unknown agent: "codx"`) || !strings.Contains(err.Error(), "Codex, ") {
		t.Fatalf("err = %v", err)
	}
	if err := itemErr(t, Config{Item: "  "}); ExitCode(err) != 2 || !errors.Is(err, scanner.ErrUnknownAgent) {
		t.Fatalf("blank name err = %v", err)
	}
}

func TestRunUpdate_Item_ScansOnlyTheAgentSource(t *testing.T) {
	restoreHooks(t)
	var seen []scanner.Selection
	runSelection = func(_ context.Context, _ model.PlatformInfo, sel scanner.Selection) []*model.SourceSummary {
		seen = append(seen, sel)
		return []*model.SourceSummary{agentSummary(codexRow(model.StatusOK))}
	}
	if _, _, code, _ := runItem(t, Config{Item: "Codex"}); code != 0 || len(seen) != 1 {
		t.Fatalf("code = %d, scans = %d; want 0 scans after the up-to-date row", code, len(seen))
	}
	sel := seen[0]
	if sel.Scope() != scanner.ScopeUpdate || sel.Only() != "agent" || len(sel.Sources()) != 1 {
		t.Fatalf("selection = scope %q only %q sources %d", sel.Scope(), sel.Only(), len(sel.Sources()))
	}
}

func TestRunUpdate_Item_NotInstalledIsExit2(t *testing.T) {
	restoreHooks(t)
	itemScan(t, []*model.Item{{Name: "Grok", Category: model.CatAgent, Status: model.StatusOK, CurrentVer: "1.0.0"}})
	mustNotUpdate(t)
	_, _, code, _ := runItem(t, Config{Item: "codex"})
	if code != 2 {
		t.Fatalf("code = %d, want 2", code)
	}
	err := itemErr(t, Config{Item: "codex"})
	if !strings.Contains(err.Error(), "Codex is not installed (not found on PATH) — nothing executed") {
		t.Fatalf("err = %v", err)
	}
}

func TestRunUpdate_Item_RefusesWhatItCannotPositivelyTarget(t *testing.T) {
	restoreHooks(t)
	cases := []struct {
		name string
		item *model.Item
		want string
	}{
		{name: "unverified", item: &model.Item{Name: "Codex", Category: model.CatAgent, Status: model.StatusUnverified, CurrentVer: "installed", Error: "probe failed"}, want: "installed version could not be verified"},
		{name: "error", item: &model.Item{Name: "Codex", Category: model.CatAgent, Status: model.StatusError, CurrentVer: "error", Error: "boom"}, want: "boom"},
		{name: "shadowed opencode", item: &model.Item{Name: "OpenCode", Category: model.CatAgent, Status: model.StatusInfo, CurrentVer: "1.19.6", Log: "shadowed: /a/opencode (v1.19.6) on PATH hides the newer v2.4.2 at ~/.opencode/bin/opencode"}, want: "shadowed:"},
		{name: "freshness not verified", item: &model.Item{Name: "Grok", Category: model.CatAgent, Status: model.StatusInfo, CurrentVer: "1.0.0"}, want: "freshness not verified"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			restoreHooks(t)
			itemScan(t, []*model.Item{tc.item})
			mustNotUpdate(t)
			err := itemErr(t, Config{Item: strings.ToLower(tc.item.Name)})
			if ExitCode(err) != 2 || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "nothing executed") {
				t.Fatalf("err = %v", err)
			}
		})
	}
}

func TestRunUpdate_Item_ReportsRowsItMustNotTouch(t *testing.T) {
	restoreHooks(t)
	cases := []struct {
		name string
		item *model.Item
		want string
	}{
		{name: "up to date", item: codexRow(model.StatusOK), want: "✓ Codex  1.2.0 is up to date"},
		{name: "held", item: codexRow(model.StatusHeld), want: "(held: UPDASH_HOLD codex)"},
		{name: "manual agent", item: &model.Item{Name: "Cursor", Category: model.CatAgent, Status: model.StatusInfo, CurrentVer: "installed", KeepPolicy: scanner.AgentKeepPolicy("Cursor")}, want: "ℹ Cursor requires a manual update — manual reinstall / app update"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			restoreHooks(t)
			itemScan(t, []*model.Item{tc.item})
			mustNotUpdate(t)
			ok, _, code, out := runItem(t, Config{Item: tc.item.Name})
			if code != 0 || ok != 0 || !strings.Contains(out, tc.want) {
				t.Fatalf("code = %d ok = %d\n%s", code, ok, out)
			}
			if strings.Contains(out, "Install identified") || strings.Contains(out, "Updating") {
				t.Fatalf("nothing must be planned:\n%s", out)
			}
		})
	}
}

func TestRunUpdate_Item_DryRunNamesTheIdentifiedInstall(t *testing.T) {
	restoreHooks(t)
	fx := writeItemFixture(t, false)
	itemScan(t, []*model.Item{codexRow(model.StatusOutdated)})
	mustNotUpdate(t)

	ok, _, code, out := runItem(t, Config{Item: "codex", DryRun: true})
	if code != 0 || ok != 0 {
		t.Fatalf("code = %d ok = %d\n%s", code, ok, out)
	}
	for _, want := range []string{
		"• Codex  1.2.0 → 1.3.0",
		"Install identified: npm global prefix " + fx.legacy,
		"dry-run: 1 update planned, nothing executed",
		"  • [exact] npm install -g --prefix " + fx.legacy + " --allow-scripts=@openai/codex @openai/codex@latest",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("output missing %q:\n%s", want, out)
		}
	}
	calls := fx.calls(t)
	if len(calls) != 0 {
		t.Fatalf("dry-run must reuse the scanned prefix, got %v", calls)
	}
}

func TestRunUpdate_Item_ActivePrefixIsSaidSo(t *testing.T) {
	restoreHooks(t)
	fx := writeItemFixture(t, false)
	fx.activeIs(t, fx.legacy)
	itemScan(t, []*model.Item{codexRow(model.StatusOutdated)})
	mustNotUpdate(t)

	_, _, code, out := runItem(t, Config{Item: "codex", DryRun: true})
	if code != 0 || !strings.Contains(out, "Install identified: npm global (active prefix)") {
		t.Fatalf("code = %d\n%s", code, out)
	}
	if !strings.Contains(out, "--prefix "+fx.legacy) {
		t.Fatalf("the plan must still name the prefix it writes to:\n%s", out)
	}
}

func TestRunUpdate_Item_RefusesNonNpmBinaryBeforeExecuting(t *testing.T) {
	restoreHooks(t)
	fx := writeItemFixture(t, true)
	itemScan(t, []*model.Item{codexRow(model.StatusOutdated)})
	mustNotUpdate(t)

	err := itemErr(t, Config{Item: "codex"})
	if ExitCode(err) != 2 || !strings.Contains(err.Error(), "not managed by npm") || !strings.Contains(err.Error(), filepath.Join(fx.dir, "codex")) {
		t.Fatalf("err = %v", err)
	}
	if calls := fx.calls(t); len(calls) != 0 {
		t.Fatalf("a refusal must run nothing, got %v", calls)
	}
}

func TestRunUpdate_Item_ExecutesOnceAndVerifies(t *testing.T) {
	restoreHooks(t)
	fx := writeItemFixture(t, false)
	itemScan(t, []*model.Item{codexRow(model.StatusOutdated)}, []*model.Item{updatedCodexRow()})
	withRealUpdater(t)

	ok, fail, code, out := runItem(t, Config{Item: "codex"})
	if code != 0 || ok != 1 || fail != 0 {
		t.Fatalf("code = %d ok = %d fail = %d\n%s", code, ok, fail, out)
	}
	for _, want := range []string{"Install identified: npm global prefix " + fx.legacy, "📦 Updating Codex", "Verified — nothing outdated remains"} {
		if !strings.Contains(out, want) {
			t.Fatalf("output missing %q:\n%s", want, out)
		}
	}
	calls := fx.calls(t)
	install := "install -g --prefix " + fx.legacy + " --allow-scripts=@openai/codex @openai/codex@latest"
	if len(calls) != 1 || calls[0] != install {
		t.Fatalf("exactly one install and no prefix probes were expected, got %q", calls)
	}
}

func TestRunUpdate_Item_InstallFailureIsExit1(t *testing.T) {
	restoreHooks(t)
	writeItemFixture(t, false)
	t.Setenv(itemInstallEnv, "1")
	itemScan(t, []*model.Item{codexRow(model.StatusOutdated)})
	withRealUpdater(t)

	_, fail, code, out := runItem(t, Config{Item: "codex"})
	if code != 1 || fail != 1 || !strings.Contains(out, "still outdated") {
		t.Fatalf("code = %d fail = %d\n%s", code, fail, out)
	}
}

func TestRunUpdate_Item_RowVanishingIsNotVerified(t *testing.T) {
	restoreHooks(t)
	writeItemFixture(t, false)
	t.Setenv(itemInstallEnv, "1")
	itemScan(t, []*model.Item{codexRow(model.StatusOutdated)}, []*model.Item{}) // gone after the failed install
	withRealUpdater(t)

	var runErr error
	var fail int
	code := 0
	out := captureStdout(t, func() {
		var ok int
		ok, fail, runErr = RunUpdate(context.Background(), Config{Item: "codex"})
		code = ExitCode(runErr)
		if code == 2 && ok != 0 {
			t.Fatal("a vanished row must not count as updated")
		}
	})
	if code != 2 || fail != 1 || !strings.Contains(out, "Codex: no longer reported by the agent scan after the update — cannot verify") {
		t.Fatalf("a vanished row is inconclusive, not verified: code = %d fail = %d\n%s", code, fail, out)
	}
	// The fixture path carries the test name, so match the headline, not the word.
	if strings.Contains(out, "✓ Verified") || !strings.Contains(out, "✘ 1 failed") {
		t.Fatalf("must report what ran without claiming verification:\n%s", out)
	}
	if runErr == nil || !strings.Contains(runErr.Error(), "1 update(s) failed; Codex: no longer reported") {
		t.Fatalf("err = %v", runErr)
	}
	if !isFatalErr(runErr) {
		t.Fatal("a failed update behind an inconclusive verification is fatal, not a harmless partial result")
	}
}

func TestRunUpdate_Item_OtherAgentsProblemsDoNotLeak(t *testing.T) {
	restoreHooks(t)
	writeItemFixture(t, false)
	grok := &model.Item{Name: "Grok", Category: model.CatAgent, Status: model.StatusUnverified, CurrentVer: "installed", Error: "probe failed"}
	itemScan(t, []*model.Item{grok, codexRow(model.StatusOutdated)}, []*model.Item{grok, updatedCodexRow()})
	withRealUpdater(t)

	ok, _, code, out := runItem(t, Config{Item: "codex"})
	if code != 0 || ok != 1 {
		t.Fatalf("another agent's probe must not turn --item into exit %d:\n%s", code, out)
	}
	if strings.Contains(out, "Grok") || strings.Contains(out, "problem(s) skipped") {
		t.Fatalf("another agent's row must stay out of the --item run:\n%s", out)
	}
}

func TestRunUpdate_Item_AgyRunsItsOwnUpdater(t *testing.T) {
	restoreHooks(t)
	dir := writeFakeAgy(t, "✓ Update successful!", 0)
	installAgyScan(t)
	withRealUpdater(t)

	ok, _, code, out := runItem(t, Config{Item: "agy"})
	if code != 0 || ok != 1 || !strings.Contains(out, "Install identified: its own updater (agy update)") {
		t.Fatalf("code = %d ok = %d\n%s", code, ok, out)
	}
	assertAgyUpdateRan(t, dir)
}

func TestRestrictToAgentItem(t *testing.T) {
	codex := codexRow(model.StatusOutdated)
	grok := &model.Item{Name: "Grok", Category: model.CatAgent, Status: model.StatusUnverified}
	brew := &model.Item{Name: "git", Category: model.CatBrew, Status: model.StatusOutdated}
	full := []*model.SourceSummary{
		nil,
		{Category: model.CatAgent, Icon: "🤖", Label: "AI Agents", Total: 7, Outdated: 3, Unverified: 2, Items: []*model.Item{grok, nil, codex, brew}},
	}
	got := restrictToAgentItem(full, "Codex")
	if len(got) != 1 || len(got[0].Items) != 1 || got[0].Items[0] != codex {
		t.Fatalf("restrict = %+v", got)
	}
	s := got[0]
	if s.Category != model.CatAgent || s.Icon != "🤖" || s.Label != "AI Agents" || s.Total != 1 || s.Outdated != 1 || s.OK != 0 || s.Unverified != 0 || s.Info != 0 || s.ErrorCount != 0 || s.Held != 0 {
		t.Fatalf("summary not recounted for the one row: %+v", s)
	}
	if restrictToAgentItem(full, "Crush") != nil || restrictToAgentItem(nil, "Codex") != nil {
		t.Fatal("an agent without a row must yield nil")
	}
	// The original summary is untouched (the TUI/JSON may still hold it).
	if full[1].Total != 7 || len(full[1].Items) != 4 {
		t.Fatalf("input summary mutated: %+v", full[1])
	}
}

func TestRejectItem_OutsideUpdate(t *testing.T) {
	restoreHooks(t)
	runSelection = func(context.Context, model.PlatformInfo, scanner.Selection) []*model.SourceSummary {
		t.Fatal("--item must be refused before any scan")
		return nil
	}
	for name, fn := range map[string]func(Config) error{
		"check": func(c Config) error { return RunCheck(context.Background(), c) },
		"clean": func(c Config) error { _, _, err := RunClean(context.Background(), c); return err },
		"all":   func(c Config) error { return RunAll(context.Background(), c) },
	} {
		if err := fn(Config{Item: "codex"}); ExitCode(err) != 2 || !strings.Contains(err.Error(), "--item requires --update") {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

func TestItemAllManualPolicies(t *testing.T) {
	for _, name := range scanner.ManualAgentNames() {
		t.Run(name, func(t *testing.T) {
			restoreHooks(t)
			policy := scanner.AgentKeepPolicy(name)
			itemScan(t, []*model.Item{{Category: model.CatAgent, Name: name, KeepPolicy: policy, Status: model.StatusInfo}})
			mustNotUpdate(t)
			if _, _, code, out := runItem(t, Config{Item: name}); code != 0 || !strings.Contains(out, policy) {
				t.Errorf("code %d %s", code, out)
			}
		})
	}
}

func TestItemInconclusiveAfterUpdate(t *testing.T) {
	for _, status := range []model.Status{model.StatusUnverified, model.StatusError, model.StatusInfo, model.StatusHeld} {
		t.Run(status.String(), func(t *testing.T) {
			restoreHooks(t)
			writeItemFixture(t, false)
			itemScan(t, []*model.Item{codexRow(model.StatusOutdated)}, []*model.Item{codexRow(status)})
			withRealUpdater(t)
			if ok, _, code, out := runItem(t, Config{Item: "codex"}); ok != 1 || code != 2 || strings.Contains(out, "✓ Verified") {
				t.Errorf("code %d %s", code, out)
			}
		})
	}
}
