package scanner

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/lgldsilva/updash/internal/config"
	"github.com/lgldsilva/updash/internal/model"
)

// Opt-in cleanups that can remove packages, volumes or system configuration.
// Scans only simulate and list: nothing here runs with sudo or removes data.
const (
	nameAptAutoremove  = "apt-autoremove"
	nameSnapRetain     = "snap-retain"
	binAptGet          = "apt-get"
	dockerVolumesType  = "local volumes"
	msgVolumeOptIn     = "not pruned: set UPDASH_DOCKER_VOLUME_PRUNE=1 to list local volumes for removal"
	msgSnapOptIn       = "not retained: set UPDASH_SNAP_RETAIN=1 (changes snap configuration with sudo)"
	unverifiedMessage  = "unable to verify"
	pacmanNoMatchCode  = 1
	aptSimRemovePrefix = "Remv "
)

// aptAutoremoveItem lists exactly the packages `apt-get autoremove` would
// remove, from a simulation with LC_ALL=C so the Remv lines are stable.
// Opt-in: without UPDASH_PACKAGE_REMOVAL no item is produced.
func aptAutoremoveItem(ctx context.Context) *model.Item {
	if !config.PackageRemovalEnabled() {
		return nil
	}
	env := append(os.Environ(), "LC_ALL=C")
	out, err := execCommandEnv(ctx, env, binAptGet, "-s", "autoremove")
	if err != nil {
		return unverifiedItem(nameAptAutoremove, model.CatCache, err)
	}
	names := parseAptRemv(string(out))
	if len(names) == 0 {
		return nil
	}
	return &model.Item{
		Name:        nameAptAutoremove,
		Category:    model.CatCache,
		CurrentVer:  fmt.Sprintf("%d package(s)", len(names)),
		Status:      model.StatusCleanCandidate,
		RemoveCount: len(names),
		Details:     names,
		KeepPolicy:  "apt-get autoremove (simulated; approved names only)",
	}
}

// parseAptRemv extracts the package name of each "Remv <name> [...]" line.
func parseAptRemv(out string) []string {
	var names []string
	for _, line := range strings.Split(out, "\n") {
		if !strings.HasPrefix(line, aptSimRemovePrefix) {
			continue
		}
		if fields := strings.Fields(line); len(fields) >= 2 {
			names = append(names, fields[1])
		}
	}
	return names
}

// pacmanOrphansItem lists the orphans and the real removal set: `pacman -Qtdq`
// names the orphans, and `pacman -Rs --print` adds the dependencies a recursive
// removal would also take. Opt-in: no query runs without UPDASH_PACKAGE_REMOVAL.
func pacmanOrphansItem(ctx context.Context) *model.Item {
	if !config.PackageRemovalEnabled() {
		return nil
	}
	out, err := execCommand(ctx, binPacman, "-Qtdq")
	if err != nil {
		if isPacmanNoMatch(err, out) {
			return nil
		}
		return unverifiedItem(namePacmanOrphans, model.CatCache, err)
	}
	orphans := splitNonEmptyLines(string(out))
	if len(orphans) == 0 {
		return nil
	}
	closure, err := execCommand(ctx, binPacman, pacmanClosureArgs(orphans)...)
	if err != nil {
		return unverifiedItem(namePacmanOrphans, model.CatCache, err)
	}
	names := splitNonEmptyLines(string(closure))
	if len(names) == 0 {
		return unverifiedItem(namePacmanOrphans, model.CatCache, errors.New("empty removal closure"))
	}
	return &model.Item{
		Name:        namePacmanOrphans,
		Category:    model.CatCache,
		CurrentVer:  fmt.Sprintf("%d package(s)", len(names)),
		Status:      model.StatusCleanCandidate,
		RemoveCount: len(names),
		Details:     names,
		KeepPolicy:  "pacman -R approved names (orphans and their dependencies)",
	}
}

func pacmanClosureArgs(orphans []string) []string {
	args := []string{"-Rs", "--print", "--print-format", "%n"}
	return append(args, orphans...)
}

// isPacmanNoMatch reports `pacman -Qtdq` finding nothing: exit 1 with no
// output is the normal "no orphans" answer, not a failure.
func isPacmanNoMatch(err error, out []byte) bool {
	var exitErr *exec.ExitError
	return errors.As(err, &exitErr) && exitErr.ExitCode() == pacmanNoMatchCode && strings.TrimSpace(string(out)) == ""
}

// dockerDfItem builds the line for one `docker system df` row. Disabled cleanups
// stay visible without contributing candidates or reclaimable bytes.
func dockerDfItem(typ, size, reclaim string) *model.Item {
	it := &model.Item{
		Name:        "docker " + typ,
		Category:    model.CatDockerClean,
		CurrentVer:  size,
		Reclaimable: reclaim,
		Status:      model.StatusCleanCandidate,
		KeepPolicy:  config.DockerResourceKeepPolicy(typ),
	}
	switch {
	case typ == dockerVolumesType && !config.DockerVolumePruneEnabled():
		it.Log = msgVolumeOptIn
	case typ == "containers" && config.ContainerPrunePolicy().Skip:
		it.Log = it.KeepPolicy
	default:
		return it
	}
	it.Status = model.StatusInfo
	it.Reclaimable = ""
	return it
}

// snapRetainItem is the snap-retain line. It changes snap configuration with
// sudo, so it is a candidate only with UPDASH_SNAP_RETAIN.
func snapRetainItem() *model.Item {
	if !config.SnapRetainEnabled() {
		return &model.Item{Name: nameSnapRetain, Category: model.CatCache, Status: model.StatusInfo,
			CurrentVer: "disabled", Log: msgSnapOptIn}
	}
	return &model.Item{Name: nameSnapRetain, Category: model.CatCache, Status: model.StatusCleanCandidate,
		KeepPolicy: "keep 2 revisions"}
}

// unverifiedItem is a probe failure: the state is unknown, so nothing is
// offered for removal.
func unverifiedItem(name string, cat model.Category, cause error) *model.Item {
	return &model.Item{Name: name, Category: cat, Status: model.StatusUnverified,
		CurrentVer: unverifiedMessage, Error: errCause(cause)}
}

func splitNonEmptyLines(s string) []string {
	var out []string
	for _, line := range strings.Split(strings.TrimSpace(s), "\n") {
		if t := strings.TrimSpace(line); t != "" {
			out = append(out, t)
		}
	}
	return out
}
