package cli

import (
	"strings"
	"testing"

	"github.com/lgldsilva/updash/internal/model"
)

// An agent StatusInfo row with a Log prints that Log verbatim (the shadow
// fact); it must not fall back to agentFreshnessNote.
func TestAgentSummary_InfoRowPrefersLog(t *testing.T) {
	const shadowLog = "shadowed: /usr/bin/opencode (v1.19.6) on PATH hides the newer v2.4.2 at ~/.opencode/bin/opencode"
	s := &model.SourceSummary{
		Category: model.CatAgent,
		Label:    "AI Agents",
		Icon:     "🤖",
		Items: []*model.Item{{
			Name: "OpenCode", Category: model.CatAgent, Status: model.StatusInfo,
			CurrentVer: "1.19.6", Log: shadowLog,
		}},
	}
	out := captureStdout(t, func() { printAgentSummary(s) })
	want := "    ℹ OpenCode  1.19.6 (" + shadowLog + ")\n"
	if !strings.Contains(out, want) {
		t.Fatalf("agent info row must print Log verbatim, got %q", out)
	}
	if strings.Contains(out, "freshness not verified") {
		t.Fatalf("Log-bearing info row must not fall back to agentFreshnessNote: %q", out)
	}
}

// The existing fallback stays: a StatusInfo agent row without a Log keeps
// the freshness note.
func TestAgentSummary_InfoRowWithoutLogKeepsFreshnessNote(t *testing.T) {
	s := &model.SourceSummary{
		Category: model.CatAgent,
		Label:    "AI Agents",
		Icon:     "🤖",
		Items: []*model.Item{{
			Name: "Agy", Category: model.CatAgent, Status: model.StatusInfo,
			CurrentVer: "1.2.16",
		}},
	}
	out := captureStdout(t, func() { printAgentSummary(s) })
	want := "    ℹ Agy  1.2.16 (freshness not verified; checked on update: agy update)\n"
	if !strings.Contains(out, want) {
		t.Fatalf("no-Log info row must keep agentFreshnessNote, got %q", out)
	}
}
