package cli

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/lgldsilva/updash/internal/cleaner"
	"github.com/lgldsilva/updash/internal/elevate"
	"github.com/lgldsilva/updash/internal/model"
	"github.com/lgldsilva/updash/internal/updater"
)

func restoreHooks(t *testing.T) {
	t.Helper()
	od, oc, ou, opb, epb, enpm, oe, on, opm, of, oi := detectPlatform, cleanOneFn, updateCategory, prepareUpdateBatch, executePreparedBatch, executeNpmSkippingElevated, canElevateNP, nativeMacAvail, promptMacSess, formatBytesFn, stdinIsTTYFn
	opu, osel, orb := planUpdateCommands, runSelection, readRebootStatus
	t.Cleanup(func() {
		planUpdateCommands, runSelection, readRebootStatus = opu, osel, orb
		detectPlatform, cleanOneFn, updateCategory, prepareUpdateBatch, executePreparedBatch = od, oc, ou, opb, epb
		executeNpmSkippingElevated = enpm
		canElevateNP, nativeMacAvail, promptMacSess = oe, on, opm
		formatBytesFn, stdinIsTTYFn = of, oi
	})
}

func fakeScan(updates, cleanup []*model.SourceSummary) {
	scopedFake(func(ctx context.Context, plat model.PlatformInfo, withCleanup bool) []*model.SourceSummary {
		var all []*model.SourceSummary
		all = append(all, updates...)
		if withCleanup {
			all = append(all, cleanup...)
		}
		return all
	})
	executePreparedBatch = func(ctx context.Context, batch *updater.PreparedUpdateBatch, opts updater.Options) []*updater.Result {
		return updateCategory(ctx, batch.Category(), batch.Items(), opts)
	}
	detectPlatform = func() model.PlatformInfo { return model.PlatformInfo{OS: "linux", Distro: "ubuntu"} }
}

func TestRunCheck(t *testing.T) {
	restoreHooks(t)
	fakeScan([]*model.SourceSummary{
		{Category: model.CatBrew, Icon: "🍺", Label: "Brew", Outdated: 0, Items: nil},
	}, nil)
	out := captureStdout(t, func() {
		if err := RunCheck(context.Background(), Config{}); err != nil {
			t.Fatal(err)
		}
	})
	if !strings.Contains(out, "Scanning") {
		t.Fatalf("%q", out)
	}
}

func TestRunCheck_JSON(t *testing.T) {
	restoreHooks(t)
	fakeScan([]*model.SourceSummary{
		{
			Category: model.CatBrew, Label: "Brew", Total: 1,
			Items: []*model.Item{
				{Name: "git", Category: model.CatBrew, Status: model.StatusOutdated, CurrentVer: "1", AvailableVer: "2"},
			},
		},
	}, nil)
	out := captureStdout(t, func() {
		if err := RunCheck(context.Background(), Config{JSON: true}); err != nil {
			t.Fatal(err)
		}
	})
	if !strings.Contains(out, `"outdated": 1`) && !strings.Contains(out, `"outdated":1`) {
		// pretty indent uses space after colon
		if !strings.Contains(out, "outdated") || !strings.Contains(out, "git") {
			t.Fatalf("json out=%s", out)
		}
	}
	// strict should fail with remaining
	fakeScan([]*model.SourceSummary{
		{
			Category: model.CatBrew, Label: "Brew",
			Items: []*model.Item{{Name: "git", Status: model.StatusOutdated, Category: model.CatBrew}},
		},
	}, nil)
	err := RunCheck(context.Background(), Config{JSON: true, Strict: true})
	if err == nil {
		t.Fatal("strict JSON should error when outdated")
	}
}

