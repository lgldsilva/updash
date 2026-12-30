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

func globalAgentFixture(t *testing.T, root, pkg, binary string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell fixtures")
	}
	withRealUpdater(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("BUN_INSTALL", "")
	t.Setenv("PNPM_HOME", filepath.Join(home, ".local/share/pnpm"))
	dir := filepath.Join(home, root, "node_modules", pkg)
	bin := filepath.Join(home, "bin")
	t.Setenv("PATH", bin)
	fixtureFile(t, filepath.Join(home, "version"), "1.2.0\n")
	fixtureFile(t, filepath.Join(dir, "package.json"), `{"name":"`+pkg+`"}`)
	target := filepath.Join(dir, "bin", binary)
	fixtureFile(t, target, `#!/bin/sh
if [ "$1" = --version ]; then read -r v < "$HOME/version"; echo "$v"; exit; fi
echo "$*" >> "$HOME/actions"
echo 1.3.0 > "$HOME/version"
`)
	fixtureFile(t, filepath.Join(bin, "npm"), `#!/bin/sh
case "$1" in
ls) echo '{}' ;;
view) echo 1.3.0 ;;
*) echo "npm $*" >> "$HOME/actions"; exit 9 ;;
esac
`)
	if err := os.Symlink(target, filepath.Join(bin, binary)); err != nil {
		t.Fatal(err)
	}
	detectPlatform = func() model.PlatformInfo { return model.PlatformInfo{OS: runtime.GOOS, HasNpm: true} }
	runSelection = scanner.RunSelection
}

func TestGlobalAgentOwnUpdater(t *testing.T) {
	const bun = ".bun/install/global"
	const pnpm = ".local/share/pnpm/global/5"
	for _, tc := range []struct{ root, pkg, binary, want string }{
		{bun, "opencode-ai", "opencode", "upgrade -m bun"},
		{pnpm, "opencode-ai", "opencode", "upgrade -m pnpm"},
		{bun, "@anthropic-ai/claude-code", "claude", "update"},
		{pnpm, "@google/gemini-cli", "gemini", "update"},
		{bun, "@mimo-ai/cli", "mimo", "upgrade"},
		{"project/" + bun, "opencode-ai", "opencode", ""},
		{"project/" + pnpm, "opencode-ai", "opencode", ""},
		{".local/share/pnpm/bin/global/5", "opencode-ai", "opencode", ""},
		{bun, "@openai/codex", "codex", ""},
	} {
		t.Run(tc.root+"/"+tc.binary, func(t *testing.T) {
			globalAgentFixture(t, tc.root, tc.pkg, tc.binary)
			_, _, code, out := runItem(t, Config{Only: "agent", SkipPassword: true})
			actions, err := os.ReadFile(filepath.Join(os.Getenv("HOME"), "actions"))
			if tc.want == "" {
				if code != 2 || !os.IsNotExist(err) {
					t.Fatalf("unsafe update %q, code=%d %s", actions, code, out)
				}
			} else if code != 0 || string(actions) != tc.want+"\n" || !strings.Contains(out, "✓ Verified") {
				t.Fatalf("actions=%q code=%d %s", actions, code, out)
			}
		})
	}
}

func TestInactivePnpmHome(t *testing.T) {
	globalAgentFixture(t, ".local/share/pnpm/global/5", "opencode-ai", "opencode")
	t.Setenv("PNPM_HOME", t.TempDir())
	_, _, code, out := runItem(t, Config{Item: "OpenCode"})
	if code != 2 {
		t.Fatalf("inactive pnpm home accepted: %s", out)
	}
}

func TestPnpmStoreVersionChange(t *testing.T) {
	const root = ".local/share/pnpm/global/5"
	globalAgentFixture(t, root, "opencode-ai", "opencode")
	modules := filepath.Join(os.Getenv("HOME"), root, "node_modules")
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
		fixtureFile(t, next+"/bin/opencode", fixtureRead(t, old+"/bin/opencode"))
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
	for _, tc := range []struct {
		change string
		code   int
	}{{"same", 0}, {"switched", 2}, {"missing", 2}} {
		t.Run(tc.change, func(t *testing.T) {
			chosen, other := agentPair(t, "chosen")
			fixtureFile(t, filepath.Join(other, "version"), "1.3.0\n")
			dir := filepath.Join(chosen, "bin")
			if err := os.Chmod(dir, 0550); err != nil {
				t.Fatal(err)
			}
			defer func() { _ = os.Chmod(dir, 0750) }()
			executePreparedBatch = func(ctx context.Context, b *updater.PreparedUpdateBatch, o updater.Options) []*updater.Result {
				results := updater.ExecutePreparedBatch(ctx, b, o)
				switch tc.change {
				case "switched":
					t.Setenv("PATH", other+"/bin:"+dir)
				case "missing":
					t.Setenv("PATH", t.TempDir())
				}
				return results
			}
			cfg := Config{Only: "agent", SkipPassword: true}
			_, _, code, out := runItem(t, cfg)
			if code != tc.code || !strings.Contains(out, elevationSkipReason(cfg)) || strings.Contains(out, "✓ Verified") ||
				strings.Contains(out, "Verification incomplete") != (tc.code == 2) {
				t.Fatalf("code=%d %s", code, out)
			}
		})
	}
}
