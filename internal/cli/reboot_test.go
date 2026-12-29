package cli

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/lgldsilva/updash/internal/model"
	"github.com/lgldsilva/updash/internal/platform"
	"github.com/lgldsilva/updash/internal/scanner"
	"github.com/lgldsilva/updash/internal/updater"
)

var (
	rebootAsked = platform.RebootStatus{State: platform.RebootRequested, Packages: []string{"linux-base", "libc6"}}
	rebootNvidi = platform.RebootStatus{State: platform.RebootNotRequested, NvidiaLoaded: "580.178.04", NvidiaInstalled: "580.196.11"}
)

const (
	askedLine   = "⚠ Reboot pending: requested by the system\n  Packages: linux-base, libc6\n"
	nvidiaLine  = "⚠ NVIDIA driver mismatch: 580.178.04 loaded, 580.196.11 installed\n"
	unknownLine = "ℹ Reboot status unknown"
)

// rebootHost fakes an apt host with one outdated package.
func rebootHost(t *testing.T, st platform.RebootStatus) {
	t.Helper()
	restoreHooks(t)
	fakeScan([]*model.SourceSummary{{
		Category: model.CatApt, Label: "apt", Total: 1, Outdated: 1,
		Items: []*model.Item{{Name: "curl", Category: model.CatApt, Status: model.StatusOutdated, CurrentVer: "1", AvailableVer: "2"}},
	}}, nil)
	detectPlatform = func() model.PlatformInfo {
		return model.PlatformInfo{OS: "linux", Distro: "ubuntu", HasApt: true, HasNpm: true}
	}
	readRebootStatus = func() platform.RebootStatus { return st }
	canElevateNP = func(context.Context) bool { return true }
	updateCategory = func(_ context.Context, _ model.Category, items []*model.Item, _ updater.Options) []*updater.Result {
		return []*updater.Result{{Item: items[0], Error: "install failed (stub)"}}
	}
}

func checkOutput(t *testing.T, cfg Config) (string, error) {
	t.Helper()
	var err error
	out := captureStdout(t, func() { err = RunCheck(context.Background(), cfg) })
	return out, err
}

func TestRunCheck_rebootNotice(t *testing.T) {
	boxed := rebootNvidi
	boxed.Container = true
	many := platform.RebootStatus{State: platform.RebootRequested, Packages: []string{"a", "b", "c", "d", "e", "f", "g"}}
	both := rebootNvidi
	both.State = platform.RebootRequested
	tests := []struct {
		name   string
		st     platform.RebootStatus
		cfg    Config
		want   []string
		absent []string
	}{
		{"requested", rebootAsked, Config{}, []string{askedLine}, []string{"NVIDIA", unknownLine}},
		{"requested, names unknown", platform.RebootStatus{State: platform.RebootRequested}, Config{}, []string{"Reboot pending"}, []string{"Packages:"}},
		{"long list is cut", many, Config{}, []string{"Packages: a, b, c, d, e (+2 more)"}, nil},
		{"nvidia only", rebootNvidi, Config{}, []string{nvidiaLine}, []string{"Reboot pending"}},
		{"nvidia in a container", boxed, Config{}, []string{nvidiaLine}, []string{"eboot", "may stop working"}},
		{"both", both, Config{}, []string{"Reboot pending", nvidiaLine}, nil},
		{"none", platform.RebootStatus{State: platform.RebootNotRequested}, Config{Verbose: true}, nil, []string{"Reboot", "NVIDIA"}},
		{"unknown is said", platform.RebootStatus{}, Config{Verbose: true}, []string{unknownLine}, []string{"pending:"}},
		{"unknown, quiet", platform.RebootStatus{}, Config{}, nil, []string{"Reboot"}},
		{"--only apt", rebootAsked, Config{Only: "apt"}, []string{askedLine}, nil},
		{"--only npm", rebootAsked, Config{Only: "npm", Verbose: true}, nil, []string{"Reboot"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rebootHost(t, tt.st)
			out, err := checkOutput(t, tt.cfg)
			if err != nil {
				t.Fatalf("the notice must not change the result: %v", err)
			}
			assertNotice(t, out, tt.want, tt.absent)
		})
	}
}

func assertNotice(t *testing.T, out string, want, absent []string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(out, w) {
			t.Errorf("missing %q in:\n%s", w, out)
		}
	}
	for _, a := range absent {
		if strings.Contains(out, a) {
			t.Errorf("unexpected %q in:\n%s", a, out)
		}
	}
}

