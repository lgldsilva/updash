package updater

import (
	"context"
	"os"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/lgldsilva/updash/internal/model"
	"github.com/lgldsilva/updash/internal/scanner"
)

// The scanner tests own the filesystem fixtures. Pin the installation
// observed at recheck independently of any executables on the host.
func scannedAgent(t *testing.T, it *model.Item, prefix string) *model.Item {
	t.Helper()
	prev, prevWritable := currentAgentInstall, agentWriteProbe
	agentWriteProbe = func(string) error { return nil }
	currentAgentInstall = func(row *model.Item) model.AgentInstall { return row.AgentInstall }
	t.Cleanup(func() { currentAgentInstall, agentWriteProbe = prev, prevWritable })
	bin := "/home/u/bin/" + scanner.AgentBinary(it.Name)
	inst := model.AgentInstall{Method: model.AgentInstallOwnUpdater, PackageID: it.PackageID, BinPath: bin, Resolved: bin}
	if prefix != "" {
		if pkg, ok := scanner.AgentNpmInstallTarget(it.Name); ok {
			it.PackageID = pkg
		}
		inst.PackageID = it.PackageID
		inst.Method = model.AgentInstallNpmOther
		inst.Prefix = prefix
		inst.Resolved = prefix + "/lib/node_modules/" + it.PackageID + "/bin/cli.js"
	}
	it.AgentInstall = inst
	return it
}

func scannedOpenCode(t *testing.T, it *model.Item) *model.Item {
	info := openCodeInstall()
	if it.PackageID == "" {
		it.PackageID = scanner.OpenCodePackageV1
	}
	prefix, _, _ := strings.Cut(info.BinPath, "/lib/node_modules/")
	if info.Method != scanner.OpenCodeMethodNpm {
		prefix = ""
	}
	scannedAgent(t, it, prefix)
	it.AgentInstall.Resolved = info.BinPath
	return it
}

func codexOutdated() *model.Item {
	return &model.Item{Name: "Codex", Category: model.CatAgent, Status: model.StatusOutdated, CurrentVer: "1.2.0", AvailableVer: "1.3.0", PackageID: "@openai/codex"}
}

// A copy the scanner placed outside the active npm prefix is updated THERE;
// an active copy stays pinned too. Only the system bin is read-only here.
func TestAgentPlans_npmAgentFollowsScannerPrefix(t *testing.T) {
	legacy := codexOutdated()
	scannedAgent(t, legacy, "/home/u/.npm-global")
	active := scannedAgent(t, codexOutdated(), "/home/u/active")
	active.AgentInstall.Method = model.AgentInstallNpmActive
	system := codexOutdated()
	scannedAgent(t, system, "/usr/local")
	agentWriteProbe = func(dir string) error {
		if dir == "/usr/local/bin" {
			return os.ErrPermission
		}
		return nil
	}
	plans, err := agentPlans(context.Background(), []*model.Item{legacy, active, system})
	if err != nil || len(plans) != 3 {
		t.Fatalf("agentPlans = %v, %v", plans, err)
	}
	wantLegacy := []string{commandInstall, flagGlobal, flagPrefix, "/home/u/.npm-global", "--allow-scripts=@openai/codex", "@openai/codex@latest"}
	if !slices.Equal(plans[0].Args, wantLegacy) || plans[0].Elevated || plans[0].Name != npmCommand {
		t.Fatalf("legacy copy must be updated in its own prefix: %+v", plans[0])
	}
	wantActive := []string{commandInstall, flagGlobal, flagPrefix, "/home/u/active", "--allow-scripts=@openai/codex", "@openai/codex@latest"}
	if !slices.Equal(plans[1].Args, wantActive) || plans[1].Elevated {
		t.Fatalf("active copy must stay pinned: %+v", plans[1])
	}
	if !slices.Equal(plans[2].Args, []string{commandInstall, flagGlobal, flagPrefix, "/usr/local", "--allow-scripts=@openai/codex", "@openai/codex@latest"}) || plans[2].Elevated != (runtime.GOOS != "windows") {
		t.Fatalf("wrong plan for a read-only prefix: %+v", plans[2])
	}
}

