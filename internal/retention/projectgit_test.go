package retention

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// fakeGitDir installs a fake `git` on a private PATH. It records argv and the
// environment it received, then prints nothing and exits 0.
func fakeGitDir(t *testing.T) (argvFile, envFile string) {
	t.Helper()
	bin := t.TempDir()
	argvFile = filepath.Join(bin, "argv.txt")
	envFile = filepath.Join(bin, "env.txt")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > '" + argvFile + "'\nexport -p > '" + envFile + "'\nexit 0\n"
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o700); err != nil { //nolint:gosec // test fixture
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	return argvFile, envFile
}

// TestRunGit_hardenedInvocation is the D2 regression for the git seam: the
// production runner must disable fsmonitor, skip optional locks and forward
// only allowlisted environment (no GIT_DIR / GIT_CONFIG_* from the parent).
func TestRunGit_hardenedInvocation(t *testing.T) {
	argvFile, envFile := fakeGitDir(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("GIT_DIR", "/hostile/.git")
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "core.fsmonitor")
	t.Setenv("GIT_CONFIG_VALUE_0", "/hostile/hook")
	t.Setenv("GIT_WORK_TREE", "/hostile/tree")

	if _, err := runGit(context.Background(), t.TempDir(), "ls-files", "-z", "--", "."); err != nil {
		t.Fatal(err)
	}
	argv, err := os.ReadFile(argvFile)
	if err != nil {
		t.Fatal(err)
	}
	if want := "-c\ncore.fsmonitor=false\nls-files\n-z\n--\n.\n"; string(argv) != want {
		t.Fatalf("argv=%q want %q", argv, want)
	}
	env, err := os.ReadFile(envFile)
	if err != nil {
		t.Fatal(err)
	}
	for _, banned := range []string{"GIT_DIR", "GIT_CONFIG_COUNT", "GIT_CONFIG_KEY_0", "GIT_WORK_TREE", "hostile"} {
		if strings.Contains(string(env), banned) {
			t.Fatalf("inherited %s reached git:\n%s", banned, env)
		}
	}
	for name, value := range map[string]string{"GIT_OPTIONAL_LOCKS": "0", "HOME": home} {
		if !hasExport(string(env), name, value) {
			t.Fatalf("missing %s=%s in git env:\n%s", name, value, env)
		}
	}
}

// hasExport reports `export NAME=value` in the output of `export -p`, whose
// quoting differs between sh implementations ('v' under dash, "v" on macOS).
func hasExport(env, name, value string) bool {
	re := regexp.MustCompile(`export ` + name + `=['"]` + regexp.QuoteMeta(value) + `['"]`)
	return re.MatchString(env)
}

func TestGitEnvAllowlist(t *testing.T) {
	env := gitEnv([]string{
		"PATH=/bin", "HOME=/h", "XDG_CONFIG_HOME=/x", "USERPROFILE=C:\\u", "SystemRoot=C:\\w",
		"systemroot=C:\\w2", "GIT_DIR=/d", "LANG=C", "SSH_AUTH_SOCK=/s",
	})
	joined := strings.Join(env, "\n")
	for _, want := range []string{"PATH=/bin", "HOME=/h", "XDG_CONFIG_HOME=/x", "USERPROFILE=C:\\u", "SystemRoot=C:\\w", "GIT_OPTIONAL_LOCKS=0"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("%s missing from %q", want, joined)
		}
	}
	for _, banned := range []string{"GIT_DIR", "LANG", "SSH_AUTH_SOCK"} {
		if strings.Contains(joined, banned) {
			t.Fatalf("%s must not be forwarded: %q", banned, joined)
		}
	}
}

// withRealGit opts one test into the production runner. Only fixtures the
// test builds under t.TempDir, with HOME pointed there, may use it.
func withRealGit(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	t.Setenv("HOME", t.TempDir())
	old := GitCommand
	GitCommand = runGit
	t.Cleanup(func() { GitCommand = old })
}
