package cli

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/lgldsilva/updash/internal/elevate"
	"github.com/lgldsilva/updash/internal/model"
	"github.com/lgldsilva/updash/internal/scanner"
	"github.com/lgldsilva/updash/internal/updater"
)

// The scanners and updater run unchanged. PATH contains only the two npm
// installations and the fixture npm. Each launcher reads its own version.
func fixtureFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0750); err != nil {
		t.Fatal(err)
	}
}

func agentPair(t *testing.T, action string) (string, string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell fixtures")
	}
	restoreHooks(t)
	withRealUpdater(t)
	home := t.TempDir()
	chosen, other := filepath.Join(home, "legacy npm"), filepath.Join(home, "active")
	for _, prefix := range []string{chosen, other} {
		pkg := filepath.Join(prefix, "lib/node_modules/@openai/codex")
		fixtureFile(t, filepath.Join(pkg, "package.json"), `{"name":"@openai/codex"}`)
		fixtureFile(t, filepath.Join(pkg, "bin/codex.js"), "#!/bin/sh\nread -r version < \""+prefix+"/version\"\necho \"$version\"\n")
		fixtureFile(t, filepath.Join(prefix, "version"), "1.2.0\n")
		if err := os.MkdirAll(filepath.Join(prefix, "bin"), 0750); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(pkg, "bin/codex.js"), filepath.Join(prefix, "bin/codex")); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", home)
	t.Setenv("PATH", filepath.Join(chosen, "bin")+":"+filepath.Join(other, "bin"))
	t.Setenv("OTHER", other)
	t.Setenv("ACTION", action)
	fixtureFile(t, filepath.Join(chosen, "bin/npm"), `#!/bin/sh
set -eu
case "$1" in
config) echo "$OTHER" ;;
ls) read -r v < "$OTHER/version"; echo '{"dependencies":{"@openai/codex":{"version":"'"$v"'"}}}' ;;
outdated) echo '{}' ;;
view) echo 1.3.0 ;;
install)
 [ "$2" = -g ] && [ "$3" = --prefix ] && [ "$5" = --allow-scripts=@openai/codex ] && [ "$6" = @openai/codex@latest ] || exit 8
 echo "$4" >> "$HOME/installs"
 case "$ACTION" in
  chosen) echo 1.3.0 > "$4/version";;
  other) echo 1.3.0 > "$OTHER/version";;
  switch) echo 1.3.0 > "$OTHER/version"; /bin/ln -sf "$OTHER/bin/codex" "$4/bin/codex";;
  *) exit 9;;
 esac ;;
*) exit 9;;
esac
`)
	detectPlatform = func() model.PlatformInfo { return model.PlatformInfo{OS: runtime.GOOS, HasNpm: true} }
	runSelection = scanner.RunSelection
	return chosen, other
}

