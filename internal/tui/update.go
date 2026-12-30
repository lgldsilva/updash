package tui

import (
	"context"
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/lgldsilva/updash/internal/cleaner"
	"github.com/lgldsilva/updash/internal/elevate"
	"github.com/lgldsilva/updash/internal/model"
	"github.com/lgldsilva/updash/internal/scanner"
	"github.com/lgldsilva/updash/internal/updater"
)

type preparedUpdateBatch interface {
	Category() model.Category
	Items() []*model.Item
	Plans() []updater.CommandPlan
}

// KeyAction handles a key press and returns a command.
type KeyAction int

const (
	KeyNone KeyAction = iota
	KeyUp
	KeyDown
	KeyPageUp
	KeyPageDown
	KeyHome
	KeyEnd
	KeySelect
	KeySelectAll
	KeySelectNone
	KeySelectCategory
	KeyDetail
	KeyUpdateSelected
	KeyUpdateAll
	KeyCleanSelected
	KeyCleanAll
	KeyTab
	KeyRefresh
	KeyHelp
	KeyFilter
	KeyFilterSubmit
	KeyFilterCancel
	KeyQuit
	KeyConfirm
	KeyCancel
	KeyPasswordSubmit
	KeyRetrySource
)

var keyActions = map[string]KeyAction{
	"up": KeyUp, "k": KeyUp,
	"down": KeyDown, "j": KeyDown,
	"pgup":   KeyPageUp,
	"pgdown": KeyPageDown,
	"home":   KeyHome,
	"end":    KeyEnd,
	" ":      KeySelect,
	"*":      KeySelectAll,
	"-":      KeySelectNone,
	".":      KeySelectCategory,
	"enter":  KeyDetail,
	"u":      KeyUpdateSelected, "U": KeyUpdateSelected,
	"c": KeyCleanSelected, "C": KeyCleanSelected,
	"r": KeyRefresh, "R": KeyRefresh,
	"f5": KeyRetrySource, // re-check only the source under the cursor
	"?":  KeyHelp,
	"/":  KeyFilter,
	"q":  KeyQuit, "Q": KeyQuit, // "ctrl+c" is handled at the top of HandleKey
}

var tabKeys = map[string]model.TabID{
	"1": model.TabUpdates,
	"2": model.TabCleanup,
	"3": model.TabLogs,
}

// submitPassword validates the sudo password without blocking the event loop.
func (s *State) submitPassword() tea.Cmd {
	pw := s.PasswordInput
	s.PasswordInput = ""
	program := s.Program
	ctx := s.Ctx
	generation := s.Generation

	if program == nil {
		return nil
	}

	go func() {
		sess, err := seams.ValidateSudo(ctx, pw)
		if err != nil {
			program.Send(PasswordResultMsg{Generation: generation, OK: false, Error: err.Error()})
			return
		}
		program.Send(PasswordResultMsg{Generation: generation, OK: true, Session: sess})
	}()

	return nil // spinner animation runs on the single tick chain (see onTick)
}

func (s *State) moveCursor(delta int) {
	s.moveCursorTo(s.Cursor + delta)
}

func (s *State) moveCursorTo(pos int) {
	items := s.CurrentItems()
	if len(items) == 0 {
		s.Cursor = 0
		return
	}
	if pos < 0 {
		pos = 0
	}
	if pos >= len(items) {
		pos = len(items) - 1
	}
	s.Cursor = pos
}

func (s *State) pageSize() int {
	_, listH, _ := s.sections()
	n := listH - 1
	if n < 3 {
		return 3
	}
	return n
}

func isSelectableStatus(status model.Status) bool {
	return status == model.StatusOutdated || status == model.StatusCleanCandidate
}

func (s *State) toggleSelection() {
	items := s.CurrentItems()
	if s.Cursor < 0 || s.Cursor >= len(items) {
		return
	}
	item := items[s.Cursor]
	if isSelectableStatus(item.Status) {
		item.Selected = !item.Selected
	}
}

func (s *State) setSelectionAll(selected bool) {
	for _, it := range s.CurrentItems() {
		if isSelectableStatus(it.Status) {
			it.Selected = selected
		}
	}
}

