package cleaner

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/lgldsilva/updash/internal/config"
	"github.com/lgldsilva/updash/internal/model"
)

// reapPlan is what the ephemeral reap may act on: the opt-in name patterns,
// the minimum uptime, and the "name (id)" entries the scan listed in Details.
type reapPlan struct {
	patterns []string
	maxAge   time.Duration
	scanned  map[string]bool
}

func newReapPlan(item *model.Item, patterns []string) reapPlan {
	plan := reapPlan{
		patterns: patterns,
		maxAge:   time.Duration(config.DockerEphemeralMaxHours()) * time.Hour,
		scanned:  make(map[string]bool, len(item.Details)),
	}
	for _, d := range item.Details {
		plan.scanned[d] = true
	}
	return plan
}

// eligible reports whether a running container is one the scan listed: its
// name matches a pattern, it is past the TTL and it is in Details. A container
// the scan did not list (for example one started after the scan) is spared.
func (p reapPlan) eligible(id, name, runningFor string) bool {
	if !matchesAnyPattern(name, p.patterns) || !p.scanned[fmt.Sprintf("%s (%s)", name, id)] {
		return false
	}
	age, err := parseDockerRunningFor(runningFor)
	return err == nil && age >= p.maxAge
}

// cleanDockerEphemeral reaps running ephemeral/test containers that leaked
// past their TTL (issue #107): `docker container prune` only touches
// exited/dead containers, so CI/E2E leftovers in `Up` state survive forever.
// Only the containers the scan listed in item.Details are stopped and removed;
// with empty Details nothing is.
func cleanDockerEphemeral(ctx context.Context, item *model.Item, opts Options) *Result {
	_ = opts // reserved: verbose listing of spared containers
	patterns := config.DockerEphemeralPatterns()
	if len(patterns) == 0 {
		item.Status = model.StatusInfo
		return &Result{Item: item, Success: true, Output: "ephemeral reap disabled (set UPDASH_DOCKER_EPHEMERAL_PATTERNS to opt in)"}
	}
	// RunningFor is human ("2 days", "3 hours") — use StartedAt for arithmetic.
	out, err := commandContext(ctx, cleanerDocker, "ps", "--filter", "status=running",
		"--format", "{{.ID}}\t{{.Names}}\t{{.RunningFor}}").CombinedOutput()
	if err != nil {
		// No docker or daemon down — same soft handling as container-logs.
		item.Status = model.StatusInfo
		return &Result{Item: item, Success: true, Output: "docker unavailable: " + err.Error()}
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	failures, log := reapScanned(ctx, lines, newReapPlan(item, patterns))
	if failures > 0 {
		item.Status = model.StatusError
		return &Result{Item: item, Success: false, Error: errCleanupIncomplete, Output: log}
	}
	item.Status = model.StatusCleaned
	item.Freed = "0B"
	return &Result{Item: item, Success: true, Output: log}
}

// reapScanned walks the docker ps lines and stops+removes each eligible
// container. Once the user cancelled, the containers not yet reached are left
// running and counted as failures.
func reapScanned(ctx context.Context, lines []string, plan reapPlan) (failures int, log string) {
	var b strings.Builder
	for _, line := range lines {
		if line == "" {
			continue
		}
		id, name, runningFor, ok := splitDockerPSLine(line)
		if !ok {
			failures++
			fmt.Fprintf(&b, "skip: unparsable ps line %q\n", line)
			continue
		}
		if !plan.eligible(id, name, runningFor) {
			continue
		}
		if err := gateErr(ctx); err != nil {
			failures++
			fmt.Fprintf(&b, "cancelled before %s (%s): remaining containers left running\n", name, id)
			break
		}
		if !stopAndRemove(ctx, id, name, &b) {
			failures++
			continue
		}
		fmt.Fprintf(&b, "reaped %s (%s, up %s)\n", name, id, runningFor)
	}
	return failures, b.String()
}

// stopAndRemove stops then removes one container, logging any failure to b.
func stopAndRemove(ctx context.Context, id, name string, b *strings.Builder) bool {
	if _, err := commandContext(ctx, cleanerDocker, "stop", "-t", "10", id).CombinedOutput(); err != nil {
		fmt.Fprintf(b, "failed to stop %s (%s): %v\n", name, id, err)
		return false
	}
	if _, err := commandContext(ctx, cleanerDocker, "rm", id).CombinedOutput(); err != nil {
		fmt.Fprintf(b, "failed to remove %s (%s): %v\n", name, id, err)
		return false
	}
	return true
}