func fixtureRead(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestAgentUpdateSameInstallation(t *testing.T) {
	for _, tc := range []struct {
		action          string
		code            int
		selected, other string
	}{
		{"chosen", 0, "1.3.0", "1.2.0"}, {"other", 1, "1.2.0", "1.3.0"}, {"switch", 2, "1.2.0", "1.3.0"},
	} {
		t.Run(tc.action, func(t *testing.T) {
			chosen, other := agentPair(t, tc.action)
			_, _, code, out := runItem(t, Config{Item: "Codex"})
			if code != tc.code || strings.Contains(out, "✓ Verified") != (tc.code == 0) {
				t.Errorf("code=%d %s", code, out)
			}
			for path, want := range map[string]string{chosen + "/version": tc.selected, other + "/version": tc.other, os.Getenv("HOME") + "/installs": chosen} {
				if got := fixtureRead(t, path); got != want+"\n" {
					t.Errorf("%s = %q want %s", path, got, want)
				}
			}
		})
	}
}

func TestAgentChangedBeforeMutation(t *testing.T) {
	for _, phase := range []string{"planning", "execution", "held"} {
		t.Run(phase, func(t *testing.T) {
			chosen, other := agentPair(t, "chosen")
			swap := func() {
				path := filepath.Join(chosen, "bin/codex")
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(filepath.Join(other, "bin/codex"), path); err != nil {
					t.Fatal(err)
				}
			}
			want := 2
			switch phase {
			case "planning":
				runSelection = func(ctx context.Context, p model.PlatformInfo, s scanner.Selection) []*model.SourceSummary {
					rows := scanner.RunSelection(ctx, p, s)
					if _, err := os.Lstat(filepath.Join(chosen, "bin/codex")); err == nil {
						swap()
					}
					return rows
				}
			case "execution":
				executePreparedBatch = func(ctx context.Context, b *updater.PreparedUpdateBatch, o updater.Options) []*updater.Result {
					swap()
					return updater.ExecutePreparedBatch(ctx, b, o)
				}
			case "held":
				t.Setenv("UPDASH_HOLD", "npm:@openai/codex")
				want = 0
			}
			_, _, code, out := runItem(t, Config{Item: "codex"})
			if code != want || strings.Contains(out, "✓ Verified") || want == 0 && !strings.Contains(out, "held:") {
				t.Errorf("code=%d %s", code, out)
			}
			if _, err := os.Stat(os.Getenv("HOME") + "/installs"); !os.IsNotExist(err) {
				t.Errorf("ran npm install: %v", err)
			}
		})
	}
}

func TestBatchRefusesStandaloneAndExplains(t *testing.T) {
	chosen, _ := agentPair(t, "chosen")
	path := filepath.Join(chosen, "bin/codex")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	fixtureFile(t, path, "#!/bin/sh\necho 1.2.0\n")
	_, _, code, out := runItem(t, Config{Only: "agent", SkipPassword: true})
	if code != 2 || !strings.Contains(out, "not managed by npm") || strings.Contains(out, "✓ Verified") {
		t.Fatalf("code %d %s", code, out)
	}
	if _, err := os.Stat(os.Getenv("HOME") + "/installs"); !os.IsNotExist(err) {
		t.Fatal("standalone reached npm install")
	}
}

// A read-only OpenCode package produces a real elevated agent plan without
// writing to /usr, consulting a host package manager or invoking sudo.
func TestAgentElevationDeniedRunsAgy(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root does not require elevation")
	}
	restoreHooks(t)
	dir := writeFakeAgy(t, "updated", 0)
	withRealUpdater(t)
	pkg := filepath.Join(t.TempDir(), "lib/node_modules/opencode-ai")
	fixtureFile(t, filepath.Join(pkg, "package.json"), `{"name":"opencode-ai"}`)
	launcher := filepath.Join(pkg, "bin/opencode")
	fixtureFile(t, launcher, "#!/bin/sh\nexit 9\n")
	if err := os.Symlink(launcher, filepath.Join(dir, "opencode")); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Dir(launcher)
	if err := os.Chmod(bin, 0550); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(bin, 0750); err != nil {
			t.Error(err)
		}
	})
	sys := &model.Item{Name: "OpenCode", PackageID: scanner.OpenCodePackageV1, CurrentVer: "1.2.0", Category: model.CatAgent, Status: model.StatusOutdated}
	sys.AgentInstall = scanner.AgentInstallOf(sys)
	agy := agyInfoSummary().Items[0]
	agy.AgentInstall = scanner.AgentInstallOf(agy)
	held := &model.Item{Name: "Grok", Status: model.StatusHeld, Category: model.CatAgent}
	b, err := updater.PrepareUpdateBatch(t.Context(), model.CatAgent, []*model.Item{sys, held, agy})
	if err != nil {
		t.Fatal(err)
	}
	if len(b.Plans()) != 2 || !b.Plans()[0].Elevated || b.Plans()[1].Elevated {
		t.Fatalf("expected real mixed batch: %+v", b.Plans())
	}
	var sess *elevate.Session
	env := updateBatchEnv{cfg: Config{SkipPassword: true}, elevSession: &sess, prepared: map[model.Category]*updater.PreparedUpdateBatch{model.CatAgent: b}}
	ok, fail, skip, res := runCategoryUpdateSection(t.Context(), env, model.CatAgent, b.Items())
	if ok != 1 || fail != 0 || skip != 1 || len(res) != 2 || held.Status != model.StatusHeld || res[0].Error != "⊘ "+elevationSkipReason(env.cfg) {
		t.Fatalf("ok=%d fail=%d skip=%d results=%+v", ok, fail, skip, res)
	}
	assertAgyUpdateRan(t, dir)

	checkMacAgentPrompt(t, b)
}

