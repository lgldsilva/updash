package upgrade

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const (
	envSkipAutoUpgrade = "UPDASH_SKIP_AUTO_UPGRADE"
	// envJustUpgraded marks a re-exec'd child of a fresh self-update. If the
	// injected build version ever disagrees with the release tag, the child
	// would "upgrade" again and loop forever — this guard breaks the cycle.
	envJustUpgraded = "UPDASH_JUST_UPGRADED"
)

// StartupResult summarizes version info and optional self-update.
type StartupResult struct {
	Current string
	Latest  string
	Updated bool
	Note    string // short status: "up to date", "upgraded", error hint
}

// FormatBuild returns version plus OS/arch (e.g. "841d04d (linux/amd64)").
func FormatBuild(version string) string {
	v := version
	if v == "" {
		v = "dev"
	}
	return fmt.Sprintf("%s (%s/%s)", v, runtime.GOOS, runtime.GOARCH)
}

// autoUpgradeSuppressed is the single flag/env gate shared by the startup
// self-update (ShouldAutoUpgrade) and the end-of-run release notice
// (releaseNoticeSuppressed): one list, so the two gates cannot drift. No
// network call may happen before this returns false.
func autoUpgradeSuppressed(skipFlag bool) bool {
	return skipFlag || os.Getenv(envSkipAutoUpgrade) == "1" || os.Getenv(envJustUpgraded) == "1"
}

// ShouldAutoUpgrade reports whether startup should try to install a newer release.
func ShouldAutoUpgrade(version string, skipFlag bool) bool {
	return !autoUpgradeSuppressed(skipFlag)
}

// selfUpdateAllowed reports whether the binary lives in a user-owned install
// location. System and package-manager installs must remain immutable so that
// their manager owns updates and integrity metadata.
func selfUpdateAllowed(executable, home string) bool {
	userBin := filepath.Join(home, ".local", "bin")
	rel, err := filepath.Rel(userBin, executable)
	if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return true
	}
	if runtime.GOOS == "windows" {
		return selfUpdateAllowedWindows(executable)
	}
	return false
}

func selfUpdateAllowedWindows(executable string) bool {
	localAppData := os.Getenv("LOCALAPPDATA")
	userProfile := os.Getenv("USERPROFILE")
	programData := os.Getenv("ProgramData")
	candidates := []string{
		filepath.Join(localAppData, "updash"),
		filepath.Join(userProfile, "scoop", "shims"),
		filepath.Join(userProfile, "bin"),
		filepath.Join(programData, "chocolatey", "bin"),
	}
	execNorm := normalizeWindowsPath(executable)
	for _, dir := range candidates {
		if dir == "" {
			continue
		}
		dirNorm := normalizeWindowsPath(dir)
		if execNorm == dirNorm || strings.HasPrefix(execNorm, dirNorm+"\\") {
			return true
		}
	}
	return false
}

func normalizeWindowsPath(p string) string {
	return strings.ToLower(strings.ReplaceAll(filepath.Clean(p), "/", "\\"))
}

// osExecutable and osUserHomeDir are variables so tests can replace them with
// fakes (same pattern as the scanner exec mocks).
var osExecutable = os.Executable
var osUserHomeDir = os.UserHomeDir
var evalSymlinks = filepath.EvalSymlinks

func canSelfUpdate() bool {
	if os.Getenv("UPDASH_ALLOW_SELF_UPDATE") == "1" {
		return true
	}
	executable, err := osExecutable()
	if err != nil {
		return false
	}
	executable, err = evalSymlinks(executable)
	if err != nil {
		return false
	}
	home, err := osUserHomeDir()
	if err != nil {
		return false
	}
	return selfUpdateAllowed(executable, home)
}

// CleanupOldBinary removes stale .old files left by a previous Windows self-update.
func CleanupOldBinary() {
	self, err := osExecutable()
	if err != nil {
		return
	}
	self, err = evalSymlinks(self)
	if err != nil {
		return
	}
	_ = os.Remove(self + ".old")
}

// Startup prints the build line, optionally upgrades, and may re-exec the binary.
func Startup(ctx context.Context, cfg Config, current string, auto bool) (StartupResult, error) {
	CleanupOldBinary()

	res := StartupResult{Current: current}

	checkCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	latest, avail, err := Check(checkCtx, cfg, current)
	res.Latest = latest

	if err != nil {
		res.Note = "upgrade check failed"
		PrintBanner(res)
		return res, err
	}

	if !avail {
		res.Note = "up to date"
		PrintBanner(res)
		return res, nil
	}

	if !auto {
		res.Note = "update available"
		PrintBanner(res)
		return res, nil
	}
	if !canSelfUpdate() {
		res.Note = "package-managed"
		PrintBanner(res)
		return res, nil
	}

	fmt.Printf("↑ update available: %s → %s\n", FormatBuild(current), latest)
	fmt.Println("↓ downloading and installing…")

	installCtx, installCancel := context.WithTimeout(ctx, 2*time.Minute)
	defer installCancel()

	if err := install(installCtx, httpClient(cfg), cfg, latest); err != nil {
		res.Note = "upgrade failed"
		PrintBanner(res)
		return res, err
	}

	res.Updated = true
	res.Note = "upgraded"
	res.Current = latest
	fmt.Printf("✓ upgraded to %s — restarting\n", latest)

	if err := Reexec(); err != nil {
		return res, fmt.Errorf("restart after upgrade: %w", err)
	}
	return res, nil
}

// PrintBanner writes the one-line build/status header to stderr so that
// machine-readable modes (--check --json) keep stdout pure JSON.
func PrintBanner(res StartupResult) {
	line := "updash " + FormatBuild(res.Current)
	switch {
	case res.Updated:
		line += fmt.Sprintf(" · %s", res.Latest)
	case res.Latest != "" && sameVersion(res.Current, res.Latest):
		line += fmt.Sprintf(" · %s · up to date", res.Latest)
	case res.Latest != "":
		line += fmt.Sprintf(" · latest %s", res.Latest)
		if res.Note == "update available" {
			line += " — run: updash --upgrade"
		}
	}
	switch res.Note {
	case "upgrade check failed":
		line += " · upgrade check skipped"
	case "upgrade failed":
		line += " · upgrade failed"
	case "package-managed":
		line += " · update with your package manager"
	}
	fmt.Fprintln(os.Stderr, line)
}

// Reexec runs the same binary with the same arguments and exits the current process.
func Reexec() error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	self, err = filepath.EvalSymlinks(self)
	if err != nil {
		return err
	}
	// Re-exec the absolute path of this binary with the original argv; args are
	// not shell-interpolated (execve), so this is not shell injection. The
	// argv-preserving re-exec is inherently flagged by taint analysis — no
	// exec API variant avoids it — so this finding is accepted here only.
	cmd := exec.Command(self, os.Args[1:]...) // #nosec G702 -- re-exec self, not user shell
	cmd.Env = append(os.Environ(), envJustUpgraded+"=1")
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return err
	}
	os.Exit(0)
	return nil
}

// ModeSkipsStartupUpgrade reports CLI modes that must not auto-upgrade or banner before work.
// Headless modes are skipped entirely: cron/automation runs must not self-replace
// the binary mid-run. Headless stdout must stay parseable (--check --json writes
// nothing to stderr); a non-JSON headless run may add at most one stderr line —
// the end-of-run newer-release notice (notice.go) — and --json never adds any.
func ModeSkipsStartupUpgrade(mode string) bool {
	switch mode {
	case "version", "help", "upgrade", "check-upgrade", "update-self", "env-defaults",
		"check", "update", "clean", "all":
		return true
	default:
		return false
	}
}
