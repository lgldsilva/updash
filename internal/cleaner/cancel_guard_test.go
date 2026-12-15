package cleaner

// cancel_guard_test.go — C1 and C3a: cancellation stops the next item, path,
// container or command, but a command already running finishes (with the item
// timeout still applied). countdownCtx makes the stop point deterministic.

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/lgldsilva/updash/internal/model"
)

// countdownCtx reports no error for its first n Err calls and context.Canceled
// afterwards, so a test can stop a loop after an exact number of checks.
type countdownCtx struct {
	context.Context
	n int
}

func (c *countdownCtx) Err() error {
	if c.n > 0 {
		c.n--
		return nil
	}
	return context.Canceled
}

// hookCommandContext wraps the fake exec seam for the duration of the test.
// before runs for each command with the context it receives.
func hookCommandContext(t *testing.T, before func(ctx context.Context, name string, args []string)) {
	t.Helper()
	prev := commandContext
	commandContext = func(ctx context.Context, name string, args ...string) *exec.Cmd {
		before(ctx, name, args)
		return prev(ctx, name, args...)
	}
	t.Cleanup(func() { commandContext = prev })
}

// Regression: an item started after the user cancelled was still cleaned.
func TestCleanAll_CancelledBeforeStartStartsNothing(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	stale := mkTree(t, root, "maven-stale", 200)
	it := &model.Item{
		Name: "dev-cache:maven", Category: model.CatHomelabClean,
		PackageID: root, Paths: []string{stale},
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	results := CleanAllWithOptions(ctx, []*model.Item{it}, SilentOptions())
	if len(results) != 1 || results[0].Success || !strings.Contains(results[0].Error, "cancel") {
		t.Fatalf("cancelled item must report not started, results=%+v", results)
	}
	mustExist(t, stale)
}

// Regression: cancellation used to kill a running `go clean` and the next item
// still started. The running command finishes; the next item does not start.
func TestCleanAll_CancelKeepsRunningCommandAndStopsNextItem(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	next := mkTree(t, filepath.Join(home, ".m2"), "stale", 200)
	log := recordExec(t)
	mark := filepath.Join(t.TempDir(), "started")
	release := filepath.Join(t.TempDir(), "release")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	built := make(chan context.Context, 1)
	prev := commandContext
	commandContext = func(c context.Context, name string, args ...string) *exec.Cmd {
		cmd := prev(c, name, args...)
		if name == "go" && slices.Contains(args, "clean") {
			built <- c
			cmd.Env = append(cmd.Env, fakeMarkEnv+"="+mark, fakeWaitEnv+"="+release)
		}
		return cmd
	}
	t.Cleanup(func() { commandContext = prev })

	items := []*model.Item{
		{Name: "go cache", Category: model.CatCache},
		{Name: "dev-cache:maven", Category: model.CatHomelabClean,
			PackageID: filepath.Join(home, ".m2"), Paths: []string{next}},
	}
	done := make(chan []*Result, 1)
	go func() { done <- CleanAllWithOptions(ctx, items, SilentOptions()) }()
	waitForFile(mark)
	inflight := <-built
	cancel()
	if inflight.Err() != nil {
		t.Fatal("running command context must not be cancelled by the user cancel")
	}
	if _, ok := inflight.Deadline(); !ok {
		t.Fatal("item timeout must still apply to the running command")
	}
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	results := <-done
	if len(results) != 2 {
		t.Fatalf("want one result per item, got %d", len(results))
	}
	if !results[0].Success {
		t.Fatalf("running command must finish after cancel, res=%+v", results[0])
	}
	if results[1].Success {
		t.Fatalf("next item must not start after cancel, res=%+v", results[1])
	}
	if got := log.joined(); !strings.Contains(got, "go clean -cache") || strings.Contains(got, "maven") {
		t.Fatalf("unexpected commands %q", got)
	}
	mustExist(t, next)
}

// Regression: cancelling mid-item must stop the removal of the remaining paths
// (C1) without touching paths in the scan that were not yet reached.
func TestCleanOne_CancelStopsBetweenPaths(t *testing.T) {
	root := t.TempDir()
	a := mkTree(t, root, "a", 200)
	b := mkTree(t, root, "b", 200)
	c := mkTree(t, root, "c", 200)
	it := &model.Item{Name: "dev-cache:maven", Category: model.CatHomelabClean,
		PackageID: root, Paths: []string{a, b, c}}
	ctx := &countdownCtx{Context: context.Background(), n: 2}
	res := CleanOne(ctx, it, SilentOptions())
	if res.Success {
		t.Fatalf("a cancelled removal must not report success: %+v", res)
	}
	gone := 0
	for _, p := range []string{a, b, c} {
		if _, err := os.Lstat(p); os.IsNotExist(err) {
			gone++
		}
	}
	if gone == 0 || gone == 3 {
		t.Fatalf("expected a proper prefix removed, %d of 3 removed", gone)
	}
	mustExist(t, c)
}

// Regression: ephemeral-reap kept stopping containers after the cancel.
func TestDockerEphemeral_CancelStopsBetweenContainers(t *testing.T) {
	t.Setenv("UPDASH_DOCKER_EPHEMERAL_PATTERNS", "sweep-*")
	t.Setenv("UPDASH_DOCKER_EPHEMERAL_MAX_HOURS", "12")
	t.Setenv(fakeStdoutEnv, "abc\tsweep-old-1\t2 days\ndef\tsweep-old-2\t2 days\n")
	log := recordExec(t)
	item := &model.Item{
		Name: "docker ephemeral-reap", Category: model.CatDockerClean,
		Details: []string{"sweep-old-1 (abc)", "sweep-old-2 (def)"},
	}
	ctx := &countdownCtx{Context: context.Background(), n: 1}
	cleanDockerEphemeral(ctx, item, SilentOptions())
	if got := log.joined(); strings.Contains(got, "def") {
		t.Fatalf("container def must not be touched after cancel, calls=%q", got)
	}
}

// Regression: the SDKMAN loop uninstalled every removable version after cancel.
func TestCleanSDKMAN_CancelStopsBetweenUninstalls(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	mkSDKCandidate(t, home, "java", "21.0.1-tem", "21.0.1-tem", "21.0.2-tem", "21.0.3-tem", "21.0.4-tem", "21.0.5-tem")
	log := recordExec(t)
	item := &model.Item{Name: "java 21", Category: model.CatSDKMAN, CurrentVer: "21.0.5-tem"}
	ctx := &countdownCtx{Context: context.Background(), n: 1}
	cleanSDKMAN(ctx, item, SilentOptions())
	got := log.joined()
	if strings.Contains(got, "uninstall java 21.0.3-tem") || strings.Contains(got, "uninstall java 21.0.4-tem") {
		t.Fatalf("uninstalls after cancel must not start, calls=%q", got)
	}
}

// Regression: a multi-command item started its second command after cancel.
// The first command finishes; the second must not start.
func TestCleanOne_CancelStopsSecondCommandOfItem(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// disk-pressure is the item with two commands (C9); apt-cache now has one.
	var calls []string
	hookCommandContext(t, func(_ context.Context, name string, args []string) {
		calls = append(calls, strings.Join(append([]string{name}, args...), " "))
		cancel()
	})

	item := &model.Item{Name: "disk-pressure", Category: model.CatHomelabClean}
	res := CleanOne(ctx, item, SilentOptions())
	if len(calls) != 1 {
		t.Fatalf("second command must not start after cancel, sudo calls=%q", calls)
	}
	if res.Success {
		t.Fatalf("an item stopped by cancel must not report success: %+v", res)
	}
}
