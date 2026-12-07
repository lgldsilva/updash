package tui

import (
	"strings"
	"testing"

	"github.com/lgldsilva/updash/internal/model"
	"github.com/lgldsilva/updash/internal/scanner"
)

// The list row of an informational agent shows the item's Log when set (the
// shadow fact leads the note column); only without a Log does it fall back
// to AgentUpdateCheckNote.
func TestRenderItemStyled_InfoRowPrefersLog(t *testing.T) {
	s := NewWithVersion("", "")
	s.Width = 160
	s.Height = 40

	item := &model.Item{
		Name: "OpenCode", Category: model.CatAgent, Status: model.StatusInfo,
		CurrentVer: "1.19.6",
		Log:        "shadowed: /usr/bin/opencode (v1.19.6) on PATH hides the newer v2.4.2 at ~/.opencode/bin/opencode",
	}
	if out := s.renderItemStyled(item); !strings.Contains(out, "shadowed:") {
		t.Fatalf("info row with a Log must show it in the note column: %s", out)
	}

	fallback := &model.Item{
		Name: "Agy", Category: model.CatAgent, Status: model.StatusInfo,
		CurrentVer: "1.2.16",
	}
	if out := s.renderItemStyled(fallback); !strings.Contains(out, scanner.AgentUpdateCheckNote("Agy")) {
		t.Fatalf("info row without a Log must keep AgentUpdateCheckNote: %s", out)
	}
}