func TestRunCheck_rebootUnknownWithoutApt(t *testing.T) {
	rebootHost(t, platform.RebootStatus{})
	detectPlatform = func() model.PlatformInfo { return model.PlatformInfo{OS: "linux", Distro: "arch", HasPacman: true} }
	out, err := checkOutput(t, Config{Verbose: true})
	if err != nil || strings.Contains(out, "Reboot") {
		t.Errorf("err=%v, a host without the information must stay silent:\n%s", err, out)
	}
}

func TestRunCheck_rebootNotRead(t *testing.T) {
	linux := model.PlatformInfo{OS: "linux", HasApt: true}
	tests := []struct {
		name string
		plat model.PlatformInfo
		cfg  Config
	}{
		{"macOS", model.PlatformInfo{OS: "darwin", HasApt: true}, Config{Verbose: true}},
		{"macOS JSON", model.PlatformInfo{OS: "darwin", HasApt: true}, Config{JSON: true}},
		{"Windows", model.PlatformInfo{OS: "windows", HasApt: true}, Config{Verbose: true}},
		{"Windows JSON", model.PlatformInfo{OS: "windows", HasApt: true}, Config{JSON: true}},
		{"dry-run", linux, Config{DryRun: true}},
		{"dry-run JSON", linux, Config{DryRun: true, JSON: true}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rebootHost(t, rebootAsked)
			detectPlatform = func() model.PlatformInfo { return tt.plat }
			readRebootStatus = func() platform.RebootStatus {
				t.Error("the reboot status must not be read")
				return rebootAsked
			}
			out, err := checkOutput(t, tt.cfg)
			if err != nil || strings.Contains(out, "eboot") {
				t.Errorf("err=%v, unexpected notice:\n%s", err, out)
			}
		})
	}
}

func TestRunCheckJSON_rebootPending(t *testing.T) {
	unknownNvidia, boxed := rebootNvidi, rebootNvidi
	unknownNvidia.State = platform.RebootUnknown
	boxed.Container = true
	boxedAsked := boxed
	boxedAsked.State = platform.RebootRequested
	tests := []struct {
		name, only string
		st         platform.RebootStatus
		want       string // "" = field absent
	}{
		{"requested", "", rebootAsked, `{"requested_by_system":true,"packages":["linux-base","libc6"]}`},
		{"nvidia", "", rebootNvidi, `{"requested_by_system":false,"nvidia":{"loaded":"580.178.04","installed":"580.196.11"}}`},
		{"nvidia, request unknown", "", unknownNvidia, `{"nvidia":{"loaded":"580.178.04","installed":"580.196.11"}}`},
		{"nvidia in a container", "", boxed, ""},
		{"nvidia in a container, reboot requested", "", boxedAsked, `{"requested_by_system":true}`},
		{"none", "", platform.RebootStatus{State: platform.RebootNotRequested}, ""},
		{"unknown", "", platform.RebootStatus{}, ""},
		{"out of scope", "npm", rebootAsked, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rebootHost(t, tt.st)
			out, err := checkOutput(t, Config{JSON: true, Verbose: true, Only: tt.only})
			if err != nil {
				t.Fatal(err)
			}
			var doc map[string]json.RawMessage
			if err := json.Unmarshal([]byte(out), &doc); err != nil {
				t.Fatalf("stdout is not one JSON document: %v\n%s", err, out)
			}
			got := strings.Join(strings.Fields(string(doc["reboot_pending"])), "")
			if got != tt.want {
				t.Fatalf("reboot_pending = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestRunUpdateAndAll_rebootNotice(t *testing.T) {
	runs := map[string]func(Config) error{
		"update": func(c Config) error { _, _, err := RunUpdate(context.Background(), c); return err },
		"all":    func(c Config) error { return RunAll(context.Background(), c) },
	}
	for name, run := range runs {
		t.Run(name, func(t *testing.T) {
			exec := func(st platform.RebootStatus, cfg Config) (out string, code int) {
				rebootHost(t, st)
				out = captureStdout(t, func() { code = ExitCode(run(cfg)) })
				return out, code
			}
			out, code := exec(rebootAsked, Config{})
			if !strings.HasSuffix(out, askedLine) || strings.Count(out, "Reboot pending") != 1 {
				t.Errorf("the notice must close the run once, even after a failed update:\n%s", out)
			}
			if _, plain := exec(platform.RebootStatus{State: platform.RebootNotRequested}, Config{}); code != plain || code != 1 {
				t.Errorf("exit code = %d with a pending reboot, %d without; want 1", code, plain)
			}
			if out, _ := exec(rebootAsked, Config{DryRun: true}); strings.Contains(out, "Reboot") {
				t.Errorf("dry-run must not show the notice:\n%s", out)
			}
		})
	}
}

func TestHasSystemCategory_emptyPhase(t *testing.T) {
	if hasSystemCategory(scanner.Selection{}) {
		t.Fatal("an empty phase covers no system packages")
	}
}
