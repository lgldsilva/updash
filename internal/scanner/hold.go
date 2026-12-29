package scanner

import (
	"strings"

	"github.com/lgldsilva/updash/internal/config"
	"github.com/lgldsilva/updash/internal/model"
)

// applyHolds turns the update targets matched by UPDASH_HOLD into StatusHeld.
// It runs once per source, after the scan, so the CLI, the TUI and every
// post-update rescan agree on what is held.
func applyHolds(source model.Category, items []*model.Item) error {
	if IsCleanupCategory(source) {
		return nil
	}
	rules, err := config.Hold()
	if err != nil {
		// Fail closed: an unreadable hold list must not free every package.
		return err
	}
	if len(rules) == 0 {
		return nil
	}
	for _, it := range items {
		if it == nil || !isUpdateTarget(it) {
			continue
		}
		if rule, ok := holdRuleFor(rules, it); ok {
			markHeld(it, config.EnvHold+" "+rule.String())
		}
	}
	return nil
}

func markHeld(it *model.Item, reason string) {
	it.Status = model.StatusHeld
	it.HoldReason = reason
}

// isUpdateTarget covers outdated rows and the agents whose update command runs
// even though the scan cannot tell whether they are outdated.
func isUpdateTarget(it *model.Item) bool {
	return it.Status == model.StatusOutdated ||
		(it.Status == model.StatusInfo && it.Category == model.CatAgent && AgentUpdatesWithoutFreshness(it.Name))
}

func holdRuleFor(rules config.HoldRules, it *model.Item) (config.HoldRule, bool) {
	// gh upgrades every extension at once and the scan has one row for all of
	// them, so a rule about any extension holds that row (their names are in
	// Details). A rule scoped to gh-ext holds it even if no name matches.
	if it.Category == model.CatGHExt {
		if rule, ok := rules.Scoped(model.CatGHExt); ok {
			return rule, true
		}
	}
	for _, id := range holdIdentities(it) {
		if rule, ok := rules.Match(id.category, id.name); ok {
			return rule, true
		}
	}
	return config.HoldRule{}, false
}

// invisibleMarks drops the direction marks some App Store names start with;
// nobody can see them, let alone type them in a rule.
var invisibleMarks = strings.NewReplacer("\u200e", "", "\u200f", "", "\ufeff", "")

type holdIdentity struct {
	category model.Category
	name     string
}

// holdIdentities lists every name an item answers to. An AI agent and its npm
// package are two rows for one installation: holding either one must hold
// both, or the other row would update it anyway.
func holdIdentities(it *model.Item) []holdIdentity {
	name := invisibleMarks.Replace(it.Name)
	ids := []holdIdentity{{it.Category, name}, {it.Category, it.PackageID}}
	switch it.Category {
	case model.CatBrew:
		// A formula from a tap also answers to its short name.
		ids = append(ids, holdIdentity{model.CatBrew, name[strings.LastIndex(name, "/")+1:]})
	case model.CatGHExt:
		for _, name := range it.Details {
			ids = append(ids, holdIdentity{model.CatGHExt, name})
		}
	case model.CatAgent:
		for _, cat := range []model.Category{model.CatNpm, model.CatPnpm, model.CatBun} {
			ids = append(ids, holdIdentity{cat, it.PackageID})
		}
	case model.CatNpm, model.CatPnpm, model.CatBun:
		if agent := agentOfPackage(it.Name); agent != "" {
			ids = append(ids, holdIdentity{model.CatAgent, agent}, holdIdentity{model.CatAgent, it.Name})
		}
	}
	return ids
}

// agentOfPackage returns the agent an npm package installs ("" = none).
func agentOfPackage(pkg string) string {
	if pkg == OpenCodePackageV2 || pkg == "@opencode-ai/cli" {
		pkg = OpenCodePackageV1 // the catalog lists one channel per agent
	}
	for _, a := range agentCatalog() {
		if a.npmPackage != "" && a.npmPackage == pkg {
			return a.name
		}
	}
	return ""
}

func hasStatus(items []*model.Item, status model.Status) bool {
	for _, it := range items {
		if it != nil && it.Status == status {
			return true
		}
	}
	return false
}

// ghExtensionNames lists what each row of `gh extension list` can be called:
// "gh dash", "dash", "gh-dash" and "dlvhdr/gh-dash".
func ghExtensionNames(output string) []string {
	var names []string
	for _, line := range strings.Split(output, scannerNL) {
		cols := strings.Split(line, "\t")
		if len(cols) < 2 {
			continue
		}
		command, repo := strings.TrimSpace(cols[0]), strings.TrimSpace(cols[1])
		names = append(names, command, strings.TrimPrefix(command, "gh "),
			strings.ReplaceAll(command, " ", "-"), repo)
	}
	return names
}
