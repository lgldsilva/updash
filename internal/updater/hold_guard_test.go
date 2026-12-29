package updater

import (
	"context"
	"fmt"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/lgldsilva/updash/internal/model"
)

// fakeUpdates records the update commands and answers probes by command line.
type fakeUpdates struct {
	ran    []string
	probes map[string]string
	fails  map[string]string
}

func stubUpdates(t *testing.T, f *fakeUpdates) {
	t.Helper()
	prevRun, prevElevated, prevOut := runUpdateCmd, runElevatedUpdateCmd, outputRunner
	t.Cleanup(func() { runUpdateCmd, runElevatedUpdateCmd, outputRunner = prevRun, prevElevated, prevOut })
	answer := func(line string) (string, error) {
		if stderr, ok := f.fails[line]; ok {
			return stderr, &exec.ExitError{Stderr: []byte(stderr)}
		}
		return f.probes[line], nil
	}
	run := func(prefix string) func(context.Context, Options, string, ...string) (string, string, error) {
		return func(_ context.Context, _ Options, name string, args ...string) (string, string, error) {
			line := prefix + strings.Join(append([]string{name}, args...), " ")
			if _, probe := f.probes[line]; !probe {
				f.ran = append(f.ran, line)
			}
			out, err := answer(line)
			return out, "", err
		}
	}
	runUpdateCmd, runElevatedUpdateCmd = run(""), run("sudo ")
	outputRunner = func(_ context.Context, name string, args ...string) ([]byte, error) {
		out, err := answer(strings.Join(append([]string{name}, args...), " "))
		return []byte(out), err
	}
}

func runHeldBatch(t *testing.T, cat model.Category, items ...*model.Item) map[string]*Result {
	t.Helper()
	batch, err := PrepareUpdateBatch(context.Background(), cat, items)
	if err != nil {
		t.Fatal(err)
	}
	byName := make(map[string]*Result)
	for _, r := range ExecutePreparedBatch(context.Background(), batch, SilentOptions()) {
		byName[r.Item.Name] = r
	}
	return byName
}

const aptSim = "apt-get -s install --only-upgrade -y "

func TestAptHold_DependencyDoesNotDragAHeldPackage(t *testing.T) {
	t.Setenv("UPDASH_HOLD", "nvidia-*")
	f := &fakeUpdates{probes: map[string]string{
		aptSim + "app tool": "Inst nvidia-driver [1] (2 x [all])\nInst app [1] (2 x [all])\nInst tool [1] (2 x [all])\n",
		aptSim + "app":      "Inst nvidia-driver:i386 [1] (2 x [all])\nInst app [1] (2 x [all])\n",
		aptSim + "tool":     "Inst tool [1] (2 x [all])\n",
	}}
	stubUpdates(t, f)
	res := runHeldBatch(t, model.CatApt, outdatedItem(model.CatApt, "app"), outdatedItem(model.CatApt, "tool"))
	if got := strings.Join(f.ran, "\n"); got != "sudo apt-get update\nsudo apt-get install --only-upgrade -y tool" {
		t.Fatalf("ran:\n%s", got)
	}
	if !res["tool"].Success || !IsHoldBlocked(res["app"]) || res["app"].Item.Status != model.StatusOutdated {
		t.Fatalf("tool=%+v app=%+v", res["tool"], res["app"])
	}
	if kind, reason := ClassifyItem(res["app"].Item, res["app"]); kind != KindHoldBlocked || reason != "held: would also change nvidia-driver" {
		t.Fatalf("kind=%v reason=%q", kind, reason)
	}
}

// With a native hold apt fails the whole simulation instead of planning the
// change; one entangled package must not stop the others.
func TestAptHold_NativeHoldConflictIsIsolated(t *testing.T) {
	unmet := " app : Depends: nvidia-driver (>= 2) but 1 is to be installed"
	f := &fakeUpdates{
		probes: map[string]string{aptSim + "tool": "Inst tool [1] (2 x [all])\n"},
		fails:  map[string]string{aptSim + "app tool": unmet, aptSim + "app": unmet},
	}
	stubUpdates(t, f)
	res := runHeldBatch(t, model.CatApt, outdatedItem(model.CatApt, "app"), outdatedItem(model.CatApt, "tool"), heldItem(model.CatApt, "nvidia-driver"))
	if !res["tool"].Success || !IsHoldBlocked(res["app"]) || res["nvidia-driver"] != nil {
		t.Fatalf("results=%+v", res)
	}
}

