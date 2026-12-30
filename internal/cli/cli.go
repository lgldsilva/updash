// Package cli implements headless updash commands.
package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/lgldsilva/updash/internal/cleaner"
	"github.com/lgldsilva/updash/internal/elevate"
	"github.com/lgldsilva/updash/internal/model"
	"github.com/lgldsilva/updash/internal/scanner"
	"github.com/lgldsilva/updash/internal/updater"
)

// Config controls headless CLI behaviour.
type Config struct {
	Verbose         bool
	DryRun          bool
	Only            string // category filter, e.g. "brew", "mas"
	Item            string // --update --item <agent>: one catalog agent by exact name (case-insensitive)
	Clean           bool   // include cleanup in RunAll
	SkipPassword    bool   // skip batches that need sudo instead of macOS dialog
	Strict          bool   // exit non-zero if any item remains outdated
	SkipAutoUpgrade bool   // skip release self-update on startup
	JSON            bool   // machine-readable --check output
}

// ExitError carries the process class without changing the public command
// functions' error-returning API. cmd/updash maps it to the documented code.
type ExitError struct {
	Code int
	Err  error
	// Failed marks a code 2 that also carries a real failure: the process
	// still exits 2, but it is not a partial result that --all may continue.
	Failed bool
}

func (e *ExitError) Error() string { return e.Err.Error() }
func (e *ExitError) Unwrap() error { return e.Err }

// ExitCode classifies CLI errors with the documented 2 > 1 > 0 precedence.
func ExitCode(err error) int {
	if err == nil {
		return 0
	}
	var exitErr *ExitError
	if errors.As(err, &exitErr) && exitErr.Code == 2 {
		return 2
	}
	return 1
}

// partitionConclusive splits each summary by item so one broken probe
// (gcloud in AI Infra) cannot hostage siblings (semidx, ai-memory).
func partitionConclusive(summaries []*model.SourceSummary) (ok, skipped []*model.SourceSummary) {
	for _, s := range summaries {
		keep, skip := splitSummary(s)
		if keep != nil {
			ok = append(ok, keep)
		}
		if skip != nil {
			skipped = append(skipped, skip)
		}
	}
	return ok, skipped
}

func splitSummary(s *model.SourceSummary) (keep, skip *model.SourceSummary) {
	if s == nil {
		return nil, nil
	}
	if len(s.Items) == 0 {
		if s.ErrorCount > 0 || s.Unverified > 0 {
			return nil, s
		}
		return s, nil
	}
	keepItems, skipItems, errs, unverified := partitionItems(s.Items)
	if len(skipItems) == 0 {
		return s, nil
	}
	skip = copySummary(s, skipItems, errs, unverified)
	if len(keepItems) == 0 {
		return nil, skip
	}
	return copySummary(s, keepItems, 0, 0), skip
}

func partitionItems(items []*model.Item) (keep, skip []*model.Item, errs, unverified int) {
	for _, it := range items {
		if it == nil {
			continue
		}
		switch it.Status {
		case model.StatusError:
			skip = append(skip, it)
			errs++
		case model.StatusUnverified:
			skip = append(skip, it)
			unverified++
		default:
			keep = append(keep, it)
		}
	}
	return keep, skip, errs, unverified
}

func copySummary(s *model.SourceSummary, items []*model.Item, errs, unverified int) *model.SourceSummary {
	out := *s
	out.Items = items
	out.ErrorCount = errs
	out.Unverified = unverified
	return &out
}

// printSkippedSources warns about inconclusive items skipped by an
// update/clean pass and returns how many problem entries were listed.
func printSkippedSources(action string, groups ...[]*model.SourceSummary) int {
	var problems []ReportItem
	appendProblems(&problems, groups...)
	if len(problems) == 0 {
		return 0
	}
	fmt.Printf("\n⚠ %s: %d problem(s) skipped — errors or unverified:\n", action, len(problems))
	for _, p := range problems {
		detail := p.Current
		if p.Error != "" {
			detail += " — " + p.Error
		}
		if detail == "" {
			detail = p.Status
		}
		fmt.Printf("  ⊘ %s (%s): %s\n", p.Name, p.Category, detail)
	}
	return len(problems)
}

// partialErr reports a pass that completed on conclusive items only.
// Code 2 preserves the documented 2 > 1 > 0 precedence so scripts still
// detect that some probes were not covered.
func partialErr(skipped int) error {
	return &ExitError{Code: 2, Err: fmt.Errorf("%d problem(s) skipped: scan contains errors or unverified sources", skipped)}
}

