package tui

import (
	"fmt"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/lgldsilva/updash/internal/model"
)

func cleanupDetailItem(name string) *model.Item {
	return &model.Item{
		Name: name, Category: model.CatCache, Status: model.StatusCleanCandidate,
		Details:   []string{name + "-detail-pkg"},
		Preserved: []model.Preserved{{Path: "/keep/" + name + ".lock", Reason: name + " in use by daemon"}},
	}
}

func confirmState(t *testing.T, w, h int, items []*model.Item) *State {
	t.Helper()
	s := NewWithVersion("", "")
	s.Width, s.Height = w, h
	s.showCleanConfirm(items)
	if !s.ShowConfirm {
		t.Fatalf("cleanup confirmation did not open: %s", s.LastSummary)
	}
	return s
}

// The last item's Details and Preserved entry must be reachable by keyboard
// scrolling inside a 58x14 terminal, and the buttons must stay visible.
func TestCleanConfirmScrollsToLastPlanLineAt58x14(t *testing.T) {
	s := confirmState(t, 58, 14, []*model.Item{cleanupDetailItem("alpha"), cleanupDetailItem("beta"), cleanupDetailItem("gamma")})
	if s.confirmMaxScroll() == 0 {
		t.Fatal("three items must overflow a 58x14 dialog, otherwise scrolling is not exercised")
	}

	top := s.Render()
	if !strings.Contains(top, "[Esc] cancel") || !strings.Contains(top, "yes") {
		t.Fatalf("pinned buttons or footer missing at top of dialog:\n%s", top)
	}

	for range 200 {
		s.HandleKey("down")
	}
	if s.ConfirmScroll != s.confirmMaxScroll() || s.ConfirmScroll == 0 {
		t.Fatalf("down must clamp to the last scroll position, got %d (max %d)", s.ConfirmScroll, s.confirmMaxScroll())
	}
	end := s.Render()
	for _, want := range []string{"gamma-detail-pkg", "gamma in use", "[Esc] cancel"} {
		if !strings.Contains(end, want) {
			t.Fatalf("scrolled dialog missing %q:\n%s", want, end)
		}
	}

	for range 200 {
		s.HandleKey("up")
	}
	if s.ConfirmScroll != 0 {
		t.Fatalf("up must clamp at the top, got %d", s.ConfirmScroll)
	}
}

func TestCleanConfirmPlanShowsDetailsAndPreserved(t *testing.T) {
	s := confirmState(t, 100, 30, []*model.Item{cleanupDetailItem("alpha")})
	out := s.Render()
	for _, want := range []string{"alpha-detail-pkg", "alpha in use by daemon"} {
		if !strings.Contains(out, want) {
			t.Fatalf("confirmation missing %q:\n%s", want, out)
		}
	}
}

// The user approves every item with one key and cannot open the Logs tab while
// the dialog is up, so the dialog must list them all.
func TestCleanConfirmListsEveryItemAndLogsFullPlan(t *testing.T) {
	var items []*model.Item
	for i := range 12 {
		items = append(items, cleanupDetailItem(fmt.Sprintf("pkg%02d", i)))
	}
	s := confirmState(t, 100, 30, items)
	if seen := scrollWholeDialog(s); !strings.Contains(seen, "pkg11-detail-pkg") {
		t.Fatalf("the last item never shows in the dialog:\n%s", seen)
	}
	if !logContains(s, "pkg11-detail-pkg") {
		t.Fatalf("full plan must reach the Logs tab, logs=%v", s.Logs)
	}
}

// Regression: a page's first and last rows can be "↑/↓ N more" markers, so a
// PgDn step equal to the page size skipped one row per page. Paging with PgDn
// alone must render every item header and detail line at 58x14.
func TestCleanConfirmPgDnPagingShowsEveryLineAt58x14(t *testing.T) {
	var items []*model.Item
	for i := range 6 {
		items = append(items, cleanupDetailItem(fmt.Sprintf("pkg%02d", i)))
	}
	s := confirmState(t, 58, 14, items)
	var seen strings.Builder
	for range 100 {
		seen.WriteString(s.Render())
		if s.ConfirmScroll >= s.confirmMaxScroll() {
			break
		}
		s.HandleKey("pgdown")
	}
	for i := range items {
		for _, want := range []string{fmt.Sprintf("• pkg%02d", i), fmt.Sprintf("pkg%02d-detail-pkg", i)} {
			if !strings.Contains(seen.String(), want) {
				t.Fatalf("PgDn-only paging never rendered %q:\n%s", want, seen.String())
			}
		}
	}
}

// A path cut at the right edge loses the part that tells it apart.
func TestCleanConfirmWrapsLongPathsInsteadOfCuttingThem(t *testing.T) {
	long := "/home/tester/Projetos/a-rather-long-project-name/packages/web/dist-TAIL"
	item := &model.Item{Name: "old builds", Category: model.CatSDKClean,
		Status: model.StatusCleanCandidate, Paths: []string{long}}
	s := confirmState(t, 58, 14, []*model.Item{item})
	if seen := scrollWholeDialog(s); !strings.Contains(seen, "dist-TAIL") {
		t.Fatalf("the end of the long path never shows:\n%s", seen)
	}
}

// scrollWholeDialog renders every scroll position and returns all of them.
func scrollWholeDialog(s *State) string {
	var seen strings.Builder
	for pos := 0; pos <= s.confirmMaxScroll(); pos++ {
		s.ConfirmScroll = pos
		seen.WriteString(s.Render())
	}
	return seen.String()
}

// An informational row whose entries were deliberately kept must leave its
// reason in the Logs tab, because the row itself carries no action.
func TestPreservedOnlyInfoRowLogsReason(t *testing.T) {
	s := NewWithVersion("", "")
	s.CleanItems = []*model.SourceSummary{{
		Category: model.CatCache, Label: "Cache",
		Items: []*model.Item{{
			Name: "docker-volumes", Category: model.CatCache, Status: model.StatusInfo,
			Preserved: []model.Preserved{{Path: "/var/lib/vol", Reason: "held by running container"}},
		}},
	}}
	s.LogPreservedReasons()
	if !logContains(s, "held by running container") {
		t.Fatalf("preserved reason must be logged, logs=%v", s.Logs)
	}
}

func TestConfirmScrollKeysDoNotLeakToList(t *testing.T) {
	s := confirmState(t, 80, 20, []*model.Item{cleanupDetailItem("alpha")})
	before := s.Cursor
	s.HandleKey(tea.KeyDown.String())
	if s.Cursor != before {
		t.Fatal("confirmation must consume scroll keys instead of moving the list cursor")
	}
}

func logContains(s *State, text string) bool {
	for _, entry := range s.Logs {
		if strings.Contains(entry.Message, text) {
			return true
		}
	}
	return false
}