func TestRunUpdate_emptyAndDryRun(t *testing.T) {
	restoreHooks(t)
	// Nothing outdated
	fakeScan([]*model.SourceSummary{
		{Category: model.CatBrew, Label: "Brew", Items: []*model.Item{{Name: "ok", Status: model.StatusOK}}},
	}, nil)
	out := captureStdout(t, func() {
		ok, fail, err := RunUpdate(context.Background(), Config{})
		if err != nil || ok != 0 || fail != 0 {
			t.Fatalf("ok=%d fail=%d err=%v", ok, fail, err)
		}
	})
	if !strings.Contains(out, "Nothing to update") {
		t.Fatalf("%q", out)
	}

	// Dry-run with outdated
	item := &model.Item{Name: "git", Status: model.StatusOutdated, Category: model.CatBrew}
	fakeScan([]*model.SourceSummary{
		{Category: model.CatBrew, Label: "Brew", Items: []*model.Item{item}},
	}, nil)
	out = captureStdout(t, func() {
		ok, fail, err := RunUpdate(context.Background(), Config{DryRun: true})
		if err != nil || ok != 0 || fail != 0 {
			t.Fatalf("ok=%d fail=%d err=%v", ok, fail, err)
		}
	})
	if !strings.Contains(out, "dry-run") || !strings.Contains(out, "git") {
		t.Fatalf("%q", out)
	}
}

func TestRunUpdate_InfoOnlyUsesTruthfulNoopWording(t *testing.T) {
	restoreHooks(t)
	fakeScan([]*model.SourceSummary{{Category: model.CatBun, Items: []*model.Item{{Name: "typescript", Category: model.CatBun, Status: model.StatusInfo}}}}, nil)
	out := captureStdout(t, func() { _, _, _ = RunUpdate(t.Context(), Config{}) })
	if strings.Contains(out, "✓ Nothing to update") || !strings.Contains(out, "not affirmatively verified") {
		t.Fatalf("output=%q", out)
	}
}

func TestRunUpdate_DryRunSkipsInconclusiveAndPlansTheRest(t *testing.T) {
	restoreHooks(t)
	item := &model.Item{Name: "eslint", Category: model.CatPnpm, Status: model.StatusOutdated}
	fakeScan([]*model.SourceSummary{
		{Category: model.CatPnpm, Label: "pnpm", Items: []*model.Item{item}},
		{Category: model.CatNpm, Label: "npm", Items: []*model.Item{{Name: "npm", Category: model.CatNpm, Status: model.StatusError}}},
	}, nil)
	updateCategory = func(context.Context, model.Category, []*model.Item, updater.Options) []*updater.Result {
		t.Fatal("dry-run must not execute updates")
		return nil
	}
	out := captureStdout(t, func() {
		_, _, err := RunUpdate(t.Context(), Config{DryRun: true})
		if ExitCode(err) != 2 {
			t.Fatalf("ExitCode(%v) = %d, want 2", err, ExitCode(err))
		}
	})
	if !strings.Contains(out, "skipped") || !strings.Contains(out, "npm") {
		t.Fatalf("dry-run must name the skipped problem:\n%s", out)
	}
	if !strings.Contains(out, "eslint") {
		t.Fatalf("conclusive plan missing:\n%s", out)
	}
}

func TestRunUpdate_withBatches(t *testing.T) {
	restoreHooks(t)
	item := &model.Item{Name: "ripgrep", Status: model.StatusOutdated, Category: model.CatBrew}
	sum := &model.SourceSummary{Category: model.CatBrew, Icon: "🍺", Label: "Brew", Items: []*model.Item{item}}
	fakeScan([]*model.SourceSummary{sum}, nil)
	// After update, verify scan shows clean
	call := 0
	scopedFake(func(ctx context.Context, plat model.PlatformInfo, withCleanup bool) []*model.SourceSummary {
		call++
		if call == 1 {
			return []*model.SourceSummary{sum}
		}
		return []*model.SourceSummary{{
			Category: model.CatBrew, Items: []*model.Item{{Name: "ripgrep", Status: model.StatusOK, Category: model.CatBrew}},
		}}
	})
	updateCategory = func(ctx context.Context, cat model.Category, items []*model.Item, opts updater.Options) []*updater.Result {
		return []*updater.Result{{Item: items[0], Success: true}}
	}
	executePreparedBatch = func(ctx context.Context, batch *updater.PreparedUpdateBatch, opts updater.Options) []*updater.Result {
		return updateCategory(ctx, batch.Category(), batch.Items(), opts)
	}
	executePreparedBatch = func(ctx context.Context, batch *updater.PreparedUpdateBatch, opts updater.Options) []*updater.Result {
		return updateCategory(ctx, batch.Category(), batch.Items(), opts)
	}
	canElevateNP = func(ctx context.Context) bool { return true }

	out := captureStdout(t, func() {
		ok, fail, err := RunUpdate(context.Background(), Config{SkipPassword: true})
		if err != nil || ok != 1 || fail != 0 {
			t.Fatalf("ok=%d fail=%d err=%v", ok, fail, err)
		}
	})
	if !strings.Contains(out, "Updating") {
		t.Fatalf("%q", out)
	}
}

