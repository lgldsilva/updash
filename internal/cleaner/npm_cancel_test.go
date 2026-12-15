package cleaner

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	"github.com/lgldsilva/updash/internal/model"
)

// Regression: cancelling while `npm cache clean` runs stopped the scoped npx
// removal, yet the item still reported Success with a "cleaned" output. A
// removal the user cancelled is a failed item with the error in Result.
func TestNpmCache_CancelDuringCacheCleanFailsItem(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	stale := mkTree(t, filepath.Join(home, ".npm", "_npx"), "stale-hash", 400)
	recordExec(t)
	mark := filepath.Join(t.TempDir(), "started")
	release := filepath.Join(t.TempDir(), "release")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	prev := commandContext
	commandContext = func(c context.Context, name string, args ...string) *exec.Cmd {
		cmd := prev(c, name, args...)
		if name == "npm" && slices.Contains(args, "cache") {
			cmd.Env = append(cmd.Env, fakeMarkEnv+"="+mark, fakeWaitEnv+"="+release)
		}
		return cmd
	}
	t.Cleanup(func() { commandContext = prev })

	item := &model.Item{Name: "npm cache", Category: model.CatCache, Paths: []string{stale}}
	done := make(chan *Result, 1)
	go func() { done <- CleanOne(ctx, item, SilentOptions()) }()
	waitForFile(mark)
	cancel()
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	res := <-done
	if res.Success {
		t.Fatalf("npx removal stopped by cancel must fail the item, res=%+v", res)
	}
	if res.Error == "" {
		t.Fatalf("failed item must carry the error in Result.Error, res=%+v", res)
	}
	mustExist(t, stale)
}
