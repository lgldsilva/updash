package retention

import (
	"context"
	"os"
	"os/exec"
	"strings"
)

// GitCommand runs git for project classification (see projectguard.go). The
// production value is runGit. The packages that execute it in tests (retention,
// scanner, cleaner) replace it with a strict mock in their TestMain; only
// fixtures under t.TempDir opt into runGit through withRealGit. cli, tui and
// cmd/updash import those packages but never reach git in tests: their TestMain
// panics on every scan or clean seam before it runs.
var GitCommand = runGit

// gitEnvAllowlist is the only parent environment forwarded to git. GIT_DIR,
// GIT_WORK_TREE, GIT_CONFIG_* and the rest are dropped so an inherited
// variable cannot redirect or reconfigure the probe.
var gitEnvAllowlist = []string{"PATH", "HOME", "XDG_CONFIG_HOME", "USERPROFILE", "SystemRoot"}

// runGit runs git in dir with fsmonitor disabled (a repository's
// core.fsmonitor hook would otherwise execute during ls-files), optional
// index locks off (the probe never writes), and the allowlisted environment.
func runGit(ctx context.Context, dir string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-c", "core.fsmonitor=false"}, args...)...)
	cmd.Dir = dir
	cmd.Env = gitEnv(os.Environ())
	return cmd.Output()
}

// gitEnv keeps the allowlisted entries of environ (names compared
// case-insensitively, as Windows does) and adds GIT_OPTIONAL_LOCKS=0.
func gitEnv(environ []string) []string {
	out := []string{"GIT_OPTIONAL_LOCKS=0"}
	for _, kv := range environ {
		name, _, _ := strings.Cut(kv, "=")
		for _, keep := range gitEnvAllowlist {
			if strings.EqualFold(name, keep) {
				out = append(out, kv)
				break
			}
		}
	}
	return out
}