// maybePartial returns a Code 2 error when probes were skipped, else nil.
func maybePartial(skipped int) error {
	if skipped > 0 {
		return partialErr(skipped)
	}
	return nil
}

// isPartialErr reports whether err is a partial-completion Code 2.
func isPartialErr(err error) bool {
	var exitErr *ExitError
	return errors.As(err, &exitErr) && exitErr.Code == 2
}

// PrintCheck renders scan results to stdout.
func PrintCheck(updates, cleanup []*model.SourceSummary) (outdated, cleanable int) {
	outdated, cleanable, _, _ = printCheckEnhanced(updates, cleanup)
	return outdated, cleanable
}

const (
	msgScanning = "🔍 Scanning %s...\n"
	msgItemFail = "  ✘ %s: %s\n"
)

// RunCheck scans and prints results.
func RunCheck(ctx context.Context, cfg Config) error {
	if err := rejectItem(cfg); err != nil {
		return err
	}
	if err := validateHold(); err != nil {
		return err
	}
	plat := detectPlatform()
	sel, err := resolvePhase(plat, scanner.ScopeCheck, cfg.Only)
	if err != nil {
		return err
	}
	cfg = scopedConfig(cfg, sel)
	updates, cleanup, elapsed := scanPhase(ctx, plat, sel)
	// --only applies to --check as well (it was silently ignored before).
	updates = filterCheckResults(updates, cfg.Only)
	cleanup = filterCheckResults(cleanup, cfg.Only)
	if cfg.JSON {
		rep := BuildCheckReport(updates, cleanup)
		rep.Platform = platformLabel(detectPlatform())
		rep.RebootPending = rebootReport(cfg, plat, sel)
		if elapsed > 0 {
			rep.ElapsedMS = elapsed.Milliseconds()
		}
		if err := WriteCheckJSON(os.Stdout, rep); err != nil {
			return err
		}
		if code := ExitCodeForReport(cfg, rep); code != 0 {
			if code == 2 {
				return &ExitError{Code: 2, Err: fmt.Errorf("scan contains errors or unverified sources")}
			}
			return fmt.Errorf("%d outdated, %d cleanable", rep.Outdated, rep.Cleanable)
		}
		return nil
	}
	fmt.Printf(msgScanning, platformLabel(detectPlatform()))
	PrintCheck(updates, cleanup)
	if elapsed > 0 {
		fmt.Printf("⏱ scan %s\n", elapsed)
	}
	printReboot(cfg, plat, sel)
	if code := ExitCodeForSummaries(cfg, updates, cleanup); code != 0 {
		if code == 2 {
			return &ExitError{Code: 2, Err: fmt.Errorf("scan contains errors or unverified sources")}
		}
		return fmt.Errorf("strict: remaining outdated/cleanable items")
	}
	return nil
}

// RunUpdate updates outdated packages. With Item set it is
// `--update --item <agent>` (see runItemUpdate).
func RunUpdate(ctx context.Context, cfg Config) (int, int, error) {
	if err := validateHold(); err != nil {
		return 0, 0, err
	}
	plat := detectPlatform()
	if cfg.Item != "" {
		if cfg.Only != "" || cfg.Clean || cfg.JSON {
			return 0, 0, &ExitError{Code: 2, Err: fmt.Errorf("--item requires --update alone")}
		}
		return runItemUpdate(ctx, cfg, plat)
	}
	sel, err := resolvePhase(plat, scanner.ScopeUpdate, cfg.Only)
	if err != nil {
		return 0, 0, err
	}
	defer printReboot(cfg, plat, sel)
	fmt.Printf(msgScanning, platformLabel(plat))
	updates, _, _ := scanPhase(ctx, plat, sel)
	return runUpdateFromScan(ctx, updatePass{plat: plat, sel: sel, cfg: scopedConfig(cfg, sel)}, updates)
}

