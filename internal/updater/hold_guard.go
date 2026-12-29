package updater

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/lgldsilva/updash/internal/model"
	"github.com/lgldsilva/updash/internal/scanner"
)

// Naming or excluding packages is not always enough: a dependency can still
// bring a held package along. For the managers where that is possible, the
// batch asks the manager itself what it is about to change and stops there.

// executeWithHolds runs a batch whose category needs that check. handled is
// false when the regular executor is already safe.
func executeWithHolds(ctx context.Context, b *PreparedUpdateBatch, opts Options) (results []*Result, handled bool) {
	if b.category == model.CatApt {
		b.hold = b.hold.withNames(aptNativeHolds(ctx))
	}
	if !b.hold.active() || len(b.plans) == 0 || b.plans[0].Scope == CommandScopeManual {
		return nil, false
	}
	switch b.category {
	case model.CatApt:
		return executeAptWithHolds(ctx, b, opts), true
	case model.CatBrew:
		if len(b.hold.names) == 0 || len(b.items) != len(b.plans) {
			return nil, false
		}
		return executeBrewWithHolds(ctx, b, opts), true
	case model.CatApk, model.CatZypper:
		return executePreviewed(ctx, b, opts), true
	case model.CatFlatpak:
		return refuseIfTouched(b, func() ([]string, error) { return flatpakPendingRuntimes(ctx) })
	case model.CatSnap:
		return refuseIfTouched(b, func() ([]string, error) { return snapHolds(ctx, b) })
	default:
		return nil, false
	}
}

// IsHoldBlocked reports a result that was stopped to protect a held package.
func IsHoldBlocked(r *Result) bool {
	return r != nil && !r.Success && strings.HasPrefix(r.Error, "⊘ "+holdReasonPrefix)
}

// holdUnchecked starts the error of an update that did not run because it was
// not possible to tell whether it would change a held package.
const holdUnchecked = "could not check held packages"

// IsHoldUnchecked reports a result that failed for that reason.
func IsHoldUnchecked(r *Result) bool {
	return r != nil && !r.Success && strings.HasPrefix(r.Error, holdUnchecked)
}

func holdBlockedResult(item *model.Item, reason string) *Result {
	return manualAgentResult(item, holdReasonPrefix+reason)
}

// holdProbeTimeout bounds one read-only query: a hung network call must not
// block an update started from the TUI, which has no batch timeout.
const holdProbeTimeout = 3 * time.Minute

func holdProbe(ctx context.Context, name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, holdProbeTimeout)
	defer cancel()
	return outputRunner(ctx, name, args...)
}

func wouldChange(touched []string) string { return "would also change " + strings.Join(touched, ", ") }

// ── brew ───────────────────────────────────────────────────────────────────

// executeBrewWithHolds skips the formulas that depend on an outdated held one:
// `brew upgrade X` upgrades the outdated dependencies of X first.
func executeBrewWithHolds(ctx context.Context, b *PreparedUpdateBatch, opts Options) []*Result {
	results := make([]*Result, len(b.items))
	for i, item := range b.items {
		touched, err := brewHeldDependencies(ctx, item, b.hold.names)
		switch {
		case err != nil:
			results[i] = holdCheckFailed([]*model.Item{item}, err)[0]
		case len(touched) > 0:
			results[i] = holdBlockedResult(item, wouldChange(touched))
		default:
			results[i] = upgradeOneBrewWithPlan(ctx, item, b.plans[i], opts)
		}
	}
	return results
}

func brewHeldDependencies(ctx context.Context, item *model.Item, held []string) ([]string, error) {
	out, err := holdProbe(ctx, "brew", "deps", item.Name)
	if err != nil {
		return nil, err
	}
	var touched []string
	for _, dep := range strings.Fields(string(out)) {
		for _, name := range held {
			if brewShortName(dep) == brewShortName(name) {
				touched = append(touched, name)
			}
		}
	}
	return touched, nil
}

// brewShortName drops the tap: "user/tap/tool" and "tool" are one package.
func brewShortName(name string) string { return name[strings.LastIndex(name, "/")+1:] }

// ── apk, zypper ────────────────────────────────────────────────────────────