func (s *State) setSelectionCategory(selected bool) {
	items := s.CurrentItems()
	if s.Cursor < 0 || s.Cursor >= len(items) {
		return
	}
	cat := items[s.Cursor].Category
	for _, it := range items {
		if it.Category == cat && isSelectableStatus(it.Status) {
			it.Selected = selected
		}
	}
}

func (s *State) toggleDetail() {
	if s.ShowDetail {
		s.ShowDetail = false
		s.DetailItem = nil
		s.DetailScroll = 0
		return
	}
	items := s.CurrentItems()
	if s.Cursor < 0 || s.Cursor >= len(items) {
		return
	}
	s.DetailItem = items[s.Cursor]
	s.DetailScroll = 0
	s.ShowDetail = true
}

// cancelOperation cancels the current scan/update/clean context and resets
// the running flags so the UI stops showing spinners.
func (s *State) cancelOperation() {
	if s.Cancel != nil {
		s.Cancel()
	}
	s.Scanning = false
	s.Updating = false
	s.Cleaning = false
	s.OperationLabel = ""
	s.LastSummary = "Cancelled"
	s.retry = nil // a cancelled re-check must never complete later
	// Invalidate before any worker can enqueue its final message.
	s.nextGeneration()
	s.AddLog("Operation cancelled by user", false)

	// Recreate context for subsequent operations.
	ctx, cancel := context.WithCancel(context.Background())
	s.Ctx = ctx
	s.Cancel = cancel
}

// busy reports whether any scan/update/clean operation is in flight.
func (s *State) busy() bool {
	return s.Scanning || s.Updating || s.Cleaning
}

// refuseBusy rejects a new operation while one is running — the alternative
// (silently dropping the confirmed action) looks like a dead key.
func (s *State) refuseBusy(action string) bool {
	if !s.busy() {
		return false
	}
	s.LastSummary = "⚠ Operation in progress — press Esc to cancel it first"
	s.AddLog(fmt.Sprintf("%s ignored: another operation is running", action), false)
	return true
}

// ---------------------------------------------------------------------------
// Scan (refresh)
// ---------------------------------------------------------------------------

// runRefresh starts a non-blocking background scan (see scan.go).
func (s *State) runRefresh() tea.Cmd {
	return s.startScan()
}

// ---------------------------------------------------------------------------
// Update (selected + all)
// ---------------------------------------------------------------------------

// collectOutdatedItems returns all outdated items, or only selected ones when
// selectedOnly is true. The applied filter is honored, symmetric with
// collectCleanCandidates — hidden items must not sneak into a batch.
// Manual-only items (KeepPolicy-driven, e.g. WhatsApp or JetBrains casks) are
// skipped, mirroring the CLI's partitionUpdatable — the TUI must not run
// updates the project defines as manual.
func (s *State) collectOutdatedItems(selectedOnly bool) []*model.Item {
	var out []*model.Item
	skipped := 0
	inconclusive := 0
	for _, it := range flattenSummaries(s.Summaries, hasUpdateItems, isUpdateNavigable, s.AppliedFilter) {
		if !updateCandidate(it, selectedOnly) {
			continue
		}
		if selectedOnly && !it.Selected {
			continue
		}
		if IsManualOnlyItem(it) {
			skipped++
			continue
		}
		if source, ok := resolveSource(s.Summaries, it); !ok || itemBlockedBySource(s.Summaries, source, it) {
			inconclusive++
			continue
		}
		out = append(out, it)
	}
	if skipped > 0 {
		s.AddLog(fmt.Sprintf("⊘ %d manual-only item(s) skipped — update them by hand (see detail)", skipped), false)
	}
	if inconclusive > 0 {
		s.LastSummary = "⚠ Update blocked — selected source has errors or is unverified"
		s.AddLog(fmt.Sprintf("⚠ %d item(s) skipped: source state is inconclusive", inconclusive), false)
	}
	return out
}

