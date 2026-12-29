package scanner

import (
	"context"
	"errors"
	"testing"

	"github.com/lgldsilva/updash/internal/model"
)

type fixedSource struct {
	cat   model.Category
	items []*model.Item
}

func (s fixedSource) Category() model.Category { return s.cat }
func (s fixedSource) Label() string            { return string(s.cat) }
func (s fixedSource) Icon() string             { return "x" }
func (s fixedSource) Scan(context.Context, model.PlatformInfo) ([]*model.Item, error) {
	return s.items, nil
}

func scanFixed(cat model.Category, items ...*model.Item) *model.SourceSummary {
	return ScanSource(context.Background(), fixedSource{cat: cat, items: items}, model.PlatformInfo{})
}

func TestScanSource_HoldsMatchingUpdates(t *testing.T) {
	t.Setenv("UPDASH_HOLD", "apt:nvidia-*")
	held := &model.Item{Name: "nvidia-driver", Category: model.CatApt, CurrentVer: "1", AvailableVer: "2", Status: model.StatusOutdated}
	free := &model.Item{Name: "curl", Category: model.CatApt, Status: model.StatusOutdated}
	current := &model.Item{Name: "nvidia-utils", Category: model.CatApt, Status: model.StatusOK}
	sum := scanFixed(model.CatApt, held, free, current)
	if held.Status != model.StatusHeld || held.HoldReason != "UPDASH_HOLD apt:nvidia-*" || held.AvailableVer != "2" {
		t.Fatalf("held item = %+v", held)
	}
	if free.Status != model.StatusOutdated || current.Status != model.StatusOK {
		t.Fatalf("free=%v current=%v", free.Status, current.Status)
	}
	if sum.Held != 1 || sum.Outdated != 1 || sum.OK != 1 || sum.Total != 3 {
		t.Fatalf("summary = %+v", sum)
	}
}

func TestScanSource_InvalidHoldFailsClosed(t *testing.T) {
	t.Setenv("UPDASH_HOLD", "nvidia-[")
	sum := scanFixed(model.CatApt, &model.Item{Name: "curl", Category: model.CatApt, Status: model.StatusOutdated})
	if sum.Outdated != 0 || sum.ErrorCount != 1 {
		t.Fatalf("an unreadable hold list must leave no update target: %+v", sum)
	}
	clean := scanFixed(model.CatDockerClean, &model.Item{Name: "x", Category: model.CatDockerClean, Status: model.StatusCleanCandidate})
	if clean.ErrorCount != 0 || clean.Outdated != 1 {
		t.Fatalf("cleanup sources do not depend on UPDASH_HOLD: %+v", clean)
	}
}

func TestScanSource_HoldIdentities(t *testing.T) {
	outdated := func(cat model.Category, name, id string) *model.Item {
		return &model.Item{Name: name, PackageID: id, Category: cat, Status: model.StatusOutdated}
	}
	gh := func() *model.Item {
		it := outdated(model.CatGHExt, "Gh Extensions", "")
		it.Details = ghExtensionNames("gh dash\tdlvhdr/gh-dash\tv4.1.0\tUpdate available\n")
		return it
	}
	agy := &model.Item{Name: "Agy", Category: model.CatAgent, Status: model.StatusInfo}
	for _, tc := range []struct {
		name, hold string
		source     model.Category
		item       *model.Item
		want       bool
	}{
		{"package id", "winget:Foo.*", model.CatWinget, outdated(model.CatWinget, "Foo App", "Foo.App"), true},
		{"npm rule holds the agent it feeds", "npm:@openai/codex", model.CatAgent, outdated(model.CatAgent, "Codex", "@openai/codex"), true},
		{"agent rule holds its npm package", "agent:Codex", model.CatNpm, outdated(model.CatNpm, "@openai/codex", ""), true},
		{"agent rule by package holds the npm row", "agent:@openai/codex", model.CatNpm, outdated(model.CatNpm, "@openai/codex", ""), true},
		{"agent rule by package holds the pnpm row", "agent:@openai/codex", model.CatPnpm, outdated(model.CatPnpm, "@openai/codex", ""), true},
		{"agent rule by package holds the bun row", "agent:@openai/*", model.CatBun, outdated(model.CatBun, "@openai/codex", ""), true},
		{"agent rule by package holds the agent", "agent:@openai/codex", model.CatAgent, outdated(model.CatAgent, "Codex", "@openai/codex"), true},
		{"OpenCode v2 package in pnpm", "agent:OpenCode", model.CatPnpm, outdated(model.CatPnpm, "@opencode/cli", ""), true},
		{"OpenCode v2 package in bun", "agent:@opencode/cli", model.CatBun, outdated(model.CatBun, "@opencode/cli", ""), true},
		{"agent glob leaves other npm packages", "agent:*", model.CatNpm, outdated(model.CatNpm, "typescript", ""), false},
		{"unrelated npm package", "agent:Codex", model.CatNpm, outdated(model.CatNpm, "typescript", ""), false},
		{"agent updated without freshness", "agent:Agy", model.CatAgent, agy, true},
		{"App Store name with an invisible mark", "mas:WhatsApp", model.CatMAS, outdated(model.CatMAS, "\u200eWhatsApp", "310633997"), true},
		{"brew tap formula by short name", "brew:terraform", model.CatBrew, outdated(model.CatBrew, "hashicorp/tap/terraform", ""), true},
		{"unscoped extension name", "gh-dash", model.CatAI, gh(), true},
		{"unscoped extension command", "dash", model.CatAI, gh(), true},
		{"unscoped extension repository", "dlvhdr/*", model.CatAI, gh(), true},
		{"unscoped other name leaves gh", "gh-copilot", model.CatAI, gh(), false},
		{"any extension rule holds the gh row", "gh-ext:gh-dash", model.CatAI, outdated(model.CatGHExt, "Gh Extensions", ""), true},
		{"other rules leave the gh row", "apt:*", model.CatAI, outdated(model.CatGHExt, "Gh Extensions", ""), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("UPDASH_HOLD", tc.hold)
			scanFixed(tc.source, tc.item)
			if got := tc.item.Status == model.StatusHeld; got != tc.want {
				t.Fatalf("held=%v, want %v", got, tc.want)
			}
		})
	}
}

