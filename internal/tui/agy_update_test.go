package tui

import (
	"strings"
	"testing"

	"github.com/lgldsilva/updash/internal/model"
	"github.com/lgldsilva/updash/internal/scanner"
	"github.com/lgldsilva/updash/internal/updater"
)

func TestCollectOutdatedItems_IncludesAgyOnUpdateAll(t *testing.T) {
	s := NewWithVersion("", "")
	agy := &model.Item{
		Name: "Agy", Category: model.CatAgent, Status: model.StatusInfo,
		CurrentVer: "1.2.16", KeepPolicy: scanner.AgentUpdateCheckNote("Agy"),
	}
	grok := &model.Item{Name: "Grok", Category: model.CatAgent, Status: model.StatusInfo, CurrentVer: "1.0.0"}
	note := &model.Item{Name: "note", Category: model.CatAI, Status: model.StatusInfo, CurrentVer: "1"}
	btop := &model.Item{Name: "btop", Category: model.CatBrew, Status: model.StatusOutdated}
	s.Summaries = []*model.SourceSummary{
		{Category: model.CatAgent, Label: "Agents", Items: []*model.Item{agy, grok}},
		{Category: model.CatAI, Label: "AI", Items: []*model.Item{note}},
		{Category: model.CatBrew, Label: "Homebrew", Items: []*model.Item{btop}},
	}

	if IsManualOnlyItem(agy) {
		t.Fatal("agy check note must not be manual-only")
	}
	got := s.collectOutdatedItems(false)
	if len(got) != 2 || got[0] != agy || got[1] != btop {
		t.Fatalf("update-all = %v", namesOf(got))
	}

	agy.Selected = true
	selected := s.collectOutdatedItems(true)
	if len(selected) != 0 {
		t.Fatalf("selection must not pull an info row: %v", namesOf(selected))
	}
}

func namesOf(items []*model.Item) []string {
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = it.Name
	}
	return out
}

func TestRenderItem_AgyInfoShowsUpdateNote(t *testing.T) {
	s := NewWithVersion("", "")
	s.Width = 160
	s.Height = 40
	item := &model.Item{
		Name: "Agy", Category: model.CatAgent, Status: model.StatusInfo,
		CurrentVer: "1.2.16", KeepPolicy: scanner.AgentUpdateCheckNote("Agy"),
	}
	out := s.renderItemStyled(item)
	if !strings.Contains(out, "checked on update") || !strings.Contains(out, "1.2.16") {
		t.Fatalf("row = %s", out)
	}
	s.DetailItem = item
	detail := strings.Join(s.detailContentLines(), "\n")
	if !strings.Contains(detail, "agy update") {
		t.Fatalf("detail = %s", detail)
	}
}

func TestAgentProblemDoesNotBlockSiblings(t *testing.T) {
	s := NewWithVersion("", "")
	bad := &model.Item{Name: "Codex", Category: model.CatAgent, Status: model.StatusUnverified, CurrentVer: "1.2.0", Error: "unconfirmed owner"}
	good := &model.Item{Name: "Agy", Category: model.CatAgent, Status: model.StatusInfo, CurrentVer: "1.0.0"}
	sum := &model.SourceSummary{Category: model.CatAgent, Label: "Agents", Unverified: 1, Items: []*model.Item{bad, good}}
	s.Summaries = []*model.SourceSummary{sum}
	if got := s.collectOutdatedItems(false); len(got) != 1 || got[0] != good || s.itemsHaveInconclusiveSource(s.Summaries, got) {
		t.Errorf("Agy blocked: %v", namesOf(got))
	}
	if line, ok := scanProblemLine(sum, bad); !ok || !strings.Contains(line, bad.Error) {
		t.Errorf("missing reason: %s", line)
	}
}

func TestAgyDoesNotClaimVersionUpdated(t *testing.T) {
	s := NewWithVersion("", "")
	s.LogUpdateResults([]*updater.Result{{Success: true, Item: &model.Item{Name: "Agy", Category: model.CatAgent}}})
	if len(s.Logs) != 1 || !strings.Contains(s.Logs[0].Message, "freshness not verified") {
		t.Fatalf("blind update reported as verified: %+v", s.Logs)
	}
}