// updateCandidate is an outdated row, or (on update-all) an auto agent whose
// update command is the freshness check. Selection stays outdated-only: info
// rows have no checkbox.
func updateCandidate(it *model.Item, selectedOnly bool) bool {
	if it == nil {
		return false
	}
	if it.Status == model.StatusOutdated {
		return true
	}
	return !selectedOnly && it.Status == model.StatusInfo && scanner.AgentUpdatesWithoutFreshness(it.Name)
}

// IsManualOnlyItem reports whether an item must be updated manually
// (KeepPolicy or brew note marks it as manual reinstall / licensed app).
func IsManualOnlyItem(it *model.Item) bool {
	if it == nil {
		return false
	}
	if it.KeepPolicy != "" {
		if kind, _ := updater.ClassifyItem(it, nil); kind == updater.KindManualOnly {
			return true
		}
	}
	return false
}

// LogUpdateResults writes per-item update outcomes to the Logs tab.
// Manual-only results log as ⊘ with the suggested command, not as failures.
func (s *State) LogUpdateResults(results []*updater.Result) {
	for _, r := range results {
		switch {
		case r.Success && r.Item.Category == model.CatAgent && scanner.AgentUpdatesWithoutFreshness(r.Item.Name):
			s.AddLog(r.Item.Name+": update command completed (freshness not verified)", true)
		case r.Success:
			s.AddLog(fmt.Sprintf("✓ %s: updated", r.Item.Name), true)
		case updater.IsHoldBlocked(r), r.Item.Category == model.CatAgent && strings.HasPrefix(r.Error, "⊘ "):
			s.AddLog(fmt.Sprintf("%s — %s", r.Item.Name, truncatePlain(r.Error, 120)), false)
		case IsManualOnlyItem(r.Item):
			s.AddLog(fmt.Sprintf("⊘ %s: manual only — %s", r.Item.Name, updater.SuggestCommand(r.Item)), false)
		default:
			s.AddLog(fmt.Sprintf("✘ %s: %s", r.Item.Name, truncatePlain(r.Error, 120)), false)
		}
	}
}

// countResults tallies batch outcomes. Manual-only items count as skipped,
// not failed — nothing was actually attempted for them.
func countResults(results []*updater.Result) (ok, fail int) {
	for _, r := range results {
		switch {
		case r.Success:
			ok++
		case IsManualOnlyItem(r.Item), updater.IsHoldBlocked(r), r.Item.Category == model.CatAgent && strings.HasPrefix(r.Error, "⊘ "):
			// skipped, not failed
		default:
			fail++
		}
	}
	return ok, fail
}

// showUpdateConfirm prepares the confirmation dialog for an update batch.
// A category-global command affects a whole source, so a filtered or partial
// selection must be rejected before a worker (and therefore any command) runs.
func (s *State) showUpdateConfirm(items []*model.Item) bool {
	if s.itemsHaveInconclusiveSource(s.Summaries, items) {
		s.LastSummary = "⚠ Update blocked — selected source has errors or is unverified"
		s.AddLog("Update blocked before confirmation: source state is inconclusive", false)
		return false
	}
	groups, err := prepareUpdateGroups(s.Ctx, s.Summaries, items)
	if err != nil {
		s.LastSummary = fmt.Sprintf("⚠ Update blocked — cannot plan commands: %v", err)
		s.AddLog(fmt.Sprintf("Update blocked before confirmation: %v", err), false)
		return false
	}
	if label, blocked := s.partialCategoryGlobalSelection(groups); blocked {
		s.LastSummary = fmt.Sprintf("⚠ %s has a category-wide update step — select all outdated items from that source", label)
		s.AddLog(fmt.Sprintf("Update blocked: partial selection for category-global source %s", label), false)
		return false
	}
	s.ShowConfirm = true
	s.ConfirmScroll = 0
	s.ConfirmMsg = confirmMessage("Update", items)
	s.PendingUpdateItems = items
	s.PendingUpdateBatches = groups
	s.mixedAgentUpdate = false
	s.PendingUpdateRequiresElevation = preparedGroupsRequireElevation(groups)
	s.ConfirmCmd = func(program Sender) tea.Cmd {
		return s.startUpdateAll(groups, program)
	}
	return true
}

