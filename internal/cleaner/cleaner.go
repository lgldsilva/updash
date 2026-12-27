// Package cleaner executes smart cleanup operations (retention policies, cache cleaning).
package cleaner

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/lgldsilva/updash/internal/config"
	"github.com/lgldsilva/updash/internal/model"
	"github.com/lgldsilva/updash/internal/retention"
)

// Result holds the outcome of a cleanup operation.
type Result struct {
	Item              *model.Item
	Success           bool
	Output            string
	Error             string
	BytesFreed        int64 // disk space reclaimed when measurable
	RemovedContainers int   // confirmed individual docker rm successes, even on partial failure
}

// CleanAllWithOptions runs cleanup with the given execution options.
func CleanAllWithOptions(ctx context.Context, items []*model.Item, opts Options) []*Result {
	var results []*Result
	for _, it := range items {
		results = append(results, CleanOne(ctx, it, opts))
	}
	return results
}

// CleanOne cleans a single item. An item the user cancelled before it starts
// is not started. A running item is not killed by the cancel: its commands
// finish, but the next command or path does not start. The item timeout applies.
func CleanOne(ctx context.Context, item *model.Item, opts Options) *Result {
	if err := gateErr(ctx); err != nil {
		return notStarted(item, err)
	}
	run, cancel := runContext(ctx, ItemTimeout(item))
	defer cancel()
	return cleanOne(run, item, opts)
}

func cleanOne(ctx context.Context, item *model.Item, opts Options) *Result {
	item.Status = model.StatusCleaning

	switch item.Category {
	case model.CatCache:
		return cleanCache(ctx, item, opts)
	case model.CatSDKMAN, model.CatSDKClean:
		return cleanSDKMAN(ctx, item, opts)
	case model.CatDockerClean:
		if item.Name == "docker ephemeral-reap" {
			return cleanDockerEphemeral(ctx, item, opts)
		}
		return cleanDocker(ctx, item, opts)
	case model.CatVSCodeClean:
		return cleanVSCodeExt(ctx, item, opts)
	case model.CatHomelabClean:
		return cleanHomelab(ctx, item, opts)
	default:
		return &Result{
			Item:    item,
			Success: false,
			Error:   fmt.Sprintf("no cleaner for category %s", item.Category),
		}
	}
}

// pacmanCleanCmdForItem maps a pacman/yay cleanup item name to its command
// (argv without sudo). Pure routing — no I/O.
func pacmanCleanCmdForItem(name string) []string {
	switch {
	case name == namePacmanOrphans:
		// Orphans are removed by name in packages.go, never by a cache command.
		return nil
	case strings.HasPrefix(name, "pacman"):
		return []string{"paccache", "-rk2"}
	case strings.HasPrefix(name, "yay"):
		return []string{"yay", "-Sc", "--aur", "--noconfirm"}
	default:
		return nil
	}
}

// pacmanCleanNeedsRoot is true for the pacman package cache and orphans.
// The yay build cache lives in ~/.cache/yay and must not run as root
// (yay refuses, or would clean /root/.cache/yay instead).
func pacmanCleanNeedsRoot(name string) bool {
	return strings.HasPrefix(name, "pacman")
}

// cleanCache routes a cache or package item. Package items are matched by
// exact name first: a prefix would send apt-autoremove and pacman-orphans to
// the cache commands (C5, C7).
func cleanCache(ctx context.Context, item *model.Item, opts Options) *Result {
	if run := packageCleaner(item.Name); run != nil {
		return run(ctx, item, opts)
	}
	return cleanToolCache(ctx, item, opts)
}

type itemCleaner func(context.Context, *model.Item, Options) *Result

// packageCleaner returns the handler for a package or system item, or nil.
func packageCleaner(name string) itemCleaner {
	switch {
	case name == nameAptCache:
		return cleanAptCache
	case name == nameAptAutoremove:
		return cleanAptAutoremove
	case name == namePacmanOrphans:
		return cleanPacmanOrphans
	case name == nameSnapRetain:
		return cleanSnapRetain
	case strings.HasPrefix(name, "pacman"), strings.HasPrefix(name, "yay"):
		return cleanPacman
	}
	return nil
}

