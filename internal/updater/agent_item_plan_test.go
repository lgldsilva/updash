package updater

import (
	"context"
	"errors"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/lgldsilva/updash/internal/model"
	"github.com/lgldsilva/updash/internal/scanner"
)

// withAgentBinary pins lookPath/evalSymlinks so a test can describe one
// agent installation without touching the machine.
func withAgentBinary(t *testing.T, binary, path, resolved string) {
	t.Helper()
	prevLook, prevEval := lookPath, evalSymlinks
	lookPath = func(file string) (string, error) {
		if file == binary {
			return path, nil
		}
		return "", exec.ErrNotFound
	}
	evalSymlinks = func(string) (string, error) { return resolved, nil }
	t.Cleanup(func() { lookPath, evalSymlinks = prevLook, prevEval })
}

func stubNpmPrefix(t *testing.T, out string, err error) {
	t.Helper()
	prev := npmPrefixRunner
	npmPrefixRunner = func(context.Context) ([]byte, error) { return []byte(out), err }
	t.Cleanup(func() { npmPrefixRunner = prev })
}

func codexOutdated() *model.Item {
	return &model.Item{Name: "Codex", Category: model.CatAgent, Status: model.StatusOutdated, CurrentVer: "1.2.0", AvailableVer: "1.3.0", PackageID: "@openai/codex"}
}

// A copy the scanner placed outside the active npm prefix is updated THERE;
// the historical command (no --prefix) is kept for the active copy, and a
// system prefix is elevated like any other explicit prefix.
func TestAgentPlans_npmAgentFollowsScannerPrefix(t *testing.T) {
	legacy := codexOutdated()
	legacy.Prefix = "/home/u/.npm-global"
	active := codexOutdated()
	system := codexOutdated()
	system.Prefix = "/usr/local"
	plans, err := agentPlans(context.Background(), []*model.Item{legacy, active, system})
	if err != nil || len(plans) != 3 {
		t.Fatalf("agentPlans = %v, %v", plans, err)
	}
	wantLegacy := []string{commandInstall, flagGlobal, flagPrefix, "/home/u/.npm-global", "--allow-scripts=@openai/codex", "@openai/codex@latest"}
	if !slices.Equal(plans[0].Args, wantLegacy) || plans[0].Elevated || plans[0].Name != npmCommand {
		t.Fatalf("legacy copy must be updated in its own prefix: %+v", plans[0])
	}
	wantActive := []string{commandInstall, flagGlobal, "--allow-scripts=@openai/codex", "@openai/codex@latest"}
	if !slices.Equal(plans[1].Args, wantActive) || plans[1].Elevated {
		t.Fatalf("active copy keeps the plain command: %+v", plans[1])
	}
	if !slices.Equal(plans[2].Args, []string{commandInstall, flagGlobal, flagPrefix, "/usr/local", "--allow-scripts=@openai/codex", "@openai/codex@latest"}) || !plans[2].Elevated {
		t.Fatalf("system prefix must be elevated: %+v", plans[2])
	}
}

func TestAgentPlans_npmAgentsKeepCatalogCommand(t *testing.T) {
	for _, name := range []string{"Codex", "pi", "Qwen Code", "Copilot CLI"} {
		plans, err := agentPlans(context.Background(), []*model.Item{{Name: name, Category: model.CatAgent, Status: model.StatusOutdated}})
		if err != nil || len(plans) != 1 {
			t.Fatalf("%s: plans = %v, %v", name, plans, err)
		}
		want := scanner.AgentUpdateCommand(name)
		if plans[0].Name != want[0] || !slices.Equal(plans[0].Args, want[1:]) || plans[0].Scope != CommandScopeExact {
			t.Fatalf("%s: plan = %+v, want %v", name, plans[0], want)
		}
	}
}

// --item resolves the prefix from the binary itself and names the
// installation for the operator, even when the scanner annotated nothing.
func TestPrepareAgentItem_targetsIdentifiedPrefix(t *testing.T) {
	withAgentBinary(t, "codex", "/home/u/bin/codex", "/home/u/.npm-global/lib/node_modules/@openai/codex/bin/codex.js")
	stubNpmPrefix(t, "/home/u/.nvm/versions/node/v24\n", nil)
	item := codexOutdated()

	batch, install, err := PrepareAgentItem(context.Background(), item, nil)
	if err != nil {
		t.Fatal(err)
	}
	plan := singlePlan(t, batch)
	want := []string{commandInstall, flagGlobal, flagPrefix, "/home/u/.npm-global", "--allow-scripts=@openai/codex", "@openai/codex@latest"}
	if !slices.Equal(plan.Args, want) || plan.Elevated || plan.Scope != CommandScopeExact {
		t.Fatalf("plan = %+v, want npm into the owning prefix", plan)
	}
	if install != "npm global prefix /home/u/.npm-global" {
		t.Fatalf("install = %q", install)
	}
	if items := batch.Items(); len(items) != 1 || items[0] != item {
		t.Fatalf("batch items = %v", items)
	}
}