func runUpdateFromScan(ctx context.Context, pass updatePass, updates []*model.SourceSummary) (int, int, error) {
	cfg, plat := pass.cfg, pass.plat
	conclusive, skippedSums := partitionConclusive(updates)
	skippedCount := printSkippedSources("update", skippedSums)
	updates = conclusive

	held := collectHeld(updates, cfg.Only)
	printHeldItems(held)
	items := collectUpdateTargets(updates, cfg.Only)
	if len(items) == 0 {
		return emptyUpdateOutcome(updates, skippedCount)
	}

	updatable, manualOnly := partitionUpdatable(items)
	if len(updatable) == 0 && len(manualOnly) == 0 {
		fmt.Println("✓ Nothing to update")
		return 0, 0, nil
	}
	if len(manualOnly) > 0 {
		fmt.Printf("ℹ %d item(s) require manual update — skipping\n", len(manualOnly))
	}
	prepared, err := prepareBatches(ctx, updatable, held)
	if err != nil {
		return 0, 0, err
	}

	if cfg.DryRun {
		printPreparedDryRun(prepared)
		return 0, 0, maybePartial(skippedCount)
	}

	opts := updater.DefaultOptions()
	if !cfg.Verbose {
		opts.Verbose = false
	}

	fmt.Printf("\n📦 Updating %d item(s)...\n", len(updatable))
	start := time.Now()
	ok, fail, skipped, results := runUpdateBatches(ctx, plat, updates, updatable, prepared, opts, cfg)
	results = append(results, manualOnlyResults(manualOnly)...)
	fmt.Printf("\n⏱ update %s — %d ok, %d skipped, %d failed\n",
		time.Since(start).Round(time.Second), ok, skipped, fail)

	return verifyUpdateResults(ctx, pass, results, ok, fail, skipped, skippedCount)
}

// emptyUpdateOutcome is the no-outdated path: skip listing already printed,
// then either Code 2 (probes skipped) or the truthful noop message.
func emptyUpdateOutcome(updates []*model.SourceSummary, skipped int) (int, int, error) {
	if err := maybePartial(skipped); err != nil {
		return 0, 0, err
	}
	if hasInformational(updates) {
		fmt.Println("ℹ No update selected; installed inventory was not affirmatively verified")
	} else if len(collectHeld(updates, "")) > 0 {
		fmt.Println("✓ Nothing else to update")
	} else {
		fmt.Println("✓ Nothing to update")
	}
	return 0, 0, nil
}

func verifyUpdateResults(ctx context.Context, pass updatePass, results []*updater.Result, ok, fail, skipped, skippedCount int) (int, int, error) {
	fmt.Println("\n🔍 Verifying...")
	updates2, _, _ := scanPhase(ctx, pass.plat, pass.sel)
	if pass.item != "" {
		updates2 = restrictToAgentItem(updates2, pass.item)
		pass.cfg.Strict = true
	}
	problems := agentVerificationProblems(updates2, results)
	if pass.item != "" && len(problems) > 0 {
		printVerifyHeader(ok, fail, skipped, 0)
		reason := problems[0]
		if fail > 0 {
			reason = fmt.Sprintf("%d update(s) failed; %s", fail, reason)
		}
		return ok, fail, &ExitError{Code: 2, Failed: fail > 0, Err: errors.New(reason)}
	}
	conclusive2, skipped2 := partitionConclusive(updates2)
	skippedCount += printSkippedSources("verify", skipped2)
	if len(problems) > 0 && len(skipped2) == 0 {
		skippedCount += len(problems)
	}
	stats := printVerifyReport(conclusive2, results, verifyStats{updated: ok, failed: fail, skipped: skipped}, skippedCount > 0)
	if pass.item != "" && fail > stats.failed {
		stats.failed = fail
	}
	return ok, stats.failed, updateOutcomeErr(pass.cfg, stats, skippedCount)
}

// updateOutcomeErr prefers classified failures / strict leftovers over a
// partial skip so --update still returns stats.failed on real update errors.
func updateOutcomeErr(cfg Config, stats verifyStats, skipped int) error {
	var err error
	if shouldFailExit(cfg, stats) {
		if stats.failed > 0 {
			err = fmt.Errorf("%d update(s) failed", stats.failed)
		} else {
			err = fmt.Errorf("%d item(s) still outdated", stats.remaining)
		}
	}
	return withSkipped(err, skipped)
}

// withSkipped applies the 2 > 1 > 0 precedence: when inconclusive problems
// were skipped the result is exit 2, even if err is a failure or a strict
// leftover. The message of err is kept; a nil err with skips is a plain
// partial result.
func withSkipped(err error, skipped int) error {
	if skipped <= 0 {
		return err
	}
	if err == nil {
		return partialErr(skipped)
	}
	return &ExitError{Code: 2, Failed: true, Err: fmt.Errorf("%w; %d problem(s) skipped: scan contains errors or unverified sources", err, skipped)}
}

func prepareBatches(ctx context.Context, items, held []*model.Item) (map[model.Category]*updater.PreparedUpdateBatch, error) {
	batches := make(map[model.Category]*updater.PreparedUpdateBatch)
	heldByCategory := groupByCategory(held)
	for cat, group := range groupByCategory(items) {
		// Held items ride along only to tell the planner what to protect.
		batch, err := prepareUpdateBatch(ctx, cat, appendItems(group, heldByCategory[cat]))
		if err != nil {
			return nil, fmt.Errorf("plan update commands for %s: %w", cat, err)
		}
		batches[cat] = batch
	}
	return batches, nil
}