// executePreviewed runs a category-wide command only after the manager listed
// what it would change, with the same privileges and therefore the same
// refreshed metadata, and nothing on that list is held.
func executePreviewed(ctx context.Context, b *PreparedUpdateBatch, opts Options) []*Result {
	touched, err := previewHeldChanges(ctx, b)
	if err != nil {
		return holdCheckFailed(b.items, err)
	}
	if len(touched) == 0 {
		return executePreparedPlans(ctx, b.items, b.plans, opts)
	}
	reason := wouldChange(touched)
	if b.category == model.CatZypper {
		reason = zypperHoldReason(touched)
	}
	return holdBlockedBatch(b, reason)
}

func holdCheckFailed(items []*model.Item, err error) []*Result {
	return failedBatch(items, fmt.Errorf(holdUnchecked+", nothing updated: %w", err))
}

func holdBlockedBatch(b *PreparedUpdateBatch, reason string) []*Result {
	results := make([]*Result, len(b.items))
	for i, item := range b.items {
		results[i] = holdBlockedResult(item, reason)
	}
	return results
}

func previewHeldChanges(ctx context.Context, b *PreparedUpdateBatch) ([]string, error) {
	plan := b.plans[0]
	run := runUpdateCmd
	if plan.Elevated {
		run = runElevatedUpdateCmd
	}
	if b.category == model.CatZypper {
		out, stderr, err := run(ctx, SilentOptions(), plan.Name, "--quiet", "--non-interactive", "list-updates")
		if err != nil {
			return nil, fmt.Errorf("%w %s", err, strings.TrimSpace(stderr))
		}
		return b.hold.touched(itemNames(scanner.ParseZypperListUpdates(out))), nil
	}
	args := append([]string{plan.Args[0], "--simulate"}, plan.Args[1:]...)
	out, stderr, err := run(ctx, SilentOptions(), plan.Name, args...)
	if err != nil {
		return nil, fmt.Errorf("%w %s", err, strings.TrimSpace(stderr))
	}
	return b.hold.touched(apkSimulatedChanges(out)), nil
}

func itemNames(items []*model.Item) []string {
	names := make([]string, len(items))
	for i, it := range items {
		names[i] = it.Name
	}
	return names
}

// apkChangeLine matches "(1/2) Upgrading musl (1.2.5-r0 -> 1.2.5-r1)".
var apkChangeLine = regexp.MustCompile(`(?m)^\(\s*\d+/\d+\)\s+\S+\s+(\S+)\s+\(`)

func apkSimulatedChanges(output string) []string {
	var names []string
	for _, m := range apkChangeLine.FindAllStringSubmatch(output, -1) {
		names = append(names, m[1])
	}
	return names
}

// ── flatpak, snap ──────────────────────────────────────────────────────────

// refuseIfTouched stops the batch when a held name is among those the probe
// returns, or when the probe fails. Otherwise the regular executor runs it.
func refuseIfTouched(b *PreparedUpdateBatch, probe func() ([]string, error)) ([]*Result, bool) {
	names, err := probe()
	if err != nil {
		return holdCheckFailed(b.items, err), true
	}
	if touched := b.hold.touched(names); len(touched) > 0 {
		return holdBlockedBatch(b, wouldChange(touched)), true
	}
	return nil, false
}

// flatpakPendingRuntimes lists the runtimes and extensions with an update. The
// scan shows applications only, but updating one also updates its runtime.
func flatpakPendingRuntimes(ctx context.Context) ([]string, error) {
	out, err := holdProbe(ctx, "flatpak", "remote-ls", "--runtime", "--updates", "--columns=application")
	return strings.Fields(string(out)), err
}

// snapHolds returns the planned snaps that snapd itself holds. The scan
// normally excludes them; this catches the ones it could not read, because
// naming a snap overrides its hold.
func snapHolds(ctx context.Context, b *PreparedUpdateBatch) ([]string, error) {
	out, err := holdProbe(ctx, "snap", "list")
	if err != nil {
		return nil, err
	}
	native := scanner.ParseSnapHeld(string(out))
	var held []string
	for _, item := range b.items {
		if native[item.Name] {
			held = append(held, item.Name)
		}
	}
	b.hold.names = append(append([]string(nil), b.hold.names...), held...)
	return held, nil
}