func checkMacAgentPrompt(t *testing.T, b *updater.PreparedUpdateBatch) {
	t.Helper()
	nativeMacAvail = func() bool { return true }
	prepared := map[model.Category]*updater.PreparedUpdateBatch{model.CatAgent: b}
	for _, tc := range []struct {
		skipPassword, cancel bool
		wantPrompts, wantOK  int
	}{{true, false, 0, 1}, {false, true, 1, 1}, {false, false, 1, 2}} {
		prompts := 0
		promptMacSess = func(context.Context, string) (*elevate.Session, error) {
			prompts++
			if tc.cancel {
				return nil, elevate.ErrDialogCancelled
			}
			return readyPasswordlessSession(), nil
		}
		executePreparedBatch = func(ctx context.Context, batch *updater.PreparedUpdateBatch, _ updater.Options) []*updater.Result {
			if updater.PlansRequireElevation(batch.Plans()) != elevate.FromContext(ctx).Ready() {
				t.Fatal("agent plan and authorization disagree")
			}
			if tc.wantOK == 1 {
				return updater.ExecutePreparedBatch(ctx, batch, updater.SilentOptions())
			}
			return []*updater.Result{{Item: b.Items()[0], Success: true}, {Item: b.Items()[1], Success: true}}
		}
		ok, fail, skip, _ := runUpdateBatches(t.Context(), model.PlatformInfo{OS: "darwin"}, nil, b.Items(), prepared, updater.SilentOptions(), Config{SkipPassword: tc.skipPassword})
		if ok != tc.wantOK || fail != 0 || skip != 2-tc.wantOK || prompts != tc.wantPrompts {
			t.Fatalf("%+v: prompts=%d ok=%d fail=%d skip=%d", tc, prompts, ok, fail, skip)
		}
	}
}

func TestActiveInstallCannotVerifyUnchangedVersion(t *testing.T) {
	restoreHooks(t)
	writeItemFixture(t, false)
	before, after := codexRow(model.StatusOutdated), codexRow(model.StatusOK)
	before.AgentInstall = scanner.AgentInstallOf(before)
	after.AgentInstall = before.AgentInstall
	if reason := scanner.AgentVerificationProblem(before, after); reason == "" {
		t.Fatal("freshness changed, version did not")
	}
}

func TestBatchAgentChangedBeforeMutation(t *testing.T) {
	for _, mode := range []string{"update", "all"} {
		for _, phase := range []string{"planning", "execution"} {
			t.Run(mode+"/"+phase, func(t *testing.T) {
				chosen, other := agentPair(t, "chosen")
				fixtureFile(t, filepath.Join(other, "version"), "1.3.0\n")
				swap := func() { t.Setenv("PATH", other+"/bin:"+chosen+"/bin") }
				if phase == "planning" {
					runSelection = func(ctx context.Context, p model.PlatformInfo, s scanner.Selection) []*model.SourceSummary {
						rows := scanner.RunSelection(ctx, p, s)
						swap()
						return rows
					}
				} else {
					executePreparedBatch = func(ctx context.Context, b *updater.PreparedUpdateBatch, o updater.Options) []*updater.Result {
						swap()
						return updater.ExecutePreparedBatch(ctx, b, o)
					}
				}
				cfg := Config{Only: "agent", SkipPassword: true}
				var err error
				out := captureStdout(t, func() {
					if mode == "all" {
						err = RunAll(t.Context(), cfg)
					} else {
						_, _, err = RunUpdate(t.Context(), cfg)
					}
				})
				if ExitCode(err) != 2 || strings.Contains(out, "✓ Verified") || !strings.Contains(out, "installation changed") {
					t.Errorf("code=%d %s", ExitCode(err), out)
				}
				if _, err := os.Stat(os.Getenv("HOME") + "/installs"); !os.IsNotExist(err) {
					t.Fatal("unexpected install")
				}
			})
		}
	}
}

