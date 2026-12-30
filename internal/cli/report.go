package cli

import (
	"fmt"
	"strings"

	"github.com/lgldsilva/updash/internal/model"
	"github.com/lgldsilva/updash/internal/scanner"
	"github.com/lgldsilva/updash/internal/updater"
)

type verifyStats struct {
	updated     int
	skipped     int
	manual      int
	failed      int
	remaining   int
	unattempted int
}

// remainingGroups buckets the outdated items of the verify rescan.
// unattempted holds items with no Result at all: every planned item gets one
// (even on batch failure), so they were never in this run's plan — packages
// published between the apt scan and the plan's `apt-get update`.
type remainingGroups struct {
	needPass, manual, failed, other, unattempted []*model.Item
	// holdBlocked was left alone because updating it would change a held package.
	holdBlocked []*model.Item
}

// PrintCheck renders scan results; returns outdated and cleanable counts.
func printCheckEnhanced(updates, cleanup []*model.SourceSummary) (outdated, cleanable, needsSudo, manualOnly int) {
	fmt.Println("\n📦 Updates:")
	for _, s := range updates {
		o, ns, mo := printUpdateSummary(s)
		outdated += o
		needsSudo += ns
		manualOnly += mo
	}

	fmt.Println("\n🧹 Cleanup:")
	for _, s := range cleanup {
		cleanable += printCleanupSummary(s)
	}

	held := countStatus(model.StatusHeld, updates)
	printCheckFooterWithTruth(checkTotals{outdated, cleanable, needsSudo, manualOnly, held}, hasNonAffirmative(updates, cleanup))
	return outdated, cleanable, needsSudo, manualOnly
}

func hasNonAffirmative(groups ...[]*model.SourceSummary) bool {
	for _, summaries := range groups {
		for _, s := range summaries {
			if s != nil {
				for _, it := range s.Items {
					if itemIsOpenQuestion(it) {
						return true
					}
				}
			}
		}
	}
	return false
}

// itemIsOpenQuestion is an error, an unverified probe, or an informational
// row that never reached a conclusion. A StatusInfo row with a log (a shadowed
// npm copy) is a known fact and does not count.
func itemIsOpenQuestion(it *model.Item) bool {
	if it == nil {
		return false
	}
	switch it.Status {
	case model.StatusError, model.StatusUnverified:
		return true
	case model.StatusInfo:
		return it.Log == ""
	default:
		return false
	}
}

func printUpdateSummary(s *model.SourceSummary) (outdated, needsSudo, manualOnly int) {
	if s.Category == model.CatAgent || s.Category == model.CatOpenCodePlugins {
		return printAgentSummary(s)
	}
	if s.Outdated == 0 {
		printSourceTruth(s)
		printHeldRows(s)
		return 0, 0, 0
	}
	fmt.Printf("  %s %s: %d outdated\n", s.Icon, s.Label, s.Outdated)
	for _, it := range s.Items {
		if it == nil || it.Status != model.StatusOutdated {
			continue
		}
		printOutdatedLine(it)
		outdated++
		countScanHints(it, &needsSudo, &manualOnly)
	}
	// Errors and unverified probes in the same source must stay visible when
	// outdated items are present. Use the item name so a legacy prefix is
	// distinguishable from the source label.
	printProbeItems(s)
	printHeldRows(s)
	// Shadowed legacy-prefix copies ride along as inventory notes: they are
	// never update targets, but the drift they represent is worth seeing.
	for _, it := range s.Items {
		if it != nil && it.Status == model.StatusInfo && it.Log != "" {
			fmt.Printf("    ℹ %s %s (%s)\n", it.Name, it.CurrentVer, it.Log)
		}
	}
	return outdated, needsSudo, manualOnly
}

func printProbeItems(s *model.SourceSummary) {
	for _, it := range s.Items {
		if it == nil {
			continue
		}
		switch it.Status {
		case model.StatusError:
			fmt.Printf("  ✘ %s %s: %s\n", s.Icon, it.Name, probeLine(it))
		case model.StatusUnverified:
			fmt.Printf("  ? %s %s: %s\n", s.Icon, it.Name, probeLine(it))
		}
	}
}

func printSourceTruth(s *model.SourceSummary) {
	for _, it := range s.Items {
		if it == nil {
			continue
		}
		switch it.Status {
		case model.StatusError:
			fmt.Printf("  ✘ %s %s: %s\n", s.Icon, s.Label, probeLine(it))
		case model.StatusUnverified:
			fmt.Printf("  ? %s %s: %s\n", s.Icon, s.Label, probeLine(it))
		case model.StatusInfo:
			if it.Log != "" {
				fmt.Printf("  ℹ %s %s: %s (%s)\n", s.Icon, it.Name, it.CurrentVer, it.Log)
				continue
			}
			fmt.Printf("  ℹ %s %s: freshness not verified\n", s.Icon, it.Name)
		}
	}
}