// cleanToolCache handles the brew, go, npm and Windows caches.
func cleanToolCache(ctx context.Context, item *model.Item, opts Options) *Result {
	switch {
	case strings.HasPrefix(item.Name, "brew"):
		return runCmdWithBuilder(ctx, item, brewCleanCmd(ctx), opts)
	case strings.HasPrefix(item.Name, "go"):
		return runCmd(ctx, item, opts, goCacheArgv[0], goCacheArgv[1:]...)
	case strings.HasPrefix(item.Name, cleanerNpm):
		return cleanNpm(ctx, item, opts)
	case strings.HasPrefix(item.Name, "win"):
		return cleanWindowsCache(ctx, item, opts)
	default:
		return &Result{
			Item:    item,
			Success: true,
			Output:  fmt.Sprintf("%s: cleaned", item.Name),
		}
	}
}

// cleanAptCache only autocleans the package cache; removing packages is
// apt-autoremove's job, behind its own opt-in (C5).
func cleanAptCache(ctx context.Context, item *model.Item, opts Options) *Result {
	return runMultiElevatedCmd(ctx, item, opts, aptCacheArgv)
}

// cleanSnapRetain changes the snap refresh policy with sudo, so it needs its
// own opt-in (C8).
func cleanSnapRetain(ctx context.Context, item *model.Item, opts Options) *Result {
	if !config.SnapRetainEnabled() {
		return optOutResult(item, msgSnapOptIn)
	}
	return runElevatedCmd(ctx, item, opts, snapRetainArgv[0], snapRetainArgv[1:]...)
}

// cleanPacman runs the pacman/yay cache and orphan cleanup commands.
// Orphan removal and the pacman package cache need root (elevated); the yay
// build cache in ~/.cache/yay is user-owned.
func cleanPacman(ctx context.Context, item *model.Item, opts Options) *Result {
	argv := pacmanCleanCmdForItem(item.Name)
	if len(argv) == 0 {
		return &Result{Item: item, Success: false, Error: "cannot parse pacman item: " + item.Name}
	}
	if pacmanCleanNeedsRoot(item.Name) {
		return runElevatedCmd(ctx, item, opts, argv[0], argv[1:]...)
	}
	return runCmd(ctx, item, opts, argv[0], argv[1:]...)
}

const (
	fmtErrLine           = "error: %s\n"
	errCleanupIncomplete = "cleanup incomplete"
)

// cleanSDKMAN removes old SDKMAN versions, keeping only the latest per major.
// It removes only the versions the scan listed in item.Paths.
func cleanSDKMAN(ctx context.Context, item *model.Item, opts Options) *Result {
	parts := strings.Fields(item.Name)
	if len(parts) < 2 {
		return &Result{Item: item, Success: false, Error: fmt.Sprintf("cannot parse SDKMAN item: %s", item.Name)}
	}
	candidate, major := parts[0], parts[1]
	verDir := filepath.Join(os.Getenv(cleanerHome), ".sdkman", "candidates", candidate)
	entries, err := os.ReadDir(verDir)
	if err != nil {
		return &Result{Item: item, Success: false, Error: err.Error()}
	}
	if item.CurrentVer == "" {
		// A stale or crafted item without a version to keep would remove the
		// whole major. Fail closed.
		item.Status = model.StatusError
		return &Result{Item: item, Success: false, Error: "refusing SDKMAN cleanup without a version to keep"}
	}
	defaultVer, known := retention.SDKMANDefaultVersion(verDir)
	if !known {
		item.Status = model.StatusError
		return &Result{Item: item, Success: false, Error: "refusing SDKMAN cleanup: cannot identify the sdk default (current is not a symlink)"}
	}
	removals := sdkmanRemovals(entries, major, item.CurrentVer, defaultVer)
	removals = scopedVersions(verDir, removals, item.Paths)
	if len(removals) == 0 {
		return &Result{Item: item, Success: true, Output: fmt.Sprintf("%s %s: nothing to remove", candidate, major)}
	}
	return sdkmanRemoveVersions(ctx, item, candidate, verDir, removals, opts)
}

