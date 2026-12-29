package cli

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/lgldsilva/updash/internal/model"
	"github.com/lgldsilva/updash/internal/updater"
)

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

// The report of a host without holds must not change for strict consumers.
func TestCheckJSON_WithoutHoldsIsUnchanged(t *testing.T) {
	curl := &model.Item{Name: "curl", Category: model.CatApt, CurrentVer: "1", AvailableVer: "2", Status: model.StatusOutdated}
	raw, err := json.Marshal(BuildCheckReport(heldSummary(curl), nil))
	const want = `{"outdated":1,"cleanable":0,"errors":0,"unverified":0,"info":0,` +
		`"updates":[{"name":"curl","category":"apt","current":"1","available":"2","status":"outdated"}],"cleanup":[],` +
		`"sources":[{"category":"apt","label":"apt","outdated":1,"total":1,"kind":"update","errors":0,"unverified":0,"info":0}]}`
	if err != nil || string(raw) != want {
		t.Fatalf("report changed (%v)\n got %s\nwant %s", err, raw, want)
	}
}
