package tui

import (
	"context"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/lgldsilva/updash/internal/model"
	"github.com/lgldsilva/updash/internal/scanner"
	"github.com/lgldsilva/updash/internal/updater"
)

type agentMessages []tea.Msg

func (m *agentMessages) Send(msg tea.Msg) { *m = append(*m, msg) }

func TestAgentWorkerVerifiesBeforeSuccess(t *testing.T) {
	prev := seams
	t.Cleanup(func() { seams = prev })
	src := &scanner.AgentSource{}
	seams.EnabledSources = func(model.PlatformInfo, bool) []scanner.Source { return []scanner.Source{src} }
	seams.PlansRequireElevation = updater.PlansRequireElevation
	for _, changed := range []bool{false, true} {
		it := &model.Item{Name: "Codex", Category: model.CatAgent, PackageID: "@openai/codex", CurrentVer: "1.2.0", AvailableVer: "1.3.0", AgentInstall: model.AgentInstall{Method: model.AgentInstallNpmOther, Prefix: "/a", BinPath: "/bin/codex", Resolved: "/a/codex.js", PackageID: "@openai/codex"}}
		group := &preparedUpdateGroup{category: model.CatAgent, source: SourceIdentity{Category: model.CatAgent, Label: src.Label()}, batch: elevBatchStub{cat: model.CatAgent, items: []*model.Item{it}}}
		seams.ExecutePreparedBatch = func(context.Context, preparedUpdateBatch, updater.Options) []*updater.Result {
			return []*updater.Result{{Item: it, Success: true}}
		}
		seams.ScanSource = func(context.Context, scanner.Source, model.PlatformInfo) *model.SourceSummary {
			next := it.Clone()
			next.Status, next.CurrentVer = model.StatusOK, "1.3.0"
			if changed {
				next.AgentInstall.Prefix = "/b"
				next.AgentInstall.Resolved = "/b/codex.js"
			}
			return &model.SourceSummary{Category: model.CatAgent, Label: src.Label(), Items: []*model.Item{next}}
		}
		var msgs agentMessages
		ok, fail, _ := runUpdateGroup(&workerEnv{ctx: t.Context()}, group, 0, 1, &msgs)
		if (ok == 1) == changed || (fail == 1) != changed || len(msgs) != 3 {
			t.Errorf("changed=%t ok=%d fail=%d msgs=%d", changed, ok, fail, len(msgs))
		}
	}
}
