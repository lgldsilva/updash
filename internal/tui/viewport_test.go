package tui

import (
	"fmt"
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/lgldsilva/updash/internal/model"
)

// Regression tests for the "TUI explodes on open" bug: with 30 scanned
// sources the old renderer painted 100+ lines, the terminal scrolled, and the
// title plus the bottom border disappeared. Every frame must now be exactly
// the terminal height, no matter how much content the scan produced.
func bigSummaries(items int) []*model.SourceSummary {
	var summaries []*model.SourceSummary
	perSource := 12
	for s := 0; s < items/perSource; s++ {
		sum := &model.SourceSummary{
			Category: model.Category(fmt.Sprintf("cat%02d", s)),
			Label:    fmt.Sprintf("Source %02d", s),
			Icon:     "🍺",
			Total:    perSource,
		}
		for i := 0; i < perSource; i++ {
			sum.Items = append(sum.Items, &model.Item{
				Name:         fmt.Sprintf("pkg-%02d-%02d", s, i),
				Category:     sum.Category,
				CurrentVer:   "1.0.0",
				AvailableVer: "1.1.0",
				Status:       model.StatusOutdated,
			})
		}
		summaries = append(summaries, sum)
	}
	return summaries
}

func lineCount(out string) int {
	if out == "" {
		return 0
	}
	return len(strings.Split(out, "\n"))
}

// TestRender_neverExceedsTerminalHeight is the core regression: the frame is
// exactly Height lines for every terminal size, and both borders stay painted.
func TestRender_neverExceedsTerminalHeight(t *testing.T) {
	sizes := []struct{ w, h int }{
		{80, 24}, {120, 30}, {40, 15}, {100, 40}, {200, 50}, {60, 10},
		{30, 5}, {30, 4}, {30, 3}, {20, 6},
	}
	for _, size := range sizes {
		s := NewWithVersion("0.21.0", "v0.21.0")
		s.Width, s.Height = size.w, size.h
		s.Platform.OS = "linux"
		s.Summaries = bigSummaries(180)
		s.Height = size.h

		out := s.Render()
		if got := lineCount(out); got != s.Height {
			t.Fatalf("%dx%d: frame has %d lines, want exactly %d", size.w, size.h, got, s.Height)
		}
		lines := strings.Split(out, "\n")
		if !strings.HasPrefix(stripANSI(lines[0]), "╭") {
			t.Fatalf("%dx%d: top border scrolled away: %q", size.w, size.h, stripANSI(lines[0]))
		}
		if last := stripANSI(lines[len(lines)-1]); !strings.HasPrefix(last, "╰") {
			t.Fatalf("%dx%d: bottom border missing: %q", size.w, size.h, last)
		}
		for i, line := range lines {
			if w := lipgloss.Width(line); w != s.boxWidth() {
				t.Fatalf("%dx%d: line %d width %d, want %d", size.w, size.h, i, w, s.boxWidth())
			}
		}
	}
}

// TestRender_cursorAlwaysVisible walks the cursor to the end of a long list
// and checks the selected row is on screen after every move.
func TestRender_cursorAlwaysVisible(t *testing.T) {
	s := NewWithVersion("", "")
	s.Width, s.Height = 80, 24
	s.Summaries = bigSummaries(120)
	items := s.CurrentItems()
	if len(items) < 60 {
		t.Fatalf("fixture too small: %d items", len(items))
	}

	for _, pos := range []int{0, 1, 10, len(items) / 2, len(items) - 2, len(items) - 1} {
		s.moveCursorTo(pos)
		out := stripANSI(s.Render())
		if !strings.Contains(out, "▸") {
			t.Fatalf("cursor %d: no cursor row rendered", pos)
		}
		if !strings.Contains(out, items[pos].Name) {
			t.Fatalf("cursor %d: selected row %q not on screen", pos, items[pos].Name)
		}
	}
}

// TestRender_scrollMarkers checks long lists advertise the cut-off rows.
func TestRender_scrollMarkers(t *testing.T) {
	s := NewWithVersion("", "")
	s.Width, s.Height = 80, 24
	s.Summaries = bigSummaries(120)
	out := stripANSI(s.Render())
	if !strings.Contains(out, "more") {
		t.Fatalf("expected a scroll marker for the hidden rows:\n%s", out)
	}
}

