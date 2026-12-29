package updater

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/lgldsilva/updash/internal/model"
	"github.com/lgldsilva/updash/internal/scanner"
)

// aptSimulationBudget caps the time spent looking for conflicts with holds.
const aptSimulationBudget = 10 * time.Minute

// aptNativeHolds reads every `apt-mark hold`. The scan only knows those that
// were outdated at the time, but apt refuses the batch for any of them. When
// they cannot be read apt still protects them.
func aptNativeHolds(ctx context.Context) []string {
	out, err := holdProbe(ctx, "apt-mark", "showhold")
	if err != nil {
		return nil
	}
	return scanner.ParseAptHolds(string(out))
}

// executeAptWithHolds refreshes the lists, drops the packages that cannot be
// upgraded without changing a held one, and installs the rest.
func executeAptWithHolds(ctx context.Context, b *PreparedUpdateBatch, opts Options) []*Result {
	refresh := runCommandPlan(ctx, b.items[0], b.plans[0], opts)
	if !refresh.Success {
		return failedBatchWithOutput(b.items, refresh.Error, refresh.Output)
	}
	split := newAptSplitter(ctx, b)
	if err := split.run(ctx, b.items); err != nil {
		return failedBatchWithOutput(b.items, err.Error(), refresh.Output)
	}
	if len(split.safe) == 0 {
		return split.left
	}
	plans, err := planApt(ctx, split.safe)
	if err != nil {
		return failedBatch(b.items, err)
	}
	install := plans[1]
	install.Elevated = b.plans[1].Elevated
	results := executeSequentialPlans(ctx, split.safe, []CommandPlan{install}, opts)
	return append(results, split.left...)
}

// aptSplitter separates the packages apt can upgrade without changing a held
// one. safe has always been simulated as a whole, so it can be installed at
// any point, even when there is no time to look at the rest.
type aptSplitter struct {
	hold     holdSet
	elevated bool
	stopped  bool // a simulation hung: do not start another one
	safe     []*model.Item
	left     []*Result // blocked by a hold, or not checked in time
}

// newAptSplitter simulates with the privileges of the install, because apt may
// read other configuration without them. It gives that up when sudo would ask
// for a password at every simulation.
func newAptSplitter(ctx context.Context, b *PreparedUpdateBatch) *aptSplitter {
	return &aptSplitter{hold: b.hold, elevated: b.plans[1].Elevated && sudoReady(ctx) == nil}
}

// run fails only when nothing may be installed.
func (s *aptSplitter) run(ctx context.Context, items []*model.Item) error {
	budget := aptSimulationBudget
	if deadline, ok := ctx.Deadline(); ok {
		// The install shares the deadline: keep at least half of it.
		budget = min(budget, time.Until(deadline)/2)
	}
	simCtx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	candidates := make([]*model.Item, 0, len(items))
	for _, item := range items {
		if slices.Contains(s.hold.names, item.Name) { // held after the scan
			s.left = append(s.left, holdBlockedResult(item, "apt-mark hold"))
			continue
		}
		candidates = append(candidates, item)
	}
	if len(candidates) == 0 {
		return nil
	}
	if err := s.add(simCtx, candidates); err != nil {
		return err
	}
	return ctx.Err()
}

// add moves items to safe or left, halving a colliding set until the culprits
// are alone.
func (s *aptSplitter) add(ctx context.Context, items []*model.Item) error {
	together := append(slices.Clone(s.safe), items...)
	var touched []string
	var err error
	if !s.stopped && ctx.Err() == nil {
		touched, err = s.heldChanges(ctx, together)
	}
	var stall *inactivityError
	s.stopped = s.stopped || ctx.Err() != nil || errors.As(err, &stall)
	switch {
	case s.stopped:
		s.left = append(s.left, failedBatch(items, errors.New(holdUnchecked+" in time, not updated"))...)
		return nil
	case len(touched) == 0:
		if err == nil {
			s.safe = together
		}
		return err // a failure unrelated to holds
	case len(items) == 1:
		s.left = append(s.left, holdBlockedResult(items[0], wouldChange(touched)))
		return nil
	}
	half := len(items) / 2
	if err := s.add(ctx, items[:half]); err != nil {
		return err
	}
	return s.add(ctx, items[half:])
}

// heldChanges simulates the install and returns the held packages it would
// change. With `apt-mark hold` apt does not plan the change, it fails with an
// unmet dependency that names the held package; that counts as well.
func (s *aptSplitter) heldChanges(ctx context.Context, items []*model.Item) ([]string, error) {
	names, err := planItemNames(items)
	if err != nil {
		return nil, err
	}
	run := runUpdateCmd
	if s.elevated {
		run = runElevatedUpdateCmd
	}
	args := append(slices.Clone(aptInstallArgs), "-s")
	out, stderr, err := run(ctx, SilentOptions(), "apt-get", append(args, names...)...)
	if err == nil {
		return s.hold.touched(aptSimulatedChanges(out)), nil
	}
	return packagesNamedIn(out+"\n"+stderr, s.hold.names), fmt.Errorf(holdUnchecked+", nothing installed: apt-get -s: %w: %s", err, strings.Join(strings.Fields(stderr), " "))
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
