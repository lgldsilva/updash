package cleaner

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strings"

	"github.com/lgldsilva/updash/internal/config"
	"github.com/lgldsilva/updash/internal/model"
)

// Package removal (C5, C7). Both items remove only the names the scan showed
// in Details. The fresh listing runs without sudo. A name outside Details, or a
// simulated side effect outside it, refuses the whole item before any
// privileged command starts.

const pacmanNoMatchCode = 1

// packageNameRe is the shape of an apt or pacman package name, with apt's
// optional ":arch" multiarch suffix. Anything else (a leading dash, a space, an
// option) is refused, so a name can never be read as an option of the removal
// command.
var packageNameRe = regexp.MustCompile(`^[A-Za-z0-9@_+][A-Za-z0-9@._+-]*(:[a-z0-9][a-z0-9-]*)?$`)

// cleanAptAutoremove removes the apt packages the scan listed.
func cleanAptAutoremove(ctx context.Context, item *model.Item, opts Options) *Result {
	if !config.PackageRemovalEnabled() {
		return optOutResult(item, msgPackageOptIn)
	}
	names, err := aptListing(ctx)
	if err != nil {
		return failResult(item, err)
	}
	if len(names) == 0 {
		return doneResult(item, "apt-autoremove: nothing to remove")
	}
	if err := approvedOnly(names, item.Details); err != nil {
		return failResult(item, err)
	}
	if err := aptSimulationStaysInside(ctx, names, item.Details); err != nil {
		return failResult(item, err)
	}
	argv := aptRemoveArgv(names)
	return runElevatedCmd(ctx, item, opts, argv[0], argv[1:]...)
}

// cleanPacmanOrphans removes the orphans and their removal closure, as listed.
func cleanPacmanOrphans(ctx context.Context, item *model.Item, opts Options) *Result {
	if !config.PackageRemovalEnabled() {
		return optOutResult(item, msgPackageOptIn)
	}
	names, err := pacmanListing(ctx)
	if err != nil {
		return failResult(item, err)
	}
	if len(names) == 0 {
		return doneResult(item, "pacman-orphans: nothing to remove")
	}
	if err := approvedOnly(names, item.Details); err != nil {
		return failResult(item, err)
	}
	argv := pacmanRemoveArgv(names)
	return runElevatedCmd(ctx, item, opts, argv[0], argv[1:]...)
}

// The argv below (without sudo) are shared by the executor and Describe.

// aptListArgv lists what `apt-get autoremove` would remove now.
var aptListArgv = []string{"apt-get", "-s", "autoremove"}

// aptSimulateArgv simulates removing names: apt would also take the dependents.
func aptSimulateArgv(names []string) []string {
	return append([]string{"apt-get", "-s", "remove", "--"}, names...)
}

// aptRemoveArgv removes exactly names.
func aptRemoveArgv(names []string) []string {
	return append([]string{"apt-get", "remove", "-y", "--"}, names...)
}

// pacmanOrphanArgv lists the orphans; exit 1 with no output means none.
var pacmanOrphanArgv = []string{"pacman", "-Qtdq"}

// pacmanClosureArgv prints the removal closure of orphans without removing it.
func pacmanClosureArgv(orphans []string) []string {
	return append([]string{"pacman", "-Rs", "--print", "--print-format", "%n"}, orphans...)
}

// pacmanRemoveArgv removes exactly names: no -s (no cascade) and no -n.
func pacmanRemoveArgv(names []string) []string {
	return append([]string{"pacman", "-R", "--noconfirm", "--"}, names...)
}

// aptListing returns the packages `apt-get autoremove` would remove now.
func aptListing(ctx context.Context) ([]string, error) {
	out, err := probeOutput(ctx, aptListArgv)
	if err != nil {
		return nil, err
	}
	return validNames(parseAptRemv(string(out)))
}

// aptSimulationStaysInside simulates removing names and refuses when apt would
// also take a package outside approved (for example a dependent).
func aptSimulationStaysInside(ctx context.Context, names, approved []string) error {
	out, err := probeOutput(ctx, aptSimulateArgv(names))
	if err != nil {
		return err
	}
	if installed := parseAptInst(string(out)); len(installed) > 0 {
		return fmt.Errorf("refusing: the simulated removal would also install %d package(s) (%s); apt would change the system beyond the scanned list", len(installed), strings.Join(installed, ", "))
	}
	removed, err := validNames(parseAptRemv(string(out)))
	if err != nil {
		return err
	}
	return approvedOnly(removed, approved)
}

// pacmanListing returns the orphans and their removal closure as they are now.
func pacmanListing(ctx context.Context) ([]string, error) {
	orphanOut, err := probeOutput(ctx, pacmanOrphanArgv)
	if err != nil {
		if pacmanNoOrphans(err, orphanOut) {
			return nil, nil
		}
		return nil, err
	}
	orphans, err := validNames(splitLines(string(orphanOut)))
	if err != nil || len(orphans) == 0 {
		return nil, err
	}
	closure, err := probeOutput(ctx, pacmanClosureArgv(orphans))
	if err != nil {
		return nil, err
	}
	return validNames(splitLines(string(closure)))
}

// probeOutput runs a read-only query without sudo, in the C locale so the
// parsed output is stable.
func probeOutput(ctx context.Context, argv []string) ([]byte, error) {
	if err := gateErr(ctx); err != nil {
		return nil, err
	}
	return withEnv(commandContext(ctx, argv[0], argv[1:]...), envLocaleC).Output()
}

// pacmanNoOrphans reports `pacman -Qtdq` finding nothing: exit 1 with no output.
func pacmanNoOrphans(err error, out []byte) bool {
	var exitErr *exec.ExitError
	return errors.As(err, &exitErr) && exitErr.ExitCode() == pacmanNoMatchCode && strings.TrimSpace(string(out)) == ""
}

// parseAptRemv extracts the package name of each "Remv <name> [...]" line.
func parseAptRemv(out string) []string {
	var names []string
	for _, line := range strings.Split(out, "\n") {
		if fields := strings.Fields(line); len(fields) >= 2 && fields[0] == "Remv" {
			names = append(names, fields[1])
		}
	}
	return names
}

// parseAptInst extracts the package name of each "Inst <name> [...]" line: a
// simulated install that a removal would trigger.
func parseAptInst(out string) []string {
	var names []string
	for _, line := range strings.Split(out, "\n") {
		if fields := strings.Fields(line); len(fields) >= 2 && fields[0] == "Inst" {
			names = append(names, fields[1])
		}
	}
	return names
}

// validNames refuses the whole list when one entry is not a package name.
func validNames(names []string) ([]string, error) {
	for _, n := range names {
		if !packageNameRe.MatchString(n) {
			return nil, fmt.Errorf("refusing: %q is not a package name", n)
		}
	}
	return names, nil
}

// approvedOnly refuses when a name is not in the list the scan showed.
func approvedOnly(names, approved []string) error {
	allowed := make(map[string]bool, len(approved))
	for _, a := range approved {
		allowed[a] = true
	}
	for _, n := range names {
		if !allowed[n] {
			return fmt.Errorf("refusing: %q was not in the scanned list (the system changed after the preview)", n)
		}
	}
	return nil
}

func splitLines(s string) []string {
	var out []string
	for _, line := range strings.Split(strings.TrimSpace(s), "\n") {
		if t := strings.TrimSpace(line); t != "" {
			out = append(out, t)
		}
	}
	return out
}
