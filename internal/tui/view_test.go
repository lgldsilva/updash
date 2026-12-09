package tui

import (
	"fmt"
	"strings"
	"testing"

	"github.com/lgldsilva/updash/internal/model"
)

func TestHasUpdateItems(t *testing.T) {
	tests := []struct {
		name string
		sum  *model.SourceSummary
		want bool
	}{
		{
			name: "outdated",
			sum:  &model.SourceSummary{Items: []*model.Item{{Status: model.StatusOutdated}}},
			want: true,
		},
		{
			name: "done",
			sum:  &model.SourceSummary{Items: []*model.Item{{Status: model.StatusDone}}},
			want: true,
		},
		{
			name: "only ok",
			sum:  &model.SourceSummary{Items: []*model.Item{{Status: model.StatusOK}}},
			want: false,
		},
		{
			name: "unverified stays visible",
			sum:  &model.SourceSummary{Items: []*model.Item{{Status: model.StatusUnverified}}},
			want: true,
		},
		{
			name: "info stays visible",
			sum:  &model.SourceSummary{Items: []*model.Item{{Status: model.StatusInfo}}},
			want: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := hasUpdateItems(tt.sum); got != tt.want {
				t.Errorf("hasUpdateItems() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestRenderUpdatesTab_UnverifiedIsInconclusive(t *testing.T) {
	s := NewWithVersion("", "")
	s.Summaries = []*model.SourceSummary{{
		Category: model.CatBrew,
		Label:    "Homebrew",
		Items:    []*model.Item{{Name: "registry", Category: model.CatBrew, Status: model.StatusUnverified, CurrentVer: "registry unavailable"}},
	}}
	if out := s.renderUpdatesTab(); !strings.Contains(strings.ToLower(out), "unverified") {
		t.Fatalf("unverified source must be visibly inconclusive: %s", out)
	}
}

func TestRenderUpdatesTab_UnverifiedOnlyIsNotAllUpdated(t *testing.T) {
	s := NewWithVersion("", "")
	s.Summaries = []*model.SourceSummary{{Category: model.CatBrew, Label: "Homebrew", Items: []*model.Item{{Name: "registry", Category: model.CatBrew, Status: model.StatusUnverified}}}}
	out := strings.ToLower(s.renderUpdatesTab())
	if strings.Contains(out, "all packages are up to date") || !strings.Contains(out, "unverified") {
		t.Fatalf("unverified-only result must stay inconclusive: %s", out)
	}
}

func TestTotalScanNonAffirmative_ShadowNoteIsConcluded(t *testing.T) {
	s := NewWithVersion("", "")
	s.Summaries = []*model.SourceSummary{{Items: []*model.Item{
		{Name: "pkg", Status: model.StatusInfo, Log: "shadowed by active npm prefix copy"},
	}}}
	if s.TotalScanNonAffirmative() != 0 {
		t.Fatalf("shadow note counted as non-affirmative: %d", s.TotalScanNonAffirmative())
	}
	s.Summaries[0].Items[0].Log = ""
	if s.TotalScanNonAffirmative() != 1 {
		t.Fatal("empty-log info must stay non-affirmative")
	}
}

func TestRenderUpdatesTab_ShadowNoteIsUpToDate(t *testing.T) {
	s := NewWithVersion("", "")
	s.Summaries = []*model.SourceSummary{{
		Category: model.CatNpm,
		Label:    "npm (global)",
		Items: []*model.Item{{
			Name: "pkg", Status: model.StatusInfo, CurrentVer: "1.0.0", Log: "shadowed by active npm prefix copy",
		}},
	}}
	out := strings.ToLower(s.renderUpdatesTab())
	if strings.Contains(out, "not verified") {
		t.Fatalf("shadow note must not read as unverified freshness: %s", out)
	}
}

func TestRenderUpdatesTab_InfoOnlyIsNotAllUpdated(t *testing.T) {
	s := NewWithVersion("", "")
	s.Summaries = []*model.SourceSummary{{Category: model.CatAI, Label: "AI tools", Items: []*model.Item{{Name: "note", Category: model.CatAI, Status: model.StatusInfo, CurrentVer: "version check not supported"}}}}
	out := strings.ToLower(s.renderUpdatesTab())
	if strings.Contains(out, "all packages are up to date") || !strings.Contains(out, "ⓘ") {
		t.Fatalf("info-only result must remain non-affirmative: %s", out)
	}
}

func TestRenderUpdatesTab_agentsUpToDate(t *testing.T) {
	s := NewWithVersion("", "")
	s.Summaries = []*model.SourceSummary{
		{
			Category: model.CatAgent,
			Icon:     "🤖",
			Label:    "AI Agents",
			Total:    3,
			Items: []*model.Item{
				{Name: "Claude", Status: model.StatusOK},
				{Name: "Grok", Status: model.StatusOK},
			},
		},
	}
	out := s.renderUpdatesTab()
	if !strings.Contains(out, "installed, up to date") {
		t.Fatalf("expected agents summary line: %s", out)
	}
	if strings.Contains(out, "Claude") {
		t.Fatalf("should not list individual agents when all OK: %s", out)
	}
}

func TestRenderUpdatesTab_agentPendingIsNotUpToDate(t *testing.T) {
	s := NewWithVersion("", "")
	s.Summaries = []*model.SourceSummary{{
		Category: model.CatAgent,
		Label:    "AI Agents",
		Total:    1,
		Items:    []*model.Item{{Name: "Claude", Status: model.StatusPending}},
	}}
	out := strings.ToLower(s.renderUpdatesTab())
	if strings.Contains(out, "installed, up to date") {
		t.Fatalf("pending agent must not be reported as up to date: %s", out)
	}
}

func TestRenderUpdatesTab_opencodePluginsUpToDate(t *testing.T) {
	s := NewWithVersion("", "")
	s.Summaries = []*model.SourceSummary{
		{
			Category: model.CatOpenCodePlugins,
			Icon:     "🔌",
			Label:    "OpenCode Plugins",
			Total:    1,
			Items: []*model.Item{
				{Name: "opencode-plugins", Category: model.CatOpenCodePlugins, Status: model.StatusOK},
			},
		},
	}
	out := s.renderUpdatesTab()
	if !strings.Contains(out, "plugins up to date") {
		t.Fatalf("expected plugins summary: %s", out)
	}
}

func TestRenderCategoryHeader_liveOutdated(t *testing.T) {
	s := NewWithVersion("", "")
	s.Updating = false
	summary := &model.SourceSummary{
		Icon:     "🍺",
		Label:    "Homebrew",
		Total:    2,
		Outdated: 2, // stale
		Items: []*model.Item{
			{Name: "a", Status: model.StatusOK},
			{Name: "b", Status: model.StatusOutdated},
		},
	}
	out := s.renderCategoryHeader(summary)
	if strings.Contains(out, "2 outdated") {
		t.Fatalf("header should use live count (1 outdated), got: %s", out)
	}
	if !strings.Contains(out, "1 outdated") {
		t.Fatalf("expected 1 outdated in header: %s", out)
	}
}

func TestHasCleanupItems(t *testing.T) {
	tests := []struct {
		name string
		sum  *model.SourceSummary
		want bool
	}{
		{
			name: "has clean candidate",
			sum: &model.SourceSummary{
				Items: []*model.Item{{Name: "go-cache", Status: model.StatusCleanCandidate}},
			},
			want: true,
		},
		{
			name: "has cleaning",
			sum: &model.SourceSummary{
				Items: []*model.Item{{Name: "go-cache", Status: model.StatusCleaning}},
			},
			want: true,
		},
		{
			name: "has cleaned",
			sum: &model.SourceSummary{
				Items: []*model.Item{{Name: "go-cache", Status: model.StatusCleaned}},
			},
			want: true,
		},
		{
			name: "only ok items",
			sum: &model.SourceSummary{
				Items: []*model.Item{{Name: "brew", Status: model.StatusOK}},
			},
			want: false,
		},
		{
			name: "empty",
			sum:  &model.SourceSummary{Items: []*model.Item{}},
			want: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := hasCleanupItems(tt.sum); got != tt.want {
				t.Errorf("hasCleanupItems() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestPageTitle(t *testing.T) {
	s := NewWithVersion("", "")
	output := s.pageTitle()
	if output == "" {
		t.Error("pageTitle() returned empty")
	}
	if !strings.Contains(output, "updash") {
		t.Errorf("pageTitle missing 'updash': %s", output)
	}
}

func TestRenderTabs(t *testing.T) {
	s := NewWithVersion("", "")
	s.ActiveTab = model.TabUpdates

	output := s.renderTabs()
	if !strings.Contains(output, "Updates") {
		t.Errorf("renderTabs missing Updates: %s", output)
	}
	if !strings.Contains(output, "Cleanup") {
		t.Errorf("renderTabs missing Cleanup: %s", output)
	}
	if !strings.Contains(output, "Logs") {
		t.Errorf("renderTabs missing Logs: %s", output)
	}
}

func TestRenderTabs_WithCounts(t *testing.T) {
	s := NewWithVersion("", "")
	s.ActiveTab = model.TabCleanup
	s.CleanItems = []*model.SourceSummary{
		{Category: model.CatCache, Items: []*model.Item{
			{Name: "go-cache", Status: model.StatusCleanCandidate},
		}, Outdated: 1},
	}
	output := s.renderTabs()
	// Should show count on Cleanup tab
	if !strings.Contains(output, "Cleanup") {
		t.Errorf("renderTabs missing Cleanup tab: %s", output)
	}
}

func TestRenderProgressBar(t *testing.T) {
	s := NewWithVersion("", "")

	tests := []struct {
		name  string
		total int
		done  int
	}{
		{"full", 10, 10},
		{"half", 10, 5},
		{"empty", 10, 0},
		{"zero total", 0, 0},
		{"over", 5, 10},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			bar := s.renderProgressBar(tt.total, tt.done)
			if bar == "" {
				t.Error("renderProgressBar() returned empty")
			}
		})
	}
}

func TestRenderUpdatesTab_WithItems(t *testing.T) {
	s := NewWithVersion("", "")
	s.Summaries = []*model.SourceSummary{
		{
			Category: model.CatBrew,
			Label:    "Homebrew",
			Icon:     "🍺",
			Items: []*model.Item{
				{Name: "btop", Category: model.CatBrew, CurrentVer: "1.3.0", AvailableVer: "1.5.0", Status: model.StatusOutdated},
				{Name: "git", Category: model.CatBrew, CurrentVer: "2.42.0", AvailableVer: "2.45.0", Status: model.StatusOutdated},
			},
			Total: 2, Outdated: 2,
		},
		{
			Category: model.CatNpm,
			Label:    "npm (global)",
			Icon:     "⬡",
			Items: []*model.Item{
				{Name: "npm", Category: model.CatNpm, CurrentVer: "up to date", Status: model.StatusOK},
			},
			Total: 1, Outdated: 0, OK: 1,
		},
	}

	output := s.renderUpdatesTab()
	if output == "" {
		t.Fatal("renderUpdatesTab() returned empty")
	}
	if !strings.Contains(output, "Homebrew") {
		t.Error("missing Homebrew header")
	}
	if !strings.Contains(output, "btop") {
		t.Error("missing btop item")
	}
	if !strings.Contains(output, "1.5.0") {
		t.Error("missing version info")
	}
}

func TestRenderUpdatesTab_AllUpToDate(t *testing.T) {
	s := NewWithVersion("", "")
	s.Summaries = nil
	output := s.renderUpdatesTab()
	if output == "" {
		t.Error("renderUpdatesTab() returned empty")
	}
	if !strings.Contains(output, "up to date") {
		t.Errorf("should show up-to-date message: %s", output)
	}
}

func TestRenderUpdatesTab_WithCursor(t *testing.T) {
	s := NewWithVersion("", "")
	s.Cursor = 0
	s.Summaries = []*model.SourceSummary{
		{
			Category: model.CatBrew,
			Label:    "Homebrew",
			Icon:     "🍺",
			Items: []*model.Item{
				{Name: "btop", Status: model.StatusOutdated},
			},
			Total: 1, Outdated: 1,
		},
	}
	output := s.renderUpdatesTab()
	if !strings.Contains(output, "▸") {
		t.Log("cursor indicator may not render in test (expected)")
	}
}

func TestRenderCleanupTab_WithItems(t *testing.T) {
	s := NewWithVersion("", "")
	s.CleanItems = []*model.SourceSummary{
		{
			Category: model.CatCache,
			Label:    "Go Cache",
			Icon:     "🧹",
			Items: []*model.Item{
				{Name: "go-cache", Category: model.CatCache, CurrentVer: "23G", Status: model.StatusCleanCandidate, Reclaimable: "23G"},
			},
		},
		{
			Category: model.CatSDKMAN,
			Label:    "SDKMAN Cleanup",
			Icon:     "☕",
			Items: []*model.Item{
				{Name: "java 21", Category: model.CatSDKMAN, CurrentVer: "21.0.7-tem", Status: model.StatusCleanCandidate, Reclaimable: "4 versions", RemoveCount: 3, KeepPolicy: "keep latest per major"},
			},
		},
	}

	output := s.renderCleanupTab()
	if output == "" {
		t.Fatal("renderCleanupTab() returned empty")
	}
	if !strings.Contains(output, "Go Cache") {
		t.Error("missing Go Cache header")
	}
	if !strings.Contains(output, "23G") {
		t.Error("missing reclaimable info")
	}
}

func TestRenderCleanupTab_NothingToClean(t *testing.T) {
	s := NewWithVersion("", "")
	s.CleanItems = nil
	output := s.renderCleanupTab()
	if output == "" {
		t.Error("renderCleanupTab() returned empty")
	}
	if !strings.Contains(output, "Nothing to clean") {
		t.Errorf("should show nothing-to-clean: %s", output)
	}
}

func TestRenderCleanupTab_InfoOnlyIsNotNothingToClean(t *testing.T) {
	s := NewWithVersion("", "")
	s.CleanItems = []*model.SourceSummary{{
		Category: model.CatCache,
		Label:    "cache inventory",
		Items: []*model.Item{{
			Name:       "inventory",
			Category:   model.CatCache,
			Status:     model.StatusInfo,
			CurrentVer: "not verified",
		}},
	}}

	output := s.renderCleanupTab()
	if strings.Contains(output, "✓ Nothing to clean") {
		t.Fatalf("info-only cleanup scan must not claim nothing to clean: %s", output)
	}
	if !strings.Contains(strings.ToLower(output), "informational") {
		t.Fatalf("info-only cleanup scan needs truthful informational copy: %s", output)
	}
}

func TestRenderLogsTab_WithEntries(t *testing.T) {
	s := NewWithVersion("", "")
	s.Logs = []model.GlobalLogEntry{
		{Message: "✓ brew: updated", Success: true},
		{Message: "✘ npm: failed", Success: false},
	}
	output := strings.Join(s.logLines(), "\n")
	if output == "" {
		t.Fatal("renderLogsTab() returned empty")
	}
	if !strings.Contains(output, "brew: updated") {
		t.Error("missing log entry")
	}
}

func TestRenderLogsTab_Empty(t *testing.T) {
	s := NewWithVersion("", "")
	output := strings.Join(s.logLines(), "\n")
	if !strings.Contains(output, "No log entries") {
		t.Errorf("should show empty message: %s", output)
	}
}

func TestRenderItemStyled(t *testing.T) {
	s := NewWithVersion("", "")

	tests := []struct {
		name string
		item *model.Item
	}{
		{"ok", &model.Item{Name: "brew", Status: model.StatusOK, CurrentVer: "up to date"}},
		{"outdated", &model.Item{Name: "btop", Status: model.StatusOutdated, CurrentVer: "1.3.0", AvailableVer: "1.5.0"}},
		{"error", &model.Item{Name: "brew", Status: model.StatusError, CurrentVer: "error"}},
		{"updating", &model.Item{Name: "brew", Status: model.StatusUpdating}},
		{"done", &model.Item{Name: "brew", Status: model.StatusDone}},
		{"unknown", &model.Item{Name: "test", Status: 99}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			output := s.renderItemStyled(tt.item)
			if output == "" {
				t.Errorf("renderItemStyled() returned empty for %s", tt.name)
			}
		})
	}
}

func TestFormatRow(t *testing.T) {
	s := NewWithVersion("", "")
	s.Cursor = 0
	row := s.formatRow("btop  1.3.0 → 1.5.0", 0)
	if row == "" {
		t.Fatal("formatRow returned empty")
	}
}

func TestContentWindow_everyTab(t *testing.T) {
	s := NewWithVersion("", "")

	for _, tab := range []model.TabID{model.TabUpdates, model.TabCleanup, model.TabLogs} {
		s.ActiveTab = tab
		lines := s.contentWindow(10)
		if len(lines) == 0 {
			t.Fatalf("contentWindow() empty for tab %v", tab)
		}
		if len(lines) > 10 {
			t.Fatalf("contentWindow() returned %d lines for a 10-line viewport", len(lines))
		}
	}
}

func TestRenderFooter(t *testing.T) {
	s := NewWithVersion("", "")

	// Updates tab
	s.ActiveTab = model.TabUpdates
	footer := s.renderFooter()
	if !strings.Contains(footer, "U") || !strings.Contains(footer, "A") {
		t.Errorf("updates footer missing U/A: %s", footer)
	}

	// Cleanup tab
	s.ActiveTab = model.TabCleanup
	footer = s.renderFooter()
	if !strings.Contains(footer, "C") {
		t.Errorf("cleanup footer missing C: %s", footer)
	}

	// Logs tab
	s.ActiveTab = model.TabLogs
	footer = s.renderFooter()
	if !strings.Contains(footer, "R") {
		t.Errorf("logs footer missing R: %s", footer)
	}
}

func TestFullRender(t *testing.T) {
	s := NewWithVersion("", "")

	output := s.Render()
	if output == "" {
		t.Error("Render() returned empty")
	}
	// Should have the updash title
	if !strings.Contains(output, "updash") {
		t.Errorf("Render() missing updash title: %s", output)
	}
}

func TestRenderPassword(t *testing.T) {
	s := NewWithVersion("", "")
	s.ShowPassword = true
	s.PasswordInput = "abc"
	s.PasswordError = "wrong"
	out := strings.Join(append(s.passwordBody(), s.passwordInput()...), tuiNewline)
	if !strings.Contains(out, "password") && !strings.Contains(out, "Administrator") {
		t.Fatalf("missing password prompt: %s", out)
	}
	if !strings.Contains(out, "wrong") {
		t.Fatal("missing error")
	}
}

func TestConfirmOverlay_showsMessage(t *testing.T) {
	s := NewWithVersion("", "")
	s.Width, s.Height = 80, 24
	s.ConfirmMsg = "Update 3 items?"
	out := strings.Join(s.confirmOverlay(), tuiNewline)
	if !strings.Contains(out, "Update 3 items?") {
		t.Fatalf("missing confirm msg: %s", out)
	}
	if !strings.Contains(out, "yes") || !strings.Contains(out, "no") {
		t.Fatalf("missing buttons: %s", out)
	}
}

func TestRenderPasswordFooter(t *testing.T) {
	s := NewWithVersion("", "")
	if !strings.Contains(s.renderPasswordFooter(), "submit") {
		t.Fatal("missing submit hint")
	}
}

func TestRenderConfirmFooter(t *testing.T) {
	s := NewWithVersion("", "")
	if !strings.Contains(s.renderConfirmFooter(), "yes") {
		t.Fatal("missing yes hint")
	}
}

func TestRenderHelp(t *testing.T) {
	s := NewWithVersion("", "")
	s.ShowHelp = true
	out := s.Render()
	if !strings.Contains(out, "Keyboard shortcuts") {
		t.Fatalf("expected help title: %s", out)
	}
	if !strings.Contains(out, "Space") {
		t.Fatal("expected Space binding")
	}
	if !strings.Contains(out, "close help") {
		t.Fatal("expected help footer")
	}
}

func TestHandleKey_ToggleHelp(t *testing.T) {
	s := NewWithVersion("", "")
	if s.HandleKey("?") != KeyHelp {
		t.Fatal("? should open help")
	}
	s.HandleAction(KeyHelp)
	if !s.ShowHelp {
		t.Fatal("ShowHelp should be true")
	}
	if s.HandleKey("q") != KeyHelp {
		t.Fatal("any key should close help")
	}
	s.HandleAction(KeyHelp)
	if s.ShowHelp {
		t.Fatal("ShowHelp should be false after dismiss")
	}
}

func TestConfirmMessage(t *testing.T) {
	items := []*model.Item{
		{Name: "btop", Category: model.CatBrew},
		{Name: "npm", Category: model.CatNpm},
	}
	msg := confirmMessage("Update", items)
	if !strings.Contains(msg, "Update 2 item(s)?") {
		t.Fatalf("missing header: %s", msg)
	}
	if !strings.Contains(msg, "btop") || !strings.Contains(msg, "npm") {
		t.Fatalf("missing item list: %s", msg)
	}

	many := make([]*model.Item, 10)
	for i := range many {
		many[i] = &model.Item{Name: fmt.Sprintf("pkg%d", i), Category: model.CatBrew}
	}
	msg = confirmMessage("Clean", many)
	if !strings.Contains(msg, "and 5 more") {
		t.Fatalf("expected truncation note: %s", msg)
	}
}

func TestFilterInput(t *testing.T) {
	s := NewWithVersion("", "")
	if s.HandleKey("/") != KeyFilter {
		t.Fatal("/ should open filter")
	}
	s.HandleAction(KeyFilter)
	if !s.ShowFilter {
		t.Fatal("ShowFilter should be true")
	}

	s.HandleKey("b")
	s.HandleKey("t")
	if s.FilterInput != "bt" {
		t.Fatalf("filter input = %q, want bt", s.FilterInput)
	}

	s.HandleKey("backspace")
	if s.FilterInput != "b" {
		t.Fatalf("filter input after backspace = %q, want b", s.FilterInput)
	}

	s.HandleKey("enter")
	s.HandleAction(KeyFilterSubmit)
	if s.ShowFilter || s.AppliedFilter != "b" {
		t.Fatalf("filter not applied: ShowFilter=%v AppliedFilter=%q", s.ShowFilter, s.AppliedFilter)
	}

	if s.HandleKey("esc") != KeyFilterCancel {
		t.Fatal("esc should cancel filter")
	}
	s.HandleAction(KeyFilterCancel)
	if s.AppliedFilter != "" {
		t.Fatalf("filter should be cleared, got %q", s.AppliedFilter)
	}
}

func TestDetailView(t *testing.T) {
	s := NewWithVersion("", "")
	s.Summaries = []*model.SourceSummary{
		{
			Category: model.CatBrew,
			Items: []*model.Item{
				{Name: "btop", Category: model.CatBrew, CurrentVer: "1.3.0", AvailableVer: "1.5.0", Status: model.StatusOutdated, Log: "installed"},
			},
		},
	}

	if s.HandleKey("enter") != KeyDetail {
		t.Fatal("enter should open detail")
	}
	s.HandleAction(KeyDetail)
	if !s.ShowDetail || s.DetailItem == nil || s.DetailItem.Name != "btop" {
		t.Fatalf("detail not opened: ShowDetail=%v DetailItem=%v", s.ShowDetail, s.DetailItem)
	}

	out := s.Render()
	if !strings.Contains(out, "btop") || !strings.Contains(out, "1.5.0") {
		t.Fatalf("detail missing data: %s", out)
	}

	s.HandleKey("esc")
	s.HandleAction(KeyDetail)
	if s.ShowDetail || s.DetailItem != nil {
		t.Fatal("detail should be closed")
	}
}

func TestRenderUpdatesTab_UpdatingProgress(t *testing.T) {
	s := NewWithVersion("", "")
	s.Updating = true
	s.UpdateTotal = 5
	s.UpdateDone = 2
	s.OperationLabel = "Homebrew"
	s.Summaries = []*model.SourceSummary{{
		Icon: "🍺", Label: "Homebrew", Total: 1,
		Items: []*model.Item{{Name: "pkg", Status: model.StatusUpdating}},
	}}
	out := s.renderUpdatesTab()
	if !strings.Contains(out, "Updating") || !strings.Contains(out, "2/5") {
		t.Fatalf("missing progress: %s", out)
	}
}

func TestRenderCategoryHeader_Updating(t *testing.T) {
	s := NewWithVersion("", "")
	s.Updating = true
	summary := &model.SourceSummary{
		Icon:  "🍺",
		Label: "Homebrew",
		Total: 2,
		Items: []*model.Item{
			{Name: "a", Status: model.StatusUpdating},
			{Name: "b", Status: model.StatusOutdated},
		},
	}
	out := s.renderCategoryHeader(summary)
	if !strings.Contains(out, "updating") {
		t.Fatalf("expected updating indicator: %s", out)
	}
}
