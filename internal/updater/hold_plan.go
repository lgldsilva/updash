package updater

import (
	"context"
	"slices"
	"strings"

	"github.com/lgldsilva/updash/internal/config"
	"github.com/lgldsilva/updash/internal/model"
	"github.com/lgldsilva/updash/internal/scanner"
)

// holdReasonPrefix starts every reason that comes from a held package. With
// the "⊘ " skip mark in front it is how reports tell "stopped on purpose"
// from a failed update.
const holdReasonPrefix = "held: "

// brewNoDependents stops `brew upgrade X` from also upgrading the outdated
// packages that depend on X, which could include a held one.
const brewNoDependents = "HOMEBREW_NO_INSTALLED_DEPENDENTS_CHECK=1"

// holdSet is what one category batch must leave alone.
type holdSet struct {
	names    []string // held packages the scan saw as upgradable
	patterns []string // UPDASH_HOLD globs that apply to the category
}

func (h holdSet) active() bool { return len(h.names) > 0 || len(h.patterns) > 0 }

// withNames returns h with more held packages.
func (h holdSet) withNames(names []string) holdSet {
	h.names = slices.Clone(h.names)
	for _, name := range names {
		if !slices.Contains(h.names, name) {
			h.names = append(h.names, name)
		}
	}
	return h
}