func TestAgentPlans_npmAgentsKeepCatalogCommand(t *testing.T) {
	for _, name := range []string{"Codex", "pi", "Qwen Code", "Copilot CLI"} {
		plans, err := agentPlans(context.Background(), []*model.Item{scannedAgent(t, &model.Item{Name: name, Category: model.CatAgent, Status: model.StatusOutdated}, "/home/u/npm")})
		if err != nil || len(plans) != 1 {
			t.Fatalf("%s: plans = %v, %v", name, plans, err)
		}
		want := scanner.AgentUpdateCommand(name)
		if plans[0].Name != want[0] || !slices.Equal(plans[0].Args, slices.Insert(want[1:], 2, "--prefix", "/home/u/npm")) || plans[0].Scope != CommandScopeExact {
			t.Fatalf("%s: plan = %+v, want %v", name, plans[0], want)
		}
	}
}

// --item names the prefix confirmed by the scanner.
func TestPrepareAgentItem_targetsIdentifiedPrefix(t *testing.T) {
	item := scannedAgent(t, codexOutdated(), "/home/u/.npm-global")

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
	item := scannedAgent(t, codexOutdated(), "/usr/local")
	item.AgentInstall.Method = model.AgentInstallNpmActive
	batch, install, err := PrepareAgentItem(context.Background(), item, nil)
	if err != nil {
		t.Fatal(err)
	}
	if plan := singlePlan(t, batch); plan.Elevated || !slices.Contains(plan.Args, "/usr/local") {
		t.Fatalf("writable prefix must stay explicit without sudo: %+v", plan)
	}
	if install != "npm global (active prefix)" {
		t.Fatalf("install = %q", install)
	}
}