func TestPrepareAgentItem_activePrefixIsSaidSo(t *testing.T) {
	withAgentBinary(t, "codex", "/usr/local/bin/codex", "/usr/local/lib/node_modules/@openai/codex/bin/codex.js")
	stubNpmPrefix(t, "/usr/local/\n", nil)
	batch, install, err := PrepareAgentItem(context.Background(), codexOutdated(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if plan := singlePlan(t, batch); !plan.Elevated || !slices.Contains(plan.Args, "/usr/local") {
		t.Fatalf("system prefix must stay explicit and elevated: %+v", plan)
	}
	if install != "npm global (active prefix)" {
		t.Fatalf("install = %q", install)
	}
}

// An unreadable active prefix is not guessed: the prefix is still named.
func TestPrepareAgentItem_unknownActivePrefixStillNamesPrefix(t *testing.T) {
	withAgentBinary(t, "codex", "/home/u/bin/codex", "/home/u/.npm-global/lib/node_modules/@openai/codex/bin/codex.js")
	stubNpmPrefix(t, "", errors.New("npm config failed"))
	_, install, err := PrepareAgentItem(context.Background(), codexOutdated(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if install != "npm global prefix /home/u/.npm-global" {
		t.Fatalf("install = %q", install)
	}
}

// The wrong copy is worse than no copy: a Codex that is not an npm
// installation is refused, with the path, and nothing is described.
func TestPrepareAgentItem_refusesNonNpmBinary(t *testing.T) {
	for _, path := range []string{"/opt/homebrew/bin/codex", "/home/u/.local/bin/codex", "/usr/bin/codex"} {
		withAgentBinary(t, "codex", path, path)
		batch, install, err := PrepareAgentItem(context.Background(), codexOutdated(), nil)
		if err != nil {
			t.Fatal(err)
		}
		plan := singlePlan(t, batch)
		if plan.Scope != CommandScopeManual || !strings.Contains(plan.Manual, "not managed by npm") || !strings.Contains(plan.Manual, path) {
			t.Fatalf("%s: want a manual refusal naming the path, got %+v", path, plan)
		}
		if install != "" {
			t.Fatalf("%s: a refusal describes no installation, got %q", path, install)
		}
	}
}

func TestPrepareAgentItem_binaryGone(t *testing.T) {
	prev := lookPath
	lookPath = func(string) (string, error) { return "", exec.ErrNotFound }
	t.Cleanup(func() { lookPath = prev })
	batch, install, err := PrepareAgentItem(context.Background(), codexOutdated(), nil)
	if err != nil {
		t.Fatal(err)
	}
	plan := singlePlan(t, batch)
	if plan.Scope != CommandScopeManual || !strings.Contains(plan.Manual, "no longer on PATH") || install != "" {
		t.Fatalf("plan = %+v install = %q", plan, install)
	}
}

func TestPrepareAgentItem_rootNeedsNoElevation(t *testing.T) {
	withAgentBinary(t, "codex", "/usr/local/bin/codex", "/usr/local/lib/node_modules/@openai/codex/bin/codex.js")
	stubNpmPrefix(t, "/home/u/.npm\n", nil)
	prev := geteuid
	geteuid = func() int { return 0 }
	t.Cleanup(func() { geteuid = prev })
	if plan := singlePlan(t, mustPrepare(t, codexOutdated())); plan.Elevated {
		t.Fatalf("root must not plan sudo: %+v", plan)
	}
}

// Agents with an updater of their own run it as the batch would; the
// description names that updater so the operator sees what will act.
func TestPrepareAgentItem_ownUpdater(t *testing.T) {
	cases := []struct {
		name, install string
	}{
		{"Claude Code", "its own updater (claude update)"},
		{"Grok", "its own updater (grok update)"},
		{"Agy", "its own updater (agy update)"},
		{"MimoCode", "its own updater (mimo upgrade)"},
		{"Gemini CLI", "its own updater (gemini update)"},
	}
	for _, tc := range cases {
		item := &model.Item{Name: tc.name, Category: model.CatAgent, Status: model.StatusOutdated}
		batch, install, err := PrepareAgentItem(context.Background(), item, nil)
		if err != nil {
			t.Fatal(err)
		}
		want := scanner.AgentUpdateCommand(tc.name)
		if plan := singlePlan(t, batch); plan.Scope == CommandScopeManual || plan.Name != want[0] || !slices.Equal(plan.Args, want[1:]) {
			t.Fatalf("%s: plan = %+v, want %v", tc.name, plan, want)
		}
		if install != tc.install {
			t.Fatalf("%s: install = %q, want %q", tc.name, install, tc.install)
		}
	}
}

func TestPrepareAgentItem_manualAgentRefuses(t *testing.T) {
	batch, install, err := PrepareAgentItem(context.Background(), &model.Item{Name: "Cursor", Category: model.CatAgent, Status: model.StatusInfo, KeepPolicy: scanner.AgentKeepPolicy("Cursor")}, nil)
	if err != nil {
		t.Fatal(err)
	}
	plan := singlePlan(t, batch)
	if plan.Scope != CommandScopeManual || !strings.Contains(plan.Manual, scanner.AgentKeepPolicy("Cursor")) || install != "" {
		t.Fatalf("plan = %+v install = %q", plan, install)
	}
}

func TestPrepareAgentItem_openCodeKeepsItsOwnResolver(t *testing.T) {
	stubOpenCodeInstall(t, scanner.OpenCodeInstallInfo{Method: scanner.OpenCodeMethodCurl, BinPath: "/home/u/.opencode/bin/opencode"})
	item := &model.Item{Name: agentOpenCode, Category: model.CatAgent, Status: model.StatusOutdated, CurrentVer: "1.18.0", PackageID: scanner.OpenCodePackageV1}
	batch, install, err := PrepareAgentItem(context.Background(), item, nil)
	if err != nil {
		t.Fatal(err)
	}
	plan := singlePlan(t, batch)
	if plan.Name != "opencode" || !slices.Equal(plan.Args, []string{"upgrade", "-m", "curl"}) {
		t.Fatalf("OpenCode must keep `opencode upgrade`, got %+v", plan)
	}
	if install != "its own updater (opencode upgrade -m curl)" {
		t.Fatalf("install = %q", install)
	}
}

func TestPrepareAgentItem_crushKeepsPrefixHook(t *testing.T) {
	withCrushBinary(t, "/usr/local/bin/crush", "/home/u/.npm-global/lib/node_modules/@charmland/crush/run-crush.js")
	stubNpmPrefix(t, "/home/u/.nvm\n", nil)
	batch, install, err := PrepareAgentItem(context.Background(), &model.Item{Name: agentCrush, Category: model.CatAgent, Status: model.StatusOutdated}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if plan := singlePlan(t, batch); plan.Scope == CommandScopeManual || !slices.Contains(plan.Args, "/home/u/.npm-global") {
		t.Fatalf("Crush plan lost its prefix: %+v", plan)
	}
	if install != "npm global prefix /home/u/.npm-global" {
		t.Fatalf("install = %q", install)
	}
}

// Held items ride along only as hold context: the plan is for the one
// requested agent.
func TestPrepareAgentItem_heldRidesAlong(t *testing.T) {
	withAgentBinary(t, "codex", "/home/u/bin/codex", "/home/u/.npm-global/lib/node_modules/@openai/codex/bin/codex.js")
	stubNpmPrefix(t, "/other\n", nil)
	held := &model.Item{Name: "Grok", Category: model.CatAgent, Status: model.StatusHeld, HoldReason: "UPDASH_HOLD grok"}
	batch, _, err := PrepareAgentItem(context.Background(), codexOutdated(), []*model.Item{held})
	if err != nil {
		t.Fatal(err)
	}
	if items := batch.Items(); len(items) != 1 || items[0].Name != "Codex" {
		t.Fatalf("batch items = %v", items)
	}
	if !batch.hold.active() || !batch.hold.holds("Grok") {
		t.Fatalf("hold context lost: %+v", batch.hold)
	}
}

func TestPrepareAgentItem_requiresExactlyOneItem(t *testing.T) {
	for _, item := range []*model.Item{nil, {Name: "Codex", Category: model.CatAgent, Status: model.StatusHeld}} {
		if batch, install, err := PrepareAgentItem(context.Background(), item, nil); err == nil || batch != nil || install != "" {
			t.Fatalf("PrepareAgentItem(%+v) = %v, %q, %v; want an error", item, batch, install, err)
		}
	}
}

func mustPrepare(t *testing.T, item *model.Item) *PreparedUpdateBatch {
	t.Helper()
	batch, _, err := PrepareAgentItem(context.Background(), item, nil)
	if err != nil {
		t.Fatal(err)
	}
	return batch
}

func singlePlan(t *testing.T, batch *PreparedUpdateBatch) CommandPlan {
	t.Helper()
	plans := batch.Plans()
	if len(plans) != 1 {
		t.Fatalf("plans = %v, want exactly one", plans)
	}
	return plans[0]
}