// sdkmanRemoveVersions uninstalls removals one by one. Once the user cancelled,
// the versions not yet reached stay installed and the result says so.
func sdkmanRemoveVersions(ctx context.Context, item *model.Item, candidate, verDir string, removals []string, opts Options) *Result {
	var allOutput strings.Builder
	var freed int64
	for i, ver := range removals {
		if err := gateErr(ctx); err != nil {
			item.Status = model.StatusError
			return &Result{Item: item, Success: false, Error: cancelledLeft(len(removals) - i), Output: allOutput.String(), BytesFreed: freed}
		}
		size := retention.DirSize(filepath.Join(verDir, ver))
		if err := sdkUninstallOne(ctx, candidate, ver, opts, &allOutput); err != nil {
			item.Status = model.StatusError
			return &Result{Item: item, Success: false, Error: err.Error(), Output: allOutput.String(), BytesFreed: freed}
		}
		freed += size
	}
	item.Status = model.StatusCleaned
	item.Freed = FormatBytes(freed)
	return &Result{Item: item, Success: true, Output: allOutput.String(), BytesFreed: freed}
}

// sdkmanRemovals lists versions of major to uninstall, keeping keepVer (the
// newest) and defaultVer (the `current` symlink target, possibly older).
func sdkmanRemovals(entries []os.DirEntry, major, keepVer, defaultVer string) []string {
	var removals []string
	for _, entry := range entries {
		if !entry.IsDir() || entry.Name() == "current" {
			continue
		}
		ver := entry.Name()
		if getMajorVersion(ver) == major && ver != keepVer && ver != defaultVer {
			removals = append(removals, ver)
		}
	}
	return removals
}

func sdkUninstallOne(ctx context.Context, candidate, ver string, opts Options, out *strings.Builder) error {
	safeCandidate := sanitizeIdent(candidate)
	safeVer := sanitizeIdent(ver)
	cmd := commandContext(ctx, "bash", "-c",
		fmt.Sprintf("source $HOME/.sdkman/bin/sdkman-init.sh && sdk uninstall %s %s", safeCandidate, safeVer))
	if opts.Verbose || opts.Interactive {
		configureCmd(opts, cmd)
		fmt.Fprintf(out, "removing %s %s...\n", candidate, ver)
		if err := cmd.Run(); err != nil {
			fmt.Fprintf(out, fmtErrLine, err)
			return fmt.Errorf("sdk uninstall %s %s failed", candidate, ver)
		}
		return nil
	}
	combined, err := cmd.CombinedOutput()
	fmt.Fprintf(out, "removed %s %s\n", candidate, ver)
	out.Write(combined)
	if err != nil {
		fmt.Fprintf(out, fmtErrLine, err)
		return fmt.Errorf("sdk uninstall %s %s failed", candidate, ver)
	}
	return nil
}

// cleanDocker prunes Docker resources.
// CLI args come from config.Docker*PruneArgs (pure policy, unit-tested).
// Builder mode (age|all): see UPDASH_DOCKER_BUILDER_MODE — "all" for CI/homelab.
func cleanDocker(ctx context.Context, item *model.Item, opts Options) *Result {
	if isVolumeItem(item.Name) && !config.DockerVolumePruneEnabled() {
		// Volumes hold data (databases, uploads). Without the opt-in nothing is pruned (C8).
		return optOutResult(item, msgVolumeOptIn)
	}
	args := dockerPruneArgsForItem(item.Name)
	if len(args) == 0 {
		return cleanWithoutPrune(ctx, item)
	}
	return runCmd(ctx, item, opts, cleanerDocker, args...)
}

// splitDockerPSLine parses "<id>\t<names>\t<running-for>".
func splitDockerPSLine(line string) (id, name, runningFor string, ok bool) {
	parts := strings.Split(line, "\t")
	if len(parts) != 3 {
		return "", "", "", false
	}
	return parts[0], parts[1], parts[2], true
}

// matchesAnyPattern reports whether name matches any comma-separated glob
// from UPDASH_DOCKER_EPHEMERAL_PATTERNS (case-insensitive, like docker names).
func matchesAnyPattern(name string, patterns []string) bool {
	lower := strings.ToLower(name)
	for _, p := range patterns {
		if ok, err := filepath.Match(strings.ToLower(p), lower); err == nil && ok {
			return true
		}
	}
	return false
}