// An unreadable active prefix is not guessed: the prefix is still named.
func TestPrepareAgentItem_unknownActivePrefixStillNamesPrefix(t *testing.T) {
	_, install, err := PrepareAgentItem(context.Background(), scannedAgent(t, codexOutdated(), "/home/u/.npm-global"), nil)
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
		item := codexOutdated()
		item.AgentInstall = model.AgentInstall{Method: model.AgentInstallOther, BinPath: path, Resolved: path}
		batch, install, err := PrepareAgentItem(context.Background(), item, nil)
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
	prev := geteuid
	geteuid = func() int { return 0 }
	t.Cleanup(func() { geteuid = prev })
	it := scannedAgent(t, codexOutdated(), "/usr/local")
	agentWriteProbe = func(string) error { return os.ErrPermission }
	if plan := singlePlan(t, mustPrepare(t, it)); plan.Elevated {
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
		item := scannedAgent(t, &model.Item{Name: tc.name, Category: model.CatAgent, Status: model.StatusOutdated}, "")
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
	t.Setenv("HOME", "/home/u")
	stubOpenCodeInstall(t, scanner.OpenCodeInstallInfo{Method: scanner.OpenCodeMethodCurl, BinPath: "/home/u/.opencode/bin/opencode"})
	item := &model.Item{Name: agentOpenCode, Category: model.CatAgent, Status: model.StatusOutdated, CurrentVer: "1.18.0", PackageID: scanner.OpenCodePackageV1}
	scannedOpenCode(t, item)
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
	batch, install, err := PrepareAgentItem(context.Background(), scannedAgent(t, &model.Item{Name: "Crush", Category: model.CatAgent, Status: model.StatusOutdated}, "/home/u/.npm-global"), nil)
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
	held := &model.Item{Name: "Grok", Category: model.CatAgent, Status: model.StatusHeld, HoldReason: "UPDASH_HOLD grok"}
	batch, _, err := PrepareAgentItem(context.Background(), scannedAgent(t, codexOutdated(), "/home/u/npm"), []*model.Item{held})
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

func TestBatchRefusesUnidentifiedAgent(t *testing.T) {
	plans, err := agentPlans(t.Context(), []*model.Item{codexOutdated()})
	if err != nil || len(plans) != 1 || plans[0].Scope != CommandScopeManual || plans[0].Manual == "" {
		t.Fatalf("unsafe batch: %+v, %v", plans, err)
	}
}

func TestMixedAgentPlansRetainHoldsAndSkipOnlySudo(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("npm shims do not use sudo")
	}
	system := scannedAgent(t, codexOutdated(), "/usr/local")
	agy := scannedAgent(t, &model.Item{Name: "Agy", Category: model.CatAgent, Status: model.StatusInfo}, "")
	held := &model.Item{Name: "Grok", Category: model.CatAgent, Status: model.StatusHeld}
	agentWriteProbe = func(string) error { return os.ErrPermission }
	batch, err := PrepareUpdateBatch(t.Context(), model.CatAgent, []*model.Item{system, held, agy})
	if err != nil {
		t.Fatal(err)
	}
	if !PlansRequireElevation(batch.Plans()) || !PlansHaveUnelevatedWork(batch.Plans()) {
		t.Fatal("fixture is not mixed")
	}
	plain := batch.SkipElevatedAgents("sudo denied")
	if !plain.hold.holds("Grok") || len(plain.Items()) != 2 || !batch.Plans()[0].Elevated {
		t.Fatal("lost hold or modified original batch")
	}
	old := runUpdateCmd
	t.Cleanup(func() { runUpdateCmd = old })
	runUpdateCmd = func(_ context.Context, _ Options, name string, args ...string) (string, string, error) {
		if name != "agy" || !slices.Equal(args, []string{"update"}) {
			t.Fatalf("unexpected command: %s %v", name, args)
		}
		return "updated", "", nil
	}
	results := ExecutePreparedBatch(t.Context(), plain, SilentOptions())
	if len(results) != 2 || results[0].Item != system || results[0].InstallChanged || results[0].Error != "⊘ sudo denied" || results[1].Item != agy || !results[1].Success {
		t.Fatalf("results %+v", results)
	}
}

func TestAgentOwnUpdaterStopsOnPrefixChange(t *testing.T) {
	it := scannedAgent(t, &model.Item{Name: "Claude Code", Category: model.CatAgent, PackageID: "@anthropic-ai/claude-code"}, "/home/u/a")
	it.AgentInstall.Method = model.AgentInstallNpmActive
	b := mustPrepare(t, it)
	old, prev := npmPrefixRunner, runUpdateCmd
	t.Cleanup(func() { npmPrefixRunner, runUpdateCmd = old, prev })
	npmPrefixRunner = func(context.Context) ([]byte, error) { return []byte("/home/u/b"), nil }
	runUpdateCmd = func(context.Context, Options, string, ...string) (string, string, error) {
		t.Fatal("updater would use another prefix")
		return "", "", nil
	}
	got := ExecutePreparedBatch(t.Context(), b, SilentOptions())
	if len(got) != 1 || !got[0].InstallChanged || !strings.Contains(got[0].Error, "prefix") {
		t.Fatalf("missing refusal: %v", got)
	}
}

func TestAgentSwitchedToSystemOpenCode(t *testing.T) {
	it := scannedAgent(t, &model.Item{Name: agentOpenCode, Category: model.CatAgent}, "")
	stubOpenCodeInstall(t, scanner.OpenCodeInstallInfo{BinPath: "/usr/bin/opencode", SystemPackage: "opencode-bin"})
	if res := updateAgent(t.Context(), it, SilentOptions()); !res.InstallChanged {
		t.Fatalf("system ownership hid the installation change: %+v", res)
	}
}

func TestAgentWriteProbeNotPermission(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("npm shims do not use sudo")
	}
	item := scannedAgent(t, codexOutdated(), t.TempDir())
	info := scanner.OpenCodeInstallInfo{Method: scanner.OpenCodeMethodNpm, BinPath: "/usr/lib/node_modules/opencode-ai/bin/opencode"}
	stubOpenCodeInstall(t, info)
	oc := scannedOpenCode(t, &model.Item{Name: agentOpenCode, Category: model.CatAgent})
	oc.AgentInstall.Method = model.AgentInstallNpmActive
	for _, cause := range []error{syscall.ENOSPC, syscall.EDQUOT, syscall.EROFS} {
		agentWriteProbe = func(dir string) error {
			if strings.HasSuffix(dir, "bin") {
				return os.ErrPermission
			}
			return &os.PathError{Op: "open", Path: dir, Err: cause}
		}
		for _, it := range []*model.Item{item, oc} {
			plan := singlePlan(t, mustPrepare(t, it))
			if plan.Elevated || plan.Scope != CommandScopeManual || !strings.Contains(plan.Manual, cause.Error()) {
				t.Errorf("%s: %v must prevent elevation: %+v", it.Name, cause, plan)
			}
		}
	}
}
