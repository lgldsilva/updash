package cli

import (
	"context"
	"fmt"
	"strings"

	"github.com/lgldsilva/updash/internal/cleaner"
	"github.com/lgldsilva/updash/internal/elevate"
	"github.com/lgldsilva/updash/internal/model"
)

// dropNeedsSudo omits, with a visible warning, the cleanup items that need sudo
// when --skip-password is set and passwordless sudo is unavailable. It returns
// the items kept and how many were omitted, and runs no privileged command. The
// exit code is not changed by the omission.
func dropNeedsSudo(ctx context.Context, cfg Config, items []*model.Item) ([]*model.Item, int) {
	if !cfg.SkipPassword || canElevateNP(ctx) {
		return items, 0
	}
	kept := make([]*model.Item, 0, len(items))
	omitted := 0
	for _, it := range items {
		if elevate.ItemNeedsElevation(it) {
			fmt.Printf("  ⊘ %s: needs sudo — skipped (--skip-password)\n", it.Name)
			omitted++
			continue
		}
		kept = append(kept, it)
	}
	if omitted > 0 {
		fmt.Printf("  ℹ %d item(s) omitted by --skip-password (they need sudo); not cleaned\n", omitted)
	}
	return kept, omitted
}

// planLines is what cleaning an item does, in print order: the commands
// cleaner.Describe renders, then each path and detail name not already shown,
// then what the scan deliberately kept and why.
func planLines(it *model.Item) []string {
	lines := append([]string(nil), cleaner.Describe(it)...)
	for _, p := range it.Paths {
		if !mentioned(lines, p) {
			lines = append(lines, "path "+p)
		}
	}
	for _, d := range it.Details {
		if !mentioned(lines, d) {
			lines = append(lines, "detail "+d)
		}
	}
	for _, pr := range it.Preserved {
		lines = append(lines, fmt.Sprintf("kept %s: %s", pr.Path, pr.Reason))
	}
	return lines
}

func mentioned(lines []string, s string) bool {
	for _, l := range lines {
		if strings.Contains(l, s) {
			return true
		}
	}
	return false
}

// printItemPlan prints the plan of one cleanup candidate under its name line.
func printItemPlan(it *model.Item) {
	for _, line := range planLines(it) {
		fmt.Printf("      %s\n", line)
	}
}

func printDisabledDockerPolicy(it *model.Item) {
	if it != nil && it.Category == model.CatDockerClean && it.Status == model.StatusInfo && it.KeepPolicy != "" && it.Log == it.KeepPolicy {
		fmt.Printf("  ⊘ %s: %s\n", it.Name, it.KeepPolicy)
	}
}

// printKeptNotes reports what the scan kept for rows that are not cleanup
// candidates. collectCleanable drops those rows, so their Preserved entries
// would otherwise never reach the operator.
func printKeptNotes(summaries []*model.SourceSummary) {
	for _, s := range summaries {
		for _, it := range s.Items {
			printDisabledDockerPolicy(it)
			if it == nil || it.Status == model.StatusCleanCandidate || len(it.Preserved) == 0 {
				continue
			}
			fmt.Printf("  ◇ %s (not a candidate)\n", it.Name)
			for _, pr := range it.Preserved {
				fmt.Printf("      kept %s: %s\n", pr.Path, pr.Reason)
			}
		}
	}
}

func removalSummary(count int) string {
	if count == 1 {
		return "removed 1 container"
	}
	return fmt.Sprintf("removed %d containers", count)
}