func TestRunUpdate_strictRemaining(t *testing.T) {
	restoreHooks(t)
	// A user-owned explicit prefix keeps planning pure (no host npm probe, no sudo).
	item := &model.Item{Name: "git", Status: model.StatusOutdated, Category: model.CatNpm, Prefix: t.TempDir()}
	sum := &model.SourceSummary{Category: model.CatNpm, Label: "npm", Items: []*model.Item{item}}
	fakeScan([]*model.SourceSummary{sum}, nil)
	updateCategory = func(ctx context.Context, cat model.Category, items []*model.Item, opts updater.Options) []*updater.Result {
		return []*updater.Result{{Item: items[0], Success: false, Error: "nope"}}
	}
	// verify still outdated
	scopedFake(func(ctx context.Context, plat model.PlatformInfo, withCleanup bool) []*model.SourceSummary {
		return []*model.SourceSummary{sum}
	})
	detectPlatform = func() model.PlatformInfo { return model.PlatformInfo{OS: "linux"} }

	captureStdout(t, func() {
		_, fail, err := RunUpdate(context.Background(), Config{Strict: true})
		if err == nil {
			t.Fatal("expected error")
		}
		if fail != 1 {
			t.Fatalf("fail=%d", fail)
		}
	})
}

func TestRunClean_emptyDryRunAndSuccess(t *testing.T) {
	restoreHooks(t)
	fakeScan(nil, []*model.SourceSummary{
		{Category: model.CatCache, Label: "Cache", Items: nil},
	})
	out := captureStdout(t, func() {
		ok, fail, err := RunClean(context.Background(), Config{})
		if err != nil || ok != 0 || fail != 0 {
			t.Fatalf("ok=%d fail=%d err=%v", ok, fail, err)
		}
	})
	if !strings.Contains(out, "Nothing to clean") {
		t.Fatalf("%q", out)
	}

	cleanItem := &model.Item{Name: "npm-cache", Status: model.StatusCleanCandidate, Category: model.CatCache}
	fakeScan(nil, []*model.SourceSummary{
		{Category: model.CatCache, Icon: "🧹", Label: "Cache", Items: []*model.Item{cleanItem}},
	})
	out = captureStdout(t, func() {
		ok, fail, err := RunClean(context.Background(), Config{DryRun: true})
		if err != nil || ok != 0 || fail != 0 {
			t.Fatalf("%v", err)
		}
	})
	if !strings.Contains(out, "dry-run") {
		t.Fatalf("%q", out)
	}

	// Real clean path with mocked cleaner
	fakeScan(nil, []*model.SourceSummary{
		{Category: model.CatCache, Icon: "🧹", Label: "Cache", Items: []*model.Item{cleanItem}},
	})
	cleanOneFn = func(ctx context.Context, item *model.Item, opts cleaner.Options) *cleaner.Result {
		return &cleaner.Result{Item: item, Success: true, BytesFreed: 1024}
	}
	formatBytesFn = func(n int64) string { return "1KB" }
	canElevateNP = func(ctx context.Context) bool { return false }

	out = captureStdout(t, func() {
		ok, fail, err := RunClean(context.Background(), Config{})
		if err != nil || ok != 1 || fail != 0 {
			t.Fatalf("ok=%d fail=%d err=%v", ok, fail, err)
		}
	})
	if !strings.Contains(out, "freed") {
		t.Fatalf("%q", out)
	}
}

func TestRunClean_InfoOnlyUsesTruthfulNoopWording(t *testing.T) {
	restoreHooks(t)
	fakeScan(nil, []*model.SourceSummary{{Category: model.CatCache, Items: []*model.Item{{Name: "cache", Category: model.CatCache, Status: model.StatusInfo}}}})
	out := captureStdout(t, func() { _, _, _ = RunClean(t.Context(), Config{}) })
	if strings.Contains(out, "✓ Nothing to clean") || !strings.Contains(out, "not affirmatively verified") {
		t.Fatalf("output=%q", out)
	}
}

