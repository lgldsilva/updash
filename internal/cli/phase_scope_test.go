package cli

import (
	"context"
	"strings"
	"testing"

	"github.com/lgldsilva/updash/internal/cleaner"
	"github.com/lgldsilva/updash/internal/model"
	"github.com/lgldsilva/updash/internal/scanner"
)

// stubSelection records every scoped scan the commands run and replies with
// reply. It is the only scan hook these tests need: each phase must go through
// runSelection, so an unscoped scan cannot slip past them.
func stubSelection(reply func(scanner.Selection) []*model.SourceSummary) *[]scanner.Selection {
	var calls []scanner.Selection
	runSelection = func(_ context.Context, _ model.PlatformInfo, sel scanner.Selection) []*model.SourceSummary {
		calls = append(calls, sel)
		return reply(sel)
	}
	return &calls
}

// scopedFake adapts a legacy "all sources" stub to the scoped hook. The stub
// sees includeCleanup for every scope except update, as the unscoped scan did.
func scopedFake(fn func(context.Context, model.PlatformInfo, bool) []*model.SourceSummary) {
	runSelection = func(ctx context.Context, plat model.PlatformInfo, sel scanner.Selection) []*model.SourceSummary {
		return fn(ctx, plat, sel.Scope() != scanner.ScopeUpdate)
	}
}

func scopesOf(calls []scanner.Selection) []scanner.Scope {
	out := make([]scanner.Scope, 0, len(calls))
	for _, c := range calls {
		out = append(out, c.Scope())
	}
	return out
}

func linuxWithDocker() model.PlatformInfo {
	return model.PlatformInfo{OS: "linux", Distro: "ubuntu", HasDocker: true}
}

func TestPhasesScanOnlyTheirOwnScope(t *testing.T) {
	restoreHooks(t)
	detectPlatform = linuxWithDocker
	calls := stubSelection(func(scanner.Selection) []*model.SourceSummary { return nil })

	captureStdout(t, func() {
		_ = RunCheck(context.Background(), Config{})
		_, _, _ = RunUpdate(context.Background(), Config{})
		_, _, _ = RunClean(context.Background(), Config{})
	})

	want := []scanner.Scope{scanner.ScopeCheck, scanner.ScopeUpdate, scanner.ScopeClean}
	if got := scopesOf(*calls); !equalScopes(got, want) {
		t.Fatalf("scans=%v, want %v", got, want)
	}
}

func TestRunAllFirstScanExcludesCleanupSources(t *testing.T) {
	restoreHooks(t)
	detectPlatform = linuxWithDocker
	calls := stubSelection(func(scanner.Selection) []*model.SourceSummary { return nil })

	captureStdout(t, func() {
		if err := RunAll(context.Background(), Config{}); err != nil {
			t.Fatal(err)
		}
	})

	want := []scanner.Scope{scanner.ScopeUpdate, scanner.ScopeClean}
	if got := scopesOf(*calls); !equalScopes(got, want) {
		t.Fatalf("--all scans=%v, want update then clean %v", got, want)
	}
}

func TestRunAllEmptyPhaseIsSkippedNotFullScan(t *testing.T) {
	restoreHooks(t)
	detectPlatform = linuxWithDocker
	calls := stubSelection(func(scanner.Selection) []*model.SourceSummary { return nil })

	captureStdout(t, func() {
		if err := RunAll(context.Background(), Config{Only: "docker-clean"}); err != nil {
			t.Fatal(err)
		}
	})

	if len(*calls) != 1 {
		t.Fatalf("scans=%d, want only the clean phase (update has no docker-clean source)", len(*calls))
	}
	got := (*calls)[0]
	if got.Scope() != scanner.ScopeClean || got.Only() != "docker-clean" {
		t.Fatalf("scan scope=%s only=%q, want clean/docker-clean", got.Scope(), got.Only())
	}
}

