package scanner

import (
	"context"
	"errors"
	"testing"

	"github.com/lgldsilva/updash/internal/model"
)

// infraTestTool returns the catalog entry for name (fails the test if absent).
func infraTestTool(t *testing.T, name string) infraTool {
	t.Helper()
	for _, tool := range aiInfraCatalog() {
		if tool.name == name {
			return tool
		}
	}
	t.Fatalf("no infra tool %q in catalog", name)
	return infraTool{}
}

// runInfraLatest runs the freshness probe of one catalog tool against the
// strict mock and returns the resulting item.
func runInfraLatest(t *testing.T, name string) *model.Item {
	t.Helper()
	tool := infraTestTool(t, name)
	it := &model.Item{Name: tool.name, Category: tool.category, Status: model.StatusInfo}
	applyInfraLatest(context.Background(), it, tool)
	return it
}

func TestInfraLatest_GcloudNonZeroExitIsUnverifiedEvenWithPartialOutput(t *testing.T) {
	enableMocks()
	t.Cleanup(enableMocks)
	tool := infraTestTool(t, binGcloud)
	// Partial stdout + non-zero exit: must not be trusted as "update available".
	setMock(binGcloud, tool.latestCmd[1:], "bq\n", errors.New("exit status 1"))

	it := runInfraLatest(t, binGcloud)
	if it.Status != model.StatusUnverified {
		t.Fatalf("gcloud partial output + exit 1: status = %v, want StatusUnverified", it.Status)
	}
}

func TestInfraLatest_GhExtensionNonZeroExitIsUnverifiedEvenWithPartialOutput(t *testing.T) {
	enableMocks()
	t.Cleanup(enableMocks)
	tool := infraTestTool(t, "Gh Extensions")
	partial := "gh copilot\tgithub/gh-copilot\tv1.2.0\tUpdate available\n"
	setMock(binGh, tool.latestCmd[1:], partial, errors.New("exit status 1"))

	it := runInfraLatest(t, "Gh Extensions")
	if it.Status != model.StatusUnverified {
		t.Fatalf("gh extension partial output + exit 1: status = %v, want StatusUnverified", it.Status)
	}
}

func TestInfraLatest_SemidxNonZeroExitWithoutMarkerIsUnverified(t *testing.T) {
	enableMocks()
	t.Cleanup(enableMocks)
	tool := infraTestTool(t, binSemidx)
	setMock(binSemidx, tool.latestCmd[1:], "error: network unreachable\n", errors.New("exit status 1"))

	it := runInfraLatest(t, binSemidx)
	if it.Status != model.StatusUnverified {
		t.Fatalf("semidx exit 1 without update marker: status = %v, want StatusUnverified", it.Status)
	}
}

func TestInfraLatest_SemidxNonZeroExitWithMarkerIsOutdated(t *testing.T) {
	enableMocks()
	t.Cleanup(enableMocks)
	tool := infraTestTool(t, binSemidx)
	out := "latest: v0.47.0\nupdate is available\n"
	setMock(binSemidx, tool.latestCmd[1:], out, errors.New("exit status 1"))

	it := runInfraLatest(t, binSemidx)
	if it.Status != model.StatusOutdated {
		t.Fatalf("semidx exit 1 with update marker: status = %v, want StatusOutdated", it.Status)
	}
	if it.AvailableVer != "v0.47.0" {
		t.Fatalf("AvailableVer = %q, want v0.47.0", it.AvailableVer)
	}
}

func TestInfraLatest_SemidxZeroExitNoMarkerIsOK(t *testing.T) {
	enableMocks()
	t.Cleanup(enableMocks)
	tool := infraTestTool(t, binSemidx)
	setMock(binSemidx, tool.latestCmd[1:], "already up to date\n", nil)

	it := runInfraLatest(t, binSemidx)
	if it.Status != model.StatusOK {
		t.Fatalf("semidx exit 0 no marker: status = %v, want StatusOK", it.Status)
	}
}
