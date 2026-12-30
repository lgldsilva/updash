// Package model defines the core data types for updash.
package model

// Category groups update/cleanup sources.
type Category string

const (
	CatBrew    Category = "brew"
	CatMAS     Category = "mas"
	CatApt     Category = "apt"
	CatDnf     Category = "dnf"
	CatZypper  Category = "zypper"
	CatApk     Category = "apk"
	CatPacman  Category = "pacman"
	CatFlatpak Category = "flatpak"
	CatSnap    Category = "snap"

	// Windows package managers
	CatWinget Category = "winget"
	CatChoco  Category = "choco"
	CatScoop  Category = "scoop"

	CatNpm             Category = "npm"
	CatPnpm            Category = "pnpm"
	CatBun             Category = "bun"
	CatPipx            Category = "pipx"
	CatGo              Category = "go"
	CatRustup          Category = "rustup"
	CatCargo           Category = "cargo"
	CatSDKMAN          Category = "sdkman"
	CatDocker          Category = "docker"
	CatWatchtower      Category = "watchtower"
	CatCloud           Category = "cloud" // gcloud, etc.
	CatAI              Category = "ai"    // ai-memory, semidx, ai-standards
	CatAgent           Category = "agent" // claude, opencode, grok, agy...
	CatGHExt           Category = "gh-ext"
	CatNvm             Category = "nvm"
	CatOpenCodePlugins Category = "opencode-plugins"
	CatOmz             Category = "oh-my-zsh"
	CatCache           Category = "cache"
	CatSDKClean        Category = "sdkman-clean"
	CatVSCodeClean     Category = "vscode-clean"
	CatDockerClean     Category = "docker-clean"
	CatHomelabClean    Category = "homelab-clean" // logs, dev caches, AI outputs, disk pressure
)

// UpdateCategories lists the categories that can hold an update target. It
// does not depend on the host, so one configuration works on every machine.
func UpdateCategories() []Category {
	return []Category{
		CatBrew, CatMAS, CatApt, CatDnf, CatZypper, CatApk, CatPacman, CatFlatpak, CatSnap,
		CatWinget, CatChoco, CatScoop,
		CatNpm, CatPnpm, CatBun, CatPipx, CatGo, CatRustup, CatCargo,
		CatAI, CatAgent, CatGHExt, CatOpenCodePlugins,
	}
}

// Status represents the current state of an item.
type Status int

const (
	StatusPending        Status = iota // not yet checked
	StatusOK                           // up to date
	StatusOutdated                     // update available
	StatusError                        // check failed
	StatusUpdating                     // update in progress
	StatusDone                         // updated successfully
	StatusCleanCandidate               // remove candidate (cleanup)
	StatusCleaning                     // cleanup in progress
	StatusCleaned                      // cleaned successfully
	StatusInfo                         // informative result; no affirmative update check
	StatusUnverified                   // source could not establish a trustworthy state
	StatusHeld                         // update available, but the user keeps this item back
)

func (s Status) String() string {
	switch s {
	case StatusPending:
		return "pending"
	case StatusOK:
		return "ok"
	case StatusOutdated:
		return "outdated"
	case StatusError:
		return "error"
	case StatusUpdating:
		return "updating"
	case StatusDone:
		return "done"
	case StatusCleanCandidate:
		return "clean-candidate"
	case StatusCleaning:
		return "cleaning"
	case StatusCleaned:
		return "cleaned"
	case StatusInfo:
		return "info"
	case StatusUnverified:
		return "unverified"
	case StatusHeld:
		return "held"
	default:
		return "unknown"
	}
}

// Item represents a single updatable/cleanable entity.
type Item struct {
	AgentInstall AgentInstall // identity of the agent probed on PATH, copied with the item
	Name         string       // display name (e.g., "btop", "OpenCode")
	PackageID    string       // source-specific ID (e.g. MAS adam ID)
	Prefix       string       // npm global prefix when the item lives outside the default one ("" = default)
	Category     Category     // group
	CurrentVer   string       // installed version ("" if N/A)
	AvailableVer string       // version available ("" if up to date)
	Status       Status
	Error        string // why the check failed (short, single line; "" if none)
	HoldReason   string // what keeps a StatusHeld item back ("apt-mark hold", "UPDASH_HOLD apt:nvidia-*")
	Selected     bool   // marked by user for action
	Log          string // output from update/clean operation

	// Cleanup-specific fields
	Reclaimable string // human-readable reclaimable info ("4 versões" / "13 GB")
	KeepPolicy  string // retention policy ("keep latest per major")
	RemoveCount int    // number of items that would be removed
	Freed       string // human-readable space reclaimed after clean (e.g. "106M")

	// Paths are the exact filesystem paths a cleanup may remove. A cleaner
	// must act only on the intersection of its recomputed selection and
	// Paths; an empty Paths removes nothing. Never mutate a shared slice in
	// place: copy it (see Item.Clone).
	Paths []string
	// Details lists the package or container names a removal will act on
	// (apt/pacman packages, Docker container IDs), shown before confirmation.
	// On the "Gh Extensions" update row it names the installed extensions.
	Details []string
	// Preserved explains what the scan deliberately kept, with the reason.
	Preserved []Preserved
}

// Preserved is a path or entry that a scan saw and deliberately kept.
type Preserved struct {
	Path   string
	Reason string
}

// SourceSummary is the aggregated state for one category/source.
type SourceSummary struct {
	Category    Category
	Label       string // display name ("Homebrew", "SDKMAN", etc.)
	Items       []*Item
	Total       int
	Outdated    int
	OK          int
	ErrorCount  int
	Unverified  int
	Info        int
	Held        int
	Reclaimable string // total reclaimable for cleanup items
	Icon        string // emoji/icon for the category
}

// TabID identifies the current dashboard tab.
type TabID int

const (
	TabUpdates TabID = iota
	TabCleanup
	TabLogs
)

func (t TabID) String() string {
	switch t {
	case TabUpdates:
		return "Updates"
	case TabCleanup:
		return "Cleanup"
	case TabLogs:
		return "Logs"
	default:
		return "?"
	}
}

// PlatformInfo holds detected OS and available package managers.
type PlatformInfo struct {
	OS      string // "darwin", "linux"
	Distro  string // "ubuntu", "arch", "cachyos", "manjaro", "macos"
	HasBrew bool
	HasMAS  bool

	// Linux package managers
	HasApt     bool
	HasDnf     bool
	HasYum     bool
	HasZypper  bool
	HasApk     bool
	HasPacman  bool
	HasYay     bool
	HasFlatpak bool
	HasSnap    bool

	// Windows package managers
	HasWinget bool
	HasChoco  bool
	HasScoop  bool

	HasNpm      bool
	HasPnpm     bool
	HasBun      bool
	HasPipx     bool
	HasGo       bool
	HasGup      bool
	HasRustup   bool
	HasCargo    bool
	HasSDKMAN   bool
	HasDocker   bool
	HasNvm      bool
	HasOpenCode bool // ~/.config/opencode present (plugins dir)
	HasOmz      bool
}

// GlobalLogEntry stores one line of the session log.
type GlobalLogEntry struct {
	Timestamp string
	Message   string
	Success   bool
}
