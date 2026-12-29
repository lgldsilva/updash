package updater

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/lgldsilva/updash/internal/model"
)

// fakeApt answers apt-get the way apt does: a simulation reports what sim
// says about the named packages, an install is recorded.
type fakeApt struct {
	native    string    // `apt-mark showhold`
	batchEnd  time.Time // deadline of the whole batch
	sim       func(ctx context.Context, names []string) (out string, err error)
	hangAfter int      // simulations answered before the rest hang (0 = never)
	simulated []string // command lines of the simulations, with their privilege
	approved  []string // the last set a simulation found clear
	reserved  bool     // every simulation left half of the batch time over
	installed []string
}

// noteDeadline checks the deadline of a simulation against the batch's.
func (f *fakeApt) noteDeadline(ctx context.Context, batchEnd time.Time) {
	end, ok := ctx.Deadline()
	f.reserved = ok && (len(f.simulated) == 0 || f.reserved) && batchEnd.Sub(end) >= time.Until(batchEnd)/2
}

func stubApt(t *testing.T, f *fakeApt) {
	t.Helper()
	prevRun, prevElevated, prevOut := runUpdateCmd, runElevatedUpdateCmd, outputRunner
	t.Cleanup(func() { runUpdateCmd, runElevatedUpdateCmd, outputRunner = prevRun, prevElevated, prevOut })
	run := func(prefix string) func(context.Context, Options, string, ...string) (string, string, error) {
		return func(ctx context.Context, _ Options, name string, args ...string) (string, string, error) {
			i := slices.Index(args, "install")
			switch {
			case i < 0:
				return "", "", nil
			case slices.Contains(args, "-s"):
				f.noteDeadline(ctx, f.batchEnd)
				f.simulated = append(f.simulated, prefix+name+" "+strings.Join(args, " "))
				if f.hangAfter > 0 && len(f.simulated) > f.hangAfter {
					<-ctx.Done()
					return "", "", errors.New("signal: killed")
				}
			}
			names := slices.DeleteFunc(slices.Clone(args[i+1:]), func(a string) bool { return strings.HasPrefix(a, "-") })
			out, err := f.sim(ctx, names)
			if err != nil {
				return "", out, err
			}
			switch {
			case !slices.Contains(args, "-s"):
				f.installed = names
			case out == "":
				f.approved = names
			}
			return out, "", nil
		}
	}
	runUpdateCmd, runElevatedUpdateCmd = run(""), run("sudo ")
	outputRunner = func(_ context.Context, name string, args ...string) ([]byte, error) {
		if name == "apt-mark" {
			return []byte(f.native), nil
		}
		return nil, fmt.Errorf("unexpected command: %s %v", name, args)
	}
}

// draggedBy builds a simulation where each culprit also changes dep. With a
// native hold apt refuses instead of planning the change.
func draggedBy(dep string, native bool, culprit func(string) bool) func(context.Context, []string) (string, error) {
	return func(_ context.Context, names []string) (string, error) {
		if !slices.ContainsFunc(names, culprit) {
			return "", nil
		}
		if native {
			return " x : Depends: " + dep + " (>= 2) but 1 is to be installed", &exec.ExitError{}
		}
		return "Inst " + dep + " [1] (2 x [amd64])", nil
	}
}

func aptItems(names ...string) []*model.Item {
	items := make([]*model.Item, len(names))
	for i, name := range names {
		items[i] = outdatedItem(model.CatApt, name)
	}
	return items
}

// `apt-get update` can reveal a new version of a package that is held but was
// current when the scan ran.
func TestAptHold_NativeHoldNotListedByTheScan(t *testing.T) {
	f := &fakeApt{native: "libheld\n", sim: draggedBy("libheld", true, func(n string) bool { return n == "app" })}
	stubApt(t, f)
	res := runHeldBatch(t, model.CatApt, aptItems("app", "tool")...)
	if !IsHoldBlocked(res["app"]) || !res["tool"].Success || !slices.Equal(f.installed, []string{"tool"}) {
		t.Fatalf("installed=%v app=%+v tool=%+v", f.installed, res["app"], res["tool"])
	}
}

func TestAptHold_PackageHeldAfterTheScan(t *testing.T) {
	f := &fakeApt{native: "app:amd64\n", sim: func(context.Context, []string) (string, error) { return "", nil }}
	stubApt(t, f)
	res := runHeldBatch(t, model.CatApt, aptItems("app", "tool")...)
	if !IsHoldBlocked(res["app"]) || !slices.Equal(f.installed, []string{"tool"}) {
		t.Fatalf("installed=%v app=%+v", f.installed, res["app"])
	}
}

func TestAptHold_ManyConflictsAreIsolated(t *testing.T) {
	t.Setenv("UPDASH_HOLD", "nvidia-*")
	conflicts := func(n string) bool { return strings.HasSuffix(n, "3") }
	f := &fakeApt{sim: draggedBy("nvidia-driver", false, conflicts)}
	stubApt(t, f)
	names := numbered(200)
	res := runHeldBatch(t, model.CatApt, aptItems(names...)...)
	for _, name := range names {
		if IsHoldBlocked(res[name]) != conflicts(name) || res[name].Success == conflicts(name) {
			t.Fatalf("%s: %+v", name, res[name])
		}
	}
	if len(f.installed) != 180 {
		t.Fatalf("installed %d of 180", len(f.installed))
	}
}