// parseDockerRunningFor converts docker's human RunningFor ("2 days",
// "About a minute", "3 hours") into a duration estimate. Conservative:
// unknown units parse to 0 so the container is spared.
func parseDockerRunningFor(s string) (time.Duration, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.TrimPrefix(s, "about ")
	s = strings.TrimSuffix(s, " ago")
	fields := strings.Fields(s)
	if len(fields) < 2 {
		return 0, fmt.Errorf("unparsable running-for %q", s)
	}
	var value int64
	if fields[0] == "a" || fields[0] == "an" {
		value = 1
	} else {
		v, err := strconv.ParseInt(fields[0], 10, 64)
		if err != nil {
			return 0, fmt.Errorf("unparsable running-for %q", s)
		}
		value = v
	}
	unit := strings.TrimSuffix(fields[1], "s")
	switch unit {
	case "second":
		return time.Duration(value) * time.Second, nil
	case "minute":
		return time.Duration(value) * time.Minute, nil
	case "hour":
		return time.Duration(value) * time.Hour, nil
	case "day":
		return time.Duration(value) * 24 * time.Hour, nil
	case "week", "month", "year":
		// Weeks/months/years are far beyond any ephemeral TTL — treat as large.
		return 365 * 24 * time.Hour, nil
	default:
		return 0, fmt.Errorf("unknown unit %q", unit)
	}
}

// dockerPruneArgsForItem maps a cleanup item name to docker subcommand args
// (everything after "docker"). Pure routing — no I/O.
func dockerPruneArgsForItem(name string) []string {
	switch {
	case strings.Contains(name, "images"):
		return config.DockerImagePruneArgs()
	case strings.Contains(name, "builder") || strings.Contains(name, "build"):
		return config.DockerBuilderPruneArgs()
	case strings.Contains(name, "container"):
		return config.DockerContainerPruneArgs()
	case strings.Contains(name, "volume"):
		return config.DockerVolumePruneArgs()
	default:
		return nil
	}
}

// rootNote explains a permission wall on container logs (C11). It names the
// daemon setting that caps growth; it does not suggest running updash as root.
func rootNote(n int) string {
	return fmt.Sprintf("%d log(s) need root to truncate; cap their growth with the Docker daemon's json-file log-opts max-size instead\n", n)
}

// cleanVSCodeExt removes old versions of VS Code extensions. Only the version
// directories that the scan listed in item.Paths are removed.
func cleanVSCodeExt(ctx context.Context, item *model.Item, _ Options) *Result {
	candidates := vscodeExtDirs()
	if len(candidates) == 0 {
		return &Result{Item: item, Success: true, Output: "no extension directories found"}
	}
	extName := strings.TrimSpace(strings.TrimPrefix(item.Name, "ext: "))
	if extName == "" {
		return &Result{Item: item, Success: false, Error: "cannot parse extension name"}
	}
	var allOutput strings.Builder
	failed := false
	var freed int64
	for _, extDir := range candidates {
		olds, bad := pruneOldExtVersions(extDir, extName, &allOutput)
		failed = failed || bad
		n, rmFailed := removeExtVersions(ctx, extDir, olds, item.Paths, &allOutput)
		freed += n
		failed = failed || rmFailed
	}
	item.Freed = FormatBytes(freed)
	if failed {
		item.Status = model.StatusError
		return &Result{Item: item, Success: false, Error: "some extension versions could not be removed", Output: allOutput.String(), BytesFreed: freed}
	}
	item.Status = model.StatusCleaned
	return &Result{Item: item, Success: true, Output: allOutput.String(), BytesFreed: freed}
}

func vscodeExtDirs() []string {
	home := os.Getenv(cleanerHome)
	var candidates []string
	for _, dir := range []string{
		filepath.Join(home, ".antigravity", "extensions"),
		filepath.Join(home, ".antigravity-ide", "extensions"),
	} {
		if _, err := os.Stat(dir); err == nil {
			candidates = append(candidates, dir)
		}
	}
	return candidates
}