// TestLogsTab_scrolls covers the Logs tab gaining a real scroll viewport.
func TestLogsTab_scrolls(t *testing.T) {
	s := NewWithVersion("", "")
	s.Width, s.Height = 80, 12
	for i := 0; i < 40; i++ {
		s.AddLog(fmt.Sprintf("entry-%02d", i), true)
	}
	s.ActiveTab = model.TabLogs

	out := stripANSI(s.Render())
	if !strings.Contains(out, "entry-39") {
		t.Fatalf("newest log entry missing:\n%s", out)
	}
	if strings.Contains(out, "entry-00") {
		t.Fatalf("oldest entry must be below the fold:\n%s", out)
	}

	for i := 0; i < 40; i++ {
		s.moveVertical(1)
	}
	out = stripANSI(s.Render())
	if !strings.Contains(out, "entry-00") {
		t.Fatalf("scrolling to the end must reveal the oldest entry:\n%s", out)
	}
	if got := lineCount(s.Render()); got != s.Height {
		t.Fatalf("logs frame is %d lines, want %d", got, s.Height)
	}
}

// TestDetailOverlay_scrolls keeps a long update log inside the frame and
// reachable with the scroll keys.
func TestDetailOverlay_scrolls(t *testing.T) {
	var log strings.Builder
	for i := 0; i < 60; i++ {
		fmt.Fprintf(&log, "line-%02d output\n", i)
	}
	s := NewWithVersion("", "")
	s.Width, s.Height = 80, 16
	s.Summaries = []*model.SourceSummary{{
		Category: model.CatBrew, Label: "Homebrew", Total: 1,
		Items: []*model.Item{{
			Name: "bigpkg", Category: model.CatBrew, Status: model.StatusOutdated,
			CurrentVer: "1", AvailableVer: "2", Log: log.String(),
		}},
	}}
	s.ShowDetail = true
	s.DetailItem = s.Summaries[0].Items[0]

	out := s.Render()
	if got := lineCount(out); got != s.Height {
		t.Fatalf("detail frame is %d lines, want %d", got, s.Height)
	}
	if !strings.Contains(stripANSI(out), "close") {
		t.Fatalf("detail footer missing:\n%s", stripANSI(out))
	}

	for i := 0; i < 80; i++ {
		s.HandleKey("down")
	}
	if !strings.Contains(stripANSI(s.Render()), "line-59") {
		t.Fatalf("scrolling must reach the last log line:\n%s", stripANSI(s.Render()))
	}
}

// TestHelpFitsDefaultTerminal guards the help overlay against the same
// overflow: it must fit 24 rows and keep its footer visible.
func TestHelpFitsDefaultTerminal(t *testing.T) {
	s := NewWithVersion("", "")
	s.Width, s.Height = 80, 24
	s.ShowHelp = true

	out := stripANSI(s.Render())
	if got := lineCount(out); got != 24 {
		t.Fatalf("help frame is %d lines, want 24", got)
	}
	for _, want := range []string{"Keyboard shortcuts", "Space", "close help"} {
		if !strings.Contains(out, want) {
			t.Fatalf("help overlay missing %q:\n%s", want, out)
		}
	}
}

// TestRender_doesNotMutateState pins the Bubble Tea invariant that View is a
// pure read: clamping happens in the key handlers, never during a render.
func TestRender_doesNotMutateState(t *testing.T) {
	s := NewWithVersion("", "")
	s.Width, s.Height = 80, 12
	for i := 0; i < 30; i++ {
		s.AddLog(fmt.Sprintf("entry-%02d", i), true)
	}
	s.ActiveTab = model.TabLogs
	s.LogScroll = 999 // out of range on purpose
	_ = s.Render()
	if s.LogScroll != 999 {
		t.Fatalf("Render mutated LogScroll: %d", s.LogScroll)
	}

	s.ActiveTab = model.TabUpdates
	s.ShowDetail = true
	s.DetailItem = &model.Item{Name: "x", Status: model.StatusOutdated, Log: "a\nb\nc\nd\ne\nf"}
	s.DetailScroll = 999
	_ = s.Render()
	if s.DetailScroll != 999 {
		t.Fatalf("Render mutated DetailScroll: %d", s.DetailScroll)
	}
}

// TestElevationCopy_isPlatformSpecific covers the copy that used to claim a
// Mac login password on every platform.
func TestElevationCopy_isPlatformSpecific(t *testing.T) {
	cases := []struct {
		os     string
		title  string
		detail string
	}{
		{"darwin", "Administrator password", "Mac login password"},
		{"linux", "sudo password", "apt/dnf"},
		{"windows", "Administrator privileges", "UAC"},
	}
	for _, tc := range cases {
		s := NewWithVersion("", "")
		s.Platform.OS = tc.os
		title, detail := s.elevationCopy()
		if !strings.Contains(title, tc.title) || !strings.Contains(detail, tc.detail) {
			t.Fatalf("%s copy = (%q, %q), want %q / %q", tc.os, title, detail, tc.title, tc.detail)
		}
		if tc.os != "darwin" && strings.Contains(detail, "Mac login") {
			t.Fatalf("%s copy still claims a Mac login password: %q", tc.os, detail)
		}
	}
}

