package cli

import (
	"context"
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
	bunGlobal  = ".bun/install/global"
	pnpmGlobal = ".local/share/pnpm/global/5"
	pnpm11     = ".local/share/pnpm/global/v11/installation"
)

func globalAgentFixture(t *testing.T, root, pkg, binary string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell fixtures")
	}
	withRealUpdater(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("INVENTORY", "{}")
	t.Setenv("BUN_INSTALL", "")
	t.Setenv("PNPM_HOME", filepath.Join(home, ".local/share/pnpm"))
	dir := filepath.Join(home, root, "node_modules", pkg)
	bin := filepath.Join(home, "bin")
	store, launcher := strings.CutSuffix(root, "/global/v11/installation")
	if launcher {
		t.Setenv("PNPM_HOME", filepath.Join(home, store))
		bin = filepath.Join(os.Getenv("PNPM_HOME"), "bin")
	}
	t.Setenv("PATH", bin)
	fixtureFile(t, filepath.Join(home, "version"), "1.2.0\n")
	target := filepath.Join(dir, "bin", binary)
	if strings.HasSuffix(root, "/bin") {
		target = filepath.Join(home, root, binary)
	} else {
		fixtureFile(t, filepath.Join(dir, "package.json"), `{"name":"`+pkg+`"}`)
	}
	fixtureFile(t, target, fakeAgent)
	fixtureFile(t, filepath.Join(bin, "npm"), fakeAgentNpm)
	if launcher {
		fixtureFile(t, filepath.Join(bin, binary), "#!/bin/sh\nexec \""+target+"\" \"$@\"\n")
	} else if err := os.Symlink(target, filepath.Join(bin, binary)); err != nil {
		t.Fatal(err)
	}
	detectPlatform = func() model.PlatformInfo { return model.PlatformInfo{OS: runtime.GOOS, HasNpm: true} }
	runSelection = scanner.RunSelection
}

const fakeAgent = `#!/bin/sh
if [ "$1" = --version ]; then read -r v < "$HOME/version"; echo "$v"; exit; fi
if [ "$*" = "update --check --json" ]; then echo '{"latestVersion":"1.3.0"}'; exit; fi
echo "${0##*/} $*" >> "$HOME/actions"
echo 1.3.0 > "$HOME/version"
`

const fakeAgentNpm = `#!/bin/sh
case "$1" in
config) echo "$HOME/npm" ;;
ls) echo "$INVENTORY" ;;
outdated) echo "$*" >> "$HOME/queries"; echo '{"opencode-ai":{"latest":"1.3.0"}}' ;;
view) echo "$*" >> "$HOME/queries"; echo 1.3.0 ;;
*) echo "npm $*" >> "$HOME/actions"; exit 9 ;;
esac
`

// Expected commands from origin/main (4bbd3a3), independent of the catalog.
func TestBatchAgentParity(t *testing.T) {
	for _, a := range []struct{ bin, pkg, cmd string }{
		{"opencode", "opencode-ai", "upgrade"}, {"claude", "@anthropic-ai/claude-code", "update"},
		{"gemini", "@google/gemini-cli", "update"}, {"mimo", "@mimo-ai/cli", "upgrade"},
		{"grok", "grok", "update"}, {"agy", "agy", "update"},
	} {
		for _, layout := range []struct{ name, root, method string }{
			{"npm", "npm/lib", "npm"}, {"bun", bunGlobal, "bun"}, {"pnpm", pnpmGlobal, "pnpm"},
			{"pnpm11", pnpm11, "pnpm"}, {"brew", "homebrew/bin", "brew"}, {"curl", ".opencode/bin", "curl"},
			{"standalone", "standalone/bin", ""}, {"unknown", ".volta/bin", ""},
			{"yarn", ".config/yarn/global", "npm"},
		} {
			t.Run(a.bin+"/"+layout.name, func(t *testing.T) {
				globalAgentFixture(t, layout.root, a.pkg, a.bin)
				if layout.name == "yarn" { // its global folder has a manifest, like a project
					fixtureFile(t, os.Getenv("HOME")+"/"+layout.root+"/package.json", "{}")
				}
				want := a.bin + " " + a.cmd
				if a.bin == "opencode" && layout.method == "" {
					want = "" // manual on main
				} else if a.bin == "opencode" {
					want += " -m " + layout.method
				}
				checkBatchAgent(t, want)
			})
		}
	}
}

