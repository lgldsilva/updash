package updater

import (
	"context"
	"strings"
	"testing"

	"github.com/lgldsilva/updash/internal/model"
)

func outdatedItem(cat model.Category, name string) *model.Item {
	return &model.Item{Name: name, PackageID: name + ".id", Category: cat, AvailableVer: "2", Status: model.StatusOutdated}
}

func heldItem(cat model.Category, name string) *model.Item {
	it := outdatedItem(cat, name)
	it.Status = model.StatusHeld
	return it
}

func planLines(plans []CommandPlan) string {
	lines := make([]string, len(plans))
	for i, p := range plans {
		lines[i] = commandText(p)
		if p.Scope == CommandScopeManual {
			lines[i] = p.Manual
		}
	}
	return strings.Join(lines, "\n")
}

// assertOnlyExcluded fails when a command names pkg other than to exclude it.
func assertOnlyExcluded(t *testing.T, plan, pkg string) {
	t.Helper()
	for _, line := range strings.Split(plan, "\n") {
		excluded := strings.Contains(line, "exclude=") || strings.Contains(line, "--ignore") || strings.HasPrefix(line, holdReasonPrefix)
		if strings.Contains(line, pkg) && !excluded {
			t.Errorf("held package reached: %s", line)
		}
	}
}

func TestHeldPackageNeverReachesACommand(t *testing.T) {
	prefix := npmPrefixRunner
	t.Cleanup(func() { npmPrefixRunner = prefix })
	npmPrefixRunner = func(context.Context) ([]byte, error) { return []byte("/home/u/.npm"), nil }

	// Commands that exclude by name mention the held package after their flag.
	want := map[model.Category]string{
		model.CatBrew:    "env HOMEBREW_NO_INSTALLED_DEPENDENTS_CHECK=1 brew upgrade --greedy good-a",
		model.CatMAS:     "mas update good-a.id",
		model.CatApt:     "sudo apt-get install --only-upgrade -y good-a good-b",
		model.CatDnf:     "sudo dnf upgrade --refresh -y --exclude=bad*",
		model.CatZypper:  "held: zypper cannot skip badpkg",
		model.CatApk:     "sudo apk upgrade --ignore badpkg",
		model.CatPacman:  "sudo pacman -Syu --noconfirm --ignore bad*,badpkg",
		model.CatFlatpak: "flatpak update -y good-a good-b",
		model.CatSnap:    "sudo snap refresh good-a good-b",
		model.CatWinget:  "--id good-a.id",
		model.CatChoco:   "choco upgrade good-a.id good-b.id -y",
		model.CatScoop:   "scoop update good-a good-b",
		model.CatNpm:     "npm update -g good-a good-b",
		model.CatPnpm:    "pnpm update -g good-a",
		model.CatBun:     "bun update -g good-a",
		model.CatPipx:    "pipx upgrade good-a",
		model.CatGo:      "gup update good-a good-b",
		model.CatRustup:  "rustup update --no-self-update good-a good-b",
		model.CatCargo:   "cargo install-update good-a good-b",
		model.CatAI:      "no auto-update",
		model.CatAgent:   "manual reinstall / app update",
		model.CatGHExt:   "gh extension upgrade --all", // one row for all extensions: held as a whole by the scanner

		model.CatOpenCodePlugins: "good-a@2 good-b@2",
	}
	for _, cat := range model.UpdateCategories() {
		t.Run(string(cat), func(t *testing.T) {
			t.Setenv("UPDASH_HOLD", "bad*")
			batch, err := PrepareUpdateBatch(context.Background(), cat,
				[]*model.Item{outdatedItem(cat, "good-a"), heldItem(cat, "badpkg"), outdatedItem(cat, "good-b")})
			if err != nil {
				t.Fatal(err)
			}
			got := planLines(batch.Plans())
			if want[cat] == "" || !strings.Contains(got, want[cat]) {
				t.Errorf("plan:\n%s\nwant: %q", got, want[cat])
			}
			if len(batch.Items()) != 2 {
				t.Errorf("held item is still in the batch: %d items", len(batch.Items()))
			}
			assertOnlyExcluded(t, got, "badpkg")
		})
	}
}

func TestPlansAreUnchangedWithoutHolds(t *testing.T) {
	want := map[model.Category]string{
		model.CatBrew:    "brew upgrade --greedy good-a",
		model.CatDnf:     "sudo dnf upgrade --refresh -y",
		model.CatZypper:  "sudo zypper --non-interactive update",
		model.CatApk:     "sudo apk upgrade",
		model.CatPacman:  "sudo pacman -Syu --noconfirm",
		model.CatFlatpak: "flatpak update -y",
		model.CatSnap:    "sudo snap refresh",
		model.CatPipx:    "pipx upgrade-all",
		model.CatGo:      "gup update",
		model.CatRustup:  "rustup update",
		model.CatCargo:   "cargo install-update -a",
	}
	// A rule for another category must not change these commands either.
	for _, hold := range []string{"", "npm:typescript"} {
		t.Setenv("UPDASH_HOLD", hold)
		for cat, line := range want {
			plans, err := PlanUpdateCommands(cat, []*model.Item{outdatedItem(cat, "good-a")})
			if err != nil || planLines(plans) != line {
				t.Errorf("hold=%q %s: %q, %v; want %q", hold, cat, planLines(plans), err, line)
			}
		}
	}
}

func TestHoldPlans_EdgeCases(t *testing.T) {
	t.Setenv("UPDASH_HOLD", "bad*")
	plan := func(cat model.Category, items ...*model.Item) string {
		t.Helper()
		plans, err := PlanUpdateCommands(cat, items)
		if err != nil {
			t.Fatal(err)
		}
		return planLines(plans)
	}
	if got := plan(model.CatFlatpak, outdatedItem(model.CatFlatpak, "flatpak")); !strings.HasPrefix(got, holdReasonPrefix) {
		t.Errorf("an aggregate row must refuse, not widen: %q", got)
	}
	if got := plan(model.CatRustup, outdatedItem(model.CatRustup, "rustup")); got != "rustup self update" {
		t.Errorf("rustup manager: %q", got)
	}
	if got := plan(model.CatZypper, outdatedItem(model.CatZypper, "vim")); got != "sudo zypper --non-interactive update" {
		t.Errorf("zypper with nothing held in the scan: %q", got)
	}
	plugin := outdatedItem(model.CatOpenCodePlugins, "plug")
	plugin.AvailableVer = ""
	if got := plan(model.CatOpenCodePlugins, plugin); !strings.HasSuffix(got, " plug") || !strings.HasPrefix(got, "npm update --prefix ") {
		t.Errorf("unversioned plugin: %q", got)
	}
	if got := plan(model.CatApt, heldItem(model.CatApt, "badpkg")); got != "" {
		t.Errorf("only held items must plan nothing: %q", got)
	}
}

func TestInvalidHoldPlansNothing(t *testing.T) {
	t.Setenv("UPDASH_HOLD", "bad[")
	items := []*model.Item{outdatedItem(model.CatApt, "curl")}
	if plans, err := PlanUpdateCommands(model.CatApt, items); err == nil || plans != nil {
		t.Fatalf("plans=%v err=%v", plans, err)
	}
	results := UpdateCategory(context.Background(), model.CatApt, items, SilentOptions())
	if len(results) != 1 || results[0].Success || !strings.Contains(results[0].Error, "UPDASH_HOLD") {
		t.Fatalf("results=%+v", results)
	}
}