// pruneOldExtVersions lists extName's directories that the editor no longer
// uses, keeping the active install from extensions.json (or the newest when
// there is no manifest). It removes nothing; an unreadable manifest yields no
// candidates and failed=true.
func pruneOldExtVersions(extDir, extName string, out *strings.Builder) (olds []string, failed bool) {
	entries, err := os.ReadDir(extDir)
	if err != nil {
		return nil, false
	}
	re := regexp.MustCompile(fmt.Sprintf(`^%s-(\d+\.\d+\.\d+)(?:-.+)?$`, regexp.QuoteMeta(extName)))
	var versions []string
	for _, entry := range entries {
		if entry.IsDir() && re.MatchString(entry.Name()) {
			versions = append(versions, entry.Name())
		}
	}
	if len(versions) <= 1 {
		return nil, false
	}
	active, _, err := retention.VSCodeActiveExtensionDirs(extDir)
	if err != nil {
		fmt.Fprintf(out, "error removing %s: cannot tell the active version: %v\n", extName, err)
		return nil, true
	}
	sort.Slice(versions, func(i, j int) bool {
		return compareVersions(extractVersion(versions[i]), extractVersion(versions[j])) > 0
	})
	keep := make(map[string]bool)
	for _, d := range retention.KeepExtensionDirs(versions, active) {
		keep[d] = true
	}
	for _, old := range versions {
		if !keep[old] {
			olds = append(olds, old)
		}
	}
	return olds, false
}

// removeExtVersions removes the old version directories that the scan approved
// (item.Paths) and stops once the user cancelled.
func removeExtVersions(ctx context.Context, extDir string, olds, approved []string, out *strings.Builder) (freed int64, failed bool) {
	scope := newPathScope(approved)
	for _, old := range olds {
		full := filepath.Join(extDir, old)
		if !scope.has(full) {
			continue
		}
		removed, n, errs := removeScoped(ctx, []string{full})
		freed += n
		if len(errs) > 0 || removed == 0 {
			fmt.Fprintf(out, "error removing %s: %s\n", old, strings.Join(errs, "; "))
			failed = true
		} else {
			fmt.Fprintf(out, "removed %s\n", old)
		}
	}
	return freed, failed
}

// --- Helpers ---

func runElevatedCmd(ctx context.Context, item *model.Item, opts Options, name string, args ...string) *Result {
	return runCmdWithBuilder(ctx, item, sudoCommand(ctx, name, args...), opts)
}

func runCmd(ctx context.Context, item *model.Item, opts Options, name string, args ...string) *Result {
	return runCmdWithBuilder(ctx, item, commandContext(ctx, name, args...), opts)
}

func runCmdWithBuilder(ctx context.Context, item *model.Item, cmd *exec.Cmd, opts Options) *Result {
	if err := gateErr(ctx); err != nil {
		return notStarted(item, err)
	}
	paths := cacheMeasurePaths(item)
	before := measurePaths(ctx, paths)
	result := executeCmd(ctx, item, cmd, opts)
	attachFreed(ctx, item, result, before)
	return result
}

func executeCmd(_ context.Context, item *model.Item, cmd *exec.Cmd, opts Options) *Result {
	var stdout, stderr bytes.Buffer
	if opts.Verbose || opts.Interactive {
		configureCmd(opts, cmd)
	} else {
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
	}

	err := cmd.Run()
	result := &Result{Item: item}

	if err != nil {
		result.Success = false
		result.Error = err.Error()
		result.Output = stderr.String() + stdout.String()
		item.Status = model.StatusError
	} else {
		result.Success = true
		result.Output = stdout.String()
		item.Status = model.StatusCleaned
	}

	return result
}

func attachFreed(ctx context.Context, item *model.Item, result *Result, before int64) {
	if !result.Success {
		return
	}
	result.BytesFreed = computeBytesFreed(ctx, item, result.Output, before)
	if result.BytesFreed > 0 {
		item.Freed = FormatBytes(result.BytesFreed)
	} else {
		item.Freed = "0B"
	}
}

// cleanNpm clears the npm content cache (always, it is a whole-cache command)
// and then removes the stale npx extraction dirs that the scan listed.
func cleanNpm(ctx context.Context, item *model.Item, opts Options) *Result {
	if err := gateErr(ctx); err != nil {
		return notStarted(item, err)
	}
	paths := cacheMeasurePaths(item)
	before := measurePaths(ctx, paths)

	result := executeCmd(ctx, item, commandContext(ctx, npmCacheArgv[0], npmCacheArgv[1:]...), opts)
	if result.Success {
		out, err := cleanScopedNpx(ctx, item)
		result.Output += out
		if err != nil {
			result.Success = false
			result.Error = err.Error()
			item.Status = model.StatusError
		}
	}

	attachFreed(ctx, item, result, before)
	return result
}

