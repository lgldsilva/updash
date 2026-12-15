package elevate

import (
	"strings"

	"github.com/lgldsilva/updash/internal/model"
	"github.com/lgldsilva/updash/internal/scanner"
)

// CategoryNeedsElevation reports whether updating items in this category may
// require privileged access on the current platform.
func CategoryNeedsElevation(cat model.Category, plat model.PlatformInfo) bool {
	if plat.OS == "windows" {
		// User-scope package managers; admin elevation is out of scope for now.
		return false
	}
	switch cat {
	case model.CatMAS, model.CatApt, model.CatSnap, model.CatDnf, model.CatZypper, model.CatApk:
		return true
	case model.CatPacman:
		// yay runs without sudo; plain pacman needs it.
		return !plat.HasYay
	default:
		return false
	}
}

// ItemNeedsUpdateElevation reports whether updating this specific item may
// require privileged access: elevation-needing categories plus brew PKG
// casks (Microsoft, etc.) whose installers prompt for sudo mid-run even
// though the brew category as a whole does not.
func ItemNeedsUpdateElevation(item *model.Item, plat model.PlatformInfo) bool {
	if CategoryNeedsElevation(item.Category, plat) {
		return true
	}
	return item.Category == model.CatBrew && scanner.BrewNeedsSudoPrime(item.Name)
}

// ItemNeedsElevation reports whether cleaning this item may require sudo.
func ItemNeedsElevation(item *model.Item) bool {
	if item.Category != model.CatCache {
		return false
	}
	name := strings.ToLower(item.Name)
	// yay runs as the user and never needs sudo; pacman cache and orphan
	// removal do (C6). apt-autoremove and snap-retain are covered by the apt
	// and snap prefixes.
	if strings.HasPrefix(name, "yay") {
		return false
	}
	return strings.HasPrefix(name, "apt") || strings.HasPrefix(name, "snap") || strings.HasPrefix(name, "pacman")
}

// ItemsNeedElevation returns true if any item in the batch needs elevation.
func ItemsNeedElevation(items []*model.Item, plat model.PlatformInfo, cleanup bool) bool {
	for _, it := range items {
		if cleanup {
			if ItemNeedsElevation(it) {
				return true
			}
		} else if ItemNeedsUpdateElevation(it, plat) {
			return true
		}
	}
	return false
}
