package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/lgldsilva/updash/internal/cleaner"
	"github.com/lgldsilva/updash/internal/cli"
	"github.com/lgldsilva/updash/internal/config"
	"github.com/lgldsilva/updash/internal/scanner"
	"github.com/lgldsilva/updash/internal/tui"
	"github.com/lgldsilva/updash/internal/upgrade"
)

// Injected at build time via ldflags: -X main.version=<tag>
var version = "dev"

// Bubble Tea model wrapper.
type bubbleModel struct {
	state   *tui.State
	program tui.Sender
}

func main() {
	mode, cfg, err := parseArgs(os.Args[1:])
	if err != nil {
		fmt.Fprintf(os.Stderr, "✘ %v\n", err)
		os.Exit(2)
	}
	ctx := context.Background()
	startupRes := runStartup(ctx, mode, cfg)
	if code := runMode(ctx, mode, cfg, startupRes); code != 0 {
		os.Exit(code)
	}
}

// runMode dispatches CLI/TUI modes. Returns process exit code (0 = ok).
// For the headless notice modes it starts the concurrent newer-release check
// and prints at most one stderr line after the mode's report is fully
// written (StartReleaseNotice returns nil — no-op Finish — everywhere else).
func runMode(ctx context.Context, mode string, cfg cli.Config, startupRes upgrade.StartupResult) int {
	notice := upgrade.StartReleaseNotice(ctx, mode, cfg.JSON, cfg.SkipAutoUpgrade, version)
	code := runModeDispatch(ctx, mode, cfg, startupRes)
	notice.Finish(os.Stderr)
	return code
}

// runModeDispatch holds the mode switch proper; the end-of-run release
// notice wraps it in runMode.
func runModeDispatch(ctx context.Context, mode string, cfg cli.Config, startupRes upgrade.StartupResult) int {
	switch mode {
	case "check":
		return exitOnErr(cli.RunCheck(ctx, cfg))
	case "update":
		return exitOnUpdateClean(cli.RunUpdate(ctx, cfg))
	case "clean":
		return exitOnUpdateClean(cli.RunClean(ctx, cfg))
	case "all":
		return exitOnErr(cli.RunAll(ctx, cfg))
	case "help":
		printHelp()
	case "version":
		fmt.Println("updash", upgrade.FormatBuild(version))
	case "env-defaults":
		fmt.Print(config.EnvDefaults())
		return exitOnInvalidHold()
	case "upgrade":
		return exitUpgrade(ctx, false)
	case "check-upgrade":
		return exitUpgrade(ctx, true)
	case modeUpdateSelf:
		updateSelf()
	default: // tui
		if code := exitOnInvalidHold(); code != 0 {
			return code
		}
		runTUI(startupRes)
	}
	return 0
}

func exitOnErr(err error) int {
	if err != nil {
		// --strict/--json failures used to exit 1 with no message at all.
		fmt.Fprintf(os.Stderr, "✘ %v\n", err)
		return cli.ExitCode(err)
	}
	return 0
}

// exitOnInvalidHold rejects a malformed UPDASH_HOLD the way an invalid
// argument is rejected. The headless commands check it themselves.
func exitOnInvalidHold() int {
	if _, err := config.Hold(); err != nil {
		fmt.Fprintf(os.Stderr, "✘ %v\n", err)
		return 2
	}
	return 0
}

func exitOnUpdateClean(_ int, fail int, err error) int {
	if err != nil {
		fmt.Fprintf(os.Stderr, "✘ %v\n", err)
		return cli.ExitCode(err)
	}
	if fail > 0 {
		return 1
	}
	return 0
}

func exitUpgrade(ctx context.Context, checkOnly bool) int {
	c := upgrade.EffectiveConfig()
	c.CheckOnly = checkOnly
	if err := upgrade.Run(ctx, c, version); err != nil {
		if checkOnly {
			fmt.Fprintf(os.Stderr, "✘ %v\n", err)
		} else {
			fmt.Fprintf(os.Stderr, "✘ upgrade: %v\n", err)
		}
		return 1
	}
	return 0
}