func printPreparedDryRun(batches map[model.Category]*updater.PreparedUpdateBatch) {
	fmt.Println("dry-run: planned update commands:")
	for _, cat := range sortedPreparedCategories(batches) {
		for _, plan := range batches[cat].Plans() {
			printPlanLine(cat, plan)
		}
	}
}

// printPlanLine renders one planned command: sudo when elevated, the manual
// reason instead of a command when nothing can run.
func printPlanLine(cat model.Category, plan updater.CommandPlan) {
	if plan.Manual != "" {
		fmt.Printf("  • %s: manual — %s\n", cat, plan.Manual)
		return
	}
	prefix := ""
	if plan.Elevated {
		prefix = "sudo "
	}
	fmt.Printf("  • [%s] %s%s %s\n", plan.Scope, prefix, plan.Name, strings.Join(plan.Args, " "))
}

func sortedPreparedCategories(batches map[model.Category]*updater.PreparedUpdateBatch) []model.Category {
	cats := make([]model.Category, 0, len(batches))
	for cat := range batches {
		cats = append(cats, cat)
	}
	sort.Slice(cats, func(i, j int) bool { return cats[i] < cats[j] })
	return cats
}

// RunClean runs cleanup operations.
func RunClean(ctx context.Context, cfg Config) (int, int, error) {
	if err := rejectItem(cfg); err != nil {
		return 0, 0, err
	}
	plat := detectPlatform()
	sel, err := resolvePhase(plat, scanner.ScopeClean, cfg.Only)
	if err != nil {
		return 0, 0, err
	}
	ok, fail, _, _, err := runCleanPhase(ctx, scopedConfig(cfg, sel), plat, sel)
	return ok, fail, err
}

// runCleanPhase scans only the cleanup sources of sel, then plans or runs the
// candidates. It returns the conclusive cleanup summaries for the caller's
// informational check, and how many items --skip-password omitted for sudo.
func runCleanPhase(ctx context.Context, cfg Config, plat model.PlatformInfo, sel scanner.Selection) (ok, fail int, cleanup []*model.SourceSummary, omitted int, err error) {
	fmt.Printf(msgScanning, platformLabel(plat))
	_, all, _ := scanPhase(ctx, plat, sel)
	conclusive, skipped := partitionConclusive(all)
	skippedCount := printSkippedSources("clean", skipped)
	printKeptNotes(conclusive)
	items, omitted := dropNeedsSudo(ctx, cfg, collectCleanable(conclusive, cfg.Only))
	if len(items) == 0 {
		return 0, 0, conclusive, omitted, emptyCleanOutcome(conclusive, skippedCount, omitted)
	}
	if cfg.DryRun {
		printDryRun("clean", items)
		return 0, 0, conclusive, omitted, maybePartial(skippedCount)
	}
	opts := cleaner.DefaultOptions()
	if !cfg.Verbose {
		opts.Verbose = false
	}
	ctx = prepareCleanElevation(ctx, plat, items, opts.Interactive)

	fmt.Printf("\n🧹 Cleaning %d item(s)...\n", len(items))
	start := time.Now()
	ok, fail, freed := runCleanBatches(ctx, conclusive, items, opts)
	fmt.Printf("\n⏱ clean %s — %d ok, %d failed", time.Since(start).Round(time.Second), ok, fail)
	if freed > 0 {
		fmt.Printf(", %s freed", cleaner.FormatBytes(freed))
	}
	fmt.Println()
	return ok, fail, conclusive, omitted, cleanResultErr(fail, skippedCount)
}

// emptyCleanOutcome is the nothing-to-clean path: probes skipped (Code 2) or
// the truthful noop message. Items omitted for sudo are not "nothing": their
// count was already printed, so no "Nothing to clean" line follows.
func emptyCleanOutcome(conclusive []*model.SourceSummary, skipped, omitted int) error {
	if skipped > 0 {
		return partialErr(skipped)
	}
	if hasInformational(conclusive) {
		fmt.Println("ℹ No cleanup selected; installed inventory was not affirmatively verified")
	} else if omitted == 0 {
		fmt.Println("✓ Nothing to clean")
	}
	return nil
}

func cleanResultErr(fail, skipped int) error {
	var err error
	if fail > 0 {
		err = fmt.Errorf("%d clean(s) failed", fail)
	}
	return withSkipped(err, skipped)
}