func TestOnlyInvalidForModeExits2WithoutScanning(t *testing.T) {
	restoreHooks(t)
	detectPlatform = linuxWithDocker
	cases := map[string]func() error{
		"update with cleanup-only source": func() error {
			_, _, err := RunUpdate(context.Background(), Config{Only: "docker-clean"})
			return err
		},
		"clean with unknown name": func() error {
			_, _, err := RunClean(context.Background(), Config{Only: "not-a-source"})
			return err
		},
		"check with blank spaces": func() error { return RunCheck(context.Background(), Config{Only: "   "}) },
		"all with blank spaces": func() error {
			return RunAll(context.Background(), Config{Only: "  \t "})
		},
	}
	for name, run := range cases {
		calls := stubSelection(func(scanner.Selection) []*model.SourceSummary { return nil })
		var err error
		captureStdout(t, func() { err = run() })
		if ExitCode(err) != 2 {
			t.Errorf("%s: exit=%d err=%v, want 2", name, ExitCode(err), err)
		}
		if len(*calls) != 0 {
			t.Errorf("%s: scanned %d phase(s) before rejecting --only", name, len(*calls))
		}
	}
}

func TestSkipPasswordOmitsSudoItemsWithoutPrivilegedCall(t *testing.T) {
	restoreHooks(t)
	detectPlatform = func() model.PlatformInfo { return model.PlatformInfo{OS: "linux", Distro: "ubuntu"} }
	stubCleanSummary := func() []*model.SourceSummary {
		return []*model.SourceSummary{{Category: model.CatCache, Label: "Caches", Items: []*model.Item{
			{Name: "apt-cache", Category: model.CatCache, Status: model.StatusCleanCandidate},
			{Name: "npm-cache", Category: model.CatCache, Status: model.StatusCleanCandidate},
		}}}
	}
	stubSelection(func(scanner.Selection) []*model.SourceSummary { return stubCleanSummary() })
	canElevateNP = func(context.Context) bool { return false }
	var cleaned []string
	cleanOneFn = func(_ context.Context, it *model.Item, _ cleaner.Options) *cleaner.Result {
		cleaned = append(cleaned, it.Name)
		return &cleaner.Result{Item: it, Success: true}
	}

	out := captureStdout(t, func() {
		if _, _, err := RunClean(context.Background(), Config{SkipPassword: true}); err != nil {
			t.Fatalf("exit must be unchanged (nil), got %v", err)
		}
	})
	if !strings.Contains(out, "⊘ apt-cache: needs sudo — skipped (--skip-password)") {
		t.Fatalf("missing skip warning:\n%s", out)
	}
	if strings.Join(cleaned, ",") != "npm-cache" {
		t.Fatalf("cleaned=%v, want only npm-cache", cleaned)
	}

	dry := captureStdout(t, func() {
		_, _, _ = RunClean(context.Background(), Config{SkipPassword: true, DryRun: true})
	})
	if strings.Contains(dry, "• apt-cache") || !strings.Contains(dry, "⊘ apt-cache: needs sudo — skipped (--skip-password)") {
		t.Fatalf("dry-run must omit the sudo item and warn:\n%s", dry)
	}
}

