package cli

import (
	"fmt"

	"github.com/lgldsilva/updash/internal/config"
	"github.com/lgldsilva/updash/internal/model"
)

// validateHold stops a run before any scan when UPDASH_HOLD is malformed.
func validateHold() error {
	if _, err := config.Hold(); err != nil {
		return &ExitError{Code: 2, Err: err}
	}
	return nil
}

// collectHeld returns the items the user keeps back. They are reported, but
// they are neither outdated nor failed.
func collectHeld(summaries []*model.SourceSummary, only string) []*model.Item {
	var held []*model.Item
	for _, s := range summaries {
		if s == nil {
			continue
		}
		for _, it := range s.Items {
			if it != nil && it.Status == model.StatusHeld && itemMatchesFilter(s, it, only) {
				held = append(held, it)
			}
		}
	}
	return held
}

// pendingUpdates counts what the scan found outdated or held, whatever became
// of it afterwards. When a run updated nothing, all of it is still pending.
func pendingUpdates(summaries []*model.SourceSummary) int {
	n := len(collectHeld(summaries, ""))
	for _, s := range summaries {
		if s != nil {
			n += s.Outdated
		}
	}
	return n
}

func printHeldItems(held []*model.Item) {
	if len(held) == 0 {
		return
	}
	fmt.Printf("⏸ %d item(s) held — not updated:\n", len(held))
	for _, it := range held {
		printHeldLine(it)
	}
}

func printHeldRows(s *model.SourceSummary) {
	held := collectHeld([]*model.SourceSummary{s}, "")
	if len(held) == 0 {
		return
	}
	if s.Outdated == 0 {
		fmt.Printf("  %s %s: %d held\n", s.Icon, s.Label, len(held))
	}
	for _, it := range held {
		printHeldLine(it)
	}
}

func printHeldLine(it *model.Item) {
	cur, avail := it.CurrentVer, it.AvailableVer
	if cur == "" {
		cur = "?"
	}
	if avail == "" {
		avail = "unknown"
	}
	fmt.Printf("    ⏸ %s  %s → %s  (held: %s)\n", it.Name, cur, avail, it.HoldReason)
}