func hasInformational(groups ...[]*model.SourceSummary) bool {
	for _, summaries := range groups {
		if summariesHaveOpenInfo(summaries) {
			return true
		}
	}
	return false
}

func summariesHaveOpenInfo(summaries []*model.SourceSummary) bool {
	for _, summary := range summaries {
		if summary == nil {
			continue
		}
		for _, item := range summary.Items {
			if openInfoItem(item) {
				return true
			}
		}
	}
	return false
}

// openInfoItem is a StatusInfo row that never reached a conclusion. A log
// (a shadowed npm copy) is a known fact and does not count.
func openInfoItem(item *model.Item) bool {
	return item != nil && item.Status == model.StatusInfo && item.Log == ""
}

// RunAll updates then cleans. Each phase scans only its own sources, and
// --only is validated once for both phases.
func RunAll(ctx context.Context, cfg Config) error {
	if err := rejectItem(cfg); err != nil {
		return err
	}
	if err := validateHold(); err != nil {
		return err
	}
	plat := detectPlatform()
	updSel, cleanSel, err := resolveAllPhases(plat, cfg.Only)
	if err != nil {
		return err
	}
	defer printReboot(cfg, plat, updSel)
	uok, ufail, updates, uerr := runAllUpdate(ctx, cfg, plat, updSel)
	if isFatalErr(uerr) {
		return uerr
	}
	cok, cfail, cleanup, cOmitted, cerr := runAllClean(ctx, cfg, plat, cleanSel)
	if isFatalErr(cerr) && cfail == 0 {
		return cerr
	}
	if err := runAllOutcome(ufail, cfail, isPartialErr(uerr) || isPartialErr(cerr)); err != nil {
		return err
	}
	if uok == 0 && cok == 0 {
		// Held packages, and updates the run left behind, were listed above.
		printNothingDone(hasInformational(updates, cleanup), cOmitted+pendingUpdates(updates))
	}
	return nil
}

// isFatalErr is an error that aborts RunAll: anything but a partial result
// that carries no failure of its own.
func isFatalErr(err error) bool {
	var exitErr *ExitError
	if errors.As(err, &exitErr) && exitErr.Failed {
		return true
	}
	return err != nil && !isPartialErr(err)
}

// runAllOutcome maps the update+clean tallies to RunAll's exit contract:
// failures are a plain error, skipped problems alone are exit 2.
func runAllOutcome(ufail, cfail int, partial bool) error {
	switch {
	case (ufail > 0 || cfail > 0) && partial:
		return &ExitError{Code: 2, Err: fmt.Errorf("finished with %d update fail(s), %d clean fail(s), plus skipped problems (errors or unverified)", ufail, cfail)}
	case ufail > 0 || cfail > 0:
		return fmt.Errorf("finished with %d update fail(s), %d clean fail(s)", ufail, cfail)
	case partial:
		return &ExitError{Code: 2, Err: fmt.Errorf("completed with skipped problems: scan contains errors or unverified sources")}
	}
	return nil
}

// printNothingDone closes a --all run that changed nothing. Items omitted for
// sudo, held by the user or left behind were not handled, so "up to date and clean" would
// be false: their count was already printed and nothing more is claimed.
func printNothingDone(informational bool, omitted int) {
	if informational {
		fmt.Println("ℹ No action selected; installed inventory was not affirmatively verified")
		return
	}
	if omitted > 0 {
		return
	}
	fmt.Println("✓ Everything is up to date and clean!")
}

type cleanGroup struct {
	label string
	items []*model.Item
}

func runCleanBatches(ctx context.Context, summaries []*model.SourceSummary, items []*model.Item, opts cleaner.Options) (ok, fail int, freed int64) {
	for _, g := range groupCleanBySummary(summaries, items) {
		fmt.Printf("\n→ %s (%d item(s))\n", g.label, len(g.items))
		for _, it := range g.items {
			printCleanItemDetail(it)
			o, f, bytes := runOneClean(ctx, it, opts)
			ok += o
			fail += f
			freed += bytes
		}
	}
	return ok, fail, freed
}

func printCleanItemDetail(it *model.Item) {
	detail := it.Name
	if it.Reclaimable != "" {
		detail = fmt.Sprintf("%s (~%s reclaimable)", it.Name, it.Reclaimable)
	}
	if it.KeepPolicy != "" {
		detail = fmt.Sprintf("%s  [%s]", detail, it.KeepPolicy)
	}
	fmt.Printf("  • %s\n", detail)
	printItemPlan(it)
}