func runStartup(ctx context.Context, mode string, cfg cli.Config) upgrade.StartupResult {
	res := upgrade.StartupResult{Current: version}
	if upgrade.ModeSkipsStartupUpgrade(mode) {
		return res
	}
	uCfg := upgrade.EffectiveConfig()
	auto := upgrade.ShouldAutoUpgrade(version, cfg.SkipAutoUpgrade)
	out, err := upgrade.Startup(ctx, uCfg, version, auto)
	if err == nil {
		return out
	}
	// Startup prints banner on check/install errors; continue with current binary.
	if out.Current != "" {
		return out
	}
	return res
}

// modeUpdateSelf is the dev self-update mode (--update-self, -u).
const modeUpdateSelf = "update-self"

// modeFlags select the run mode; the last one given wins.
var modeFlags = map[string]string{
	"--check": "check", "-c": "check",
	"--update": "update",
	"--clean":  "clean",
	"--all":    "all", "-a": "all",
	"--help": "help", "-h": "help",
	"--version": "version", "-v": "version",
	"--env-defaults": "env-defaults",
	"--update-self":  modeUpdateSelf, "-u": modeUpdateSelf,
	"--upgrade":       "upgrade",
	"--check-upgrade": "check-upgrade",
}

// configFlags are boolean options that adjust cli.Config.
var configFlags = map[string]func(*cli.Config){
	"--dry-run":           func(c *cli.Config) { c.DryRun = true },
	"--quiet":             func(c *cli.Config) { c.Verbose = false },
	"-q":                  func(c *cli.Config) { c.Verbose = false },
	"--verbose":           func(c *cli.Config) { c.Verbose = true },
	"--skip-password":     func(c *cli.Config) { c.SkipPassword = true },
	"--skip-auto-upgrade": func(c *cli.Config) { c.SkipAutoUpgrade = true },
	"--strict":            func(c *cli.Config) { c.Strict = true },
	"--json":              func(c *cli.Config) { c.JSON = true },
}

func parseArgs(args []string) (mode string, cfg cli.Config, err error) {
	cfg.Verbose = true
	mode = "tui"
	seen := make(map[string]bool)
	onlyGiven := false
	itemGiven := false

	for i := 0; i < len(args); i++ {
		arg := args[i]
		if m, ok := modeFlags[arg]; ok {
			mode, seen[m] = m, true
			continue
		}
		if set, ok := configFlags[arg]; ok {
			set(&cfg)
			continue
		}
		which, err := valueFlag(&cfg, args, i)
		if err != nil {
			return "", cfg, err
		}
		if which == "" {
			return "", cfg, fmt.Errorf("unknown argument: %s (try --help)", arg)
		}
		i++
		onlyGiven = onlyGiven || which == "only"
		if which == "item" {
			if itemGiven {
				return "", cfg, errors.New("--item can only be given once")
			}
			itemGiven = true
		}
	}
	// --update --clean (either order) is --all: update everything, then clean.
	// A later exclusive mode (--check, --help, …) still wins.
	if seen["update"] && seen["clean"] && (mode == "update" || mode == "clean") {
		mode = "all"
	}
	if err := validateOnly(mode, cfg.Only, onlyGiven); err != nil {
		return "", cfg, err
	}
	if err := validateItem(seen, cfg.Item, itemGiven, onlyGiven); err != nil {
		return "", cfg, err
	}
	if err := cli.ValidateJSONMode(mode, cfg.JSON); err != nil {
		return "", cfg, err
	}
	return mode, cfg, nil
}

// validateItem rejects an --item that is blank, or that is given to anything
// but a plain --update: --item narrows one update to one agent, so it cannot
// be combined with --only (another narrowing), with --all/--clean (a wider
// run) or with a mode that updates nothing.
func validateItem(seen map[string]bool, item string, given, onlyGiven bool) error {
	if !given {
		return nil
	}
	if strings.TrimSpace(item) == "" || strings.HasPrefix(strings.TrimSpace(item), "-") {
		return fmt.Errorf("--item requires a non-empty agent name")
	}
	if !seen["update"] || len(seen) != 1 {
		return fmt.Errorf("--item requires --update alone (not --check, --clean, --all or the TUI)")
	}
	if onlyGiven {
		return fmt.Errorf("--item cannot be combined with --only")
	}
	return nil
}

