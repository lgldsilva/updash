package updater

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/lgldsilva/updash/internal/model"
	"github.com/lgldsilva/updash/internal/scanner"
)

// Re-read the launcher at preflight and immediately before dispatch. A
// changed PATH must never silently select a replacement for a scanned row.
var currentAgentInstall = scanner.AgentInstallOf

func agentPlans(_ context.Context, items []*model.Item) ([]CommandPlan, error) {
	plans := make([]CommandPlan, 0, len(items))
	for _, it := range items {
		plans = append(plans, agentItemPlan(it))
	}
	return plans, nil
}

const (
	agentInstallChanged = "installation changed since scan — rescan before updating"
	agentPrefixChanged  = "active npm prefix changed or unavailable — rescan before updating"
)

func agentRefusal(it *model.Item) string {
	inst := it.AgentInstall
	switch inst.Method {
	case model.AgentInstallUnknown:
		return "installation unknown or no longer on PATH"
	case model.AgentInstallOther:
		return fmt.Sprintf("%s at %s is not managed by npm or a supported updater — use its own installer", it.Name, inst.BinPath)
	}
	if inst.PackageID != it.PackageID || !scanner.SameAgentInstall(inst, currentAgentInstall(it)) {
		return agentInstallChanged
	}
	return ""
}

// An agent's own npm updater cannot take --prefix. Before invoking it,
// confirm npm still targets the same global installation.
func agentDispatchRefusal(ctx context.Context, it *model.Item, plan CommandPlan) string {
	if plan.Name != npmCommand && it.AgentInstall.Method == model.AgentInstallNpmActive {
		out, err := npmPrefixRunner(ctx)
		if err != nil || !scanner.SameDir(strings.TrimSpace(string(out)), it.AgentInstall.Prefix) {
			return agentPrefixChanged
		}
	}
	return agentRefusal(it)
}

func agentItemPlan(it *model.Item) CommandPlan {
	cmd := scanner.AgentUpdateCommand(it.Name)
	if len(cmd) == 0 {
		return manualPlan(agentManualReason(it))
	}
	if reason := agentRefusal(it); reason != "" {
		return manualPlan(reason)
	}
	if it.Name == agentOpenCode {
		return openCodeUpgradePlan(cmd, it)
	}
	if pkg, ok := scanner.AgentNpmInstallTarget(it.Name); ok {
		if pkg != it.PackageID || it.AgentInstall.Prefix == "" {
			return manualPlan("npm package ownership not confirmed")
		}
		return npmAgentPlan(it.AgentInstall.Prefix, pkg)
	}
	if it.AgentInstall.Method == model.AgentInstallNpmOther {
		return manualPlan("own updater cannot target an alternate npm prefix — update that installation manually")
	}
	return CommandPlan{Name: cmd[0], Args: cmd[1:], Scope: CommandScopeExact}
}

func npmAgentPlan(prefix, pkg string) CommandPlan {
	elevated, err := npmAgentNeedsSudo(prefix, pkg)
	if err != nil {
		return manualPlan("cannot write to installation: " + err.Error())
	}
	args := []string{commandInstall, flagGlobal, flagPrefix, prefix, "--allow-scripts=" + pkg, pkg + "@latest"}
	return CommandPlan{Name: npmCommand, Args: args, Scope: CommandScopeExact, Elevated: elevated}
}

var agentWriteProbe = scanner.ProbeAgentNpmDir

// npm replaces the launcher and package, and writes its hidden lockfile in
// node_modules. The prefix itself need not be writable (e.g. Homebrew).
func npmAgentNeedsSudo(prefix, pkg string) (bool, error) {
	if runtime.GOOS == "windows" {
		return false, nil // no sudo for npm shims
	}
	modules := filepath.Join(prefix, "lib", "node_modules")
	dir := filepath.Join(modules, pkg)
	dirs := []string{filepath.Join(prefix, "bin"), modules, dir}
	if scope := filepath.Dir(dir); scope != modules {
		dirs = append(dirs, scope)
	}
	elevated := false
	for _, path := range dirs {
		if err := agentWriteProbe(path); errors.Is(err, os.ErrPermission) {
			elevated = true
		} else if err != nil {
			return false, err
		}
	}
	return elevated, nil
}

func agentManualReason(item *model.Item) string {
	if reason := scanner.AgentKeepPolicy(item.Name); reason != "" {
		return reason
	}
	if item.KeepPolicy != "" {
		return item.KeepPolicy
	}
	return "manual reinstall / app update"
}

// UnconfirmedAgentMessage is also shown for an already-current --item.
func UnconfirmedAgentMessage(item *model.Item) string {
	return fmt.Sprintf("%s at %s: installation not confirmed for --item — try updash --update --only agent", item.Name, item.AgentInstall.BinPath)
}

// PrepareAgentItem shares the batch planner and its hold/elevation policy.
func PrepareAgentItem(ctx context.Context, item *model.Item, held []*model.Item) (*PreparedUpdateBatch, string, error) {
	batch, err := PrepareUpdateBatch(ctx, model.CatAgent, append([]*model.Item{item}, held...))
	if err != nil {
		return nil, "", err
	}
	if len(batch.items) != 1 || batch.items[0] != item || len(batch.plans) != 1 {
		return nil, "", fmt.Errorf("--item needs exactly one agent to update")
	}
	if item.AgentInstall.Method == model.AgentInstallBatchOnly {
		batch.plans[0] = manualPlan(UnconfirmedAgentMessage(item))
	}
	plan := batch.plans[0]
	switch {
	case plan.Scope == CommandScopeManual:
		return batch, "", nil
	case plan.Name != npmCommand:
		return batch, "its own updater (" + plan.Name + " " + strings.Join(plan.Args, " ") + ")", nil
	case item.AgentInstall.Method == model.AgentInstallNpmActive:
		return batch, "npm global (active prefix)", nil
	default:
		return batch, "npm global prefix " + item.AgentInstall.Prefix, nil
	}
}

// SkipElevatedAgents retains the original ordering, holds and approved
// commands. Only the elevated entries become no-command plans.
func (b *PreparedUpdateBatch) SkipElevatedAgents(reason string) *PreparedUpdateBatch {
	copyBatch := *b
	copyBatch.plans = b.Plans()
	for i, plan := range copyBatch.plans {
		if plan.Elevated {
			copyBatch.plans[i] = manualPlan(reason)
		}
	}
	return &copyBatch
}