func runOneClean(ctx context.Context, it *model.Item, opts cleaner.Options) (ok, fail int, freed int64) {
	itemCtx, cancel := context.WithTimeout(ctx, cleaner.ItemTimeout(it))
	r := cleanOneFn(itemCtx, it, opts)
	cancel()
	summary := r.Summary(formatBytesFn)
	if !r.Success {
		fmt.Printf(msgItemFail, it.Name, summary)
		return 0, 1, 0
	}
	fmt.Printf("  ✓ %s (%s)\n", it.Name, summary)
	return 1, 0, r.BytesFreed
}

func groupCleanBySummary(summaries []*model.SourceSummary, items []*model.Item) []cleanGroup {
	want := make(map[*model.Item]bool, len(items))
	for _, it := range items {
		want[it] = true
	}

	var groups []cleanGroup
	for _, s := range summaries {
		var groupItems []*model.Item
		for _, it := range s.Items {
			if want[it] {
				groupItems = append(groupItems, it)
			}
		}
		if len(groupItems) > 0 {
			groups = append(groups, cleanGroup{
				label: fmt.Sprintf("%s %s", s.Icon, s.Label),
				items: groupItems,
			})
		}
	}
	return groups
}

// updateBatchEnv groups shared state for update-section helpers (keeps
// function parameter counts under Sonar S107).
type updateBatchEnv struct {
	plat        model.PlatformInfo
	summaries   []*model.SourceSummary
	prepared    map[model.Category]*updater.PreparedUpdateBatch
	opts        updater.Options
	cfg         Config
	elevSession **elevate.Session
}

func runUpdateBatches(
	ctx context.Context,
	plat model.PlatformInfo,
	summaries []*model.SourceSummary,
	items []*model.Item,
	prepared map[model.Category]*updater.PreparedUpdateBatch,
	opts updater.Options,
	cfg Config,
) (ok, fail, skipped int, allResults []*updater.Result) {
	nativeItems, normalItems := partitionNativeElevated(plat, items, cfg)
	var elevSession *elevate.Session
	deferNative := plat.OS == "darwin" && nativeMacAvail()
	// Agents share the native group's prompt, but may be the only elevated plans.
	if agents := prepared[model.CatAgent]; agents != nil && updater.PlansRequireElevation(agents.Plans()) {
		deferNative = len(nativeItems) > 0
	}
	ctx = primeElevationSessionForBatches(ctx, deferNative, prepared, cfg, &elevSession)

	env := updateBatchEnv{
		plat:        plat,
		summaries:   summaries,
		prepared:    prepared,
		opts:        opts,
		cfg:         cfg,
		elevSession: &elevSession,
	}

	o, f, sk, res := runNativeUpdateSection(ctx, env, nativeItems)
	ok, fail, skipped = o, f, sk
	allResults = append(allResults, res...)

	groups := groupByCategory(normalItems)
	for _, cat := range sortedCategories(groups) {
		o, f, sk, res := runCategoryUpdateSection(ctx, env, cat, groups[cat])
		ok += o
		fail += f
		skipped += sk
		allResults = append(allResults, res...)
	}
	return ok, fail, skipped, allResults
}

func tallyUpdateResults(results []*updater.Result) (ok, fail, skipped int) {
	for _, r := range results {
		switch {
		case r.Success:
			fmt.Printf("  ✓ %s\n", r.Item.Name)
			ok++
		case isSkippedResult(r):
			fmt.Printf("  ⊘ %s: %s\n", r.Item.Name, strings.TrimPrefix(r.Error, "⊘ "))
			skipped++
		default:
			errMsg := r.Error
			if errMsg == "" {
				errMsg = "failed"
			}
			fmt.Printf(msgItemFail, r.Item.Name, errMsg)
			fail++
		}
	}
	return ok, fail, skipped
}

func runNativeUpdateSection(
	ctx context.Context,
	env updateBatchEnv,
	nativeItems []*model.Item,
) (ok, fail, skipped int, results []*updater.Result) {
	if len(nativeItems) == 0 {
		return 0, 0, 0, nil
	}
	fmt.Printf("\n→ 🔐 Privileged updates (%d item(s))\n", len(nativeItems))
	for _, it := range nativeItems {
		fmt.Printf("  • %s\n", it.Name)
	}
	results = runNativeElevatedItems(ctx, env.plat, nativeItems, env.opts, env.cfg, env.elevSession, env.prepared)
	ok, fail, skipped = tallyUpdateResults(results)
	return ok, fail, skipped, results
}