// valueFlag matches args[i] as an option that takes args[i+1] as its value
// and stores it in cfg. It reports which option matched ("" = none of them).
func valueFlag(cfg *cli.Config, args []string, i int) (string, error) {
	switch args[i] {
	case "--only":
		if i+1 >= len(args) {
			return "", errors.New("--only requires a category name")
		}
		cfg.Only = args[i+1]
		return "only", nil
	case "--item":
		if i+1 >= len(args) {
			return "", errors.New("--item requires an agent name (e.g. --item codex)")
		}
		cfg.Item = args[i+1]
		return "item", nil
	}
	return "", nil
}

// validateOnly rejects an --only that is blank, or that is given to a mode
// which is not headless: without one, the run would fall through to the TUI
// and the filter would be silently ignored.
func validateOnly(mode, only string, given bool) error {
	if !given {
		return nil
	}
	if strings.TrimSpace(only) == "" {
		return fmt.Errorf("--only requires a non-empty category name")
	}
	switch mode {
	case "check", "update", "clean", "all":
		return nil
	}
	return fmt.Errorf("--only requires --check, --update, --clean or --all")
}

func runTUI(startupRes upgrade.StartupResult) {
	state := tui.NewWithVersion(startupRes.Current, startupRes.Latest)
	m := &bubbleModel{state: state}

	p := tea.NewProgram(m, tea.WithAltScreen())
	m.program = p
	m.state.SetProgram(p)
	if _, err := p.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
}

func (m *bubbleModel) Init() tea.Cmd {
	// startScan already starts the spinner chain through EnsureTick, so
	// scheduling another tick here would run two chains and double the frame
	// rate for the whole startup scan.
	return m.state.HandleAction(tui.KeyRefresh)
}

func (m *bubbleModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		return m.onWindowSize(msg)
	case tea.KeyMsg:
		return m.onKey(msg)
	case tui.TickMsg:
		return m.onTick()
	case tui.ScanSourceDoneMsg:
		return m.onScanSourceDone(msg)
	case tui.SourceRetryDoneMsg:
		m.state.FinishSourceRetry(msg)
		return m, nil
	case tui.ScanFinishedMsg:
		return m.onScanFinished(msg)
	case tui.UpdateBatchDoneMsg:
		return m.onUpdateBatch(msg)
	case tui.UpdateAllDoneMsg:
		return m.onUpdateAllDone(msg)
	case tui.CleanBatchDoneMsg:
		return m.onCleanBatch(msg)
	case tui.CleanAllDoneMsg:
		return m.onCleanAllDone(msg)
	case tui.OutputLineMsg:
		return m.onOutputLine(msg)
	case tui.ElevRequiredMsg:
		return m.onElevRequired(msg)
	case tui.PasswordResultMsg:
		return m.onPasswordResult(msg)
	case tui.PasswordlessResultMsg:
		return m.onPasswordlessResult(msg)
	default:
		return m, nil
	}
}

func (m *bubbleModel) onWindowSize(msg tea.WindowSizeMsg) (tea.Model, tea.Cmd) {
	m.state.Width = msg.Width
	m.state.Height = msg.Height
	m.state.LogWindowSize(msg.Width, msg.Height)
	return m, nil
}

func (m *bubbleModel) onKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	// A paste (and some terminals, including Windows conhost and high-latency
	// SSH sessions) delivers several runes in a single KeyMsg. The State key
	// handlers take one character per event, so a batched message would be
	// dropped — split it and feed the runes one by one.
	if msg.Type == tea.KeyRunes && len(msg.Runes) > 1 {
		// Batch every resulting cmd: pasting "QR code" must still quit, and
		// two terminal commands cannot be collapsed into the last one.
		var cmds []tea.Cmd
		for _, r := range msg.Runes {
			next, c := m.onKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}, Alt: msg.Alt})
			if typed, ok := next.(*bubbleModel); ok {
				m = typed
			}
			if c != nil {
				cmds = append(cmds, c)
			}
		}
		return m, tea.Batch(cmds...)
	}

	action := m.state.HandleKey(msg.String())
	switch action {
	case tui.KeyQuit:
		return m.onQuit()
	case tui.KeyConfirm:
		return m, m.state.ConsumeConfirmCmd(m.program)
	case tui.KeyCancel:
		// Esc while an operation runs must cancel it (dialog/password Esc
		// paths already resolved themselves inline in HandleKey).
		return m, m.state.HandleAction(tui.KeyCancel)
	default:
		return m, m.state.HandleAction(action)
	}
}