func checkBatchAgent(t *testing.T, want string) {
	t.Helper()
	rows, err := (&scanner.AgentSource{}).Scan(t.Context(), detectPlatform())
	if err != nil || len(rows) != 1 {
		t.Fatalf("scan %v: %v", rows, err)
	}
	it := rows[0]
	if it.PackageID != "" && fixtureRead(t, os.Getenv("HOME")+"/queries") != "view "+it.PackageID+" version\n" {
		t.Fatal("unexpected version probe")
	}
	outdated := it.Status == model.StatusOutdated && it.AvailableVer == "1.3.0"
	if it.CurrentVer != "1.2.0" || (!outdated && !idempotentAgentUpdate(it)) {
		t.Fatalf("unexpected row: %+v", it)
	}
	plans, err := updater.PlanUpdateCommands(model.CatAgent, rows)
	if err != nil || len(plans) != 1 {
		t.Fatalf("plan %v: %v", plans, err)
	}
	p := plans[0]
	if want == "" && p.Scope == updater.CommandScopeManual && p.Name == "" {
		return
	}
	if p.Scope != updater.CommandScopeExact || p.Elevated || p.Name+" "+strings.Join(p.Args, " ") != want {
		t.Fatalf("plan %+v, want %q", p, want)
	}
	_, _, code, out := runItem(t, Config{Only: "agent", SkipPassword: true})
	if code != 0 || fixtureRead(t, os.Getenv("HOME")+"/actions") != want+"\n" || strings.Contains(out, "✓ Verified") != (it.Name != "Agy") {
		t.Fatalf("want %q code=%d %s", want, code, out)
	}
}

func assertNoAgentAction(t *testing.T) {
	t.Helper()
	home := os.Getenv("HOME")
	if _, err := os.Stat(home + "/actions"); !os.IsNotExist(err) || fixtureRead(t, home+"/version") != "1.2.0\n" {
		t.Fatalf("unexpected update: actions stat = %v", err)
	}
}

func TestAgentProjectAndNpmOnly(t *testing.T) {
	for _, tc := range []struct{ root, pkg, bin string }{
		{"project/" + bunGlobal, "opencode-ai", "opencode"}, {"project/" + pnpmGlobal, "opencode-ai", "opencode"},
		{".local/share/pnpm/bin/global/5", "opencode-ai", "opencode"}, {bunGlobal, "@openai/codex", "codex"},
	} {
		t.Run(tc.root, func(t *testing.T) {
			globalAgentFixture(t, tc.root, tc.pkg, tc.bin)
			fixtureFile(t, os.Getenv("HOME")+"/project/package.json", "{}")
			_, _, code, out := runItem(t, Config{Only: "agent", SkipPassword: true})
			assertNoAgentAction(t)
			if code != 2 {
				t.Fatal(out)
			}
		})
	}
}

func TestProjectBinOnPath(t *testing.T) {
	globalAgentFixture(t, "project", "@anthropic-ai/claude-code", "claude")
	home := os.Getenv("HOME")
	fixtureFile(t, home+"/project/node_modules/.bin/claude", fakeAgent)
	t.Setenv("PATH", home+"/project/node_modules/.bin:"+home+"/bin")
	_, _, code, out := runItem(t, Config{Only: "agent", SkipPassword: true})
	assertNoAgentAction(t)
	if code != 2 {
		t.Fatal(out)
	}
}

func TestCustomGlobalAgentHome(t *testing.T) {
	for _, tc := range []struct{ env, root, method string }{
		{"BUN_INSTALL", "tools/install/global", "bun"}, {"PNPM_HOME", "tools/global/5", "pnpm"},
	} {
		t.Run(tc.method, func(t *testing.T) {
			globalAgentFixture(t, tc.root, "opencode-ai", "opencode")
			t.Setenv(tc.env, filepath.Join(os.Getenv("HOME"), "tools"))
			_, _, code, out := runItem(t, Config{Item: "OpenCode"})
			if code != 0 || fixtureRead(t, os.Getenv("HOME")+"/actions") != "opencode upgrade -m "+tc.method+"\n" {
				t.Fatalf("code=%d %s", code, out)
			}
		})
	}
}

func TestInactivePnpmHome(t *testing.T) {
	for root, cfg := range map[string]Config{pnpmGlobal: {Item: "OpenCode"}, pnpm11: {Only: "agent", SkipPassword: true}} {
		t.Run(root, func(t *testing.T) {
			globalAgentFixture(t, root, "opencode-ai", "opencode")
			t.Setenv("PNPM_HOME", t.TempDir())
			err := itemErr(t, cfg)
			assertNoAgentAction(t)
			if ExitCode(err) != 2 {
				t.Fatalf("inactive pnpm home: %v", err)
			}
		})
	}
}

