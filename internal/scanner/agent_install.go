package scanner

import (
	"errors"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

// ErrUnknownAgent marks an --item value that matches no catalog agent name.
var ErrUnknownAgent = errors.New("unknown agent")

// AgentInstallMethod is the kind of installation behind an agent's PATH entry.
type AgentInstallMethod int

const (
	// AgentInstallUnknown: no PATH entry (the agent is not installed).
	AgentInstallUnknown AgentInstallMethod = iota
	// AgentInstallNpmActive: the active npm global prefix owns the binary.
	AgentInstallNpmActive
	// AgentInstallNpmOther: an npm prefix that is not the active one owns it.
	AgentInstallNpmOther
	// AgentInstallOther: any other layout (Homebrew, a standalone download,
	// bun/pnpm, pipx, a distro package).
	AgentInstallOther
)

// AgentInstall is the identity of one agent installation: which executable
// PATH resolves, where it really lives, and which npm prefix (if any) owns
// it. Freshness and update planning must both be decided against this, never
// against whatever copy a package manager happens to list first.
type AgentInstall struct {
	Method   AgentInstallMethod
	BinPath  string // the PATH entry as exec.LookPath returned it
	Resolved string // BinPath after symlink resolution
	Prefix   string // npm prefix owning Resolved ("" when not npm-managed)
}

// IdentifyAgentInstall resolves the installation behind the PATH entry of an
// agent binary. The entry is followed through its symlinks — npm links
// <prefix>/bin/<name> into the package — and classified against the active
// npm prefix ("" when it could not be determined: then no prefix is assumed
// to be the active one). Filesystem only; no command runs.
func IdentifyAgentInstall(binPath, activePrefix string) AgentInstall {
	inst := AgentInstall{Method: AgentInstallUnknown, BinPath: binPath}
	if binPath == "" {
		return inst
	}
	resolved, err := filepath.EvalSymlinks(binPath)
	if err != nil || resolved == "" {
		resolved = binPath
	}
	inst.Resolved = resolved
	inst.Prefix = NpmPrefixForPath(resolved)
	switch {
	case inst.Prefix == "":
		inst.Method = AgentInstallOther
	case activePrefix != "" && sameDir(inst.Prefix, activePrefix):
		inst.Method = AgentInstallNpmActive
	default:
		inst.Method = AgentInstallNpmOther
	}
	return inst
}

// AgentInstallOf resolves the installation of a catalog agent by name
// (catalog name, case-sensitive). An agent without a PATH entry comes back
// as AgentInstallUnknown.
func AgentInstallOf(name, activePrefix string) AgentInstall {
	a, ok := lookupAgentDef(name)
	if !ok {
		return AgentInstall{}
	}
	path, err := exec.LookPath(a.binary)
	if err != nil || path == "" {
		return AgentInstall{}
	}
	return IdentifyAgentInstall(path, activePrefix)
}

// AgentCatalogNames lists the display names accepted by --item, sorted.
func AgentCatalogNames() []string {
	names := make([]string, 0, len(agentCatalog()))
	for _, a := range agentCatalog() {
		names = append(names, a.name)
	}
	sort.Strings(names)
	return names
}

// ManualAgentNames lists the catalog agents updash cannot update by itself,
// sorted (--item reports their policy and runs nothing).
func ManualAgentNames() []string {
	names := make([]string, 0)
	for _, a := range agentCatalog() {
		if a.mode == agentUpdateManual {
			names = append(names, a.name)
		}
	}
	sort.Strings(names)
	return names
}

// ResolveAgentName maps a user-typed --item value to the exact catalog
// display name, ignoring case and surrounding whitespace. Partial matches
// are refused: two agents must never share one update.
func ResolveAgentName(raw string) (string, error) {
	want := strings.ToLower(strings.TrimSpace(raw))
	if want == "" {
		return "", ErrUnknownAgent
	}
	for _, a := range agentCatalog() {
		if strings.ToLower(a.name) == want {
			return a.name, nil
		}
	}
	return "", ErrUnknownAgent
}

// AgentBinary returns the executable name a catalog agent is probed by.
func AgentBinary(name string) string {
	a, ok := lookupAgentDef(name)
	if !ok {
		return ""
	}
	return a.binary
}

// AgentNpmInstallTarget reports whether an agent is updated through the
// generic `npm install -g <pkg>` (no updater of its own) and names that
// package. Those are the agents whose copy the npm prefix decides. Crush is
// one too; the planner resolves its owning prefix through its own hook.
func AgentNpmInstallTarget(name string) (string, bool) {
	a, ok := lookupAgentDef(name)
	if !ok || a.mode != agentUpdateAuto || a.npmPackage == "" {
		return "", false
	}
	if len(a.updateCmd) > 0 && strings.Join(a.updateCmd, " ") != strings.Join(npmGlobalInstallCmd(a.npmPackage), " ") {
		return "", false
	}
	return a.npmPackage, true
}
