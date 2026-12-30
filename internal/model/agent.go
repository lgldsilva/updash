package model

// AgentInstallMethod is the kind of installation behind an agent's PATH entry.
type AgentInstallMethod int

const (
	// AgentInstallUnknown: missing or unresolvable launcher.
	AgentInstallUnknown AgentInstallMethod = iota
	// AgentInstallNpmActive: the active npm global prefix owns the binary.
	AgentInstallNpmActive
	// AgentInstallNpmOther: an npm prefix that is not the active one owns it.
	AgentInstallNpmOther
	AgentInstallOwnUpdater
	AgentInstallBun
	AgentInstallPnpm
	// AgentInstallBatchOnly: stable launcher, unconfirmed owner. Only the
	// catalog updater can act on it, never --item or an npm install.
	AgentInstallBatchOnly
	AgentInstallOther
)

// AgentInstall is the identity of one agent installation: which executable
// PATH resolves, where it really lives, and which npm prefix (if any) owns
// it. Freshness and update planning must both be decided against this, never
// against whatever copy a package manager happens to list first.
type AgentInstall struct {
	Method     AgentInstallMethod
	PackageID  string // catalog package or channel selected by the version probe
	BinPath    string // the PATH entry as exec.LookPath returned it
	Resolved   string // BinPath after symlink resolution
	ShimTarget string // script launched by a Windows npm .cmd file
	Prefix     string // npm prefix owning Resolved ("" when not npm-managed)
}