// partialCategoryGlobalSelection reports whether a selected source has a
// category-global command but omits any automatically updatable outdated item
// from that same (category, label) source. The comparison uses PackageID when
// supplied, so display-name changes cannot turn a partial selection into a
// false complete one.
func (s *State) partialCategoryGlobalSelection(groups []*preparedUpdateGroup) (string, bool) {
	selected := make(map[SourceIdentity][]*model.Item)
	for _, group := range groups {
		selected[group.source] = append(selected[group.source], group.batch.Items()...)
	}
	for _, group := range groups {
		chosen := selected[group.source]
		if !hasCategoryGlobalPlan(group.batch.Plans()) {
			continue
		}
		all := s.outdatedItemsForSource(group.source)
		if !sameItemSet(chosen, all) {
			return group.source.Label, true
		}
	}
	return "", false
}

func preparedGroupsRequireElevation(groups []*preparedUpdateGroup) bool {
	for _, group := range groups {
		if seams.PlansRequireElevation(group.batch.Plans()) {
			return true
		}
	}
	return false
}

func hasCategoryGlobalPlan(plans []updater.CommandPlan) bool {
	for _, plan := range plans {
		if plan.Scope == updater.CommandScopeCategoryGlobal {
			return true
		}
	}
	return false
}

func (s *State) outdatedItemsForSource(source SourceIdentity) []*model.Item {
	var items []*model.Item
	for _, summary := range s.Summaries {
		if summary.Category != source.Category || summary.Label != source.Label {
			continue
		}
		for _, item := range summary.Items {
			if item.Status == model.StatusOutdated && !IsManualOnlyItem(item) {
				items = append(items, item)
			}
		}
	}
	return items
}

func sameItemSet(left, right []*model.Item) bool {
	if len(left) != len(right) {
		return false
	}
	seen := make(map[string]struct{}, len(left))
	for _, item := range left {
		seen[itemIdentityKey(itemIdentity(item))] = struct{}{}
	}
	if len(seen) != len(left) {
		return false
	}
	for _, item := range right {
		if _, ok := seen[itemIdentityKey(itemIdentity(item))]; !ok {
			return false
		}
	}
	return true
}

// runUpdateSelected prepares selected items for async update and shows confirm.
func (s *State) runUpdateSelected() {
	selected := s.collectOutdatedItems(true)
	if len(selected) == 0 {
		if s.LastSummary == "" {
			s.LastSummary = "No items selected — press Space on outdated items first"
		}
		s.AddLog("No items selected for update", false)
		return
	}
	s.showUpdateConfirm(selected)
}

// runUpdateAll prepares all outdated items for async update and shows confirm.
func (s *State) runUpdateAll() {
	if held := s.TotalHeld(); held > 0 {
		s.AddLog(fmt.Sprintf("ⓘ %d held item(s) not updated", held), true)
	}
	outdated := s.collectOutdatedItems(false)
	if len(outdated) == 0 {
		s.AddLog("Nothing to update", false)
		return
	}
	s.showUpdateConfirm(outdated)
}

// startUpdateAll returns a tea.Cmd that runs updates async.
// Processes each category as a batch and sends progress messages. Workers
// operate on item copies and an env snapshot; the event loop applies
// results back onto live items (see items.go).
func (s *State) startUpdateAll(groups []*preparedUpdateGroup, program Sender) tea.Cmd {
	if s.refuseBusy("Update") {
		return nil
	}
	s.Updating = true
	s.nextGeneration()
	s.OperationLabel = ""
	s.LastSummary = ""
	total := 0
	for _, group := range groups {
		total += len(group.batch.Items())
	}
	s.AddLog(fmt.Sprintf("Starting update of %d items...", total), true)

	env := s.snapshotEnv()

	go func() {
		done, success, failed := 0, 0, 0
		defer func() {
			program.Send(UpdateAllDoneMsg{Generation: env.generation, Success: success, Failed: failed, Total: total})
		}()
		for _, group := range groups {
			if len(group.batch.Items()) == 0 {
				continue
			}
			ok, fail, n := runUpdateGroup(&env, group, done, total, program)
			success += ok
			failed += fail
			done += n
			if group.category != model.CatAgent {
				rescanCategory(env.ctx, env.platform, program, env.generation, group.source.Category, false)
			}
		}
	}()
	return s.EnsureTick() // spinner animation runs on the single tick chain (see onTick)
}

