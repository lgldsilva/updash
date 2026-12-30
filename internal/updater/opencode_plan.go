package updater

import (
	"fmt"

	"github.com/lgldsilva/updash/internal/model"
	"github.com/lgldsilva/updash/internal/scanner"
)

// openCodeNpmPackage is the v1 npm package. v2 uses scanner.OpenCodePackageV2.
const openCodeNpmPackage = scanner.OpenCodePackageV1

// openCodeInstall resolves the local OpenCode installation. Variable so tests
// can describe an installation without touching the machine.
var openCodeInstall = scanner.OpenCodeInstall

// Both majors use the same curl destination. Only the canonical launcher
// may select that method. The installed major decides the npm channel.
func openCodeUpgradePlan(base []string, item *model.Item) CommandPlan {
	info := openCodeInstall()
	if item != nil && item.AgentInstall.Resolved != info.BinPath {
		return manualPlan(agentInstallChanged)
	}
	if info.WriteError != nil {
		return manualPlan("cannot write to installation: " + info.WriteError.Error())
	}
	if info.SystemPackage != "" {
		return manualPlan(fmt.Sprintf("OpenCode at %s is owned by the system package manager (%s) — update it there", info.BinPath, info.SystemPackage))
	}
	if item != nil && item.AgentInstall.Method == model.AgentInstallOwnUpdater && len(base) > 0 {
		if method := scanner.GlobalAgentManager(info.BinPath, item.PackageID); method != "" {
			return openCodeMethodPlan(base, method)
		}
	}
	if info.Method == scanner.OpenCodeMethodNpm || (item != nil && item.AgentInstall.Prefix != "") {
		return openCodeNpmPlan(item, info)
	}
	if info.Method == scanner.OpenCodeMethodBun || info.Method == scanner.OpenCodeMethodPnpm {
		return manualPlan("unsupported OpenCode installation: " + info.Method)
	}
	if info.Method == scanner.OpenCodeMethodCurl && !scanner.OpenCodeCanonicalCurl(info.BinPath) {
		return manualPlan(openCodeStandaloneReason(info, item))
	}
	if info.Method == scanner.OpenCodeMethodUnknown || len(base) == 0 {
		if openCodeItemV2(item) {
			return manualPlan(openCodeStandaloneReason(info, item))
		}
		return manualPlan(openCodeManualReason(info))
	}
	return openCodeMethodPlan(base, info.Method)
}

func openCodeNpmPlan(item *model.Item, info scanner.OpenCodeInstallInfo) CommandPlan {
	pkg := openCodeNpmPackage
	if openCodeItemV2(item) {
		pkg = scanner.OpenCodePackageV2
	}
	if item == nil || item.AgentInstall.Prefix == "" || item.PackageID != pkg {
		return manualPlan("OpenCode npm package ownership not confirmed")
	}
	plan := npmAgentPlan(item.AgentInstall.Prefix, pkg)
	if plan.Scope == CommandScopeManual {
		return plan
	}
	plan.Elevated = plan.Elevated || info.SystemPrefix
	if !plan.Elevated && item.AgentInstall.Method == model.AgentInstallNpmActive {
		return openCodeMethodPlan(scanner.AgentUpdateCommand(item.Name), scanner.OpenCodeMethodNpm)
	}
	return plan
}

func openCodeItemV2(item *model.Item) bool {
	if item == nil {
		return false
	}
	if item.PackageID == scanner.OpenCodePackageV2 {
		return true
	}
	return scanner.OpenCodeMajor(item.CurrentVer) >= 2
}

func openCodeMethodPlan(base []string, method string) CommandPlan {
	args := append(append([]string{}, base[1:]...), "-m", method)
	return CommandPlan{Name: base[0], Args: args, Scope: CommandScopeExact}
}

// openCodeManualReason explains why no safe automatic command exists, always
// with the recovery command the user can run themselves.
func openCodeManualReason(info scanner.OpenCodeInstallInfo) string {
	where := info.BinPath
	if where == "" {
		where = "not found on PATH"
	}
	return fmt.Sprintf("unknown OpenCode install method (%s) — run `%s`", where, opencodeReinstallHint)
}

func openCodeStandaloneReason(info scanner.OpenCodeInstallInfo, item *model.Item) string {
	pkg := scanner.OpenCodePackageV1
	if openCodeItemV2(item) {
		pkg = scanner.OpenCodePackageV2
	}
	return fmt.Sprintf("OpenCode at %s uses the %s channel. The curl installer targets ~/.opencode/bin/opencode — update the selected binary in place", info.BinPath, pkg)
}