// probeLine renders a failed/unverified probe: the status word plus, when the
// scanner captured it, the cause — "error — fork/exec …: exec format error".
func probeLine(it *model.Item) string {
	if it.Error == "" {
		return it.CurrentVer
	}
	return it.CurrentVer + " — " + it.Error
}

func printAgentSummary(s *model.SourceSummary) (outdated, needsSudo, manualOnly int) {
	agentsOut := 0
	for _, it := range s.Items {
		if it.Status == model.StatusOutdated {
			agentsOut++
		}
	}
	fmt.Printf("  %s %s: %d installed (%d outdated)\n", s.Icon, s.Label, len(s.Items), agentsOut)
	for _, it := range s.Items {
		if it.Status == model.StatusOutdated {
			printOutdatedLine(it)
			outdated++
			countScanHints(it, &needsSudo, &manualOnly)
		} else if it.Status == model.StatusHeld {
			printHeldLine(it)
		} else if it.CurrentVer != "" {
			switch it.Status {
			case model.StatusOK:
				fmt.Printf("    ✓ %s  %s\n", it.Name, it.CurrentVer)
			case model.StatusInfo:
				fmt.Printf("    ℹ %s  %s (%s)\n", it.Name, it.CurrentVer, agentInfoNote(it))
			case model.StatusUnverified:
				fmt.Printf("    ? %s  %s (verification failed)\n", it.Name, probeLine(it))
			case model.StatusError:
				fmt.Printf("    ✘ %s  %s\n", it.Name, probeLine(it))
			}
		}
	}
	return outdated, needsSudo, manualOnly
}

func printCleanupSummary(s *model.SourceSummary) int {
	count := 0
	for _, it := range s.Items {
		printDisabledDockerPolicy(it)
		if it.Status == model.StatusCleanCandidate {
			count++
		}
	}
	if count == 0 {
		return 0
	}
	reclaim := s.Reclaimable
	if reclaim == "" {
		reclaim = fmt.Sprintf("%d item(s)", count)
	}
	fmt.Printf("  %s %s: %s\n", s.Icon, s.Label, reclaim)
	return count
}

// checkTotals are the counters of the --check footer.
type checkTotals struct{ outdated, cleanable, needsSudo, manualOnly, held int }

func printCheckFooterWithTruth(n checkTotals, nonAffirmative bool) {
	if n.outdated == 0 && n.cleanable == 0 {
		if nonAffirmative {
			fmt.Println("\n⚠ No pending updates found, but some sources were not affirmatively verified.")
		}
		if n.held > 0 {
			fmt.Printf("\n⏸ Nothing to update — %d held\n", n.held)
		} else if !nonAffirmative {
			fmt.Println("\n✓ Everything is up to date!")
		}
		return
	}
	fmt.Printf("\n%d outdated", n.outdated)
	if n.needsSudo > 0 {
		fmt.Printf(" · %d need sudo", n.needsSudo)
	}
	if n.manualOnly > 0 {
		fmt.Printf(" · %d manual-only", n.manualOnly)
	}
	if n.cleanable > 0 {
		fmt.Printf(" · %d cleanable", n.cleanable)
	}
	if n.held > 0 {
		fmt.Printf(" · %d held", n.held)
	}
	fmt.Println()
}

func printOutdatedLine(it *model.Item) {
	extra := ""
	if it.KeepPolicy != "" {
		extra = fmt.Sprintf("  (%s)", it.KeepPolicy)
	}
	cur := it.CurrentVer
	if cur == "" {
		cur = "?"
	}
	avail := it.AvailableVer
	if avail == "" {
		avail = "newer"
	}
	fmt.Printf("    • %s  %s → %s%s\n", it.Name, cur, avail, extra)
}

func countScanHints(it *model.Item, needsSudo, manualOnly *int) {
	kind, _ := updater.ClassifyItem(it, nil)
	switch kind {
	case updater.KindNeedsPassword:
		*needsSudo++
	case updater.KindManualOnly:
		*manualOnly++
	}
}

// PrintVerifyReport summarizes update results and remaining outdated items.
func PrintVerifyReport(
	updates []*model.SourceSummary,
	results []*updater.Result,
	ok, fail, skipped int,
) verifyStats {
	return printVerifyReport(updates, results, verifyStats{updated: ok, skipped: skipped, failed: fail}, false)
}

