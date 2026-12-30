package updater

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/lgldsilva/updash/internal/model"
	"github.com/lgldsilva/updash/internal/scanner"
)

// agentPlans plans every agent item of a batch (see agentItemPlan).
func agentPlans(ctx context.Context, items []*model.Item) ([]CommandPlan, error) {
	plans := make([]CommandPlan, 0, len(items))
	for _, item := range items {
		plan, err := agentItemPlan(ctx, item, false)
		if err != nil {
			return nil, err
		}
		plans = append(plans, plan)
	}
	return plans, nil
}

// agentItemPlan is the one entry point for an agent item. OpenCode and Crush
// resolve their own installation (openCodeUpgradePlan, crushUpgradePlan);
// an agent whose only channel is `npm install -g` goes through npmAgentPlan;
// an agent with an updater of its own runs it. strict is the --item path.
func agentItemPlan(ctx context.Context, item *model.Item, strict bool) (CommandPlan, error) {
	switch item.Name {
	case agentOpenCode:
		// OpenCode resolves its own install method and prompts when it fails;
		// updash decides the method (or the npm fallback) up front instead.
		return openCodeUpgradePlan(scanner.AgentUpdateCommand(item.Name), item), nil
	case agentCrush:
		// Crush lives in whatever npm prefix owns the PATH binary; updating it
		// there avoids installing a shadowing second copy into the ambient one.
		return crushUpgradePlan(), nil
	}
	if _, ok := scanner.AgentNpmInstallTarget(item.Name); ok {
		return npmAgentPlan(ctx, item, strict)
	}
	if cmd := scanner.AgentUpdateCommand(item.Name); len(cmd) > 0 {
		return CommandPlan{Name: cmd[0], Args: cmd[1:], Scope: CommandScopeExact}, nil
	}
	return manualPlan(agentManualReason(item)), nil
}

func agentManualReason(item *model.Item) string {
	reason := item.KeepPolicy
	if reason == "" {
		reason = scanner.AgentKeepPolicy(item.Name)
	}
	if reason == "" {
		reason = "manual reinstall / app update"
	}
	return reason
}

// npmAgentPlan updates an npm-distributed agent inside the prefix that owns
// the copy that runs. A batch follows the scanner's Prefix annotation (set
// only for a copy outside the active npm prefix); --item resolves the prefix
// from the binary itself and refuses a binary that is not an npm
// installation: a generic `npm install -g` would then add a second copy
// instead of updating the one on PATH.
func npmAgentPlan(ctx context.Context, item *model.Item, strict bool) (CommandPlan, error) {
	prefix := item.Prefix
	if strict {
		resolved, err := strictNpmPrefix(item.Name)
		if err != nil {
			return manualPlan(err.Error()), nil
		}
		prefix = resolved
	}
	cmd := scanner.AgentUpdateCommand(item.Name) // npm install -g --allow-scripts=<pkg> <pkg>@latest
	args := append([]string(nil), cmd[1:]...)
	if prefix != "" {
		args = slices.Insert(args, 2, flagPrefix, prefix)
	}
	return CommandPlan{Name: npmCommand, Args: args, Scope: CommandScopeExact, Elevated: npmPrefixNeedsSudo(prefix)}, nil
}

// strictNpmPrefix resolves the npm prefix owning the agent's PATH binary.
// Every outcome that is not positively an npm installation is an error.
func strictNpmPrefix(name string) (string, error) {
	path, err := lookPath(scanner.AgentBinary(name))
	if err != nil || path == "" {
		return "", fmt.Errorf("%s is no longer on PATH — nothing to update", name)
	}
	if resolved, rerr := evalSymlinks(path); rerr == nil && resolved != "" {
		path = resolved
	}
	prefix := scanner.NpmPrefixForPath(path)
	if prefix == "" {
		return "", fmt.Errorf("%s at %s is not managed by npm; --item only updates the npm installation it identifies — update that copy with its own installer", name, path)
	}
	return prefix, nil
}

// PrepareAgentItem plans `--update --item <agent>`: exactly one catalog
// agent against the installation that actually runs. install describes that
// installation for the operator ("" when the plan is a refusal, which the
// caller must report instead of executing). held only carries hold context,
// exactly as in a batch.
func PrepareAgentItem(ctx context.Context, item *model.Item, held []*model.Item) (batch *PreparedUpdateBatch, install string, err error) {
	selected, hold, err := splitHeld(model.CatAgent, append(validItems([]*model.Item{item}), held...))
	if err != nil {
		return nil, "", err
	}
	if len(selected) != 1 {
		return nil, "", fmt.Errorf("--item needs exactly one agent to update")
	}
	plan, err := agentItemPlan(ctx, selected[0], true)
	if err != nil {
		return nil, "", err
	}
	if plan.Scope != CommandScopeManual {
		install = planInstallDescription(ctx, plan)
	}
	if geteuid() == 0 {
		plan.Elevated = false // root needs no sudo; see planUpdateCommands
	}
	return &PreparedUpdateBatch{category: model.CatAgent, items: selected, plans: []CommandPlan{plan}, hold: hold}, install, nil
}

// planInstallDescription names the installation a non-manual agent plan
// writes to, derived from the plan itself so nothing is probed twice.
func planInstallDescription(ctx context.Context, plan CommandPlan) string {
	if plan.Name != npmCommand {
		return "its own updater (" + plan.Name + " " + strings.Join(plan.Args, " ") + ")"
	}
	args := plan.Args
	if len(args) < 3 || args[0] != commandInstall || args[1] != flagGlobal {
		return npmCommand + " " + strings.Join(args, " ")
	}
	prefix := planPrefix(args)
	if prefix == "" {
		return "npm global (active prefix)"
	}
	if active := activeNpmPrefixOf(ctx); active != "" && scanner.SameDir(prefix, active) {
		return "npm global (active prefix)"
	}
	return "npm global prefix " + prefix
}

// planPrefix returns the --prefix value of an npm argument list ("" = none).
func planPrefix(args []string) string {
	for i := 0; i+1 < len(args); i++ {
		if args[i] == flagPrefix {
			return args[i+1]
		}
	}
	return ""
}

func activeNpmPrefixOf(ctx context.Context) string {
	out, err := npmPrefixRunner(ctx)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}
