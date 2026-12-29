package updater

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"strings"
	"unicode"

	"github.com/lgldsilva/updash/internal/model"
)

// executeAptWithHolds refreshes the lists, drops the packages that cannot be
// upgraded without changing a held one, and installs the rest.
func executeAptWithHolds(ctx context.Context, b *PreparedUpdateBatch, opts Options) []*Result {
	refresh := runCommandPlan(ctx, b.items[0], b.plans[0], opts)
	if !refresh.Success {
		return failedBatchWithOutput(b.items, refresh.Error, refresh.Output)
	}
	keep, blocked, err := aptKeepClearOfHolds(ctx, b.items, b.hold)
	if err != nil {
		return failedBatchWithOutput(b.items, err.Error(), refresh.Output)
	}
	if len(keep) == 0 {
		return blocked
	}
	plans, err := planApt(ctx, keep)
	if err != nil {
		return failedBatch(b.items, err)
	}
	install := plans[1]
	install.Elevated = b.plans[1].Elevated
	results := executeSequentialPlans(ctx, keep, []CommandPlan{install}, opts)
	return append(results, blocked...)
}

// aptKeepClearOfHolds splits items into those apt can upgrade without changing
// a held package and results explaining the others.
func aptKeepClearOfHolds(ctx context.Context, items []*model.Item, hold holdSet) (keep []*model.Item, blocked []*Result, err error) {
	keep, blocked, err = aptSplitByHolds(ctx, items, hold)
	if err != nil || len(keep) == 0 || len(blocked) == 0 {
		return keep, blocked, err
	}
	// Each part is clear on its own; together they may still collide.
	touched, err := aptHeldChanges(ctx, keep, hold)
	if len(touched) == 0 {
		return keep, blocked, err
	}
	return nil, append(blocked, aptBlocked(keep, touched)...), nil
}

// aptSplitByHolds halves a colliding set until the culprits are alone. One
// simulation can take many seconds, so testing a long list one by one could
// use up the time of the whole batch.
func aptSplitByHolds(ctx context.Context, items []*model.Item, hold holdSet) (keep []*model.Item, blocked []*Result, err error) {
	touched, err := aptHeldChanges(ctx, items, hold)
	if len(touched) == 0 {
		return items, nil, err // clear, or a failure unrelated to holds
	}
	if len(items) == 1 {
		return nil, aptBlocked(items, touched), nil
	}
	half := len(items) / 2
	for _, part := range [][]*model.Item{items[:half], items[half:]} {
		partKeep, partBlocked, err := aptSplitByHolds(ctx, part, hold)
		if err != nil {
			return nil, nil, err
		}
		keep, blocked = append(keep, partKeep...), append(blocked, partBlocked...)
	}
	if len(blocked) == 0 { // only the combination collides
		return nil, aptBlocked(items, touched), nil
	}
	return keep, blocked, nil
}

func aptBlocked(items []*model.Item, touched []string) []*Result {
	results := make([]*Result, len(items))
	for i, item := range items {
		results[i] = holdBlockedResult(item, wouldChange(touched))
	}
	return results
}

// aptHeldChanges simulates the install and returns the held packages it would
// change. With `apt-mark hold` apt does not plan the change, it fails with an
// unmet dependency that names the held package; that counts as well.
func aptHeldChanges(ctx context.Context, items []*model.Item, hold holdSet) ([]string, error) {
	names, err := planItemNames(items)
	if err != nil {
		return nil, err
	}
	out, err := holdProbe(ctx, "apt-get", append([]string{"-s", "install", "--only-upgrade", flagYes}, names...)...)
	if err == nil {
		return hold.touched(aptSimulatedChanges(string(out))), nil
	}
	text := string(out)
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		text += "\n" + string(exitErr.Stderr)
	}
	return packagesNamedIn(text, hold.names), fmt.Errorf("could not check held packages, nothing installed: apt-get -s: %w", err)
}

// aptSimulatedChanges lists the packages of the Inst/Remv lines of apt-get -s.
func aptSimulatedChanges(output string) []string {
	var names []string
	for _, line := range strings.Split(output, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 || (fields[0] != "Inst" && fields[0] != "Remv") {
			continue
		}
		name, _, _ := strings.Cut(fields[1], ":")
		names = append(names, name)
	}
	return names
}

// packagesNamedIn returns the names that appear in text as whole words.
func packagesNamedIn(text string, names []string) []string {
	words := strings.FieldsFunc(text, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune("+-.", r)
	})
	var out []string
	for _, name := range names {
		if slices.Contains(words, name) {
			out = append(out, name)
		}
	}
	return out
}