func TestAptHold_FailsClosed(t *testing.T) {
	t.Setenv("UPDASH_HOLD", "nvidia-*")
	for name, f := range map[string]*fakeUpdates{
		"simulation error": {fails: map[string]string{aptSim + "app tool": "dpkg was interrupted", aptSim + "app": "x", aptSim + "tool": "x"}},
		"refresh error":    {fails: map[string]string{"sudo apt-get update": "no network"}},
	} {
		t.Run(name, func(t *testing.T) {
			stubUpdates(t, f)
			res := runHeldBatch(t, model.CatApt, outdatedItem(model.CatApt, "app"), outdatedItem(model.CatApt, "tool"))
			if len(f.ran) != 1 || res["app"].Success || IsHoldBlocked(res["app"]) {
				t.Fatalf("ran=%v app=%+v", f.ran, res["app"])
			}
		})
	}
	// Only the combination touches a held package: nothing may be installed.
	f := &fakeUpdates{probes: map[string]string{aptSim + "app tool": "Remv nvidia-driver [1]\n"}}
	stubUpdates(t, f)
	res := runHeldBatch(t, model.CatApt, outdatedItem(model.CatApt, "app"), outdatedItem(model.CatApt, "tool"))
	if len(f.ran) != 1 || !IsHoldBlocked(res["app"]) || !IsHoldBlocked(res["tool"]) {
		t.Fatalf("ran=%v results=%+v", f.ran, res)
	}
}

func TestBrewHold_SkipsDependentsOfAHeldFormula(t *testing.T) {
	f := &fakeUpdates{
		probes: map[string]string{"brew deps curl": "ca-certificates\nhomebrew/core/openssl@3\n", "brew deps jq": "oniguruma\n"},
		fails:  map[string]string{"brew deps odd": "boom"},
	}
	stubUpdates(t, f)
	log := recordExec(t)
	res := runHeldBatch(t, model.CatBrew, outdatedItem(model.CatBrew, "curl"), outdatedItem(model.CatBrew, "jq"),
		outdatedItem(model.CatBrew, "odd"), heldItem(model.CatBrew, "openssl@3"))
	if !IsHoldBlocked(res["curl"]) || IsHoldBlocked(res["odd"]) || res["odd"].Success || IsHoldBlocked(res["jq"]) {
		t.Fatalf("curl=%+v odd=%+v jq=%+v", res["curl"], res["odd"], res["jq"])
	}
	if got := log.joined(); got != "env "+brewNoDependents+" brew upgrade --greedy jq\n" {
		t.Fatalf("ran %q", got)
	}
}

func TestPreviewedManagers(t *testing.T) {
	t.Setenv("UPDASH_HOLD", "linux-*")
	zypper := "sudo zypper --quiet --non-interactive list-updates"
	for _, tc := range []struct {
		name          string
		cat           model.Category
		probe, output string
		fail, blocked bool
	}{
		{"zypper clear", model.CatZypper, zypper, "v | repo | vim | 1 | 2 | x86_64\n", false, false},
		{"zypper refreshed list has a held package", model.CatZypper, zypper, "v | repo | linux-fw | 1 | 2 | x86_64\n", false, true},
		{"zypper preview fails", model.CatZypper, zypper, "", true, false},
		{"apk clear", model.CatApk, "sudo apk upgrade --simulate", "(1/1) Upgrading vim (1 -> 2)\nOK\n", false, false},
		{"apk dependency is held", model.CatApk, "sudo apk upgrade --simulate", "( 1/12) Upgrading linux-lts (1 -> 2)\n", false, true},
		{"apk preview fails", model.CatApk, "sudo apk upgrade --simulate", "", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeUpdates{probes: map[string]string{tc.probe: tc.output}}
			if tc.fail {
				f.fails = map[string]string{tc.probe: "boom"}
			}
			stubUpdates(t, f)
			res := runHeldBatch(t, tc.cat, outdatedItem(tc.cat, "vim"), outdatedItem(tc.cat, "git"))
			clear := !tc.fail && !tc.blocked
			if (len(f.ran) == 1) != clear || res["vim"].Success != clear || IsHoldBlocked(res["git"]) != tc.blocked {
				t.Fatalf("ran=%v vim=%+v", f.ran, res["vim"])
			}
		})
	}
}

