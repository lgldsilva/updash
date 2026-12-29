package cli

import (
	"context"
	"encoding/json"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/lgldsilva/updash/internal/model"
	"github.com/lgldsilva/updash/internal/scanner"
	"github.com/lgldsilva/updash/internal/updater"
)

// installHoldApt wires the real apt source, planner and executor to fixture
// binaries that are the whole PATH. apt-get behaves like the real one about
// holds: naming a package held with apt-mark fails the whole -y batch.
func installHoldApt(t *testing.T, native string) (calls string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("apt fixtures are shell scripts")
	}
	restoreHooks(t)
	fakeScan(nil, nil)
	withRealUpdater(t)
	canElevateNP = func(context.Context) bool { return true }
	dir := t.TempDir()
	calls = filepath.Join(dir, "calls")
	done := filepath.Join(dir, "done")
	writeScript(t, filepath.Join(dir, "apt"), "#!/bin/sh\necho Listing...\n"+
		"[ -f "+shQuote(done)+" ] || echo 'curl/stable 8.2 amd64 [upgradable from: 8.1]'\n"+
		"echo 'nvidia-driver/stable 580 amd64 [upgradable from: 570]'\n")
	writeScript(t, filepath.Join(dir, "apt-mark"), "#!/bin/sh\necho "+shQuote(native)+"\n")
	writeScript(t, filepath.Join(dir, "apt-get"), "#!/bin/sh\nif [ \"$1\" = -s ]; then echo 'Inst curl [8.1] (8.2 stable [amd64])'; fi\n")
	writeScript(t, filepath.Join(dir, "sudo"), "#!/bin/sh\nprintf '%s\\n' \"$*\" >> "+shQuote(calls)+"\n"+
		"case \"$*\" in\n*install*nvidia-driver*) echo 'E: Held packages were changed and -y was used without --allow-change-held-packages.' >&2; exit 100 ;;\n"+
		"*install*) : > "+shQuote(done)+" ;;\nesac\n")
	dropInheritedUpdateEnv(t)
	t.Setenv("PATH", dir)
	scopedFake(func(ctx context.Context, plat model.PlatformInfo, _ bool) []*model.SourceSummary {
		return []*model.SourceSummary{scanner.ScanSource(ctx, &scanner.AptSource{}, plat)}
	})
	return calls
}

func TestRunUpdate_HeldAptPackageDoesNotBreakOrJoinTheBatch(t *testing.T) {
	for _, tc := range []struct{ name, native, env, reason string }{
		{"apt-mark hold", "nvidia-driver", "", "apt-mark hold"},
		{"UPDASH_HOLD", "", "apt:nvidia-*", "UPDASH_HOLD apt:nvidia-*"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := installHoldApt(t, tc.native)
			t.Setenv("UPDASH_HOLD", tc.env)
			var ok, fail int
			var err error
			out := captureStdout(t, func() { ok, fail, err = RunUpdate(context.Background(), Config{Strict: true}) })
			if err != nil || ok != 1 || fail != 0 {
				t.Fatalf("ok=%d fail=%d err=%v\n%s", ok, fail, err, out)
			}
			if got := readLines(t, calls); !containsLine(got, "apt-get install --only-upgrade -y curl") || strings.Contains(strings.Join(got, "\n"), "nvidia") {
				t.Fatalf("commands: %v", got)
			}
			for _, want := range []string{"1 item(s) held", "nvidia-driver  570 → 580", "(held: " + tc.reason + ")", "nothing else is outdated (1 held)"} {
				if !strings.Contains(out, want) {
					t.Errorf("missing %q in:\n%s", want, out)
				}
			}
			for _, unwanted := range []string{"still outdated", "not attempted", "✘"} {
				if strings.Contains(out, unwanted) {
					t.Errorf("held item reported as %q:\n%s", unwanted, out)
				}
			}
		})
	}
}

func heldSummary(items ...*model.Item) []*model.SourceSummary {
	s := &model.SourceSummary{Category: model.CatApt, Label: "apt", Icon: "🐧", Items: items, Total: len(items)}
	for _, it := range items {
		switch it.Status {
		case model.StatusHeld:
			s.Held++
		case model.StatusOutdated:
			s.Outdated++
		}
	}
	return []*model.SourceSummary{s}
}

func nvidiaHeld() *model.Item {
	return &model.Item{Name: "nvidia-driver", Category: model.CatApt, CurrentVer: "570", AvailableVer: "580", Status: model.StatusHeld, HoldReason: "apt-mark hold"}
}