// cleanScopedNpx removes the stale _npx entries that are also in item.Paths.
// Any failure, including a stop by the user's cancel, is returned as an error
// so the item fails instead of reporting a clean that did not happen.
func cleanScopedNpx(ctx context.Context, item *model.Item) (string, error) {
	npxDir := filepath.Join(os.Getenv(cleanerHome), ".npm", "_npx")
	stale := scopedPaths(staleNpxDirs(npxDir, time.Now()), item.Paths)
	_, _, errs := removeScoped(ctx, stale)
	if len(errs) == 0 {
		return "", nil
	}
	var b strings.Builder
	for _, e := range errs {
		fmt.Fprintf(&b, "npx remove: %s\n", e)
	}
	return b.String(), errors.New("npx cache cleanup incomplete: " + strings.Join(errs, "; "))
}

func runMultiElevatedCmd(ctx context.Context, item *model.Item, opts Options, cmds ...[]string) *Result {
	var allOutput strings.Builder
	var lastErr error
	for i, args := range cmds {
		if err := gateErr(ctx); err != nil {
			lastErr = err
			fmt.Fprintf(&allOutput, fmtErrLine, cancelledLeft(len(cmds)-i))
			break
		}
		cmd := sudoCommand(ctx, args[0], args[1:]...)
		if opts.Verbose || opts.Interactive {
			configureCmd(opts, cmd)
			if err := cmd.Run(); err != nil {
				lastErr = err
				fmt.Fprintf(&allOutput, fmtErrLine, err)
			}
		} else {
			out, err := cmd.CombinedOutput()
			allOutput.Write(out)
			if err != nil {
				lastErr = err
				fmt.Fprintf(&allOutput, fmtErrLine, err)
			}
		}
	}
	result := &Result{
		Item:   item,
		Output: allOutput.String(),
	}
	if lastErr != nil {
		result.Success = false
		result.Error = lastErr.Error()
		item.Status = model.StatusError
	} else {
		result.Success = true
		item.Status = model.StatusCleaned
	}
	return result
}

func getMajorVersion(ver string) string {
	re := regexp.MustCompile(`^(\d+)`)
	m := re.FindString(ver)
	return m
}

func extractVersion(dirName string) string {
	re := regexp.MustCompile(`-(\d+\.\d+\.\d+)`)
	m := re.FindStringSubmatch(dirName)
	if len(m) >= 2 {
		return m[1]
	}
	return ""
}

func compareVersions(a, b string) int {
	aParts := parseVersionParts(a)
	bParts := parseVersionParts(b)

	minLen := len(aParts)
	if len(bParts) < minLen {
		minLen = len(bParts)
	}

	for i := 0; i < minLen; i++ {
		if aParts[i] < bParts[i] {
			return -1
		}
		if aParts[i] > bParts[i] {
			return 1
		}
	}

	if len(aParts) < len(bParts) {
		return -1
	}
	if len(aParts) > len(bParts) {
		return 1
	}
	return 0
}

func parseVersionParts(ver string) []int {
	if idx := strings.Index(ver, "-"); idx >= 0 {
		ver = ver[:idx]
	}
	parts := strings.Split(ver, ".")
	var nums []int
	for _, p := range parts {
		var n int
		if _, err := fmt.Sscanf(p, "%d", &n); err != nil {
			n = 0
		}
		nums = append(nums, n)
	}
	return nums
}

// cleanWindowsCache handles Windows temp/cache cleanup.
func cleanWindowsCache(ctx context.Context, item *model.Item, opts Options) *Result {
	argv := windowsCleanArgv(item.Name)
	return runCmd(ctx, item, opts, argv[0], argv[1:]...)
}

// windowsCleanArgv is the Windows cache command for an item name.
func windowsCleanArgv(name string) []string {
	switch {
	case strings.Contains(name, "temp") || strings.Contains(name, "TEMP"):
		return []string{"cmd", "/c", "del /q /s %TEMP%\\* >nul 2>&1"}
	case strings.Contains(name, cleanerNpm):
		return npmCacheArgv
	default:
		return []string{"cmd", "/c", "echo No Windows cleaner defined"}
	}
}

// sanitizeIdent strips characters that could be used for command injection.
// Allows: alphanumeric, dots, hyphens, underscores.
func sanitizeIdent(s string) string {
	var safe strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '-' || r == '_' {
			safe.WriteRune(r)
		}
	}
	return safe.String()
}