func TestRefusedCategoryIsSkippedNotFailed(t *testing.T) {
	f := &fakeUpdates{}
	stubUpdates(t, f)
	res := runHeldBatch(t, model.CatZypper, outdatedItem(model.CatZypper, "vim"), outdatedItem(model.CatZypper, "git"), heldItem(model.CatZypper, "nvidia"))
	if len(f.ran) != 0 || !IsHoldBlocked(res["vim"]) || res["git"].Item.Status != model.StatusOutdated {
		t.Fatalf("ran=%v results=%+v", f.ran, res)
	}
}

func TestHoldGuards_PlannerSafeBatchesTakeTheRegularPath(t *testing.T) {
	t.Setenv("UPDASH_HOLD", "bad*")
	f := &fakeUpdates{probes: map[string]string{"snap list": "Name Version Rev Tracking Publisher Notes\nlxd 5 7 stable canonical -\n"}}
	stubUpdates(t, f)
	res := runHeldBatch(t, model.CatSnap, outdatedItem(model.CatSnap, "lxd"))
	if !res["lxd"].Success || strings.Join(f.ran, "\n") != "sudo snap refresh lxd" {
		t.Fatalf("ran=%v results=%+v", f.ran, res)
	}
	// A glob without a held brew row in the scan needs no dependency check.
	log := recordExec(t)
	runHeldBatch(t, model.CatBrew, outdatedItem(model.CatBrew, "jq"))
	if got := log.joined(); got != "brew upgrade --greedy jq\n" {
		t.Fatalf("ran %q", got)
	}
}

func TestNamedManagers_RefuseWhenAHeldPackageWouldFollow(t *testing.T) {
	t.Setenv("UPDASH_HOLD", "*nvidia*")
	const runtimes, snaps = "flatpak remote-ls --runtime --updates --columns=application", "snap list"
	for _, tc := range []struct {
		name          string
		cat           model.Category
		probe, output string
		fail, blocked bool
	}{
		{"flatpak runtime is held", model.CatFlatpak, runtimes, "org.gnome.Platform\norg.freedesktop.Platform.GL.nvidia-580\n", false, true},
		{"flatpak other runtimes", model.CatFlatpak, runtimes, "org.gnome.Platform\n", false, false},
		{"flatpak probe fails", model.CatFlatpak, runtimes, "", true, false},
		{"snap hold the scan missed", model.CatSnap, snaps, "app 1 2 stable x held\n", false, true},
		{"snap probe fails", model.CatSnap, snaps, "", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeUpdates{probes: map[string]string{tc.probe: tc.output}}
			if tc.fail {
				f.fails = map[string]string{tc.probe: "boom"}
			}
			stubUpdates(t, f)
			res := runHeldBatch(t, tc.cat, outdatedItem(tc.cat, "app"))["app"]
			clear := !tc.fail && !tc.blocked
			if (len(f.ran) == 1) != clear || res.Success != clear || IsHoldBlocked(res) != tc.blocked {
				t.Fatalf("ran=%v res=%+v", f.ran, res)
			}
		})
	}
}

// A linear search over a large backlog would use up the batch timeout.
func TestAptHold_FindsTheCulpritWithFewSimulations(t *testing.T) {
	t.Setenv("UPDASH_HOLD", "nvidia-*")
	stubUpdates(t, &fakeUpdates{})
	sims := 0
	outputRunner = func(_ context.Context, _ string, args ...string) ([]byte, error) {
		sims++
		if slices.Contains(args, "p77") {
			return []byte("Inst nvidia-driver [1] (2 x [all])\n"), nil
		}
		return nil, nil
	}
	items := make([]*model.Item, 200)
	for i := range items {
		items[i] = outdatedItem(model.CatApt, fmt.Sprintf("p%d", i))
	}
	res := runHeldBatch(t, model.CatApt, items...)
	if len(res) != 200 || !IsHoldBlocked(res["p77"]) || !res["p0"].Success || sims > 20 {
		t.Fatalf("results=%d sims=%d p77=%+v", len(res), sims, res["p77"])
	}
}
