package cli

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/lgldsilva/updash/internal/model"
	"github.com/lgldsilva/updash/internal/scanner"
	"github.com/lgldsilva/updash/internal/updater"
)

// holdApt describes the apt host the fixtures imitate. curl has no relation to
// the held nvidia-driver; app needs its new version.
type holdApt struct {
	native     string // `apt-mark showhold`
	simulate   string // shell run by every simulation first ("" = nothing)
	upgradable string // names `apt list --upgradable` prints before the install
}

// installHoldApt wires the real apt source, planner and executor to fixture
// binaries that are the whole PATH, and returns the log of every sudo and
// apt-get call. The fake sudo runs the fake apt-get, which behaves like the
// real one about holds: it refuses the whole -y batch.
func installHoldApt(t *testing.T, host holdApt) (calls string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("apt fixtures are shell scripts")
	}
	restoreHooks(t)
	fakeScan(nil, nil)
	withRealUpdater(t)
	canElevateNP = func(context.Context) bool { return true }
	dir := t.TempDir()
	calls = filepath.Join(dir, "calls")
	done := filepath.Join(dir, "done")
	writeScript(t, filepath.Join(dir, "apt"), "#!/bin/sh\necho Listing...\n"+
		"for p in "+host.upgradable+"; do\n"+
		"  if [ -f "+shQuote(done)+" ]; then case \"$p\" in curl) continue ;; esac; fi\n"+
		"  echo \"$p/stable 580 amd64 [upgradable from: 570]\"\ndone\n")
	writeScript(t, filepath.Join(dir, "apt-mark"), "#!/bin/sh\necho "+shQuote(host.native)+"\n")
	writeScript(t, filepath.Join(dir, "sudo"), "#!/bin/sh\n"+
		"if [ \"$1\" = -n ]; then exit 0; fi\nAS=sudo exec \"$@\"\n")
	writeScript(t, filepath.Join(dir, "apt-get"), "#!/bin/sh\nprintf '%s\\n' \"${AS:-user} $*\" >> "+shQuote(calls)+"\n"+
		"native="+shQuote(host.native)+"\n"+
		"case \"$* \" in\n"+
		"update*) exit 0 ;;\n"+
		"*' -s '*) :; "+host.simulate+" ;;\nesac\n"+
		"case \"$* \" in\n"+
		"*' nvidia-driver '*) [ -z \"$native\" ] || { echo 'E: Held packages were changed and -y was used without --allow-change-held-packages.' >&2; exit 100; } ;;\n"+
		"*' app '*) [ -z \"$native\" ] || { echo ' app : Depends: nvidia-driver (>= 580)' >&2; exit 100; }\n"+
		"  echo 'Inst nvidia-driver [570] (580 stable [amd64])' ;;\n"+
		"esac\n"+
		"case \"$* \" in *' -s '*) ;; *) : > "+shQuote(done)+" ;; esac\n")
	dropInheritedUpdateEnv(t)
	t.Setenv("PATH", dir)
	scopedFake(func(ctx context.Context, plat model.PlatformInfo, _ bool) []*model.SourceSummary {
		return []*model.SourceSummary{scanner.ScanSource(ctx, &scanner.AptSource{}, plat)}
	})
	return calls
}

// aptCaller is who the fixture log says ran apt-get: root needs no sudo.
func aptCaller() string {
	if os.Geteuid() == 0 {
		return "user "
	}
	return "sudo "
}

func assertOutput(t *testing.T, out string, want, unwanted []string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(out, w) {
			t.Errorf("missing %q in:\n%s", w, out)
		}
	}
	for _, u := range unwanted {
		if strings.Contains(out, u) {
			t.Errorf("unexpected %q in:\n%s", u, out)
		}
	}
}

var holdOrigins = []struct{ name, native, env, reason string }{
	{"apt-mark hold", "nvidia-driver", "", "apt-mark hold"},
	{"UPDASH_HOLD", "", "apt:nvidia-*", "UPDASH_HOLD apt:nvidia-*"},
	{"UPDASH_HOLD with architecture", "", "apt:nvidia-driver:amd64", "UPDASH_HOLD apt:nvidia-driver"},
}

