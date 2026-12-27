package cleaner

import (
	"strings"

	"github.com/lgldsilva/updash/internal/config"
	"github.com/lgldsilva/updash/internal/model"
)

const (
	nameEphemeralReap = "docker ephemeral-reap"
	nameDiskPressure  = "disk-pressure"
	nameContainerLogs = "container-logs"
	ephemeralStopTime = "10"
)

// Describe returns the commands that cleaning item runs, one per line, in
// execution order (C10). The CLI and the TUI show it before the user confirms.
//
// Format:
//   - a line is the argv joined by single spaces, exactly as the executor runs it;
//   - "sudo " prefixes a command that runs elevated;
//   - "VAR=value " prefixes a command that runs with that environment override;
//   - "<orphans>" stands for a value known only at clean time (the orphan
//     listing that feeds the closure probe);
//   - "remove <path>" is a scan-approved path. The cleaner removes the subset
//     it recomputes as stale, never more;
//   - "truncate <path>" is a scan-approved container log, truncated only if it
//     is still over the threshold at clean time;
//   - an empty result means nothing runs: the opt-in is off, the item has no
//     approved names, or the category has no command.
//
// Describe is pure: it runs no command.
func Describe(item *model.Item) []string {
	if item == nil {
		return nil
	}
	switch item.Category {
	case model.CatCache:
		return describeCache(item)
	case model.CatSDKMAN, model.CatSDKClean, model.CatVSCodeClean:
		return describePaths(item.Paths)
	case model.CatDockerClean:
		return describeDocker(item)
	case model.CatHomelabClean:
		return describeHomelab(item)
	default:
		return nil
	}
}

func describeCache(item *model.Item) []string {
	name := item.Name
	switch {
	case name == nameAptCache:
		return []string{commandLine(true, aptCacheArgv)}
	case name == nameAptAutoremove:
		return describeAptAutoremove(item)
	case name == namePacmanOrphans:
		return describePacmanOrphans(item)
	case name == nameSnapRetain:
		return optIn(config.SnapRetainEnabled(), []string{commandLine(true, snapRetainArgv)})
	case strings.HasPrefix(name, "brew"):
		return []string{envBrewNoAutoremove + " " + commandLine(false, brewCleanArgv)}
	case strings.HasPrefix(name, "go"):
		return []string{commandLine(false, goCacheArgv)}
	case strings.HasPrefix(name, cleanerNpm):
		return append([]string{commandLine(false, npmCacheArgv)}, describePaths(item.Paths)...)
	case strings.HasPrefix(name, "pacman"), strings.HasPrefix(name, "yay"):
		return describePackageCache(item)
	case strings.HasPrefix(name, "win"):
		return []string{commandLine(false, windowsCleanArgv(name))}
	default:
		return nil
	}
}

func describePackageCache(item *model.Item) []string {
	argv := pacmanCleanCmdForItem(item.Name)
	if argv == nil {
		return nil
	}
	return []string{commandLine(pacmanCleanNeedsRoot(item.Name), argv)}
}

func describeAptAutoremove(item *model.Item) []string {
	if !config.PackageRemovalEnabled() || len(item.Details) == 0 {
		return nil
	}
	return []string{
		commandLine(false, aptListArgv),
		commandLine(false, aptSimulateArgv(item.Details)),
		commandLine(true, aptRemoveArgv(item.Details)),
	}
}

func describePacmanOrphans(item *model.Item) []string {
	if !config.PackageRemovalEnabled() || len(item.Details) == 0 {
		return nil
	}
	return []string{
		commandLine(false, pacmanOrphanArgv),
		commandLine(false, pacmanClosureArgv([]string{"<orphans>"})),
		commandLine(true, pacmanRemoveArgv(item.Details)),
	}
}

func describeDocker(item *model.Item) []string {
	switch {
	case item.Name == nameEphemeralReap:
		return describeEphemeralReap(item)
	case isVolumeItem(item.Name):
		return optIn(config.DockerVolumePruneEnabled(), dockerLine(item.Name))
	default:
		return dockerLine(item.Name)
	}
}

// describeEphemeralReap lists the stop and remove of each scanned container.
// The uptime check runs at clean time, so a listed container may be spared.
func describeEphemeralReap(item *model.Item) []string {
	if len(config.DockerEphemeralPatterns()) == 0 {
		return nil
	}
	var lines []string
	for _, d := range item.Details {
		id := containerID(d)
		if id == "" {
			continue
		}
		lines = append(lines,
			commandLine(false, []string{cleanerDocker, "stop", "-t", ephemeralStopTime, id}),
			commandLine(false, []string{cleanerDocker, "rm", id}))
	}
	return lines
}

// containerID extracts the id from a scanned "name (id)" entry.
func containerID(entry string) string {
	open := strings.LastIndex(entry, " (")
	if open < 0 || !strings.HasSuffix(entry, ")") {
		return ""
	}
	return entry[open+2 : len(entry)-1]
}

func describeHomelab(item *model.Item) []string {
	switch item.Name {
	case nameDiskPressure:
		lines := make([]string, 0, len(diskPressureSteps))
		for _, argv := range diskPressureSteps {
			lines = append(lines, commandLine(false, append([]string{cleanerDocker}, argv...)))
		}
		return lines
	case nameContainerLogs:
		// Only the scan-listed logs are truncated, each if still over the threshold.
		return truncateLines(item.Paths)
	default:
		return describePaths(item.Paths)
	}
}

// dockerLine is the docker command for an item name (see dockerPruneArgsForItem).
func dockerLine(name string) []string {
	args := dockerPruneArgsForItem(name)
	if len(args) == 0 {
		return []string{config.DockerResourceKeepPolicy(name)}
	}
	return []string{commandLine(false, append([]string{cleanerDocker}, args...))}
}

// truncateLines renders one "truncate <path>" line per container log path.
func truncateLines(paths []string) []string {
	lines := make([]string, 0, len(paths))
	for _, p := range paths {
		lines = append(lines, "truncate "+p)
	}
	return lines
}

func describePaths(paths []string) []string {
	lines := make([]string, 0, len(paths))
	for _, p := range paths {
		lines = append(lines, "remove "+p)
	}
	return lines
}

// commandLine renders argv as the executor runs it, with the sudo prefix.
func commandLine(elevated bool, argv []string) string {
	line := strings.Join(argv, " ")
	if elevated {
		return "sudo " + line
	}
	return line
}

func optIn(enabled bool, lines []string) []string {
	if !enabled {
		return nil
	}
	return lines
}

// isVolumeItem reports a Docker local-volume item, which needs its own opt-in.
func isVolumeItem(name string) bool {
	return strings.Contains(name, "volume")
}