func runCategoryUpdateSection(
	ctx context.Context,
	env updateBatchEnv,
	cat model.Category,
	groupItems []*model.Item,
) (ok, fail, skipped int, results []*updater.Result) {
	label := categoryLabel(env.summaries, cat)
	fmt.Printf("\n→ %s (%d item(s))\n", label, len(groupItems))

	batchCtx, cancel := context.WithTimeout(ctx, updater.BatchTimeout(cat))
	defer cancel()

	prepared := env.prepared[cat]
	if prepared == nil {
		results = updatePlanErrorResults(groupItems, fmt.Errorf("missing prepared update batch"))
	} else if cat == model.CatBrew {
		results = runPreparedBrewUpdateBatch(batchCtx, prepared, groupItems, env.opts, env.cfg, env.elevSession)
	} else if !updater.PlansRequireElevation(prepared.Plans()) {
		results = executePreparedBatch(batchCtx, prepared, env.opts)
	} else {
		elevCtx, batchSkipped, skipReason := ensurePlannedElevation(batchCtx, updater.PlansRequireElevation(prepared.Plans()), env.cfg, env.elevSession)
		results = categoryResultsAfterElevation(batchCtx, elevCtx, cat, categoryElevation{
			prepared:     prepared,
			items:        groupItems,
			opts:         env.opts,
			batchSkipped: batchSkipped,
			skipReason:   skipReason,
		})
	}
	ok, fail, skipped = tallyUpdateResults(results)
	return ok, fail, skipped, results
}

// categoryElevation is the privilege outcome for one category batch.
// The two contexts stay function parameters, and the remaining arguments
// stay grouped so the function remains under Sonar's parameter limit.
type categoryElevation struct {
	prepared     *updater.PreparedUpdateBatch
	items        []*model.Item
	opts         updater.Options
	batchSkipped bool
	skipReason   string
}

// categoryResultsAfterElevation runs the batch, or skips it when elevation was
// declined. npm is one plan per prefix: a declined password skips only the
// elevated groups and still updates user-owned prefixes. Agents skip only elevated plans. Other categories stay
// whole-batch skips. The npm path uses batchCtx so it does not inherit a
// cancelled elevation context.
func categoryResultsAfterElevation(batchCtx, elevCtx context.Context, cat model.Category, in categoryElevation) []*updater.Result {
	if !in.batchSkipped {
		return executePreparedBatch(elevCtx, in.prepared, in.opts)
	}
	if cat == model.CatAgent {
		return executePreparedBatch(batchCtx, in.prepared.SkipElevatedAgents(in.skipReason), in.opts)
	}
	if cat == model.CatNpm && updater.PlansHaveUnelevatedWork(in.prepared.Plans()) {
		return executeNpmSkippingElevated(batchCtx, in.prepared, in.opts, in.skipReason)
	}
	return skipBatchResults(in.items, in.skipReason)
}

func runPreparedBrewUpdateBatch(
	ctx context.Context,
	prepared *updater.PreparedUpdateBatch,
	items []*model.Item,
	opts updater.Options,
	cfg Config,
	sess **elevate.Session,
) []*updater.Result {
	var plain, password []*model.Item
	for _, item := range items {
		if brewItemNeedsPassword(item) {
			password = append(password, item)
		} else {
			plain = append(plain, item)
		}
	}

	results := make([]*updater.Result, 0, len(items))
	if len(plain) > 0 {
		plainBatch, err := prepared.Subset(plain)
		if err != nil {
			results = append(results, updatePlanErrorResults(plain, err)...)
		} else {
			results = append(results, executePreparedBatch(ctx, plainBatch, opts)...)
		}
	}
	if len(password) > 0 {
		passCtx, skipped, reason := ensureBrewPassword(ctx, password, cfg, sess)
		if skipped {
			results = append(results, skipBatchResults(password, reason)...)
			return results
		}
		passwordBatch, err := prepared.Subset(password)
		if err != nil {
			results = append(results, updatePlanErrorResults(password, err)...)
		} else {
			results = append(results, executePreparedBatch(passCtx, passwordBatch, opts)...)
		}
	}
	return results
}

func updatePlanErrorResults(items []*model.Item, err error) []*updater.Result {
	results := make([]*updater.Result, 0, len(items))
	for _, item := range items {
		results = append(results, &updater.Result{Item: item, Error: err.Error()})
	}
	return results
}

func collectOutdated(summaries []*model.SourceSummary, only string) []*model.Item {
	var items []*model.Item
	for _, s := range summaries {
		if s == nil {
			continue
		}
		for _, it := range s.Items {
			if it != nil && it.Status == model.StatusOutdated && itemMatchesFilter(s, it, only) {
				items = append(items, it)
			}
		}
	}
	return items
}