func TestRunClean_DryRunWarnsOnInconclusiveScan(t *testing.T) {
	restoreHooks(t)
	clean := &model.Item{Name: "cache", Category: model.CatCache, Status: model.StatusCleanCandidate}
	// The unverified probe is a cleanup source: clean never consults update sources.
	fakeScan(nil, []*model.SourceSummary{
		{Category: model.CatCache, Label: "caches", Items: []*model.Item{{Name: "probe", Category: model.CatCache, Status: model.StatusUnverified}}},
		{Category: model.CatCache, Items: []*model.Item{clean}},
	})
	cleanOneFn = func(context.Context, *model.Item, cleaner.Options) *cleaner.Result {
		t.Fatal("dry-run must not execute cleanup")
		return nil
	}
	out := captureStdout(t, func() {
		_, _, err := RunClean(t.Context(), Config{DryRun: true})
		if ExitCode(err) != 2 {
			t.Fatalf("ExitCode(%v) = %d, want 2", err, ExitCode(err))
		}
	})
	if !strings.Contains(out, "skipped") || !strings.Contains(out, "would clean") {
		t.Fatalf("dry-run must warn about the skipped source and still print the plan:\n%s", out)
	}
}

func TestRunClean_fail(t *testing.T) {
	restoreHooks(t)
	cleanItem := &model.Item{Name: "x", Status: model.StatusCleanCandidate, Category: model.CatCache}
	fakeScan(nil, []*model.SourceSummary{
		{Category: model.CatCache, Label: "Cache", Items: []*model.Item{cleanItem}},
	})
	cleanOneFn = func(ctx context.Context, item *model.Item, opts cleaner.Options) *cleaner.Result {
		return &cleaner.Result{Item: item, Success: false, Error: ""}
	}
	captureStdout(t, func() {
		_, fail, err := RunClean(context.Background(), Config{})
		if err == nil || fail != 1 {
			t.Fatalf("fail=%d err=%v", fail, err)
		}
	})
}

func TestRunAll(t *testing.T) {
	restoreHooks(t)
	// Nothing to do
	fakeScan(nil, nil)
	out := captureStdout(t, func() {
		if err := RunAll(context.Background(), Config{}); err != nil {
			t.Fatal(err)
		}
	})
	if !strings.Contains(out, "up to date and clean") && !strings.Contains(out, "Nothing") {
		t.Fatalf("%q", out)
	}
}

func TestRunOneClean_successPaths(t *testing.T) {
	restoreHooks(t)
	cleanOneFn = func(ctx context.Context, item *model.Item, opts cleaner.Options) *cleaner.Result {
		return &cleaner.Result{Item: item, Success: true, BytesFreed: 0}
	}
	out := captureStdout(t, func() {
		ok, fail, freed := runOneClean(context.Background(), &model.Item{Name: "a"}, cleaner.Options{})
		if ok != 1 || fail != 0 || freed != 0 {
			t.Fatalf("ok=%d fail=%d freed=%d", ok, fail, freed)
		}
	})
	if !strings.Contains(out, "nothing to remove") {
		t.Fatalf("%q", out)
	}

	cleanOneFn = func(ctx context.Context, item *model.Item, opts cleaner.Options) *cleaner.Result {
		return &cleaner.Result{Item: item, Success: true, BytesFreed: 2048}
	}
	formatBytesFn = func(n int64) string { return "2KB" }
	out = captureStdout(t, func() {
		ok, _, freed := runOneClean(context.Background(), &model.Item{Name: "b"}, cleaner.Options{})
		if ok != 1 || freed != 2048 {
			t.Fatalf("ok=%d freed=%d", ok, freed)
		}
	})
	if !strings.Contains(out, "2KB") {
		t.Fatalf("%q", out)
	}
}

func readyPasswordlessSession() *elevate.Session {
	s := elevate.NewSession()
	s.SetPasswordless()
	return s
}

