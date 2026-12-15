package scanner_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/lgldsilva/updash/internal/cleaner"
	"github.com/lgldsilva/updash/internal/model"
	"github.com/lgldsilva/updash/internal/scanner"
)

// Regression: a symlinked host-log root (~/.local/state -> elsewhere) was not
// followed, so the scan found no rotated log and reported nothing. This is the
// scan -> clean path through the public scanner API, with HOME pointing at a
// temp dir whose .local/state is a symlink.
func TestHostLogs_symlinkedStateRootScanThenClean(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	real := filepath.Join(t.TempDir(), "real-state")
	if err := os.MkdirAll(filepath.Join(home, ".local"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, filepath.Join(home, ".local", "state")); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(real, "app", "run.log.1")
	if err := os.MkdirAll(filepath.Dir(logPath), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(logPath, []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().AddDate(0, 0, -60)
	if err := os.Chtimes(logPath, old, old); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	plat := model.PlatformInfo{OS: "linux", Distro: "ubuntu"}
	var item *model.Item
	for _, src := range scanner.EnabledSources(plat, true) {
		if src.Category() != model.CatHomelabClean {
			continue
		}
		for _, it := range scanner.ScanSource(ctx, src, plat).Items {
			if it.Name == "host-logs:user-state" {
				item = it
			}
		}
	}
	if item == nil || item.Status != model.StatusCleanCandidate || len(item.Paths) != 1 {
		t.Fatalf("scan must find the rotated log through the symlinked state root: %+v", item)
	}

	res := cleaner.CleanAllWithOptions(ctx, []*model.Item{item}, cleaner.SilentOptions())
	if len(res) != 1 || !res[0].Success {
		t.Fatalf("clean through the symlinked state root failed: %+v", res)
	}
	if _, err := os.Lstat(logPath); !os.IsNotExist(err) {
		t.Fatalf("approved rotated log must be removed, lstat err=%v", err)
	}
}