func printVerifyReport(updates []*model.SourceSummary, results []*updater.Result, stats verifyStats, incomplete bool) verifyStats {
	resultByItem := indexResults(results)

	groups := classifyRemaining(updates, resultByItem, &stats)
	// The execution counter (fail) counts every unsuccessful command, but the
	// exit decision and this report answer a different question: what is still
	// outdated and NOT resolvable without the user. An item that failed once
	// but scans clean now, or whose leftover is manual-only (Toolbox, disabled
	// cask, origin conflict), is not a failed update.
	// Agents with no freshness channel never rescan as outdated, so a failed
	// idempotent update is the failure — it must not disappear into rc 0.
	blind := blindUpdateFailures(updates, results)
	stats.failed = len(groups.failed) + len(blind)
	stats.manual = len(groups.manual)
	printVerifyHeader(stats.updated, stats.failed, stats.skipped, stats.unattempted)

	if stats.remaining == 0 && len(blind) == 0 {
		switch {
		case incomplete:
			fmt.Println("\n⚠ Verification incomplete")
		case len(checkedOnUpdateItems(updates)) > 0:
			fmt.Println("\nℹ No known updates remain — freshness not verified for agents checked on update")
		default:
			printVerifiedClean(stats.unattempted, countStatus(model.StatusHeld, updates))
		}
		printVerifyUnattempted(groups.unattempted)
		return stats
	}
	if stats.remaining > 0 {
		fmt.Printf("\n⚠ %d item(s) still outdated:\n", stats.remaining)
	}
	printVerifyGroup("Need password / Terminal", groups.needPass, resultByItem)
	printVerifyGroup("Manual update only", groups.manual, resultByItem)
	printVerifyGroup("Not updated to protect a held package", groups.holdBlocked, resultByItem)
	printVerifyGroup("Failed", appendItems(groups.failed, blind), resultByItem)
	printVerifyGroup("Others", groups.other, resultByItem)
	printVerifyUnattempted(groups.unattempted)
	return stats
}

// printVerifiedClean closes a report with nothing left to resolve. When only
// unattempted items remain, the headline says so instead of claiming that
// nothing is outdated.
func printVerifiedClean(unattempted, held int) {
	if unattempted > 0 {
		fmt.Println("\n✓ Verified — no planned item is still outdated")
		return
	}
	if held > 0 {
		fmt.Printf("\n✓ Verified — nothing else is outdated (%d held)\n", held)
		return
	}
	fmt.Println("\n✓ Verified — nothing outdated remains")
}

// printVerifyUnattempted lists outdated items that had no result because they
// were not in this run's plan. They never print the generic "still outdated
// after update" reason: nothing was attempted against them.
func printVerifyUnattempted(items []*model.Item) {
	if len(items) == 0 {
		return
	}
	fmt.Printf("\n  ℹ Not attempted this run (%d item(s) not in this run's plan — package lists may have been refreshed after the scan):\n", len(items))
	for _, it := range items {
		printOutdatedLine(it)
	}
	fmt.Println("    → run again to pick them up")
}

// agentInfoNote is the parenthetical on an informational agent row: a
// recorded fact (a shadowed OpenCode install) prints verbatim; only a row
// without one falls back to the freshness note.
func agentInfoNote(it *model.Item) string {
	if it != nil && it.Log != "" {
		return it.Log
	}
	return agentFreshnessNote(it)
}

// agentFreshnessNote is the parenthetical on an informational agent row.
// Agents checked by an idempotent update command say so; everyone else stays
// the plain "freshness not verified" line.
func agentFreshnessNote(it *model.Item) string {
	note := "freshness not verified"
	if it == nil {
		return note
	}
	if extra := scanner.AgentUpdateCheckNote(it.Name); extra != "" {
		note += "; " + extra
	}
	return note
}

// blindUpdateFailures are failed idempotent agent updates that a rescan
// cannot show as outdated (there is no latest channel). Skips and items
// already counted as remaining-outdated failures are left alone.
func blindUpdateFailures(updates []*model.SourceSummary, results []*updater.Result) []*model.Item {
	outdated := outdatedItemKeys(updates)
	seen := map[itemKey]bool{}
	var failed []*model.Item
	for _, r := range results {
		if it := blindUpdateFailure(r, outdated, seen); it != nil {
			failed = append(failed, it)
		}
	}
	return failed
}