func TestRunNativeElevatedItems(t *testing.T) {
	restoreHooks(t)
	var sess *elevate.Session
	items := []*model.Item{
		{Name: "microsoft-office", Category: model.CatBrew},
		{Name: "app", Category: model.CatMAS},
	}
	stdinIsTTYFn = func() bool { return false }

	// cancelled
	promptMacSess = func(context.Context, string) (*elevate.Session, error) {
		return nil, elevate.ErrDialogCancelled
	}
	res := runNativeElevatedItems(context.Background(), model.PlatformInfo{OS: "darwin"}, items, updater.Options{}, Config{}, &sess)
	if len(res) != 2 || !strings.Contains(res[0].Error, "⊘") {
		t.Fatalf("%+v", res)
	}

	// other error
	promptMacSess = func(context.Context, string) (*elevate.Session, error) {
		return nil, errors.New("boom")
	}
	res = runNativeElevatedItems(context.Background(), model.PlatformInfo{OS: "darwin"}, items, updater.Options{}, Config{}, &sess)
	if len(res) != 2 || res[0].Error != "boom" {
		t.Fatalf("%+v", res)
	}

	// success keeps the prompted session (not a fresh passwordless one)
	prompted := readyPasswordlessSession()
	promptMacSess = func(context.Context, string) (*elevate.Session, error) {
		return prompted, nil
	}
	updateCategory = func(ctx context.Context, cat model.Category, items []*model.Item, opts updater.Options) []*updater.Result {
		out := make([]*updater.Result, len(items))
		for i, it := range items {
			out[i] = &updater.Result{Item: it, Success: true}
		}
		return out
	}
	stdinIsTTYFn = func() bool { return true }
	sess = nil
	out := captureStdout(t, func() {
		res = runNativeElevatedItems(context.Background(), model.PlatformInfo{OS: "darwin"}, items, updater.Options{}, Config{}, &sess)
	})
	if len(res) != 2 || !res[0].Success || sess != prompted {
		t.Fatalf("res=%+v sess=%v", res, sess)
	}
	if !strings.Contains(out, "password once") {
		t.Fatalf("stdout=%q", out)
	}
}

func TestRunNativeElevatedItems_passwordlessSkipsDialog(t *testing.T) {
	restoreHooks(t)
	called := false
	promptMacSess = func(context.Context, string) (*elevate.Session, error) {
		called = true
		return nil, errors.New("dialog should not open")
	}
	updateCategory = func(ctx context.Context, cat model.Category, items []*model.Item, opts updater.Options) []*updater.Result {
		return []*updater.Result{{Item: items[0], Success: true}}
	}
	sess := readyPasswordlessSession()
	items := []*model.Item{{Name: "microsoft-office", Category: model.CatBrew}}
	res := runNativeElevatedItems(context.Background(), model.PlatformInfo{OS: "darwin"}, items, updater.Options{}, Config{}, &sess)
	if called {
		t.Fatal("NOPASSWD session must not open the password dialog")
	}
	if len(res) != 1 || !res[0].Success || sess == nil || !sess.Ready() {
		t.Fatalf("res=%+v sess=%v", res, sess)
	}
}

func TestRunNativeUpdateSection_withItems(t *testing.T) {
	restoreHooks(t)
	promptMacSess = func(context.Context, string) (*elevate.Session, error) {
		return nil, elevate.ErrDialogCancelled
	}
	stdinIsTTYFn = func() bool { return true }
	var sess *elevate.Session
	env := updateBatchEnv{
		plat:        model.PlatformInfo{OS: "darwin"},
		cfg:         Config{},
		elevSession: &sess,
	}
	items := []*model.Item{{Name: "app", Category: model.CatMAS}}
	out := captureStdout(t, func() {
		_, _, skipped, _ := runNativeUpdateSection(context.Background(), env, items)
		if skipped != 1 {
			t.Fatalf("skipped=%d", skipped)
		}
	})
	if !strings.Contains(out, "Authorization cancelled") && !strings.Contains(out, "macOS dialog") {
		t.Fatalf("%q", out)
	}
}

