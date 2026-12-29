package cli

import (
	"fmt"
	"strings"

	"github.com/lgldsilva/updash/internal/model"
	"github.com/lgldsilva/updash/internal/platform"
	"github.com/lgldsilva/updash/internal/scanner"
)

// maxRebootPackages bounds the names in the text notice; JSON has them all.
const maxRebootPackages = 5

// RebootReport is the --json form of a pending reboot.
type RebootReport struct {
	// RequestedBySystem is absent when the host cannot tell.
	RequestedBySystem *bool         `json:"requested_by_system,omitempty"`
	Packages          []string      `json:"packages,omitempty"`
	Nvidia            *NvidiaReport `json:"nvidia,omitempty"`
}

// NvidiaReport is a loaded driver that differs from the installed one.
type NvidiaReport struct {
	Loaded    string `json:"loaded"`
	Installed string `json:"installed"`
}

// rebootFor reads the reboot status when the run covers system packages: a
// full run, or --only with the category of a Linux system package manager. A
// dry run does not read it.
// ok is false when the question does not apply to this run.
func rebootFor(cfg Config, plat model.PlatformInfo, sel scanner.Selection) (st platform.RebootStatus, ok bool) {
	if cfg.DryRun || plat.OS != "linux" || (sel.Only() != "" && !hasSystemCategory(sel)) {
		return platform.RebootStatus{}, false
	}
	return readRebootStatus(), true
}

func hasSystemCategory(sel scanner.Selection) bool {
	for _, cat := range sel.Categories() {
		switch cat {
		case model.CatApt, model.CatDnf, model.CatZypper, model.CatPacman, model.CatApk:
			return true
		}
	}
	return false
}

func rebootReport(cfg Config, plat model.PlatformInfo, sel scanner.Selection) *RebootReport {
	st, ok := rebootFor(cfg, plat, sel)
	if !ok || !st.Pending() {
		return nil
	}
	rep := &RebootReport{Packages: st.Packages}
	if st.State != platform.RebootUnknown {
		requested := st.State == platform.RebootRequested
		rep.RequestedBySystem = &requested
	}
	if st.NvidiaLoaded != "" && !st.Container {
		rep.Nvidia = &NvidiaReport{Loaded: st.NvidiaLoaded, Installed: st.NvidiaInstalled}
	}
	return rep
}

// printReboot closes a text run with the pending reboot, if any. It only
// informs: updash never restarts the host, and the exit code is not affected.
// Where apt is present but nothing records the requests, it says so, because
// silence would read as "no reboot needed".
func printReboot(cfg Config, plat model.PlatformInfo, sel scanner.Selection) {
	st, ok := rebootFor(cfg, plat, sel)
	if !ok {
		return
	}
	switch {
	case st.State == platform.RebootRequested:
		fmt.Println("\n⚠ Reboot pending: requested by the system")
		if len(st.Packages) > 0 {
			fmt.Printf("  Packages: %s\n", shortList(st.Packages, maxRebootPackages))
		}
	case st.State == platform.RebootUnknown && plat.HasApt && cfg.Verbose:
		fmt.Println("\nℹ Reboot status unknown: could not tell whether this system is waiting for one")
	}
	if st.NvidiaLoaded != "" {
		fmt.Printf("\n⚠ NVIDIA driver mismatch: %s loaded, %s installed\n", st.NvidiaLoaded, st.NvidiaInstalled)
		if !st.Container {
			fmt.Println("  The GPU may stop working until the installed driver is loaded, normally at the next reboot")
		}
	}
}

func shortList(names []string, limit int) string {
	if len(names) <= limit {
		return strings.Join(names, ", ")
	}
	return fmt.Sprintf("%s (+%d more)", strings.Join(names[:limit], ", "), len(names)-limit)
}