// TestUpdateOrder_OutdatedBeforeInfo pins the severity ordering that keeps
// actionable rows above informational noise.
func TestUpdateOrder_OutdatedBeforeInfo(t *testing.T) {
	s := NewWithVersion("", "")
	s.Summaries = []*model.SourceSummary{
		{Category: model.CatGo, Label: "Go tools", Items: []*model.Item{
			{Name: "gopls", Category: model.CatGo, Status: model.StatusInfo},
		}},
		{Category: model.CatBrew, Label: "Homebrew", Items: []*model.Item{
			{Name: "btop", Category: model.CatBrew, Status: model.StatusOutdated},
		}},
		{Category: model.CatNpm, Label: "npm", Items: []*model.Item{
			{Name: "npm", Category: model.CatNpm, Status: model.StatusError, CurrentVer: "boom"},
		}},
	}

	out := stripANSI(s.renderUpdatesTab())
	brew := strings.Index(out, "Homebrew")
	npm := strings.Index(out, "npm")
	goTools := strings.Index(out, "Go tools")
	if brew < 0 || npm < 0 || goTools < 0 {
		t.Fatalf("missing sources:\n%s", out)
	}
	if brew >= npm || npm >= goTools {
		t.Fatalf("expected outdated → error → info order, got brew=%d npm=%d go=%d\n%s", brew, npm, goTools, out)
	}

	// The navigable order must match the rendered order or the cursor would
	// highlight a different row than the one that is selected.
	items := s.CurrentItems()
	if len(items) != 3 || items[0].Name != "btop" {
		t.Fatalf("flatten order does not follow display order: %v", items)
	}
}

// TestLogsEndThenUp_isNotDead: End must land on the last *page*, so an Up
// afterwards moves immediately instead of burning presses inside an oversized
// offset.
func TestLogsEndThenUp_isNotDead(t *testing.T) {
	s := NewWithVersion("", "")
	s.Width, s.Height = 80, 12
	for i := 0; i < 40; i++ {
		s.AddLog(fmt.Sprintf("entry-%02d", i), true)
	}
	s.ActiveTab = model.TabLogs

	s.HandleAction(KeyEnd)
	if got, want := s.LogScroll, s.logMaxScroll(); got != want {
		t.Fatalf("End stored %d, viewport max is %d", got, want)
	}
	before := s.LogScroll
	s.HandleAction(KeyUp)
	if s.LogScroll != before-1 {
		t.Fatalf("Up after End was swallowed: %d -> %d", before, s.LogScroll)
	}

	// Resizing must not leave a stale offset that swallows presses either.
	s.Height = 90
	s.LogScroll = 999
	s.HandleAction(KeyUp)
	if s.LogScroll > s.logMaxScroll() {
		t.Fatalf("Up left the offset beyond the viewport: %d > %d", s.LogScroll, s.logMaxScroll())
	}
}

// TestUpdateInFlightKeepsOrder: starting an update must not reorder the list
// under the cursor (Space/Enter/./. act on the cursor row).
func TestUpdateInFlightKeepsOrder(t *testing.T) {
	s := NewWithVersion("", "")
	s.Width, s.Height = 100, 30
	s.Summaries = []*model.SourceSummary{
		{Category: model.CatApt, Label: "apt", Total: 1, Items: []*model.Item{
			{Name: "apt-pkg", Category: model.CatApt, Status: model.StatusOutdated},
		}},
		{Category: model.CatBrew, Label: "Homebrew", Total: 1, Items: []*model.Item{
			{Name: "brew-pkg", Category: model.CatBrew, Status: model.StatusOutdated},
		}},
		{Category: model.CatNpm, Label: "npm", Total: 1, Items: []*model.Item{
			{Name: "npm-pkg", Category: model.CatNpm, Status: model.StatusOutdated},
		}},
	}
	s.Cursor = 0
	first := s.CurrentItems()[0].Name

	s.MarkItemsUpdating(SourceIdentity{Category: model.CatApt, Label: "apt"}, []ItemIdentity{{Name: "apt-pkg", Category: model.CatApt}})
	if s.Summaries[0].Items[0].Status != model.StatusUpdating {
		t.Fatal("fixture did not flip the item to updating")
	}
	if got := s.CurrentItems()[0].Name; got != first {
		t.Fatalf("list reordered while updating: first=%q want %q (all=%v)", got, first, namesOf(s.CurrentItems()))
	}
	if row := stripANSI(strings.Join(s.windowRows(s.updateRows(), 20), "\n")); !strings.Contains(row, first) {
		t.Fatalf("rendered list lost %q:\n%s", first, row)
	}
}