// collectUpdateTargets is the --update batch: outdated items, plus auto agents
// whose update command is itself the freshness check. Those stay StatusInfo
// (no latest channel) but still run, because the command is idempotent.
func collectUpdateTargets(summaries []*model.SourceSummary, only string) []*model.Item {
	items := collectOutdated(summaries, only)
	seen := make(map[*model.Item]bool, len(items))
	for _, it := range items {
		seen[it] = true
	}
	for _, s := range summaries {
		if s == nil {
			continue
		}
		for _, it := range s.Items {
			if it == nil || seen[it] || !itemMatchesFilter(s, it, only) {
				continue
			}
			if !idempotentAgentUpdate(it) {
				continue
			}
			items = append(items, it)
		}
	}
	return items
}

func idempotentAgentUpdate(it *model.Item) bool {
	return it != nil && it.Status == model.StatusInfo && scanner.AgentUpdatesWithoutFreshness(it.Name)
}

func collectCleanable(summaries []*model.SourceSummary, only string) []*model.Item {
	var items []*model.Item
	for _, s := range summaries {
		for _, it := range s.Items {
			if it.Status == model.StatusCleanCandidate && itemMatchesFilter(s, it, only) {
				items = append(items, it)
			}
		}
	}
	return items
}

func itemMatchesFilter(s *model.SourceSummary, it *model.Item, only string) bool {
	if only == "" {
		return true
	}
	o := strings.ToLower(strings.TrimSpace(only))
	if strings.EqualFold(string(s.Category), o) {
		return true
	}
	if it != nil {
		if strings.EqualFold(string(it.Category), o) {
			return true
		}
		if strings.Contains(strings.ToLower(it.Name), o) {
			return true
		}
	}
	if strings.Contains(strings.ToLower(s.Label), o) {
		return true
	}
	return false
}

// filterCheckResults applies --only to scan summaries: a summary matching
// by category/label is kept whole, otherwise only matching items survive
// and emptied summaries are dropped.
func filterCheckResults(summaries []*model.SourceSummary, only string) []*model.SourceSummary {
	if strings.TrimSpace(only) == "" {
		return summaries
	}
	var out []*model.SourceSummary
	for _, s := range summaries {
		if itemMatchesFilter(s, nil, only) {
			out = append(out, s)
			continue
		}
		var kept []*model.Item
		for _, it := range s.Items {
			if itemMatchesFilter(s, it, only) {
				kept = append(kept, it)
			}
		}
		if len(kept) == 0 {
			continue
		}
		clone := *s
		clone.Items = kept
		out = append(out, &clone)
	}
	return out
}

func printDryRun(action string, items []*model.Item) {
	fmt.Printf("dry-run: would %s:\n", action)
	for _, it := range items {
		extra := ""
		if it.Reclaimable != "" {
			extra = fmt.Sprintf(" — %s", it.Reclaimable)
		}
		fmt.Printf("  • %s (%s)%s\n", it.Name, it.Category, extra)
		printItemPlan(it)
	}
}

func groupByCategory(items []*model.Item) map[model.Category][]*model.Item {
	groups := make(map[model.Category][]*model.Item)
	for _, it := range items {
		groups[it.Category] = append(groups[it.Category], it)
	}
	return groups
}

func sortedCategories(groups map[model.Category][]*model.Item) []model.Category {
	cats := make([]model.Category, 0, len(groups))
	for cat := range groups {
		cats = append(cats, cat)
	}
	sort.Slice(cats, func(i, j int) bool { return cats[i] < cats[j] })
	return cats
}

func categoryLabel(summaries []*model.SourceSummary, cat model.Category) string {
	for _, s := range summaries {
		if s.Category == cat {
			return fmt.Sprintf("%s %s", s.Icon, s.Label)
		}
	}
	return string(cat)
}

func prepareCleanElevation(ctx context.Context, plat model.PlatformInfo, items []*model.Item, interactive bool) context.Context {
	if !elevate.ItemsNeedElevation(items, plat, true) {
		return ctx
	}
	if canElevateNP(ctx) {
		sess := elevate.NewSession()
		sess.SetPasswordless()
		return elevate.WithSession(ctx, sess)
	}
	if interactive {
		fmt.Fprintln(os.Stderr, "ℹ sudo may prompt for your password during cleanup")
	}
	return ctx
}

func platformLabel(p model.PlatformInfo) string {
	switch p.OS {
	case "darwin":
		return "macOS"
	case "windows":
		return "Windows"
	case "linux":
		if p.Distro != "" {
			return p.Distro
		}
		return "linux"
	}
	return "system"
}
