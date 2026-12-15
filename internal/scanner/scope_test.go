package scanner

import (
	"context"
	"testing"

	"github.com/lgldsilva/updash/internal/model"
)

func scopeTestPlatform() model.PlatformInfo {
	return model.PlatformInfo{
		OS: "linux", HasBrew: true, HasApt: true, HasNpm: true, HasDocker: true,
		HasSnap: true, HasGo: true, HasPacman: true,
	}
}

type fakeSource struct{ cat model.Category }

func (f *fakeSource) Category() model.Category { return f.cat }
func (f *fakeSource) Label() string            { return string(f.cat) }
func (f *fakeSource) Icon() string             { return "x" }
func (f *fakeSource) Scan(_ context.Context, _ model.PlatformInfo) ([]*model.Item, error) {
	return []*model.Item{{Name: "fake", Category: f.cat, Status: model.StatusOK}}, nil
}

func TestResolveOnly_BlankIsInvalidInEveryScope(t *testing.T) {
	for _, scope := range []Scope{ScopeCheck, ScopeUpdate, ScopeClean} {
		for _, raw := range []string{"", "   "} {
			if _, err := ResolveOnly(scopeTestPlatform(), scope, raw); err == nil {
				t.Fatalf("scope %s: blank --only %q must be invalid", scope, raw)
			}
		}
	}
}

func TestResolveOnly_UpdateRejectsCleanupCategory(t *testing.T) {
	for _, raw := range []string{"docker-clean", "cache", "sdkman-clean", "homelab-clean"} {
		if _, err := ResolveOnly(scopeTestPlatform(), ScopeUpdate, raw); err == nil {
			t.Fatalf("--update --only %q must be invalid (cleanup-only category)", raw)
		}
	}
}

func TestResolveOnly_CleanDockerAliasesResolveToSamePlan(t *testing.T) {
	for _, raw := range []string{"docker", "docker-clean"} {
		sel, err := ResolveOnly(scopeTestPlatform(), ScopeClean, raw)
		if err != nil {
			t.Fatalf("--clean --only %s: %v", raw, err)
		}
		if len(sel.Sources()) != 1 {
			t.Fatalf("--clean --only %s: want exactly the docker cleanup source, got %d", raw, len(sel.Sources()))
		}
		if _, ok := sel.Sources()[0].(*DockerCleanSource); !ok {
			t.Fatalf("--clean --only %s: got %T, want *DockerCleanSource", raw, sel.Sources()[0])
		}
	}
}

func TestResolveOnly_CleanBrewIsCleanSourceOnly(t *testing.T) {
	sel, err := ResolveOnly(scopeTestPlatform(), ScopeClean, "brew")
	if err != nil {
		t.Fatal(err)
	}
	if len(sel.Sources()) != 1 {
		t.Fatalf("want one source, got %d", len(sel.Sources()))
	}
	if _, ok := sel.Sources()[0].(*BrewCleanSource); !ok {
		t.Fatalf("got %T, want *BrewCleanSource", sel.Sources()[0])
	}
}

func TestResolveOnly_UpdateBrewIsUpdateSource(t *testing.T) {
	sel, err := ResolveOnly(scopeTestPlatform(), ScopeUpdate, "brew")
	if err != nil {
		t.Fatal(err)
	}
	if len(sel.Sources()) != 1 {
		t.Fatalf("want one source, got %d", len(sel.Sources()))
	}
	if _, ok := sel.Sources()[0].(*BrewSource); !ok {
		t.Fatalf("got %T, want *BrewSource", sel.Sources()[0])
	}
}

func TestResolveOnly_CleanRejectsGhExt(t *testing.T) {
	if _, err := ResolveOnly(scopeTestPlatform(), ScopeClean, "gh-ext"); err == nil {
		t.Fatal("--clean --only gh-ext must be invalid")
	}
}

func TestResolveOnly_GhExtProbesOnlyGh(t *testing.T) {
	sel, err := ResolveOnly(scopeTestPlatform(), ScopeCheck, "gh-ext")
	if err != nil {
		t.Fatal(err)
	}
	if len(sel.Sources()) != 1 {
		t.Fatalf("want one source, got %d", len(sel.Sources()))
	}
	ai, ok := sel.Sources()[0].(*AIInfraSource)
	if !ok || ai.Only != model.CatGHExt {
		t.Fatalf("gh-ext must select AIInfraSource limited to gh-ext, got %#v", sel.Sources()[0])
	}
	tools := ai.tools()
	if len(tools) != 1 || tools[0].binary != binGh {
		t.Fatalf("gh-ext must probe only gh, got %+v", tools)
	}
}

func TestResolveOnly_LabelsAreNotAliases(t *testing.T) {
	for _, raw := range []string{"Homebrew Cache", "Docker Cleanup", "nonexistent"} {
		if _, err := ResolveOnly(scopeTestPlatform(), ScopeCheck, raw); err == nil {
			t.Fatalf("--check --only %q must be invalid", raw)
		}
	}
}

func TestResolveOnlyAll_ClassifiesPhases(t *testing.T) {
	plat := scopeTestPlatform()
	upd, clean, err := ResolveOnlyAll(plat, "docker-clean")
	if err != nil {
		t.Fatalf("docker-clean is valid in the clean phase: %v", err)
	}
	if !upd.Empty() || clean.Empty() {
		t.Fatalf("update phase must be empty and clean phase non-empty: upd=%d clean=%d",
			len(upd.Sources()), len(clean.Sources()))
	}

	upd, clean, err = ResolveOnlyAll(plat, "brew")
	if err != nil || upd.Empty() || clean.Empty() {
		t.Fatalf("brew is valid in both phases: err=%v upd=%d clean=%d", err, len(upd.Sources()), len(clean.Sources()))
	}

	if _, _, err := ResolveOnlyAll(plat, "nonexistent"); err == nil {
		t.Fatal("a value empty in both phases must be invalid")
	}
}

func TestFullSelection_StaysInItsScope(t *testing.T) {
	plat := scopeTestPlatform()
	for _, src := range FullSelection(plat, ScopeUpdate).Sources() {
		if IsCleanupCategory(src.Category()) {
			t.Fatalf("update scope must not carry cleanup source %T", src)
		}
	}
	if len(FullSelection(plat, ScopeClean).Sources()) == 0 {
		t.Fatal("clean scope must have sources on this platform")
	}
	for _, src := range FullSelection(plat, ScopeClean).Sources() {
		if !IsCleanupCategory(src.Category()) {
			t.Fatalf("clean scope must not carry update source %T", src)
		}
	}
}

func TestRunSelection_ScansOnlySelectedSources(t *testing.T) {
	sel := Selection{scope: ScopeUpdate, only: "fake", sources: []Source{&fakeSource{cat: model.CatGo}}}
	out := RunSelection(t.Context(), model.PlatformInfo{}, sel)
	if len(out) != 1 || out[0].Category != model.CatGo || out[0].Total != 1 {
		t.Fatalf("RunSelection must scan exactly the selected sources, got %+v", out)
	}
}

func TestSourceMatchesSelection_CleanupOnlyAcceptsDockerClean(t *testing.T) {
	want := map[model.Category]struct{}{model.CatDockerClean: {}}
	if !sourceMatchesSelection(&DockerCleanSource{}, want, true) {
		t.Fatal("docker-clean category must select the docker cleanup source in cleanup-only runs")
	}
}