func TestPrimeElevationSession_passwordlessAndPrompt(t *testing.T) {
	restoreHooks(t)
	ctx := context.Background()
	var sess *elevate.Session
	items := []*model.Item{{Name: "curl", Category: model.CatApt}}

	canElevateNP = func(context.Context) bool { return true }
	got := primeElevationSession(ctx, model.PlatformInfo{OS: "linux"}, items, Config{}, &sess)
	if elevate.FromContext(got) == nil || sess == nil {
		t.Fatal("expected passwordless session")
	}

	// darwin native defers to native sheet
	sess = nil
	canElevateNP = func(context.Context) bool { return false }
	nativeMacAvail = func() bool { return true }
	got = primeElevationSession(ctx, model.PlatformInfo{OS: "darwin"}, items, Config{}, &sess)
	if got != ctx {
		t.Fatal("darwin native should defer")
	}

	// prompt errors
	nativeMacAvail = func() bool { return false }
	for _, e := range []error{elevate.ErrDialogCancelled, elevate.ErrDialogUnavailable, errors.New("bad")} {
		promptMacSess = func(ctx context.Context, reason string) (*elevate.Session, error) {
			return nil, e
		}
		got = primeElevationSession(ctx, model.PlatformInfo{OS: "linux"}, items, Config{}, &sess)
		if got != ctx {
			t.Fatalf("err %v should leave ctx", e)
		}
	}

	// prompt success
	s := elevate.NewSession()
	s.SetPasswordless()
	promptMacSess = func(ctx context.Context, reason string) (*elevate.Session, error) {
		return s, nil
	}
	got = primeElevationSession(ctx, model.PlatformInfo{OS: "linux"}, items, Config{}, &sess)
	if elevate.FromContext(got) != s {
		t.Fatal("expected prompted session")
	}
}

func TestRunCategoryUpdateSection_updatePath(t *testing.T) {
	restoreHooks(t)
	updateCategory = func(ctx context.Context, cat model.Category, items []*model.Item, opts updater.Options) []*updater.Result {
		return []*updater.Result{{Item: items[0], Success: true}}
	}
	executePreparedBatch = func(ctx context.Context, batch *updater.PreparedUpdateBatch, opts updater.Options) []*updater.Result {
		return updateCategory(ctx, batch.Category(), batch.Items(), opts)
	}
	var sess *elevate.Session
	items := []*model.Item{{Name: "curl", Category: model.CatApt}}
	batch, err := updater.PrepareUpdateBatch(context.Background(), model.CatApt, items)
	if err != nil {
		t.Fatal(err)
	}
	sess = elevate.NewSession()
	sess.SetPasswordless()
	env := updateBatchEnv{
		plat: model.PlatformInfo{OS: "linux"},
		summaries: []*model.SourceSummary{
			{Category: model.CatApt, Icon: "📦", Label: "apt"},
		},
		prepared:    map[model.Category]*updater.PreparedUpdateBatch{model.CatApt: batch},
		elevSession: &sess,
	}
	out := captureStdout(t, func() {
		ok, _, _, _ := runCategoryUpdateSection(context.Background(), env, model.CatApt, items)
		if ok != 1 {
			t.Fatalf("ok=%d", ok)
		}
	})
	if !strings.Contains(out, "apt") {
		t.Fatalf("%q", out)
	}
}

func TestPrepareCleanElevation_passwordless(t *testing.T) {
	restoreHooks(t)
	canElevateNP = func(context.Context) bool { return true }
	ctx := context.Background()
	got := prepareCleanElevation(ctx, model.PlatformInfo{OS: "linux"}, []*model.Item{
		{Name: "apt-cache", Category: model.CatCache},
	}, false)
	if elevate.FromContext(got) == nil {
		t.Fatal("expected session")
	}
}

func TestShouldUseNativeMacAuth_available(t *testing.T) {
	restoreHooks(t)
	nativeMacAvail = func() bool { return true }
	if !shouldUseNativeMacAuth(model.PlatformInfo{OS: "darwin"}, []*model.Item{
		{Name: "app", Category: model.CatMAS},
	}, Config{}) {
		t.Fatal("expected true")
	}
}

