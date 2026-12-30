package cli

import (
	"fmt"

	"github.com/lgldsilva/updash/internal/model"
	"github.com/lgldsilva/updash/internal/scanner"
	"github.com/lgldsilva/updash/internal/updater"
)

// Check the exact installations before filtering out failed probes. An
// outdated match is conclusive and handled by the normal leftover report.
func agentVerificationProblems(rows []*model.SourceSummary, results []*updater.Result) []string {
	var problems []string
	for _, r := range results {
		if r == nil || r.Item == nil || r.Item.Category != model.CatAgent || isSkippedResult(r) {
			continue
		}
		before := r.Item
		after := agentItemRow(rows, before.Name)
		if reason := scanner.AgentVerificationProblem(before, after); reason != "" {
			msg := fmt.Sprintf("%s: %s — cannot verify", before.Name, reason)
			fmt.Printf("\n⚠ %s\n", msg)
			problems = append(problems, msg)
		}
	}
	return problems
}
