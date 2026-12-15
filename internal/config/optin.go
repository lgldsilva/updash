package config

import (
	"os"
	"strings"
)

// Destructive opt-ins default to off. Each one brings back a cleanup that can
// remove data the operator may still need (packages, volumes, system
// configuration), so the scanner lists it only after an explicit opt-in.
const (
	envPackageRemoval    = "UPDASH_PACKAGE_REMOVAL"
	envDockerVolumePrune = "UPDASH_DOCKER_VOLUME_PRUNE"
	envSnapRetain        = "UPDASH_SNAP_RETAIN"
)

// PackageRemovalEnabled gates the apt-autoremove and pacman-orphans cleanups.
func PackageRemovalEnabled() bool { return optInEnabled(envPackageRemoval) }

// DockerVolumePruneEnabled gates listing Docker local volumes as removable.
func DockerVolumePruneEnabled() bool { return optInEnabled(envDockerVolumePrune) }

// SnapRetainEnabled gates the snap-retain cleanup, which changes system
// configuration through sudo.
func SnapRetainEnabled() bool { return optInEnabled(envSnapRetain) }

// optInEnabled accepts the same truthy spellings as the other opt-ins:
// 1, true, on, yes (case and surrounding spaces ignored).
func optInEnabled(key string) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(key))) {
	case "1", "true", "on", "yes":
		return true
	default:
		return false
	}
}
