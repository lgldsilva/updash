package platform

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"regexp"
	"strings"
)

// RebootState says what the host reports about a pending reboot.
type RebootState int

const (
	// RebootUnknown: the host has nothing that would tell, or it could not be
	// read. It must never be presented as "no reboot needed".
	RebootUnknown RebootState = iota
	// RebootNotRequested: the host records reboot requests and has none.
	RebootNotRequested
	// RebootRequested: the host asks for a reboot.
	RebootRequested
)

// RebootStatus is what can be read, without running any command, about a
// reboot the host is waiting for.
type RebootStatus struct {
	State    RebootState
	Packages []string // who asked, when the host says so
	// NvidiaLoaded and NvidiaInstalled are set only when the running kernel
	// module and the installed driver are known to be different versions.
	NvidiaLoaded    string
	NvidiaInstalled string
	// Container is set when updash runs in a recognizable container: the
	// module belongs to the host and the library to the container, so a
	// difference between them does not call for a reboot.
	Container bool
}

// Pending reports whether there is a reason to reboot this host.
func (s RebootStatus) Pending() bool {
	return s.State == RebootRequested || (s.NvidiaLoaded != "" && !s.Container)
}

const (
	rebootFlag        = "run/reboot-required"
	rebootPackages    = "run/reboot-required.pkgs"
	nvidiaLoadedFile  = "sys/module/nvidia/version"
	nvidiaLibrary     = "libnvidia-ml.so."
	maxRebootFileSize = 64 << 10
	maxPackageName    = 128
)

// rebootWriters are the hooks that create the flag (update-notifier-common,
// unattended-upgrades, Debian's linux-base). Without an enabled one,
// a missing flag proves nothing.
var rebootWriters = []string{
	"usr/share/update-notifier/notify-reboot-required",
	"etc/kernel/postinst.d/unattended-upgrades",
	"usr/share/kernel/postinst.d/touch-reboot-required",
}

// containerMarkers are left by Docker, Podman and systemd (nspawn, LXC).
var containerMarkers = []string{".dockerenv", "run/.containerenv", "run/systemd/container"}

// nvidiaLibDirs hold the 64-bit driver libraries on Debian/Ubuntu, Fedora,
// openSUSE and Arch.
var nvidiaLibDirs = []string{
	"usr/lib/x86_64-linux-gnu",
	"usr/lib/x86_64-linux-gnu/nvidia/current",
	"usr/lib/aarch64-linux-gnu",
	"usr/lib/aarch64-linux-gnu/nvidia/current",
	"usr/lib64",
	"usr/lib",
}

var (
	packageNameRE   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9+.:~_-]*$`)
	nvidiaVersionRE = regexp.MustCompile(`^[0-9]+(\.[0-9]+)+$`)
)

// ReadRebootStatus inspects the running Linux host. It only reads files.
func ReadRebootStatus() RebootStatus {
	return rebootStatus(os.DirFS("/"))
}

func rebootStatus(root fs.FS) RebootStatus {
	st := RebootStatus{State: rebootState(root)}
	if st.State == RebootRequested {
		st.Packages = rebootRequesters(root)
	}
	st.NvidiaLoaded, st.NvidiaInstalled = nvidiaMismatch(root)
	st.Container = inContainer(root)
	return st
}

func rebootState(root fs.FS) RebootState {
	_, err := fs.Stat(root, rebootFlag)
	switch {
	case err == nil:
		return RebootRequested
	case !errors.Is(err, fs.ErrNotExist):
		return RebootUnknown
	}
	for _, hook := range rebootWriters {
		if info, err := fs.Stat(root, hook); err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0 {
			return RebootNotRequested
		}
	}
	return RebootUnknown
}

func inContainer(root fs.FS) bool {
	for _, marker := range containerMarkers {
		if _, err := fs.Stat(root, marker); err == nil {
			return true
		}
	}
	return false
}

// rebootRequesters lists each package once, in the order they asked. Lines
// that are not package names are dropped: they end up on a terminal.
func rebootRequesters(root fs.FS) []string {
	var out []string
	seen := make(map[string]bool)
	for _, line := range strings.Split(readSmallFile(root, rebootPackages), "\n") {
		name := strings.TrimSpace(line)
		if seen[name] || len(name) > maxPackageName || !packageNameRE.MatchString(name) {
			continue
		}
		seen[name] = true
		out = append(out, name)
	}
	return out
}

// nvidiaMismatch compares the loaded kernel module with the installed driver
// library, whose file name carries the version. NVIDIA requires both to be the
// same. Anything short of one clear installed version yields no result.
func nvidiaMismatch(root fs.FS) (loaded, installed string) {
	loaded = strings.TrimSpace(readSmallFile(root, nvidiaLoadedFile))
	if !nvidiaVersionRE.MatchString(loaded) {
		return "", ""
	}
	installed = installedNvidia(root)
	if installed == "" || installed == loaded {
		return "", ""
	}
	return loaded, installed
}

// installedNvidia returns the only driver version found, or "" when there is
// none or when leftovers make it ambiguous.
func installedNvidia(root fs.FS) string {
	found := ""
	for _, dir := range nvidiaLibDirs {
		matches, err := fs.Glob(root, path.Join(dir, nvidiaLibrary+"*"))
		if err != nil {
			continue
		}
		for _, file := range matches {
			version := strings.TrimPrefix(path.Base(file), nvidiaLibrary)
			if !nvidiaVersionRE.MatchString(version) || version == found {
				continue
			}
			if found != "" {
				return ""
			}
			found = version
		}
	}
	return found
}

// readSmallFile returns the complete lines within the size limit of a regular
// file, or "" when it cannot be read.
func readSmallFile(root fs.FS, name string) string {
	info, err := fs.Stat(root, name)
	if err != nil || !info.Mode().IsRegular() {
		return ""
	}
	f, err := root.Open(name)
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, maxRebootFileSize+1))
	if err != nil {
		return ""
	}
	if len(data) <= maxRebootFileSize {
		return string(data)
	}
	text := string(data[:maxRebootFileSize])
	return text[:strings.LastIndexByte(text, '\n')+1]
}