func TestRunUpdateBatches_linux(t *testing.T) {
	restoreHooks(t)
	updateCategory = func(ctx context.Context, cat model.Category, items []*model.Item, opts updater.Options) []*updater.Result {
		return []*updater.Result{{Item: items[0], Success: true}}
	}
	canElevateNP = func(context.Context) bool { return true }
	// Never execute the prepared batch for real: it used to run
	// `npm update -g x` on the host (and, elevated, would run it under sudo).
	executePreparedBatch = func(ctx context.Context, batch *updater.PreparedUpdateBatch, opts updater.Options) []*updater.Result {
		return updateCategory(ctx, batch.Category(), batch.Items(), opts)
	}
	// An explicit system prefix keeps planning pure: no `npm config get prefix`
	// probe against the host (it took ~20s and depended on the local npm).
	batch, err := updater.PrepareUpdateBatch(context.Background(), model.CatNpm, []*model.Item{{Name: "x", Category: model.CatNpm, Prefix: "/usr/local"}})
	if err != nil {
		t.Fatal(err)
	}
	if !updater.PlansRequireElevation(batch.Plans()) {
		t.Fatalf("a /usr prefix must plan an elevated npm update: %+v", batch.Plans())
	}
	out := captureStdout(t, func() {
		ok, _, _, _ := runUpdateBatches(
			context.Background(),
			model.PlatformInfo{OS: "linux"},
			[]*model.SourceSummary{{Category: model.CatNpm, Icon: "n", Label: "npm"}},
			[]*model.Item{{Name: "x", Category: model.CatNpm}},
			map[model.Category]*updater.PreparedUpdateBatch{model.CatNpm: batch},
			updater.Options{},
			Config{},
		)
		if ok != 1 {
			t.Fatalf("ok=%d", ok)
		}
	})
	_ = out
}

func TestDockerZeroByteSuccess(t *testing.T) {
	restoreHooks(t)
	it := &model.Item{Name: "docker containers", Category: model.CatDockerClean}
	cleanOneFn = func(context.Context, *model.Item, cleaner.Options) *cleaner.Result {
		return &cleaner.Result{Item: it, Success: true, Output: "Total reclaimed space: 0B"}
	}
	out := captureStdout(t, func() {
		runOneClean(t.Context(), it, cleaner.Options{})
	})
	if strings.Contains(out, "nothing to remove") || !strings.Contains(out, "completed") {
		t.Fatalf("zero measured bytes cannot prove no removals: %q", out)
	}
}

func TestDockerRemovalSummary(t *testing.T) {
	restoreHooks(t)
	it := &model.Item{Name: "docker containers", Category: model.CatDockerClean}
	for _, success := range []bool{true, false} {
		cleanOneFn = func(context.Context, *model.Item, cleaner.Options) *cleaner.Result {
			return &cleaner.Result{Item: it, Success: success, RemovedContainers: 2, Error: "rm failed"}
		}
		out := captureStdout(t, func() {
			ok, fail, freed := runOneClean(t.Context(), it, cleaner.Options{})
			if (ok == 1) != success || ok+fail != 1 || freed != 0 {
				t.Fatalf("ok=%d fail=%d freed=%d", ok, fail, freed)
			}
		})
		if !strings.Contains(out, "removed 2 containers") || strings.Contains(out, "rm failed") == success {
			t.Fatalf("success=%t: %q", success, out)
		}
	}
}

func TestDockerDisabledPolicyVisible(t *testing.T) {
	const reason = "container prune disabled by UPDASH_DOCKER_SKIP_CONTAINER_PRUNE"
	s := &model.SourceSummary{Category: model.CatDockerClean, Items: []*model.Item{
		{Name: "docker containers", Category: model.CatDockerClean, Status: model.StatusInfo, Log: reason, KeepPolicy: reason},
	}}
	group := []*model.SourceSummary{s}
	for want := 0; want <= 1; want++ {
		rep := BuildCheckReport(nil, group)
		if rep.Cleanable != want || rep.Info != 1 || rep.Unverified != 0 || hasInformational(group) {
			t.Fatalf("unexpected report: %+v", rep)
		}
		out := captureStdout(t, func() {
			_, count, _, _ := printCheckEnhanced(nil, group)
			if count != want {
				t.Fatalf("count=%d want=%d", count, want)
			}
			printKeptNotes(group)
		})
		if strings.Count(out, reason) != 2 || strings.Contains(out, "not affirmatively verified") {
			t.Errorf("missing policy in check or clean: %q", out)
		}
		s.Items = append(s.Items, &model.Item{Name: "docker images", Status: model.StatusCleanCandidate})
	}
}