// runUpdateGroup runs one category batch on the worker goroutine. It only
// touches the env snapshot and item copies — never State.
func runUpdateGroup(env *workerEnv, group *preparedUpdateGroup, done, total int, program Sender) (ok, fail, n int) {
	items := group.batch.Items()
	program.Send(UpdateBatchDoneMsg{
		Generation: env.generation,
		Results:    nil, Done: done, Total: total,
		Category: group.label(),
		Source:   group.source,
		Items:    itemIdentities(items),
	})

	sess, elevErr := tryMASElevation(*env, group, program)
	var results []*updater.Result
	if elevErr != nil {
		results = resultsAfterElevationDenied(*env, group, elevErr, program)
	} else {
		env.sess = sess
		results = execUpdateBatch(*env, group, program)
	}
	var fresh *model.SourceSummary
	if group.category == model.CatAgent {
		fresh = env.retrySource(group.source)
		verifyAgentResults(results, fresh)
	}
	ok, fail = countResults(results)
	program.Send(UpdateBatchDoneMsg{Generation: env.generation, Results: results, Done: done + len(results), Total: total, Source: group.source, Items: itemIdentities(items)})
	if fresh != nil && env.ctx.Err() == nil {
		program.Send(ScanSourceDoneMsg{Generation: env.generation, Summary: fresh, Rescan: true})
	}
	return ok, fail, len(results)
}

func verifyAgentResults(results []*updater.Result, fresh *model.SourceSummary) {
	rows := make(map[string]*model.Item)
	if fresh != nil {
		for _, it := range fresh.Items {
			if it != nil && it.Category == model.CatAgent {
				rows[it.Name] = it
			}
		}
	}
	for _, r := range results {
		if !r.Success {
			continue
		}
		after := rows[r.Item.Name]
		reason := scanner.AgentVerificationProblem(r.Item, after)
		if reason == "" && after.Status == model.StatusOutdated {
			reason = "still outdated"
		}
		if reason != "" {
			r.Success, r.Error, r.Item.Status = false, reason, model.StatusUnverified
		}
	}
}

// tryMASElevation blocks (on the worker) until sudo is ready for the batch,
// prompting via ElevRequiredMsg when needed. The returned session must back
// the batch context. A denial is returned as an error and does not mutate
// items; the caller decides which plans can still run.
func tryMASElevation(env workerEnv, group *preparedUpdateGroup, program Sender) (*elevate.Session, error) {
	if !seams.PlansRequireElevation(group.batch.Plans()) {
		return env.sess, nil
	}
	waitCtx, cancel := context.WithTimeout(env.ctx, updater.BatchTimeout(group.category))
	defer cancel()
	return waitForElevation(waitCtx, program, ElevRequiredMsg{Generation: env.generation, Reason: group.label() + " updates need your administrator password"}, env.sess)
}

// resultsAfterElevationDenied skips only the elevated agent or npm prefix plans when
// the rest of the batch can run without sudo. Every other batch fails closed
// the way a whole-category elevation denial used to.
func resultsAfterElevationDenied(env workerEnv, group *preparedUpdateGroup, elevErr error, program Sender) []*updater.Result {
	if batch, ok := group.batch.(*updater.PreparedUpdateBatch); ok && group.category == model.CatAgent {
		plain := *group
		plain.batch = batch.SkipElevatedAgents(elevErr.Error())
		return execUpdateBatch(env, &plain, program)
	}
	if batch, ok := npmBatchSkippingElevated(group); ok {
		opts := updater.SilentOptions()
		log := newOutputLog(program, env.generation)
		opts.Output = log
		results := updater.ExecuteNpmSkippingElevated(env.ctx, batch, opts, elevErr.Error())
		log.Flush()
		return results
	}
	items := group.batch.Items()
	for _, it := range items {
		it.Status = model.StatusError
	}
	return masElevFailResults(items, elevErr)
}