// The simulations share the batch deadline with the install. When they use up
// their part, what is already proven safe is installed and the rest is named.
func TestAptHold_SlowSimulationsLeaveTimeToInstall(t *testing.T) {
	t.Setenv("UPDASH_HOLD", "nvidia-*")
	conflicts := func(n string) bool { return strings.HasSuffix(n, "3") }
	f := &fakeApt{hangAfter: 20, sim: draggedBy("nvidia-driver", false, conflicts)}
	stubApt(t, f)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	f.batchEnd, _ = ctx.Deadline()
	batch, err := PrepareUpdateBatch(ctx, model.CatApt, aptItems(numbered(200)...))
	if err != nil {
		t.Fatal(err)
	}
	results := ExecutePreparedBatch(ctx, batch, SilentOptions())
	if ctx.Err() != nil {
		t.Fatal("the simulations used the time reserved for the install")
	}
	ok, blocked, unchecked := 0, 0, 0
	for _, r := range results {
		switch {
		case r.Success:
			ok++
		case IsHoldBlocked(r):
			blocked++
		case strings.Contains(r.Error, "could not check held packages"):
			unchecked++
		default:
			t.Fatalf("unexpected result: %+v", r)
		}
	}
	if len(f.installed) == 0 || ok != len(f.installed) || unchecked == 0 || ok+blocked+unchecked != 200 {
		t.Fatalf("installed=%d ok=%d blocked=%d unchecked=%d", len(f.installed), ok, blocked, unchecked)
	}
	if !slices.Equal(f.installed, f.approved) {
		t.Fatalf("installed a set no simulation approved:\n%v\n%v", f.installed, f.approved)
	}
	if !f.reserved {
		t.Fatal("a simulation could use more than half of the batch time")
	}
}

func numbered(n int) []string {
	names := make([]string, n)
	for i := range names {
		names[i] = fmt.Sprintf("p%d", i)
	}
	return names
}

func TestAptHold_SimulatesWithTheInstallCommand(t *testing.T) {
	t.Setenv("UPDASH_HOLD", "nvidia-*")
	f := &fakeApt{sim: func(context.Context, []string) (string, error) { return "", nil }}
	stubApt(t, f)
	runHeldBatch(t, model.CatApt, aptItems("tool")...)
	if want := []string{"sudo apt-get install --only-upgrade -y -s tool"}; !slices.Equal(f.simulated, want) {
		t.Fatalf("simulated %v, want %v", f.simulated, want)
	}
}

func TestAptHold_QualifiedNameProtectsEveryArchitecture(t *testing.T) {
	t.Setenv("UPDASH_HOLD", "apt:libnvidia-*:amd64")
	f := &fakeApt{sim: draggedBy("libnvidia-compute-580", false, func(n string) bool { return n == "app" })}
	stubApt(t, f)
	res := runHeldBatch(t, model.CatApt, aptItems("app", "tool")...)
	if !IsHoldBlocked(res["app"]) || !slices.Equal(f.installed, []string{"tool"}) {
		t.Fatalf("installed=%v app=%+v", f.installed, res["app"])
	}
}

// When sudo would ask for the password again at every simulation, they run
// without it; only the install is elevated.
func TestAptHold_SimulationNeverAsksForAnotherPassword(t *testing.T) {
	t.Setenv("UPDASH_HOLD", "nvidia-*")
	prev := sudoReady
	t.Cleanup(func() { sudoReady = prev })
	sudoReady = func(context.Context) error { return errors.New("sudo password required") }
	f := &fakeApt{sim: func(context.Context, []string) (string, error) { return "", nil }}
	stubApt(t, f)
	res := runHeldBatch(t, model.CatApt, aptItems("tool")...)
	if want := []string{"apt-get install --only-upgrade -y -s tool"}; !slices.Equal(f.simulated, want) || !res["tool"].Success {
		t.Fatalf("simulated %v, want %v", f.simulated, want)
	}
}

// The inactivity watchdog can end a simulation before the time budget does.
func TestAptHold_StalledSimulationKeepsWhatIsProvenSafe(t *testing.T) {
	t.Setenv("UPDASH_HOLD", "nvidia-*")
	f := &fakeApt{}
	conflict := draggedBy("nvidia-driver", false, func(n string) bool { return n == "p7" })
	f.sim = func(ctx context.Context, names []string) (string, error) {
		if len(f.simulated) == 3 && f.installed == nil && !slices.Equal(names, numbered(4)) {
			return "", &inactivityError{command: "apt-get", window: time.Minute}
		}
		return conflict(ctx, names)
	}
	stubApt(t, f)
	res := runHeldBatch(t, model.CatApt, aptItems(numbered(8)...)...)
	if !slices.Equal(f.installed, numbered(4)) || len(f.simulated) != 3 || !IsHoldUnchecked(res["p5"]) || !res["p0"].Success {
		t.Fatalf("installed=%v simulated=%d p5=%+v", f.installed, len(f.simulated), res["p5"])
	}
}

func TestAptHold_SimulationFailureShowsTheReason(t *testing.T) {
	t.Setenv("UPDASH_HOLD", "nvidia-*")
	f := &fakeApt{sim: func(context.Context, []string) (string, error) {
		return "E: dpkg was interrupted\n", errors.New("exit status 100")
	}}
	stubApt(t, f)
	res := runHeldBatch(t, model.CatApt, aptItems("tool")...)
	if !strings.Contains(res["tool"].Error, "dpkg was interrupted") || f.installed != nil {
		t.Fatalf("tool=%+v", res["tool"])
	}
}