// selectors are the names and globs for a package manager's own exclusion
// flag. The globs also cover packages published after the scan.
func (h holdSet) selectors() []string {
	out := append([]string(nil), h.patterns...)
	for _, name := range h.names {
		if !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	return out
}

func (h holdSet) holds(name string) bool {
	return slices.Contains(h.names, name) || slices.ContainsFunc(h.patterns, func(p string) bool {
		return config.HoldGlobMatch(p, name)
	})
}

// touched returns the held packages among names, deduplicated.
func (h holdSet) touched(names []string) []string {
	var out []string
	for _, name := range names {
		if h.holds(name) && !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	return out
}

// splitHeld separates held items from the update targets. Held items never
// reach a planner; they only describe what the plan has to avoid.
func splitHeld(cat model.Category, items []*model.Item) ([]*model.Item, holdSet, error) {
	rules, err := config.Hold()
	if err != nil {
		return nil, holdSet{}, err
	}
	hold := holdSet{patterns: rules.Patterns(cat)}
	targets := make([]*model.Item, 0, len(items))
	for _, item := range validItems(items) {
		if item.Status == model.StatusHeld {
			hold.names = append(hold.names, item.Name)
			continue
		}
		targets = append(targets, item)
	}
	return targets, hold, nil
}

// holdPlanners replace the regular planner while a hold applies, for the
// managers whose regular command could reach a held package. Every other
// category already names exactly the packages it updates.
var holdPlanners = map[model.Category]func(ctx context.Context, items []*model.Item, hold holdSet) ([]CommandPlan, error){
	model.CatBrew:   planBrewWithHolds,
	model.CatDnf:    planDnfWithHolds,
	model.CatPacman: planPacmanWithHolds,
	model.CatApk:    planApkWithHolds,
	model.CatZypper: planZypperWithHolds,
	model.CatFlatpak: func(_ context.Context, items []*model.Item, _ holdSet) ([]CommandPlan, error) {
		return namedPlan(CommandPlan{Name: "flatpak", Args: []string{commandUpdate, flagYes}}, items)
	},
	model.CatSnap: func(_ context.Context, items []*model.Item, _ holdSet) ([]CommandPlan, error) {
		return namedPlan(CommandPlan{Name: "snap", Args: []string{"refresh"}, Elevated: true}, items)
	},
	model.CatGo: func(_ context.Context, items []*model.Item, _ holdSet) ([]CommandPlan, error) {
		return namedPlan(CommandPlan{Name: "gup", Args: []string{commandUpdate}}, items)
	},
	model.CatCargo: func(_ context.Context, items []*model.Item, _ holdSet) ([]CommandPlan, error) {
		return namedPlan(CommandPlan{Name: "cargo", Args: []string{"install-update"}}, items)
	},
	model.CatPipx: func(_ context.Context, items []*model.Item, _ holdSet) ([]CommandPlan, error) {
		return exactPlans("pipx", []string{commandUpgrade}, items)
	},
	model.CatRustup:          planRustupWithHolds,
	model.CatOpenCodePlugins: planOpenCodePluginsWithHolds,
}

// namedPlan appends the item names to base. A row that is not a real package
// name (a source that only knows "updates pending") cannot be updated without
// widening the command, so the whole batch is refused instead.
func namedPlan(base CommandPlan, items []*model.Item) ([]CommandPlan, error) {
	names, err := planItemNames(items)
	if err != nil {
		return nil, err
	}
	for _, name := range names {
		if strings.HasPrefix(name, "-") || strings.ContainsAny(name, " \t") || name == base.Name {
			return []CommandPlan{holdPlan("updash cannot name each package here, so " + base.Name + " could update a held one")}, nil
		}
	}
	base.Args = append(append([]string(nil), base.Args...), names...)
	base.Scope = CommandScopeExact
	return []CommandPlan{base}, nil
}

func holdPlan(reason string) CommandPlan { return manualPlan(holdReasonPrefix + reason) }

func planBrewWithHolds(_ context.Context, items []*model.Item, hold holdSet) ([]CommandPlan, error) {
	if len(hold.names) == 0 {
		return exactPlans("brew", []string{commandUpgrade, "--greedy"}, items)
	}
	return exactPlans("env", []string{brewNoDependents, "brew", commandUpgrade, "--greedy"}, items)
}

func planDnfWithHolds(ctx context.Context, items []*model.Item, hold holdSet) ([]CommandPlan, error) {
	plans, err := planDnf(ctx, items)
	for i := range plans {
		for _, sel := range hold.selectors() {
			plans[i].Args = append(plans[i].Args, "--exclude="+sel)
		}
	}
	return plans, err
}

func planPacmanWithHolds(ctx context.Context, items []*model.Item, hold holdSet) ([]CommandPlan, error) {
	plans, err := planPacman(ctx, items)
	for i := range plans {
		plans[i].Args = append(plans[i].Args, "--ignore", strings.Join(hold.selectors(), ","))
	}
	return plans, err
}

// planApkWithHolds: --ignore takes package names, not globs. The guard run
// before execution (see hold_guard.go) covers what the names miss.
func planApkWithHolds(ctx context.Context, items []*model.Item, hold holdSet) ([]CommandPlan, error) {
	plans, err := planApk(ctx, items)
	if len(hold.names) == 0 {
		return plans, err
	}
	for i := range plans {
		plans[i].Args = append(append(plans[i].Args, "--ignore"), hold.names...)
	}
	return plans, err
}

// planZypperWithHolds: `zypper update` has no per-run exclusion, only
// persistent locks, and updash does not change that configuration.
func planZypperWithHolds(ctx context.Context, items []*model.Item, hold holdSet) ([]CommandPlan, error) {
	if len(hold.names) > 0 {
		return []CommandPlan{holdPlan(zypperHoldReason(hold.names))}, nil
	}
	return categoryPlanners[model.CatZypper](ctx, items)
}

func zypperHoldReason(names []string) string {
	return "zypper cannot skip " + strings.Join(names, ", ") + " for one run — lock it with `zypper addlock`, then the other packages update again"
}

// planRustupWithHolds names the toolchains and stops rustup from updating
// itself along the way when only the toolchains were selected.
func planRustupWithHolds(_ context.Context, items []*model.Item, _ holdSet) ([]CommandPlan, error) {
	var toolchains, manager []*model.Item
	for _, it := range items {
		if it.Name == rustupManagerName {
			manager = append(manager, it)
		} else {
			toolchains = append(toolchains, it)
		}
	}
	plans, err := rustupPlans(manager)
	if err != nil || len(toolchains) == 0 {
		return plans, err
	}
	named, err := namedPlan(CommandPlan{Name: rustupManagerName, Args: []string{commandUpdate, "--no-self-update"}}, toolchains)
	return append(plans, named...), err
}

// planOpenCodePluginsWithHolds names the plugins without a known target
// version: a bare `npm update` would move the held ones too.
func planOpenCodePluginsWithHolds(_ context.Context, items []*model.Item, _ holdSet) ([]CommandPlan, error) {
	var pinned, unversioned []*model.Item
	for _, it := range items {
		if it.AvailableVer == "" {
			unversioned = append(unversioned, it)
		} else {
			pinned = append(pinned, it)
		}
	}
	var plans []CommandPlan
	if len(pinned) > 0 {
		var err error
		if plans, err = opencodePluginPlans(pinned); err != nil {
			return nil, err
		}
	}
	if len(unversioned) == 0 {
		return plans, nil
	}
	dir := scanner.OpenCodeConfigDir()
	named, err := namedPlan(CommandPlan{Name: npmCommand, Args: []string{commandUpdate, flagPrefix, dir}}, unversioned)
	return append(plans, named...), err
}