// TestPasswordOverlay_keepsInputAndFooter: clamping may cut the explanation,
// but never the field the user types into, the error, or the key hints.
func TestPasswordOverlay_keepsInputAndFooter(t *testing.T) {
	for _, size := range []struct{ w, h int }{{80, 24}, {40, 12}, {40, 9}, {40, 6}} {
		s := NewWithVersion("", "")
		s.Width, s.Height = size.w, size.h
		s.ShowPassword = true
		s.PasswordInput = "abc"
		out := stripANSI(s.Render())
		if got := lineCount(out); got != size.h {
			t.Fatalf("%dx%d: password frame %d lines, want %d", size.w, size.h, got, size.h)
		}
		if !strings.Contains(out, "•••_") {
			t.Fatalf("%dx%d: masked input missing:\n%s", size.w, size.h, out)
		}
		if !strings.Contains(out, "[Esc] cancel") {
			t.Fatalf("%dx%d: password footer missing:\n%s", size.w, size.h, out)
		}
	}

	for _, size := range []struct{ w, h int }{{40, 13}, {40, 7}} {
		s := NewWithVersion("", "")
		s.Width, s.Height = size.w, size.h
		s.ShowPassword = true
		s.PasswordInput = "abc"
		s.PasswordError = "wrong password"
		out := stripANSI(s.Render())
		if got := lineCount(out); got != size.h {
			t.Fatalf("%dx%d: password frame %d lines, want %d", size.w, size.h, got, size.h)
		}
		// The error and the input outrank the spacing, even at 7 rows.
		for _, want := range []string{"wrong password", "•••_", "[Esc] cancel"} {
			if !strings.Contains(out, want) {
				t.Fatalf("%dx%d: %q clipped away:\n%s", size.w, size.h, want, out)
			}
		}
	}
}

// TestConfirmOverlay_keepsButtonsAndFooter: a long confirmation list must not
// push the yes/no buttons or the hints out of the frame.
func TestConfirmOverlay_keepsButtonsAndFooter(t *testing.T) {
	s := NewWithVersion("", "")
	s.Width, s.Height = 40, 15
	items := make([]*model.Item, 0, 20)
	for i := 0; i < 20; i++ {
		items = append(items, &model.Item{Name: fmt.Sprintf("pkg-%02d", i), Category: model.CatBrew})
	}
	s.ShowConfirm = true
	s.ConfirmMsg = confirmMessage("Update", items)

	out := stripANSI(s.Render())
	if got := lineCount(out); got != s.Height {
		t.Fatalf("confirm frame %d lines, want %d", got, s.Height)
	}
	for _, want := range []string{"yes", "no", "[Y] yes", "[Esc] cancel"} {
		if !strings.Contains(out, want) {
			t.Fatalf("confirm overlay missing %q:\n%s", want, out)
		}
	}
}

// TestFilter_keepsCursorOnSelectedRow: the painted rows and CurrentItems must
// agree under an applied filter, or Space/Enter act on an invisible row.
func TestFilter_keepsCursorOnSelectedRow(t *testing.T) {
	s := NewWithVersion("", "")
	s.Width, s.Height = 100, 30
	s.Summaries = bigSummaries(60)
	s.CleanItems = []*model.SourceSummary{{
		Category: model.CatCache, Label: "Caches",
		Items: []*model.Item{
			{Name: "go-cache", Category: model.CatCache, Status: model.StatusCleanCandidate},
			{Name: "npm-cache", Category: model.CatCache, Status: model.StatusCleanCandidate},
		},
	}}

	for _, tab := range []model.TabID{model.TabUpdates, model.TabCleanup} {
		s.ActiveTab = tab
		for _, filter := range []string{"pkg-00", "pkg-01", "cache", "zzz-no-match"} {
			s.AppliedFilter = filter
			s.Cursor = 0
			s.ClampCursor()

			items := s.CurrentItems()
			out := stripANSI(s.Render())
			if len(items) == 0 {
				if !strings.Contains(out, "No items match") {
					t.Fatalf("tab=%v filter=%q: empty result without a hint", tab, filter)
				}
				continue
			}
			want := items[s.Cursor].Name
			row := cursorRow(out)
			if row == "" || !strings.Contains(row, want) {
				t.Fatalf("tab=%v filter=%q: cursor row %q does not hold %q", tab, filter, row, want)
			}
		}
	}
}

// cursorRow returns the painted row carrying the selection marker.
func cursorRow(screen string) string {
	for _, line := range strings.Split(screen, "\n") {
		if strings.Contains(line, "\u25b8") {
			return line
		}
	}
	return ""
}