func npmBatchSkippingElevated(group *preparedUpdateGroup) (*updater.PreparedUpdateBatch, bool) {
	if group == nil || group.category != model.CatNpm {
		return nil, false
	}
	batch, ok := group.batch.(*updater.PreparedUpdateBatch)
	if !ok || !updater.PlansHaveUnelevatedWork(group.batch.Plans()) {
		return nil, false
	}
	return batch, true
}

func execUpdateBatch(env workerEnv, group *preparedUpdateGroup, program Sender) []*updater.Result {
	needsElev := seams.PlansRequireElevation(group.batch.Plans())
	cmdCtx := env.ctxWithElev()
	hasSession := elevate.FromContext(cmdCtx) != nil && elevate.FromContext(cmdCtx).Ready()
	leaveAlt := needsElev && !hasSession
	if leaveAlt {
		program.Send(tea.ExitAltScreen())
	}
	opts := updater.SilentOptions()
	opts.Output = newOutputLog(program, env.generation)
	results := seams.ExecutePreparedBatch(cmdCtx, group.batch, opts)
	opts.Output.(*outputLog).Flush()
	if leaveAlt {
		program.Send(tea.EnterAltScreen())
	}
	return results
}

// categoryGroup holds items grouped by category.
type categoryGroup struct {
	category model.Category
	source   SourceIdentity
	items    []*model.Item
}

type preparedUpdateGroup struct {
	category model.Category
	source   SourceIdentity
	batch    preparedUpdateBatch
}

type cleanTarget struct {
	item   *model.Item
	source SourceIdentity
}

func (g *preparedUpdateGroup) label() string {
	if g.source.Label != "" {
		return g.source.Label
	}
	return string(g.category)
}

// categoryLabel returns the human-readable label for a category from summaries.
// groupOutdatedByCategory groups copied update targets directly. It resolves
// their immutable source/item identities while still on the event loop, so no
// worker ever receives a shallow summary snapshot or relies on pointer identity.
func groupOutdatedByCategory(summaries []*model.SourceSummary, items []*model.Item) []categoryGroup {
	type operationKey struct {
		source   SourceIdentity
		category model.Category
	}
	byOperation := make(map[operationKey]int)
	groups := make([]categoryGroup, 0, len(items))
	for _, item := range items {
		source, ok := resolveSource(summaries, item)
		if !ok {
			// An ambiguous or vanished target must not be sent to a package
			// manager. The caller's copies are simply excluded from the batch.
			continue
		}
		key := operationKey{source: source, category: item.Category}
		idx, ok := byOperation[key]
		if !ok {
			idx = len(groups)
			byOperation[key] = idx
			groups = append(groups, categoryGroup{category: item.Category, source: source})
		}
		groups[idx].items = append(groups[idx].items, item)
	}
	return groups
}

func prepareUpdateGroups(ctx context.Context, summaries []*model.SourceSummary, items []*model.Item) ([]*preparedUpdateGroup, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	raw := groupOutdatedByCategory(summaries, copyItems(items))
	groups := make([]*preparedUpdateGroup, 0, len(raw))
	for _, group := range raw {
		// Held items ride along only to tell the planner what to protect.
		planned := append(group.items, heldItems(summaries, group.source, group.category)...)
		batch, err := seams.PrepareUpdateBatch(ctx, group.category, planned)
		if err != nil {
			return nil, err
		}
		groups = append(groups, &preparedUpdateGroup{category: group.category, source: group.source, batch: batch})
	}
	return groups, nil
}

// heldItems returns copies of the held rows of one source and category.
func heldItems(summaries []*model.SourceSummary, source SourceIdentity, cat model.Category) []*model.Item {
	var held []*model.Item
	for _, summary := range summaries {
		if summary.Category != source.Category || summary.Label != source.Label {
			continue
		}
		for _, it := range summary.Items {
			if it != nil && it.Status == model.StatusHeld && it.Category == cat {
				held = append(held, it)
			}
		}
	}
	return copyItems(held)
}