// onTick drives the single perpetual spinner chain only while work is in
// flight: an idle dashboard repaints nothing, so the CPU stays quiet.
func (m *bubbleModel) onTick() (tea.Model, tea.Cmd) {
	if !m.state.NeedsSpinner() {
		m.state.Ticking = false
		return m, nil
	}
	m.state.AdvanceSpinner()
	return m, tui.TickCmd()
}

func (m *bubbleModel) onScanSourceDone(msg tui.ScanSourceDoneMsg) (tea.Model, tea.Cmd) {
	if !m.state.IsCurrentGeneration(msg.Generation) {
		return m, nil
	}
	if msg.IsCleanup {
		m.state.CleanItems = tui.MergeSummary(m.state.CleanItems, msg.Summary)
	} else {
		m.state.Summaries = tui.MergeSummary(m.state.Summaries, msg.Summary)
	}
	// Post-update/clean rescans replace summaries but must not advance the
	// scan progress counter or flicker the operation label.
	if !msg.Rescan && m.state.Scanning {
		m.state.ScanDone++
		m.state.OperationLabel = msg.Summary.Label
	}
	return m, nil
}

func (m *bubbleModel) onScanFinished(msg tui.ScanFinishedMsg) (tea.Model, tea.Cmd) {
	if !m.state.IsCurrentGeneration(msg.Generation) {
		return m, nil
	}
	m.state.LogPreservedReasons()
	m.state.Scanning = false
	m.state.OperationLabel = ""
	m.state.ClampCursor()
	elapsed := ""
	if msg.Elapsed > 0 {
		elapsed = fmt.Sprintf(" (%s)", msg.Elapsed)
	}
	if errs := m.state.TotalScanInconclusive(); errs > 0 {
		m.state.LogScanErrors()
		m.state.LastSummary = fmt.Sprintf("⚠ Scan done — %d inconclusive source result(s), see Logs tab", errs)
		m.state.AddLog(fmt.Sprintf("Scan complete: %d outdated, %d cleanable, %d inconclusive result(s)%s",
			m.state.TotalOutdated(), m.state.TotalCleanable(), errs, elapsed), false)
	} else if nonAffirmative := m.state.TotalScanNonAffirmative(); nonAffirmative > 0 {
		m.state.LogScanErrors()
		m.state.LastSummary = fmt.Sprintf("ⓘ Scan done — %d non-affirmative informational result(s), see Logs tab", nonAffirmative)
		m.state.AddLog(fmt.Sprintf("Scan complete: %d outdated, %d cleanable, %d informational result(s)%s",
			m.state.TotalOutdated(), m.state.TotalCleanable(), nonAffirmative, elapsed), false)
	} else {
		m.state.LastSummary = ""
		m.state.AddLog(fmt.Sprintf("Scan complete: %d outdated, %d cleanable%s",
			m.state.TotalOutdated(), m.state.TotalCleanable(), elapsed), true)
	}
	return m, nil
}

// truncateErr shortens long command output for one-line log entries.
// Rune-based so multi-byte package names never end up as mojibake.
func truncateErr(s string) string {
	const max = 120
	runes := []rune(s)
	if len(runes) > max {
		return string(runes[:max]) + "..."
	}
	return s
}

func (m *bubbleModel) onUpdateBatch(msg tui.UpdateBatchDoneMsg) (tea.Model, tea.Cmd) {
	if !m.state.IsCurrentGeneration(msg.Generation) {
		return m, nil
	}
	m.state.UpdateDone = msg.Done
	m.state.UpdateTotal = msg.Total
	if msg.Results == nil && msg.Category != "" {
		m.state.OperationLabel = msg.Category
		m.state.MarkItemsUpdating(msg.Source, msg.Items)
		m.state.AddLog(fmt.Sprintf("⟳ %s: updating...", msg.Category), true)
		return m, nil
	}
	if ambiguous := m.state.ApplyUpdateResultsForSource(msg.Results, msg.Source); ambiguous > 0 {
		m.state.AddLog(fmt.Sprintf("⚠ %d update result(s) ignored: ambiguous source/item identity", ambiguous), false)
	}
	m.state.LogUpdateResults(msg.Results)
	return m, nil
}