func outdatedItemKeys(updates []*model.SourceSummary) map[itemKey]bool {
	outdated := map[itemKey]bool{}
	for _, s := range updates {
		collectOutdatedKeys(outdated, s)
	}
	return outdated
}

func collectOutdatedKeys(outdated map[itemKey]bool, s *model.SourceSummary) {
	if s == nil {
		return
	}
	for _, it := range s.Items {
		if it != nil && it.Status == model.StatusOutdated {
			outdated[keyOf(it)] = true
		}
	}
}

func blindUpdateFailure(r *updater.Result, outdated, seen map[itemKey]bool) *model.Item {
	if skippedBlindResult(r) || !scanner.AgentUpdatesWithoutFreshness(r.Item.Name) {
		return nil
	}
	k := keyOf(r.Item)
	if outdated[k] || seen[k] {
		return nil
	}
	seen[k] = true
	return r.Item
}

func skippedBlindResult(r *updater.Result) bool {
	return r == nil || r.Item == nil || r.Success || isSkippedResult(r)
}

func appendItems(a, b []*model.Item) []*model.Item {
	if len(b) == 0 {
		return a
	}
	out := make([]*model.Item, 0, len(a)+len(b))
	out = append(out, a...)
	out = append(out, b...)
	return out
}

// itemKey identifies an item across two independent scan passes, whose
// *model.Item pointers never match (each Scan() allocates fresh objects).
type itemKey struct {
	category model.Category
	name     string
}

func keyOf(it *model.Item) itemKey {
	return itemKey{category: it.Category, name: it.Name}
}

func indexResults(results []*updater.Result) map[itemKey]*updater.Result {
	m := make(map[itemKey]*updater.Result, len(results))
	for _, r := range results {
		if r != nil && r.Item != nil {
			m[keyOf(r.Item)] = r
		}
	}
	return m
}

func printVerifyHeader(ok, fail, skipped, unattempted int) {
	fmt.Println("\n📋 Report:")
	fmt.Printf("  ✓ %d updated", ok)
	if skipped > 0 {
		fmt.Printf(" · ⊘ %d skipped (password/cancelled/held)", skipped)
	}
	if fail > 0 {
		fmt.Printf(" · ✘ %d failed", fail)
	}
	if unattempted > 0 {
		fmt.Printf(" · ℹ %d not attempted", unattempted)
	}
	fmt.Println()
}

func classifyRemaining(
	updates []*model.SourceSummary,
	resultByItem map[itemKey]*updater.Result,
	stats *verifyStats,
) remainingGroups {
	var g remainingGroups
	for _, s := range updates {
		for _, it := range s.Items {
			if it == nil || it.Status != model.StatusOutdated {
				continue
			}
			res := resultByItem[keyOf(it)]
			if res == nil {
				stats.unattempted++
				g.unattempted = append(g.unattempted, it)
				continue
			}
			stats.remaining++
			switch kind, _ := updater.ClassifyItem(it, res); kind {
			case updater.KindNeedsPassword:
				g.needPass = append(g.needPass, it)
			case updater.KindManualOnly:
				g.manual = append(g.manual, it)
			case updater.KindHoldBlocked:
				g.holdBlocked = append(g.holdBlocked, it)
			case updater.KindFailed:
				g.failed = append(g.failed, it)
			default:
				g.other = append(g.other, it)
			}
		}
	}
	return g
}

func printVerifyGroup(title string, items []*model.Item, results map[itemKey]*updater.Result) {
	if len(items) == 0 {
		return
	}
	fmt.Printf("\n  %s:\n", title)
	for _, it := range items {
		res := results[keyOf(it)]
		_, reason := updater.ClassifyItem(it, res)
		if reason == "" && res != nil {
			reason = res.Error
		}
		if reason == "" && it.KeepPolicy != "" {
			reason = it.KeepPolicy
		}
		cmd := updater.SuggestCommand(it)
		if updater.IsHoldBlocked(res) || updater.IsHoldUnchecked(res) {
			cmd = "" // running it by hand could change the held package
		}
		line := fmt.Sprintf("    • %s", it.Name)
		if reason != "" {
			line += " — " + reason
		}
		fmt.Println(line)
		if cmd != "" {
			fmt.Printf("      → %s\n", cmd)
		}
	}
}

// shouldFailExit returns whether CLI should exit non-zero.
func shouldFailExit(cfg Config, stats verifyStats) bool {
	if cfg.Strict && stats.remaining > 0 {
		return true
	}
	return stats.failed > 0
}

func isSkippedResult(r *updater.Result) bool {
	return r != nil && strings.HasPrefix(r.Error, "⊘ ")
}