func TestItemOnlyProbesRequestedAgent(t *testing.T) {
	chosen, active := agentPair(t, "chosen")
	t.Setenv("PATH", active+"/bin:"+chosen+"/bin")
	pkg := filepath.Join(active, "lib/node_modules/@github/copilot")
	fixtureFile(t, filepath.Join(pkg, "package.json"), `{"name":"@github/copilot"}`)
	fixtureFile(t, filepath.Join(pkg, "cli.js"), "#!/bin/sh\necho 1.2.0\n")
	if err := os.Symlink(filepath.Join(pkg, "cli.js"), filepath.Join(active, "bin/copilot")); err != nil {
		t.Fatal(err)
	}
	fixtureFile(t, filepath.Join(active, "bin/npm"), `#!/bin/sh
read -r v < "$OTHER/version"
case "$1" in
config) echo "$OTHER";;
ls) echo '{"dependencies":{"@openai/codex":{"version":"'"$v"'"},"@github/copilot":{"version":"1.2.0"}}}';;
outdated)
 echo "$*" >> "$HOME/probes"
 case "$*" in
  *@github/copilot*) echo '{"@github/copilot":{}}';;
  *) echo '{"@openai/codex":{"latest":"1.3.0"}}';;
 esac;;
install) echo 1.3.0 > "$OTHER/version";;
*) exit 9;;
esac
`)
	_, _, code, out := runItem(t, Config{Item: "codex"})
	if got := fixtureRead(t, os.Getenv("HOME")+"/probes"); code != 0 || got != strings.Repeat("outdated -g --json @openai/codex\n", 2) || !strings.Contains(out, "✓ Verified") {
		t.Fatalf("code=%d probes=%q %s", code, got, out)
	}
}

func TestAgentNpmDirectoryElevation(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root needs no sudo")
	}
	chosen, _ := agentPair(t, "chosen")
	item := codexRow(model.StatusOutdated)
	item.AgentInstall = scanner.AgentInstallOf(item)
	for _, sub := range []string{"bin", "lib/node_modules", "lib/node_modules/@openai", "lib/node_modules/@openai/codex"} {
		t.Run(sub, func(t *testing.T) {
			dir := filepath.Join(chosen, sub)
			if err := os.Chmod(dir, 0550); err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := os.Chmod(dir, 0750); err != nil {
					t.Error(err)
				}
			}()
			b, _, err := updater.PrepareAgentItem(t.Context(), item, nil)
			if err != nil || !updater.PlansRequireElevation(b.Plans()) {
				t.Fatalf("read-only %s needs elevation: %v", dir, err)
			}
		})
	}
}

func TestAgentCanCreateMissingBin(t *testing.T) {
	chosen, _ := agentPair(t, "chosen")
	external := filepath.Join(t.TempDir(), "external")
	if err := os.Rename(filepath.Join(chosen, "bin"), external); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", external)
	_, _, code, out := runItem(t, Config{Only: "agent", SkipPassword: true})
	if code != 0 || !strings.Contains(out, "✓ 1 updated") {
		t.Fatalf("code=%d %s", code, out)
	}
}