func TestRunUpdate_OnlyHeldItems(t *testing.T) {
	restoreHooks(t)
	fakeScan(heldSummary(nvidiaHeld()), nil)
	out := captureStdout(t, func() {
		if _, _, err := RunUpdate(context.Background(), Config{Strict: true}); err != nil {
			t.Fatal(err)
		}
	})
	if !strings.Contains(out, "✓ Nothing else to update") || !strings.Contains(out, "nvidia-driver") {
		t.Fatalf("output:\n%s", out)
	}
	out = captureStdout(t, func() {
		if err := RunAll(context.Background(), Config{}); err != nil {
			t.Fatal(err)
		}
	})
	if strings.Contains(out, "Everything is up to date") {
		t.Fatalf("a held update is not up to date:\n%s", out)
	}
}

func TestCheck_ShowsHeldItems(t *testing.T) {
	curl := &model.Item{Name: "curl", Category: model.CatApt, CurrentVer: "1", AvailableVer: "2", Status: model.StatusOutdated}
	agent := &model.SourceSummary{Category: model.CatAgent, Label: "AI Agents", Items: []*model.Item{
		{Name: "Agy", Category: model.CatAgent, Status: model.StatusHeld, HoldReason: "UPDASH_HOLD agent:Agy"}}}
	for _, tc := range []struct {
		name    string
		updates []*model.SourceSummary
		want    []string
	}{
		{"alone", heldSummary(nvidiaHeld()), []string{"apt: 1 held", "nvidia-driver  570 → 580  (held: apt-mark hold)", "Nothing to update — 1 held"}},
		{"with outdated", heldSummary(curl, nvidiaHeld()), []string{"apt: 1 outdated", "⏸ nvidia-driver", "1 outdated · 1 held"}},
		{"agent", []*model.SourceSummary{agent}, []string{"Agy  ? → unknown  (held: UPDASH_HOLD agent:Agy)"}},
	} {
		out := captureStdout(t, func() { PrintCheck(tc.updates, nil) })
		for _, want := range tc.want {
			if !strings.Contains(out, want) {
				t.Errorf("%s: missing %q in:\n%s", tc.name, want, out)
			}
		}
		if strings.Contains(out, "Everything is up to date") {
			t.Errorf("%s: false all-clear:\n%s", tc.name, out)
		}
	}
}

func TestCheckJSON_HeldPackages(t *testing.T) {
	rep := BuildCheckReport(heldSummary(nvidiaHeld()), nil)
	if rep.Held != 1 || rep.Outdated != 0 || len(rep.Updates) != 0 || rep.Sources[0].Held != 1 || rep.Errors+rep.Unverified+rep.Info != 0 {
		t.Fatalf("report=%+v", rep)
	}
	if code := ExitCodeForReport(Config{Strict: true}, rep); code != 0 {
		t.Fatalf("a held package must not fail --strict: %d", code)
	}
	raw, err := json.Marshal(rep.HeldPackages[0])
	if err != nil || string(raw) != `{"name":"nvidia-driver","category":"apt","current":"570","available":"580","status":"held","hold_reason":"apt-mark hold"}` {
		t.Fatalf("%s %v", raw, err)
	}
}

func TestInvalidHoldStopsBeforeAnyScan(t *testing.T) {
	restoreHooks(t) // runSelection panics when reached
	t.Setenv("UPDASH_HOLD", "aptt:nvidia-*")
	ctx := context.Background()
	_, _, updateErr := RunUpdate(ctx, Config{})
	for name, err := range map[string]error{"check": RunCheck(ctx, Config{}), "update": updateErr, "all": RunAll(ctx, Config{})} {
		if ExitCode(err) != 2 || !strings.Contains(err.Error(), `unknown update category "aptt"`) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestVerifyReport_HoldBlockedIsNotAFailure(t *testing.T) {
	app := &model.Item{Name: "app", Category: model.CatApt, CurrentVer: "1", AvailableVer: "2", Status: model.StatusOutdated}
	blocked := &updater.Result{Item: app, Error: "⊘ held: would also change nvidia-driver"}
	var stats verifyStats
	out := captureStdout(t, func() {
		stats = PrintVerifyReport(heldSummary(app, nvidiaHeld()), []*updater.Result{blocked}, 0, 0, 1)
	})
	if strings.Contains(out, "→ ") {
		t.Fatalf("must not suggest the command that breaks the hold:\n%s", out)
	}
	if stats.failed != 0 || stats.remaining != 1 || shouldFailExit(Config{}, stats) {
		t.Fatalf("stats=%+v", stats)
	}
	if !strings.Contains(out, "Not updated to protect a held package") || !strings.Contains(out, "app — held: would also change nvidia-driver") {
		t.Fatalf("output:\n%s", out)
	}
}