func TestRunUpdate_HeldAptPackageDoesNotBreakOrJoinTheBatch(t *testing.T) {
	for _, tc := range holdOrigins {
		t.Run(tc.name, func(t *testing.T) {
			calls := installHoldApt(t, holdApt{native: tc.native, upgradable: "curl nvidia-driver"})
			t.Setenv("UPDASH_HOLD", tc.env)
			var ok, fail int
			var err error
			out := captureStdout(t, func() { ok, fail, err = RunUpdate(context.Background(), Config{Strict: true}) })
			if err != nil || ok != 1 || fail != 0 {
				t.Fatalf("ok=%d fail=%d err=%v\n%s", ok, fail, err, out)
			}
			want := []string{aptCaller() + "update", aptCaller() + "install --only-upgrade -y -s curl", aptCaller() + "install --only-upgrade -y curl"}
			if got := readLines(t, calls); !slices.Equal(got, want) {
				t.Fatalf("calls:\n%s", strings.Join(got, "\n"))
			}
			assertOutput(t, out,
				[]string{"1 item(s) held", "nvidia-driver  570 → 580", "(held: " + tc.reason + ")", "nothing else is outdated (1 held)"},
				[]string{"still outdated", "not attempted", "✘"})
		})
	}
}

// The held package is not in the first scan at all: only the simulation shows
// that app would bring it along.
func TestRunUpdate_SimulationFindsAHeldDependency(t *testing.T) {
	for _, tc := range holdOrigins {
		t.Run(tc.name, func(t *testing.T) {
			calls := installHoldApt(t, holdApt{native: tc.native, upgradable: "app curl"})
			t.Setenv("UPDASH_HOLD", tc.env)
			var ok, fail int
			out := captureStdout(t, func() { ok, fail, _ = RunUpdate(context.Background(), Config{}) })
			want := []string{
				aptCaller() + "update",
				aptCaller() + "install --only-upgrade -y -s app curl",
				aptCaller() + "install --only-upgrade -y -s app",
				aptCaller() + "install --only-upgrade -y -s curl",
				aptCaller() + "install --only-upgrade -y curl",
			}
			if got := readLines(t, calls); ok != 1 || fail != 0 || !slices.Equal(got, want) {
				t.Fatalf("ok=%d fail=%d calls:\n%s\n%s", ok, fail, strings.Join(got, "\n"), out)
			}
			assertOutput(t, out, []string{"app — held: would also change nvidia-driver"}, nil)
		})
	}
}

func TestRunAll_BlockedUpdatesAreNotUpToDate(t *testing.T) {
	installHoldApt(t, holdApt{upgradable: "app"})
	t.Setenv("UPDASH_HOLD", "apt:nvidia-*")
	out := captureStdout(t, func() {
		if err := RunAll(context.Background(), Config{}); err != nil {
			t.Fatal(err)
		}
	})
	assertOutput(t, out, []string{"app — held: would also change nvidia-driver"}, []string{"Everything is up to date"})
}

// A package that could not be checked is a failure for cron, whatever its name
// or apt's message look like to the password and Homebrew heuristics.
func TestRunUpdate_UncheckedHoldsFailTheRun(t *testing.T) {
	for _, tc := range []struct{ name, pkg, simulate, reason string }{
		{"message mentions sudo", "curl", "echo 'E: run dpkg --configure -a with sudo' >&2; exit 100", "with sudo"},
		{"out of time, name of a Homebrew hint", "microsoft-edge-stable", "kill -STOP $$", "in time"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			installHoldApt(t, holdApt{upgradable: tc.pkg, simulate: tc.simulate})
			t.Setenv("UPDASH_HOLD", "apt:nvidia-*")
			executePreparedBatch = func(ctx context.Context, b *updater.PreparedUpdateBatch, opts updater.Options) []*updater.Result {
				ctx, cancel := context.WithTimeout(ctx, 6*time.Second) // half of it goes to the simulation
				defer cancel()
				return updater.ExecutePreparedBatch(ctx, b, opts)
			}
			var fail int
			var err error
			out := captureStdout(t, func() { _, fail, err = RunUpdate(context.Background(), Config{}) })
			if fail != 1 || ExitCode(err) == 0 {
				t.Fatalf("fail=%d err=%v\n%s", fail, err, out)
			}
			assertOutput(t, out, []string{"Failed:", "could not check held packages", tc.reason}, []string{"Need password"})
		})
	}
}