// swapExecCommand answers commands from replies; anything else is missing.
func swapExecCommand(t *testing.T, replies map[string]string) {
	t.Helper()
	prev := execCommand
	t.Cleanup(func() { execCommand = prev })
	execCommand = func(_ context.Context, name string, args ...string) ([]byte, error) {
		key := name
		for _, a := range args {
			key += " " + a
		}
		if out, ok := replies[key]; ok {
			return []byte(out), nil
		}
		return nil, errors.New("not mocked: " + key)
	}
}

const aptTwoUpgradable = "Listing...\n" +
	"curl/stable 8.2 amd64 [upgradable from: 8.1]\n" +
	"nvidia-driver/stable 580 amd64 [upgradable from: 570]\n"

func TestAptScan_RespectsAptMarkHold(t *testing.T) {
	swapExecCommand(t, map[string]string{
		"apt list --upgradable -q": aptTwoUpgradable,
		"apt-mark showhold":        "nvidia-driver:i386\nzsh\n",
	})
	items, err := (&AptSource{}).Scan(context.Background(), model.PlatformInfo{})
	if err != nil || len(items) != 2 {
		t.Fatalf("items=%v err=%v", items, err)
	}
	if items[0].Status != model.StatusOutdated {
		t.Errorf("curl = %+v", items[0])
	}
	if items[1].Status != model.StatusHeld || items[1].HoldReason != "apt-mark hold" || items[1].AvailableVer != "580" {
		t.Errorf("nvidia-driver = %+v", items[1])
	}
}

func TestAptScan_UnreadableHoldsKeepTheScan(t *testing.T) {
	swapExecCommand(t, map[string]string{"apt list --upgradable -q": aptTwoUpgradable})
	items, _ := (&AptSource{}).Scan(context.Background(), model.PlatformInfo{})
	if len(items) != 2 || items[1].Status != model.StatusOutdated {
		t.Fatalf("items=%v", items)
	}
}

func TestSnapScan_RespectsRefreshHold(t *testing.T) {
	swapExecCommand(t, map[string]string{
		"snap refresh --list": "Name  Version Rev Size Publisher Notes\nfirefox 141 9 1MB mozilla -\nlxd 6 8 1MB canonical -\n",
		"snap list":           "Name  Version Rev Tracking Publisher Notes\nfirefox 140 8 latest/stable mozilla held\nlxd 5 7 latest/stable canonical classic\n",
	})
	items, _ := (&SnapSource{}).Scan(context.Background(), model.PlatformInfo{})
	if len(items) != 2 || items[0].Status != model.StatusHeld || items[1].Status != model.StatusOutdated {
		t.Fatalf("items=%+v", items)
	}
}

func TestGhExtensionsRow_CarriesTheNamesToHold(t *testing.T) {
	enableMocks()
	t.Cleanup(enableMocks)
	tool := infraTestTool(t, "Gh Extensions")
	setMock(binGh, tool.latestCmd[1:], "gh dash\tdlvhdr/gh-dash\tv4.1.0\tUpdate available\n", nil)
	it := runInfraLatest(t, "Gh Extensions")
	t.Setenv("UPDASH_HOLD", "gh-dash")
	scanFixed(model.CatAI, it)
	if it.Status != model.StatusHeld {
		t.Fatalf("item = %+v", it)
	}
}