func (m *bubbleModel) onUpdateAllDone(msg tui.UpdateAllDoneMsg) (tea.Model, tea.Cmd) {
	if !m.state.IsCurrentGeneration(msg.Generation) {
		return m, nil
	}
	m.state.Updating = false
	m.state.OperationLabel = ""
	m.state.LastSummary = fmt.Sprintf("✓ Update done: %d ok, %d failed of %d",
		msg.Success, msg.Failed, msg.Total)
	m.state.AddLog(fmt.Sprintf("Update complete: %d ok, %d failed of %d",
		msg.Success, msg.Failed, msg.Total), msg.Failed == 0)
	m.state.ClampCursor()
	return m, nil
}

func (m *bubbleModel) onCleanBatch(msg tui.CleanBatchDoneMsg) (tea.Model, tea.Cmd) {
	if !m.state.IsCurrentGeneration(msg.Generation) {
		return m, nil
	}
	m.state.CleanDone = msg.Done
	m.state.CleanTotal = msg.Total
	if msg.Results == nil && msg.Category != "" {
		m.state.OperationLabel = msg.Category
		for _, item := range msg.Items {
			m.state.MarkItemCleaning(msg.Source, item)
		}
		m.state.AddLog(fmt.Sprintf("⟳ %s: cleaning...", msg.Category), true)
		return m, nil
	}
	if ambiguous := m.state.ApplyCleanResultsForSource(msg.Results, msg.Source); ambiguous > 0 {
		m.state.AddLog(fmt.Sprintf("⚠ %d cleanup result(s) ignored: ambiguous source/item identity", ambiguous), false)
	}
	for _, r := range msg.Results {
		summary := r.Summary(cleaner.FormatBytes)
		if !r.Success {
			m.state.AddLog(fmt.Sprintf("✘ %s: %s", r.Item.Name, truncateErr(summary)), false)
			continue
		}
		m.state.AddLog(fmt.Sprintf("✓ %s: %s", r.Item.Name, summary), true)
	}
	return m, nil
}

func (m *bubbleModel) onCleanAllDone(msg tui.CleanAllDoneMsg) (tea.Model, tea.Cmd) {
	if !m.state.IsCurrentGeneration(msg.Generation) {
		return m, nil
	}
	m.state.FinishCleanup()
	if msg.Cancelled {
		m.state.LogCleanupCancelled(msg)
		return m.quitIfRequested()
	}
	progress := msg.Progress()
	if msg.Failed > 0 {
		if progress != "" {
			progress = ", " + progress
		}
		m.state.LastSummary = fmt.Sprintf("⚠ Cleanup complete — %d item(s) failed%s, see Logs tab", msg.Failed, progress)
		m.state.AddLog(fmt.Sprintf("Cleanup complete with %d failure(s)%s", msg.Failed, progress), false)
		return m.quitIfRequested()
	}
	summary := "Cleanup complete"
	if progress != "" {
		summary += " — " + progress
	} else if !msg.DockerCompleted {
		summary += " — nothing to remove"
	}
	m.state.LastSummary = "✓ " + summary
	m.state.AddLog(summary, true)
	return m.quitIfRequested()
}

func (m *bubbleModel) onOutputLine(msg tui.OutputLineMsg) (tea.Model, tea.Cmd) {
	if !m.state.IsCurrentGeneration(msg.Generation) {
		return m, nil
	}
	line := msg.Line
	// Rune-safe truncation: package names and emoji are multi-byte.
	if runes := []rune(line); len(runes) > 72 {
		line = string(runes[:72]) + "…"
	}
	m.state.OperationLabel = line
	return m, nil
}

func (m *bubbleModel) onElevRequired(msg tui.ElevRequiredMsg) (tea.Model, tea.Cmd) {
	if !m.state.IsCurrentGeneration(msg.Generation) {
		return m, nil
	}
	m.state.ElevWait = msg.Wait
	m.state.ShowPassword = true
	m.state.PasswordInput = ""
	m.state.PasswordError = ""
	if msg.Reason != "" {
		m.state.LastSummary = msg.Reason
	}
	return m, nil
}