// Regression: when --skip-password omits every item, both --clean and --all
// said "Nothing to clean" / "Everything is up to date", which is false. The
// output must count the omitted items; the exit code stays 0.
func TestSkipPasswordAllOmittedIsNotReportedAsClean(t *testing.T) {
	restoreHooks(t)
	detectPlatform = func() model.PlatformInfo { return model.PlatformInfo{OS: "linux", Distro: "ubuntu"} }
	stubSelection(func(scanner.Selection) []*model.SourceSummary {
		return []*model.SourceSummary{{Category: model.CatCache, Label: "Caches", Items: []*model.Item{
			{Name: "apt-cache", Category: model.CatCache, Status: model.StatusCleanCandidate},
		}}}
	})
	canElevateNP = func(context.Context) bool { return false }
	cleanOneFn = func(_ context.Context, it *model.Item, _ cleaner.Options) *cleaner.Result {
		t.Errorf("no item may run: %s", it.Name)
		return &cleaner.Result{Item: it, Success: true}
	}

	var cleanErr error
	clean := captureStdout(t, func() {
		_, _, cleanErr = RunClean(context.Background(), Config{SkipPassword: true})
	})
	if cleanErr != nil {
		t.Fatalf("exit must stay 0, got %v", cleanErr)
	}
	if strings.Contains(clean, "Nothing to clean") || !strings.Contains(clean, "1 item(s) omitted") {
		t.Fatalf("--clean must count the omitted sudo item:\n%s", clean)
	}

	var allErr error
	all := captureStdout(t, func() {
		allErr = RunAll(context.Background(), Config{SkipPassword: true})
	})
	if allErr != nil {
		t.Fatalf("--all exit must stay 0, got %v", allErr)
	}
	if strings.Contains(all, "Everything is up to date") || !strings.Contains(all, "1 item(s) omitted") {
		t.Fatalf("--all must count the omitted sudo item:\n%s", all)
	}
}

func TestCleanOutputShowsPathsDetailsAndPreserved(t *testing.T) {
	restoreHooks(t)
	detectPlatform = func() model.PlatformInfo { return model.PlatformInfo{OS: "linux", Distro: "ubuntu"} }
	candidate := &model.Item{
		Name: "java-17", Category: model.CatSDKClean, Status: model.StatusCleanCandidate,
		Paths:     []string{"/home/u/.sdkman/candidates/java/17"},
		Details:   []string{"temurin-17-detail"},
		Preserved: []model.Preserved{{Path: "/home/u/.sdkman/candidates/java/21", Reason: "current default"}},
	}
	kept := &model.Item{
		Name: "java-21", Category: model.CatSDKClean, Status: model.StatusOK,
		Preserved: []model.Preserved{{Path: "/keep/project-x", Reason: "in use by project-x"}},
	}
	stubSelection(func(scanner.Selection) []*model.SourceSummary {
		return []*model.SourceSummary{{Category: model.CatSDKMAN, Label: "SDKMAN", Items: []*model.Item{candidate, kept}}}
	})
	cleanOneFn = func(_ context.Context, it *model.Item, _ cleaner.Options) *cleaner.Result {
		return &cleaner.Result{Item: it, Success: true}
	}
	want := []string{
		"remove /home/u/.sdkman/candidates/java/17",
		"temurin-17-detail",
		"/home/u/.sdkman/candidates/java/21",
		"current default",
		"/keep/project-x",
		"in use by project-x",
	}

	for _, dry := range []bool{true, false} {
		out := captureStdout(t, func() {
			if _, _, err := RunClean(context.Background(), Config{DryRun: dry}); err != nil {
				t.Fatal(err)
			}
		})
		for _, w := range want {
			if !strings.Contains(out, w) {
				t.Errorf("dryRun=%v: output lacks %q:\n%s", dry, w, out)
			}
		}
	}
}

func equalScopes(a, b []scanner.Scope) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestCleanAliasDockerKeepsDockerCleanItems(t *testing.T) {
	restoreHooks(t)
	detectPlatform = linuxWithDocker
	stubSelection(func(scanner.Selection) []*model.SourceSummary {
		return []*model.SourceSummary{{Category: model.CatDockerClean, Label: "Docker", Items: []*model.Item{
			{Name: "docker-prune", Category: model.CatDockerClean, Status: model.StatusCleanCandidate},
		}}}
	})
	out := captureStdout(t, func() {
		if _, _, err := RunClean(context.Background(), Config{Only: "docker", DryRun: true}); err != nil {
			t.Fatal(err)
		}
	})
	if !strings.Contains(out, "• docker-prune") {
		t.Fatalf("--only docker must keep the docker-clean candidates:\n%s", out)
	}
}