func TestPnpmLauncherSelection(t *testing.T) {
	globalAgentFixture(t, "tools/global/v11/installation", "opencode-ai", "opencode")
	t.Setenv("INVENTORY", `{"dependencies":{"opencode-ai":{"version":"1.1.0"}}}`)
	rows, err := (&scanner.AgentSource{}).Scan(t.Context(), detectPlatform())
	if err != nil || len(rows) != 1 || rows[0].Status != model.StatusOutdated || fixtureRead(t, os.Getenv("HOME")+"/queries") != "outdated -g --json opencode-ai\n" {
		t.Fatalf("unexpected inventory check: %+v, %v", rows, err)
	}
	rows, err = (&scanner.AgentSource{}).Scan(t.Context(), model.PlatformInfo{})
	if err != nil || len(rows) != 1 || rows[0].Status != model.StatusInfo {
		t.Fatalf("without npm: %+v, %v", rows, err)
	}
	fixtureFile(t, os.Getenv("PATH")+"/npm", "#!/bin/sh\ncase $1 in ls) echo '{}';; view) echo 1.2.0;; esac\n")
	err = itemErr(t, Config{Item: "OpenCode"})
	assertNoAgentAction(t)
	if ExitCode(err) != 2 || !strings.Contains(err.Error(), os.Getenv("PATH")+"/opencode") || !strings.Contains(err.Error(), "--update") {
		t.Fatalf("current but unconfirmed: %v", err)
	}
}

func TestUnconfirmedAgentChanged(t *testing.T) {
	for _, phase := range []string{"before", "after", "missing", "during-view"} {
		t.Run(phase, func(t *testing.T) {
			globalAgentFixture(t, pnpm11, "opencode-ai", "opencode")
			bin := os.Getenv("PATH")
			other := t.TempDir()
			fixtureFile(t, other+"/opencode", fakeAgent)
			executePreparedBatch = func(ctx context.Context, b *updater.PreparedUpdateBatch, o updater.Options) []*updater.Result {
				if phase == "before" {
					t.Setenv("PATH", other+":"+bin)
				}
				results := updater.ExecutePreparedBatch(ctx, b, o)
				switch phase {
				case "during-view":
					fixtureFile(t, bin+"/npm", strings.Replace(fakeAgentNpm, "view)", `view) /bin/mv "$PNPM_HOME/bin/opencode" "$HOME/old";`, 1))
				case "missing":
					t.Setenv("PATH", t.TempDir())
				case "after":
					t.Setenv("PATH", other+":"+bin)
				}
				return results
			}
			_, _, code, out := runItem(t, Config{Only: "agent", SkipPassword: true})
			if phase == "before" {
				assertNoAgentAction(t)
			}
			if code != 2 || strings.Contains(out, "✓ Verified") {
				t.Fatalf("code=%d %s", code, out)
			}
		})
	}
}

func TestPnpmStoreVersionChange(t *testing.T) {
	globalAgentFixture(t, pnpmGlobal, "opencode-ai", "opencode")
	modules := filepath.Join(os.Getenv("HOME"), pnpmGlobal, "node_modules")
	pkg := filepath.Join(modules, "opencode-ai")
	old := filepath.Join(modules, ".pnpm/opencode-ai@1.2.0/node_modules/opencode-ai")
	if err := os.MkdirAll(filepath.Dir(old), 0750); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(pkg, old); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(old, pkg); err != nil {
		t.Fatal(err)
	}
	executePreparedBatch = func(ctx context.Context, b *updater.PreparedUpdateBatch, o updater.Options) []*updater.Result {
		results := updater.ExecutePreparedBatch(ctx, b, o)
		next := strings.Replace(old, "@1.2.0/", "@1.3.0/", 1)
		fixtureFile(t, next+"/package.json", fixtureRead(t, old+"/package.json"))
		fixtureFile(t, next+"/bin/opencode", fakeAgent)
		if err := os.Remove(pkg); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(next, pkg); err != nil {
			t.Fatal(err)
		}
		return results
	}
	_, _, code, out := runItem(t, Config{Item: "OpenCode"})
	if code != 0 || !strings.Contains(out, "✓ Verified") {
		t.Fatalf("code=%d %s", code, out)
	}
}

func TestSkippedAgentSecondScan(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root does not require elevation")
	}
	for change, wantCode := range map[string]int{"same": 0, "switched": 2, "missing": 2} {
		t.Run(change, func(t *testing.T) {
			chosen, other := agentPair(t, "chosen")
			fixtureFile(t, filepath.Join(other, "version"), "1.3.0\n")
			dir := filepath.Join(chosen, "bin")
			if err := os.Chmod(dir, 0550); err != nil {
				t.Fatal(err)
			}
			defer func() { _ = os.Chmod(dir, 0750) }()
			executePreparedBatch = func(ctx context.Context, b *updater.PreparedUpdateBatch, o updater.Options) []*updater.Result {
				results := updater.ExecutePreparedBatch(ctx, b, o)
				switch change {
				case "switched":
					t.Setenv("PATH", other+"/bin:"+dir)
				case "missing":
					t.Setenv("PATH", t.TempDir())
				}
				return results
			}
			cfg := Config{Only: "agent", SkipPassword: true}
			_, _, code, out := runItem(t, cfg)
			if code != wantCode || !strings.Contains(out, elevationSkipReason(cfg)) || strings.Contains(out, "✓ Verified") ||
				strings.Contains(out, "Verification incomplete") != (wantCode == 2) {
				t.Fatalf("code=%d %s", code, out)
			}
		})
	}
}
