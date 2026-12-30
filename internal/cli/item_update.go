package cli

import (
	"context"
	"fmt"
	"time"

	"github.com/lgldsilva/updash/internal/model"
	"github.com/lgldsilva/updash/internal/scanner"
	"github.com/lgldsilva/updash/internal/updater"
)

// itemOnlySelection is the --item scan: the agent source and nothing else.
const itemOnlySelection = string(model.CatAgent)

// runItemUpdate is `--update --item <agent>`: one catalog agent, one
// installation, one action. Only the agent source is scanned, before and
// after the update, and only the named row is looked at, so another agent's
// broken probe can neither block the run nor hide behind it. Nothing runs
// unless the target was positively identified; every refusal is exit code 2
// and executes nothing. Held and manual agents are reported, not executed,
// like a batch would.
func runItemUpdate(ctx context.Context, cfg Config, plat model.PlatformInfo) (int, int, error) {
	name, err := scanner.ResolveAgentName(cfg.Item)
	if err != nil {
		return 0, 0, &ExitError{Code: 2, Err: fmt.Errorf("%w: %q — accepted names: %s", err, cfg.Item, joinNames(scanner.AgentCatalogNames()))}
	}
	sel, err := resolvePhase(plat, scanner.ScopeUpdate, itemOnlySelection)
	if err != nil {
		return 0, 0, err
	}
	defer printReboot(cfg, plat, sel)
	pass := updatePass{plat: plat, sel: sel, cfg: cfg, item: name}

	fmt.Printf(msgScanning, platformLabel(plat))
	updates, _, _ := scanPhase(ctx, plat, sel)
	held := collectHeld(updates, "")
	updates = restrictToAgentItem(updates, name)
	item := agentItemRow(updates, name)
	if item == nil {
		return 0, 0, &ExitError{Code: 2, Err: fmt.Errorf("%s is not installed (not found on PATH) — nothing executed", name)}
	}
	// A manual agent is never an error: reported with its policy, like a batch.
	targets, manualOnly := partitionUpdatable([]*model.Item{item})
	if len(targets) == 0 {
		fmt.Printf("ℹ %s requires a manual update — %s\n", item.Name, manualOnly[0].KeepPolicy)
		return 0, 0, nil
	}
	if reason := itemRefusal(item); reason != "" {
		return 0, 0, &ExitError{Code: 2, Err: fmt.Errorf("%s — nothing executed", reason)}
	}
	printItemTarget(item)
	if item.Status != model.StatusOutdated && !idempotentAgentUpdate(item) {
		return 0, 0, nil // already reported as up to date or held
	}

	batch, install, err := updater.PrepareAgentItem(ctx, item, held)
	if err != nil {
		return 0, 0, err
	}
	plan := singleBatchPlan(batch)
	if plan.Scope == updater.CommandScopeManual {
		return 0, 0, &ExitError{Code: 2, Err: fmt.Errorf("%s: %s — nothing executed", item.Name, plan.Manual)}
	}
	fmt.Printf("Install identified: %s\n", install)
	if cfg.DryRun {
		fmt.Println("dry-run: 1 update planned, nothing executed")
		printPlanLine(model.CatAgent, plan)
		return 0, 0, nil
	}

	opts := updater.DefaultOptions()
	if !cfg.Verbose {
		opts.Verbose = false
	}
	fmt.Printf("\n📦 Updating %s...\n", item.Name)
	start := time.Now()
	batches := map[model.Category]*updater.PreparedUpdateBatch{model.CatAgent: batch}
	ok, fail, skipped, results := runUpdateBatches(ctx, plat, updates, targets, batches, opts, cfg)
	fmt.Printf("\n⏱ update %s — %d ok, %d skipped, %d failed\n",
		time.Since(start).Round(time.Second), ok, skipped, fail)
	return verifyUpdateResults(ctx, pass, results, ok, fail, skipped, 0)
}

func joinNames(names []string) string {
	out := ""
	for i, n := range names {
		if i > 0 {
			out += ", "
		}
		out += n
	}
	return out
}