func (m *bubbleModel) onPasswordResult(msg tui.PasswordResultMsg) (tea.Model, tea.Cmd) {
	if !m.state.IsCurrentGeneration(msg.Generation) {
		return m, nil
	}
	if msg.OK {
		return m, m.state.HandlePasswordOK(msg.Session, m.program)
	}
	m.state.PasswordError = msg.Error
	m.state.ShowPassword = true
	return m, nil
}

func (m *bubbleModel) onPasswordlessResult(msg tui.PasswordlessResultMsg) (tea.Model, tea.Cmd) {
	if !m.state.IsCurrentGeneration(msg.Generation) {
		return m, nil
	}
	return m, m.state.HandlePasswordless(msg.OK, m.program)
}

func (m *bubbleModel) View() string {
	return m.state.Render()
}

func printHelp() {
	text := strings.NewReplacer(
		"{{AGENT_NAMES}}", strings.Join(scanner.AgentCatalogNames(), ", "),
		"{{MANUAL_AGENTS}}", strings.Join(scanner.ManualAgentNames(), ", "),
	).Replace(`updash — System Update Dashboard  (macOS / Linux / Windows)

Usage:
  updash                      Interactive TUI dashboard
  updash --check, -c          Scan and show outdated packages
  updash --update             Update outdated packages (CLI, live output)
  updash --update --item <agent>
                              Update one AI agent by exact catalog name (codex,
                              claude code, opencode, …); case-insensitive
  updash --clean              Run cleanup operations (CLI)
  updash --update --clean     Update everything, then clean (same as --all)
  updash --all, -a            Update then clean (--update --clean is the same)
  updash --upgrade            Self-update from latest GitHub release
  updash --check-upgrade      Check for self-update without installing
  updash --version, -v        Show version
  updash --env-defaults       Print UPDASH_* retention vars (effective values)
  updash --update-self, -u    Update updash via git pull + rebuild (dev)
  updash --help, -h           Show this help

Exit codes: 0 ok · 1 update/clean failures or --strict findings ·
2 inconclusive scan (errors or unverified sources). --update/--clean/--all
still apply conclusive items and list skipped problems (⊘) instead of
aborting blindly; use --check --json problems[] to inspect culprits.

Options (CLI modes):
  --only <category>           Limit to one source (brew, mas, npm, docker, …);
                              needs --check, --update, --clean or --all
  --item <agent>              With --update only: update exactly one AI agent
                              (exact catalog name, case-insensitive, --dry-run OK).
                              Scans, updates and verifies that agent alone; refuses
                              (exit 2, nothing executed) an unknown name, a missing
                              agent, an unreadable version or an installation it
                              cannot identify positively. Not with --only/--clean/--all
  --dry-run                   Show what would run without executing
  --quiet, -q                 Hide command output (errors still shown)
  --verbose                   Force live command output (default on TTY)
  --skip-password             Skip updates that need sudo (no macOS dialog)
  --skip-auto-upgrade         Skip release self-update on startup and
                              the end-of-run release notice
  --strict                    Exit non-zero if anything stays outdated
  --json                      Machine-readable --check output (JSON)

Docker cleanup age defaults to 336h (14d). Override with UPDASH_DOCKER_IMAGE_MAX_AGE,
UPDASH_DOCKER_BUILDER_MAX_AGE, UPDASH_DOCKER_CONTAINER_MAX_AGE (e.g. 168h for 7d).
Builder prune: UPDASH_DOCKER_BUILDER_MODE=age|all (CI/homelab: use all — age often
reclaims 0B on active build caches). See README for the update-check variables.
Hold packages: UPDASH_HOLD='apt:nvidia-*,docker-ce' keeps matching packages out of every
update ([category:]glob, comma-separated); they stay listed as held. Packages held with
apt-mark hold or snap refresh --hold are respected without configuration.
Update checks: UPDASH_AUR_RPC, UPDASH_AUR_UPSTREAM, UPDASH_GITHUB_BASE (AUR freshness probes).
Accepted --item names (exact, case-insensitive): {{AGENT_NAMES}}.
UPDASH_HOLD applies: a held agent is reported and left alone. Manual agents
({{MANUAL_AGENTS}}) print their manual step and run nothing (exit 0). An
installation that is not npm-managed is refused with the path (exit 2) when
its only update channel is npm.
UPDASH_SHADOW_AUDIT=1 adds an opt-in audit of unmanaged PATH entries shadowing
pacman-owned binaries (informational rows only; nothing is executed).

On startup (TUI only — headless modes are skipped), updash prints its build
version and checks the GitHub release API. When a newer release exists, it
downloads, verifies, and reinstalls itself before the dashboard starts.

Examples:
  updash --check
  updash --check --json       Cron / monitoring friendly JSON
  updash --all                Scan + update + clean (macOS password dialog when needed)
  updash --update --only brew
  updash --update --item codex --dry-run
  updash --update --item opencode
  updash --clean --dry-run
  updash --clean --only brew
  updash --clean --only docker
  updash --clean --only homelab-clean
  updash --all

Package managers by platform:
  macOS:   brew, mas, npm, pipx, Go, Rust, SDKMAN, Docker, AI agents,
           OpenCode plugins
  Linux:   apt, pacman/yay, flatpak, snap, brew, npm, pipx, Go, Rust,
           SDKMAN, Docker, AI agents, OpenCode plugins
  Windows: winget, choco, scoop, npm, pipx, Go, Rust, Docker, AI agents
`)
	fmt.Print(text)
}

