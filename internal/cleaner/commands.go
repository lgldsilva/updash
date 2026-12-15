package cleaner

import (
	"context"
	"os"
	"os/exec"

	"github.com/lgldsilva/updash/internal/model"
)

// Static cleanup commands. The executor and Describe both read them from here,
// so the preview cannot drift from what actually runs.
const (
	nameAptCache      = "apt-cache"
	nameAptAutoremove = "apt-autoremove"
	namePacmanCache   = "pacman-cache"
	namePacmanOrphans = "pacman-orphans"
	nameSnapRetain    = "snap-retain"

	envBrewNoAutoremove = "HOMEBREW_NO_AUTOREMOVE=1"
	envLocaleC          = "LC_ALL=C"

	msgPackageOptIn = "package removal disabled: set UPDASH_PACKAGE_REMOVAL=1 to opt in"
	msgSnapOptIn    = "not retained: set UPDASH_SNAP_RETAIN=1 (changes snap configuration with sudo)"
	msgVolumeOptIn  = "not pruned: set UPDASH_DOCKER_VOLUME_PRUNE=1 to allow removing Docker local volumes"
)

var (
	brewCleanArgv     = []string{"brew", "cleanup", "-s"}
	aptCacheArgv      = []string{"apt-get", "autoclean"}
	goCacheArgv       = []string{"go", cleanCommand, "-cache"}
	npmCacheArgv      = []string{cleanerNpm, "cache", cleanCommand, "--force"}
	snapRetainArgv    = []string{"snap", "set", "system", "refresh.retain=2"}
	diskPressureSteps = [][]string{{"image", "prune", "-af"}, {"builder", "prune", "-af"}}
)

// brewCleanCmd runs brew cleanup with brew's own autoremove disabled, so it
// never uninstalls formulae that nobody approved (C7).
func brewCleanCmd(ctx context.Context) *exec.Cmd {
	return withEnv(commandContext(ctx, brewCleanArgv[0], brewCleanArgv[1:]...), envBrewNoAutoremove)
}

// withEnv adds KEY=VALUE overrides to the command environment, keeping the
// inherited environment when the command has none of its own yet.
func withEnv(cmd *exec.Cmd, overrides ...string) *exec.Cmd {
	env := cmd.Env
	if env == nil {
		env = os.Environ()
	}
	cmd.Env = append(env, overrides...)
	return cmd
}

// optOutResult reports an item that is disabled by policy: nothing ran, and
// the status says so without marking the run as failed.
func optOutResult(item *model.Item, msg string) *Result {
	item.Status = model.StatusInfo
	return &Result{Item: item, Success: true, Output: msg}
}

// failResult records a refusal or a probe failure on the item.
func failResult(item *model.Item, err error) *Result {
	item.Status = model.StatusError
	return &Result{Item: item, Success: false, Error: err.Error()}
}

// doneResult is a successful item that had nothing left to do.
func doneResult(item *model.Item, msg string) *Result {
	item.Status = model.StatusCleaned
	return &Result{Item: item, Success: true, Output: msg}
}