// reportVanishedItem closes a --item run whose agent no longer appears in the
// rescan. The execution tally is printed, no verification is claimed, and
// the outcome is exit 2 (inconclusive) — marked as a failure too when the
// update command itself failed, so nothing downstream may continue as if
// the partial result were harmless.
func reportVanishedItem(name string, ok, fail, skipped int) (int, int, error) {
	fmt.Printf("\n⚠ %s: no longer reported by the agent scan after the update — cannot verify\n", name)
	printVerifyHeader(ok, fail, skipped, 0)
	err := fmt.Errorf("%s: no longer reported by the agent scan after the update — cannot verify", name)
	if fail > 0 {
		err = fmt.Errorf("%d update(s) failed; %w", fail, err)
	}
	return ok, fail, &ExitError{Code: 2, Failed: fail > 0, Err: err}
}

// agentItemRow returns the named agent's row, or nil when the scan did not
// produce one (the agent is not installed).
func agentItemRow(summaries []*model.SourceSummary, name string) *model.Item {
	for _, s := range summaries {
		for _, it := range s.Items {
			if it != nil && it.Name == name {
				return it
			}
		}
	}
	return nil
}

// itemRefusal is why --item will not touch this installation: a probe that
// could not read the version, or a recorded fact about the installation
// itself (a shadowed OpenCode copy) that no update of the PATH entry solves.
// "" means the row may proceed.
func itemRefusal(item *model.Item) string {
	switch item.Status {
	case model.StatusError:
		return fmt.Sprintf("%s: %s", item.Name, probeLine(item))
	case model.StatusUnverified:
		return fmt.Sprintf("%s: the installed version could not be verified (%s)", item.Name, probeLine(item))
	case model.StatusInfo:
		if item.Log != "" {
			return fmt.Sprintf("%s: %s", item.Name, item.Log)
		}
		if !idempotentAgentUpdate(item) {
			return fmt.Sprintf("%s %s: freshness not verified", item.Name, item.CurrentVer)
		}
	}
	return ""
}

// printItemTarget is the one row the run is about: versions when known.
func printItemTarget(item *model.Item) {
	switch item.Status {
	case model.StatusOutdated:
		printOutdatedLine(item)
	case model.StatusHeld:
		printHeldLine(item)
	case model.StatusInfo:
		fmt.Printf("    ℹ %s  %s (%s)\n", item.Name, item.CurrentVer, agentInfoNote(item))
	default:
		fmt.Printf("    ✓ %s  %s is up to date\n", item.Name, item.CurrentVer)
	}
}

func singleBatchPlan(batch *updater.PreparedUpdateBatch) updater.CommandPlan {
	plans := batch.Plans()
	if len(plans) != 1 {
		return updater.CommandPlan{Scope: updater.CommandScopeManual, Manual: "internal agent plan does not match the requested item"}
	}
	return plans[0]
}

// restrictToAgentItem keeps only the named agent's row, in a fresh summary
// with recounted totals, so neither the update nor its verification can be
// swayed by another agent's state. nil when the agent has no row.
func restrictToAgentItem(summaries []*model.SourceSummary, name string) []*model.SourceSummary {
	for _, s := range summaries {
		if s == nil {
			continue
		}
		for _, it := range s.Items {
			if it == nil || it.Category != model.CatAgent || it.Name != name {
				continue
			}
			kept := *s
			kept.Items = []*model.Item{it}
			kept.Total, kept.Outdated, kept.OK, kept.ErrorCount, kept.Unverified, kept.Info, kept.Held = 1, 0, 0, 0, 0, 0, 0
			switch it.Status {
			case model.StatusOutdated, model.StatusCleanCandidate:
				kept.Outdated++
			case model.StatusOK:
				kept.OK++
			case model.StatusError:
				kept.ErrorCount++
			case model.StatusUnverified:
				kept.Unverified++
			case model.StatusInfo:
				kept.Info++
			case model.StatusHeld:
				kept.Held++
			}
			return []*model.SourceSummary{&kept}
		}
	}
	return nil
}

// rejectItem guards the commands --item does not belong to; parseArgs already
// refuses those combinations, the package API must not accept them either.
func rejectItem(cfg Config) error {
	if cfg.Item != "" {
		return &ExitError{Code: 2, Err: fmt.Errorf("--item requires --update alone")}
	}
	return nil
}
