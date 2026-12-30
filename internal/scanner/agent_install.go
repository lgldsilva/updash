package scanner

import (
	"errors"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/lgldsilva/updash/internal/model"
)

// ErrUnknownAgent marks an --item value that matches no catalog agent name.
var ErrUnknownAgent = errors.New("unknown agent")

// IdentifyAgentInstall classifies one launcher using its catalog package.
// A path alone never establishes npm ownership.
func IdentifyAgentInstall(it *model.Item, binPath string) model.AgentInstall {
	inst := model.AgentInstall{BinPath: binPath, PackageID: it.PackageID}
	resolved, err := filepath.EvalSymlinks(binPath)
	if err != nil || !filepath.IsAbs(resolved) {
		return inst
	}
	inst.Resolved = resolved
	inst.Method = model.AgentInstallOther
	_, npmOnly := AgentNpmInstallTarget(it.Name)
	own := !npmOnly && len(AgentUpdateCommand(it.Name)) != 0
	if own && (binPath == resolved || !hasNodeModules(binPath)) && GlobalAgentManager(resolved, it.PackageID) != "" {
		inst.Method = model.AgentInstallOwnUpdater
		return inst
	}
	if foreignAgentPath(binPath) || foreignAgentPath(resolved) {
		return inst
	}
	inst.Prefix, inst.ShimTarget = agentNpmPrefix(resolved, it.PackageID)
	if inst.Prefix != "" {
		inst.Method = model.AgentInstallNpmOther
		return inst
	}
	if own && !hasNodeModules(resolved) && !strings.EqualFold(filepath.Ext(resolved), ".cmd") {
		inst.Method = model.AgentInstallOwnUpdater
	}
	return inst
}

// AgentInstallOf re-reads the PATH entry and package ownership. The active
// prefix affects freshness, never which installation is selected for writes.
func AgentInstallOf(it *model.Item) model.AgentInstall {
	path, err := exec.LookPath(AgentBinary(it.Name))
	if err != nil {
		return model.AgentInstall{}
	}
	return IdentifyAgentInstall(it, path)
}

// SameAgentInstall ignores only the ambient npm configuration. Both npm
// methods must have independently confirmed the same physical package.
func SameAgentInstall(a, b model.AgentInstall) bool {
	if a.Method == model.AgentInstallNpmActive {
		a.Method = model.AgentInstallNpmOther
	}
	if b.Method == model.AgentInstallNpmActive {
		b.Method = model.AgentInstallNpmOther
	}
	return a.Resolved != "" && a == b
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
// package. Those are the agents whose copy the npm prefix decides. Crush uses the same path.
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

// AgentIdentityProblem also applies to skipped updates, which need no version change.
func AgentIdentityProblem(before, after *model.Item) string {
	if after == nil {
		return "no longer reported by the agent scan after the update"
	}
	if !SameAgentInstall(before.AgentInstall, after.AgentInstall) || before.PackageID != after.PackageID {
		return "installation changed since scan"
	}
	return ""
}

// A successful pnpm update can move the target inside the same global store.
// Only the version component may change. Skips and preflight stay strict.
func pnpmStoreUpdated(before, after *model.Item) bool {
	if before.Status != model.StatusDone || after == nil || after.Status != model.StatusOK ||
		before.AgentInstall.Method != model.AgentInstallOwnUpdater || before.PackageID != after.PackageID ||
		GlobalAgentManager(after.AgentInstall.Resolved, after.PackageID) != OpenCodeMethodPnpm {
		return false
	}
	store := func(it *model.Item) string {
		key := strings.ReplaceAll(it.PackageID, "/", "+") + "@" + normalizeAgentVer(it.CurrentVer)
		return filepath.FromSlash("/node_modules/.pnpm/" + key + "/node_modules/" + it.PackageID + "/")
	}
	expected := before.AgentInstall
	expected.Resolved = strings.Replace(expected.Resolved, store(before), store(after), 1)
	return SameAgentInstall(expected, after.AgentInstall)
}

// AgentVerificationProblem checks identity before freshness. A matching
// outdated row is conclusive and is reported separately as still outdated.
func AgentVerificationProblem(before, after *model.Item) string {
	if reason := AgentIdentityProblem(before, after); reason != "" && !pnpmStoreUpdated(before, after) {
		return reason
	}
	switch {
	case after.Status == model.StatusOK && before.AvailableVer != "" && before.CurrentVer == after.CurrentVer:
		return "installed version did not change"
	case after.Status == model.StatusOK && after.CurrentVer != "":
		return ""
	case after.Status == model.StatusOutdated, after.Status == model.StatusInfo && AgentUpdatesWithoutFreshness(after.Name):
		return ""
	default:
		return strings.TrimSpace(after.Status.String() + " " + after.Error)
	}
}