const (
	// Binary name used for build output and install path under repo/home.
	updashBinary = "updash"
)

func updateSelf() {
	home, err := os.UserHomeDir()
	if err != nil {
		fmt.Fprintf(os.Stderr, "✘ could not resolve home directory: %v\n", err)
		os.Exit(1)
	}
	repoDir := filepath.Join(home, ".config", "updash")
	installDir := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(installDir, 0o750); err != nil {
		fmt.Fprintf(os.Stderr, "✘ failed to create install dir: %v\n", err)
		os.Exit(1)
	}

	fmt.Println("📦 Updating updash itself...")

	if gitBin, err := exec.LookPath("git"); err != nil {
		fmt.Printf("⚠ git not found — building current checkout: %v\n", err)
	} else {
		pull := exec.Command(gitBin, "-C", repoDir, "pull", "--ff-only")
		pull.Stdout = os.Stdout
		pull.Stderr = os.Stderr
		if err := pull.Run(); err != nil {
			fmt.Printf("⚠ git pull failed (not a git repo?): %v\n", err)
		}
	}

	goBin, err := exec.LookPath("go")
	if err != nil {
		fmt.Fprintf(os.Stderr, "✘ go toolchain not found (install Go or run `make install`): %v\n", err)
		os.Exit(1)
	}
	binName := updashBinary
	if runtime.GOOS == "windows" {
		binName += ".exe"
	}
	buildStage, err := os.CreateTemp(installDir, ".updash.build-*")
	if err != nil {
		fmt.Fprintf(os.Stderr, "✘ failed to stage build: %v\n", err)
		os.Exit(1)
	}
	buildPath := buildStage.Name()
	if err := buildStage.Close(); err != nil {
		_ = os.Remove(buildPath)
		fmt.Fprintf(os.Stderr, "✘ failed to prepare build stage: %v\n", err)
		os.Exit(1)
	}
	defer func() { _ = os.Remove(buildPath) }()

	// Build into an unpredictable temporary file, then use the same atomic
	// replacement path as release self-update. A failed build cannot truncate
	// the installed binary.
	build := exec.Command(goBin, "build", "-o", buildPath, filepath.Join("cmd", "updash"))
	build.Dir = repoDir
	build.Stdout = os.Stdout
	build.Stderr = os.Stderr
	if err := build.Run(); err != nil {
		_ = os.Remove(buildPath)
		fmt.Printf("✘ Build failed: %v\n", err)
		os.Exit(1)
	}
	// buildPath is the O_EXCL temporary file created above inside installDir.
	payload, err := os.ReadFile(buildPath) // #nosec G304 -- path is locally created and controlled
	if err != nil {
		_ = os.Remove(buildPath)
		fmt.Fprintf(os.Stderr, "✘ failed to read built binary: %v\n", err)
		os.Exit(1)
	}
	if err := upgrade.ReplaceBinaryAt(payload, filepath.Join(installDir, binName), runtime.GOOS); err != nil {
		_ = os.Remove(buildPath)
		fmt.Fprintf(os.Stderr, "✘ failed to install built binary: %v\n", err)
		os.Exit(1)
	}

	fmt.Println("✓ updash updated!")
}