func resolveSource(summaries []*model.SourceSummary, item *model.Item) (SourceIdentity, bool) {
	var source SourceIdentity
	matches := 0
	for _, summary := range summaries {
		for _, live := range summary.Items {
			liveID := itemIdentityFor(live, summary.Category)
			itemID := itemIdentityFor(item, liveID.Category)
			if sameItemIdentity(liveID, itemID) {
				item.Category = itemID.Category
				source = SourceIdentity{Category: summary.Category, Label: summary.Label}
				matches++
			}
		}
	}
	return source, matches == 1
}

func masElevFailResults(items []*model.Item, err error) []*updater.Result {
	msg := err.Error()
	results := make([]*updater.Result, len(items))
	for i, it := range items {
		results[i] = &updater.Result{Item: it, Success: false, Error: msg}
	}
	return results
}

// confirmMessage builds a confirmation dialog text that lists the first
// few items so the user knows exactly what will be touched.
func confirmMessage(verb string, items []*model.Item) string {
	if len(items) == 0 {
		return fmt.Sprintf("%s 0 items?", verb)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s %d item(s)?\n\n", verb, len(items))
	const maxVisible = 5
	for i, it := range items {
		if i >= maxVisible {
			fmt.Fprintf(&b, "… and %d more\n", len(items)-maxVisible)
			break
		}
		fmt.Fprintf(&b, "  • %s  (%s)\n", it.Name, it.Category)
	}
	return strings.TrimSpace(b.String())
}

// ---------------------------------------------------------------------------
// Cleanup (selected)
// ---------------------------------------------------------------------------

// collectCleanCandidates returns all cleanable items, selecting them when selectAll is true.
func (s *State) collectCleanCandidates(selectAll bool) []*model.Item {
	var out []*model.Item
	inconclusive := 0
	for _, it := range s.FlattenCleanItems() {
		if it.Status != model.StatusCleanCandidate {
			continue
		}
		if source, ok := resolveSource(s.CleanItems, it); !ok || sourceIsInconclusive(s.CleanItems, source) {
			inconclusive++
			continue
		}
		if selectAll {
			it.Selected = true
		}
		out = append(out, it)
	}
	if inconclusive > 0 {
		s.LastSummary = "⚠ Cleanup blocked — selected source has errors or is unverified"
		s.AddLog(fmt.Sprintf("⚠ %d cleanup item(s) skipped: source state is inconclusive", inconclusive), false)
	}
	return out
}

// Each agent owns one exact plan. A failed probe for another agent
// cannot broaden its scope or change the installation it targets.
func itemBlockedBySource(summaries []*model.SourceSummary, source SourceIdentity, it *model.Item) bool {
	if source.Category == model.CatAgent && it.Category == model.CatAgent {
		return it.Status == model.StatusError || it.Status == model.StatusUnverified
	}
	return sourceIsInconclusive(summaries, source)
}

func sourceIsInconclusive(summaries []*model.SourceSummary, source SourceIdentity) bool {
	for _, summary := range summaries {
		if summary.Category != source.Category || summary.Label != source.Label {
			continue
		}
		if summary.ErrorCount > 0 || summary.Unverified > 0 {
			return true
		}
		for _, item := range summary.Items {
			if item.Status == model.StatusError || item.Status == model.StatusUnverified {
				return true
			}
		}
	}
	return false
}

// sourceIsNonAffirmative includes informational results for presentation and
// reporting only. Info does not block unrelated action targets.
func sourceIsNonAffirmative(summaries []*model.SourceSummary, source SourceIdentity) bool {
	for _, summary := range summaries {
		if summary.Category != source.Category || summary.Label != source.Label {
			continue
		}
		if sourceIsInconclusive(summaries, source) {
			return true
		}
		for _, item := range summary.Items {
			if item != nil && item.Status == model.StatusInfo && item.Log == "" {
				return true
			}
		}
	}
	return false
}

// showCleanConfirm prepares the confirmation dialog for a cleanup batch.
func (s *State) showCleanConfirm(items []*model.Item) {
	if s.itemsHaveInconclusiveSource(s.CleanItems, items) {
		s.LastSummary = "⚠ Cleanup blocked — selected source has errors or is unverified"
		s.AddLog("Cleanup blocked before confirmation: source state is inconclusive", false)
		return
	}
	s.ShowConfirm = true
	s.ConfirmScroll = 0
	s.ConfirmMsg = fmt.Sprintf("Clean %d item(s)?", len(items))
	s.PendingCleanItems = items
	s.logCleanPlan(items)
	s.ConfirmCmd = func(program Sender) tea.Cmd {
		return s.startCleanSelected(items, program)
	}
}

func (s *State) itemsHaveInconclusiveSource(summaries []*model.SourceSummary, items []*model.Item) bool {
	for _, item := range items {
		source, ok := resolveSource(summaries, item)
		if ok && itemBlockedBySource(summaries, source, item) {
			return true
		}
	}
	return false
}

// runCleanSelected prepares selected cleanup items and shows confirm.
func (s *State) runCleanSelected() {
	selected := s.collectCleanCandidates(false)
	var matched []*model.Item
	for _, it := range selected {
		if it.Selected {
			matched = append(matched, it)
		}
	}
	if len(matched) == 0 {
		if s.LastSummary == "" {
			s.LastSummary = "No items selected — press Space on cleanup items first"
		}
		s.AddLog("No items selected for cleanup", false)
		return
	}
	s.showCleanConfirm(matched)
}

// runCleanAll prepares ALL cleanable items and shows confirm.
func (s *State) runCleanAll() {
	all := s.collectCleanCandidates(true)
	if len(all) == 0 {
		s.AddLog("Nothing to clean", false)
		return
	}
	s.showCleanConfirm(all)
}

// startCleanSelected returns a tea.Cmd that runs cleanup async.
// Items are processed one-by-one with progress messages, on copies; the
// event loop applies results back onto live items (see items.go).
func (s *State) startCleanSelected(items []*model.Item, program Sender) tea.Cmd {
	if s.refuseBusy("Clean") {
		return nil
	}
	s.Cleaning = true
	s.nextGeneration()
	s.OperationLabel = ""
	s.LastSummary = ""
	s.AddLog(fmt.Sprintf("Starting cleanup of %d items...", len(items)), true)

	env := s.snapshotEnv()
	batch := copyItems(items)
	targets := make([]cleanTarget, 0, len(batch))
	for _, item := range batch {
		source, ok := resolveSource(s.CleanItems, item)
		if !ok {
			continue
		}
		targets = append(targets, cleanTarget{item: item, source: source})
	}
	if blocked := len(batch) - len(targets); blocked > 0 {
		s.AddLog(fmt.Sprintf("⚠ %d cleanup target(s) blocked: ambiguous source/item identity", blocked), false)
	}

	go runCleanWorker(env, targets, program)
	return s.EnsureTick() // spinner animation runs on the single tick chain (see onTick)
}

func cleanOneItem(env workerEnv, it *model.Item, source SourceIdentity, i, total int, program Sender) (freed int64, failed, removed int) {
	program.Send(CleanBatchDoneMsg{
		Generation: env.generation,
		Results:    nil, Done: i, Total: total, Category: it.Name,
		Source: source, Items: []ItemIdentity{itemIdentity(it)},
	})

	cmdCtx, cancel := context.WithTimeout(env.ctxWithElev(), cleaner.ItemTimeout(it))
	needsElev := elevate.ItemNeedsElevation(it)
	hasSession := elevate.FromContext(cmdCtx) != nil && elevate.FromContext(cmdCtx).Ready()
	leaveAlt := needsElev && !hasSession
	if leaveAlt {
		program.Send(tea.ExitAltScreen())
	}
	opts := cleaner.SilentOptions()
	opts.Output = newOutputLog(program, env.generation)
	results := seams.CleanItem(cmdCtx, it, opts)
	opts.Output.(*outputLog).Flush()
	cancel()
	if leaveAlt {
		program.Send(tea.EnterAltScreen())
	}

	for _, r := range results {
		// A failed item may have removed part of what it listed (stopped
		// between steps), so count both bytes and confirmed removals.
		freed += r.BytesFreed
		removed += r.RemovedContainers
		if !r.Success {
			failed++
		}
	}
	program.Send(CleanBatchDoneMsg{Generation: env.generation, Results: results, Done: i + 1, Total: total, Source: source, Items: []ItemIdentity{itemIdentity(it)}})
	return freed, failed, removed
}
