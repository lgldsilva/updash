# Changelog

All notable changes to this project are documented here.
Format follows [Keep a Changelog](https://keepachangelog.com/); versions follow [Semantic Versioning](https://semver.org/).

## [Unreleased]

### Added
- `--update --item <agent>`: update exactly one AI agent from the terminal (`updash --update --item codex`, `--dry-run` supported). Names are the exact catalog entries, case-insensitive; an unknown name exits `2` listing every accepted name. Only the agent source is scanned and only the named row is planned, executed and verified. The installation is identified first (`Install identified: npm global (active prefix)` / `npm global prefix <path>` / `its own updater (<command>)`) and an npm-managed agent is updated inside the prefix that owns the copy on `PATH`. Exit `2` with nothing executed for an agent not on `PATH`, an unreadable version, unknown freshness, a shadowed OpenCode copy, or a binary that is not an npm installation (refused with its path — no parallel copy). Up-to-date, `UPDASH_HOLD`-held and manual agents are reported with exit `0`. Exclusive to a plain `--update` (`--only`, `--clean`/`--all`, `--check`, `--json`, TUI → exit `2`)
- TUI: press `F5` on a failed or unverified source in Updates or Cleanup to re-check just that source. Other sources stay visible, the filter stays active and only unambiguous selections carry over. `Esc` cancels the check and `R` still refreshes all sources.
- Pending reboot notice on Linux: `--check`, `--update` and `--all` say when the system asked for a reboot (`/run/reboot-required`, with the packages that asked) and when the loaded NVIDIA module differs from the installed driver. Informational only: updash never restarts the machine and exit codes do not change. `--check --json` gains `reboot_pending`, present only when something is pending. An apt system that cannot tell is reported as unknown, not as fine
- `UPDASH_HOLD`: comma-separated `[category:]glob` list of packages updash never updates (`apt:nvidia-*,docker-ce`; empty by default). Held items stay in the scan with the new version and a `held` status, and never reach `--update`, `--all` or the TUI update-all. Category-wide commands exclude them (`dnf --exclude`, `pacman --ignore`, `apk --ignore`), name the other packages instead (flatpak, snap, pipx, gup, rustup, cargo) or refuse the category with the reason (zypper). apt, apk, zypper and brew are also checked for dependencies that would change a held package. An invalid entry exits with code 2 before scanning. `--check --json` gains `held`, `held_packages` and `hold_reason`; held items do not affect `outdated` or the exit code. Without holds the report is unchanged. Snaps held with `snap refresh --hold` are respected too
- Opt-in PATH shadow audit (`UPDASH_SHADOW_AUDIT=1|true|on|yes`, default off): in the pacman/yay scan, every directory on `PATH` that precedes `/usr/bin` is listed (top level only, regular executables and symlinks) for names whose `/usr/bin/<name>` exists. A symlink pointing at the managed binary is one install and is skipped before any pacman call; at most two batched `pacman -Qo -- <paths…>` calls resolve the owners (stdout parsed regardless of the exit status — pacman exits 1 when any path is unowned). When `/usr/bin/<name>` is package-owned and the PATH entry is unmanaged, one informational row appears — `shadowed: <path> (unmanaged) hides /usr/bin/<name> from <pkg> <ver>-<rel>`. Nothing is ever executed (a `--version` on arbitrary tools can launch GUIs); rows skip names already reported (including the `pacman`/`checkupdates` probe items); `/usr/bin` absent or first on `PATH`, a failing pacman or any parse failure all stay silent; never an `--update`/`--all` target, not listed in `--env-defaults`
- Shadowed OpenCode canonical install: at the very end of the agent scan, after the freshness channels, the `opencode` entry PATH resolves is compared (inode-level, so a symlink switch pointing at the canonical file is one install) with `~/.opencode/bin/opencode`. When the files differ, one bounded `--version` probe of the canonical file runs and — only if both versions parse and the canonical one is strictly newer — the OpenCode row becomes informational: `shadowed: <path> (v<old>) on PATH hides the newer v<canonical> at ~/.opencode/bin/opencode`. A shadowed outdated row is unverified and cannot run. Both OpenCode majors restrict curl to the current user’s canonical installation. Error and unverified rows retain their diagnostics. The default install (PATH `opencode` = the canonical file) execs nothing extra; reporting only — never an update target, no PATH edits
- AUR packages lagging their upstream GitHub release: foreign packages whose project URL is on `github.com` get one bounded `HEAD` request to `/releases/latest` (≤ 3 redirects, never https → http, ≤ 6 concurrent probes, 4 s per request inside the shared 6 s deadline) to resolve the latest tag; when it is strictly newer than the installed `pkgver` the scan prints one informational row — `upstream <tag> is ahead of installed <pkgver> (AUR may lag; not fixable by -Syu)`. Pre-release tags (`-rc`, `-beta`, build suffixes), non-GitHub hosts and every failure stay silent; connect/DNS/TLS errors fast-fail the rest of the run; the GitHub base is overridable with `UPDASH_GITHUB_BASE` and the whole phase is disabled by `UPDASH_AUR_UPSTREAM=0` (the AUR RPC still runs for the flagged rows)
- AUR packages flagged out-of-date: after `pacman -Qm`, the pacman/yay scan queries the AUR RPC v5 `info` endpoint (batches of ≤ 40 names, 1 MiB body cap, shared 6 s deadline that runs concurrently with `checkupdates`/`yay -Qua`) and prints one informational row per foreign package flagged in the AUR — `flagged out-of-date in AUR since YYYY-MM-DD (AUR <version>; not fixable by -Syu)`. The base URL is overridable with `UPDASH_AUR_RPC`; every failure (network, HTTP, parse, deadline) stays silent and the `yay -Qua` result remains the only update truth: flagged rows are never `--update`/`--all` targets
- Headless release notice: `--check`, `--update`, `--clean` and `--all` query the GitHub release API in the background while they run and, when a newer release exists, print at most one stderr line (`updash <current> → <latest> available — run `updash upgrade``) after the report is written. Suppressed before any network call by `--json`, `--skip-auto-upgrade`, `UPDASH_SKIP_AUTO_UPGRADE=1` or `UPDASH_JUST_UPGRADED=1`; the end-of-run wait is capped at 1 s, errors stay silent, stdout and exit codes are unchanged, and a `dev` build never gets a notice (a dirty git-describe build is compared by its numeric base, so it notices exactly when that base is older than the latest release). Each such run costs one unauthenticated GitHub API request (60/h per IP — past the limit, cron users get silence)
- Homelab cleanup `ai-releases:*`: self-updating AI CLIs keep every version they ever installed (Codex app-server/standalone releases, Grok downloads, Copilot `pkg`), a few hundred MB each. Only the release in use is kept — the target of the sibling `current` link, else the newest — and the list is recomputed at clean time
- Linux system scanners: dnf/yum (Fedora/RHEL), zypper (openSUSE), apk (Alpine) — scan + sudo-aware update
- pnpm and bun global-store scanners with update support
- Agent catalog entries: pi, Qwen Code, Aider, Amazon Q, Windsurf
- Registry-based latest lookup for agents (`npm view`) — native/brew/pnpm/bun installs now get flagged outdated
- AI infra outdated detection: semidx (`upgrade --check`), gh extension update marker, gcloud components
- Data-driven agent/infra catalogs: `AgentUpdateCommand`/`InfraUpdateCommand` replace substring dispatch
- CI cross-build job (darwin/windows/linux × amd64/arm64) in the PR gate; `validate.sh` cross-build gate

### Fixed
- Agent updates now validate package ownership and the launcher before execution, including Windows npm shims. A missing inventory falls back to the registry. A changed or inconclusive installation cannot report verified success. Declining sudo skips only elevated agents, including in the TUI.
- `--item` rejects conflicting modes in either order and repeated or missing values. Manual agents print their catalog instructions and exit successfully. A still-outdated target exits 1 even without `--strict`.
- The scanner compares the PATH version against its own npm inventory or the registry. An unrelated active package can no longer make a stale copy appear current. Unsupported package layouts show a reason and never trigger a global npm install.

### Changed
- Agy (Google Antigravity CLI, standalone `agy` — not the AUR IDE package) updates via `agy update`. The CLI has no check-only latest probe, so an auto agent with an idempotent `updateCmd` and no freshness channel is included in `--update` and TUI update-all even while the scan still reports freshness as not verified. A zero exit (including "already on the latest version") is success; a working `agy --version` is informational, not an unverified source
- Agent update dispatch is catalog-driven (no more `strings.Contains`); manual agents keep explicit notes (Aider → pipx, Amazon Q → doctor)
- Agent `info` rows with a recorded fact (a shadowed OpenCode install, an npm shadow note) print that log verbatim in the CLI report and the TUI list row instead of the generic freshness note; the detail dialog is unchanged
- nvm/omz/SDKMAN updates degrade to a manual note when bash is missing (bare Windows hosts); nvm scan understands nvm-windows paths

### Fixed
- Packages held with `apt-mark hold` no longer make the whole apt batch fail. `apt list --upgradable` lists them, and naming one in `apt-get install --only-upgrade -y` aborts the command for every package; they are now reported as `held` and left out
- `--all` no longer ends with "Everything is up to date and clean!" when it updated nothing but left outdated packages behind
- `--update` verify report no longer counts as failed the apt packages that were published between the fast scan and the `apt-get update` run by the update plan. The plan only installs the names the scan found, so such packages rescan as outdated with no result at all; they are now listed under "Not attempted this run" (header: `ℹ N not attempted`) with a hint to run again, and do not affect `failed`, the strict-mode `remaining` count or the exit code. Items that did run keep their classification (failed, manual-only, needs password)
- macOS `--update` asks for the administrator password once and reuses it for brew/mas via `SUDO_ASKPASS`, so privileged cask steps (such as `launchctl` service removal) no longer prompt again on their own terminal
- OpenCode v2 (`2.x`, npm channel `@opencode/cli`) is no longer checked against the v1 package `opencode-ai`, so a newer v2 release stays visible while a preserved v1 install is still on the machine. The installed major selects the channel. `@opencode/cli` is protected from the generic `npm update -g` batch, same single-owner rule as `opencode-ai`. A v2 standalone whose resolved path is not exactly the current user's `~/.opencode/bin/opencode` is not updated with `opencode upgrade -m curl`, which reinstalls over a version switch and leaves a stale binary. A path that only shares that suffix, or differs in case, does not count. `opencode --version` lines prefixed with the command name (`opencode v2.0.24`) still parse as `2.0.24`
- npm ≥ 12 blocks dependency install scripts by default (RFC npm/rfcs#868): `npm update -g` and npm-based agent updates now pass `--allow-scripts` for the packages being updated, so wrapper packages like `@anthropic-ai/claude-code` no longer end up with a silently skipped postinstall ("Error: claude native binary not installed")
- Claude Code updates self-heal: after an update, updash verifies `claude --version` and re-runs the wrapper's postinstall when npm left the placeholder stub in place; retries the update once when it failed because claude was already the broken stub
- nvm detection on Windows no longer points the updater at unix-only `nvm.sh`
- `updash --update` no longer hangs on `opencode upgrade`: OpenCode's install method is now detected up front and passed as `-m <method>`, which is what suppresses its "Install anyways?" prompt. A binary under a non-writable global prefix updates through an elevated `npm install -g --prefix <prefix>` instead, and one owned by the distro package manager (pacman/apt/rpm/apk) is left to that package manager
- Update commands run with a non-interactive environment (`CI`, `NONINTERACTIVE`, `DEBIAN_FRONTEND`, `NO_COLOR`) and an inactivity watchdog: a command that produces no output for 5 minutes is killed and reported as a likely interactive prompt instead of blocking the whole batch. Agent updates also get an 8-minute per-item timeout
- flatpak updates recover from two failures that used to leave every app outdated: a broken static delta on the remote ("Decompressed delta part exceeds configured limit") is retried with `--no-static-deltas`, and a system-wide install refused for lack of an authorising polkit session ("not allowed for user") is retried elevated. The retried command and the reason are shown in the item log
- `rustup check` exits 100 while printing a valid report when a toolchain update is available, and rustup 1.29 lowercased "update available": both made the rustup source report an error, and a single errored source blocks every update. The output is now trusted whenever it parses, and the phrasing match is case-insensitive
- pnpm refuses to run global commands when its global bin directory is missing from PATH ("Run `pnpm setup`"), which turned the whole pnpm source into a scan error. Scans and updates now run pnpm with its global directory on PATH regardless of the user's shell configuration
- `install_test.sh` reads file modes with GNU `stat` first — on Linux the BSD probe (`stat -f`) succeeds with filesystem info, which made the permission assertions compare garbage
- Startup banner prints to stderr; headless modes (`--check`, `--update`, `--clean`, `--all`) skip startup auto-upgrade and banner entirely so `--check --json` output stays machine-parseable and cron runs never self-replace mid-run
- The TUI frame is now a fixed-height viewport: title, tabs, status line and footer are pinned and only the list scrolls (with `↑/↓ N more` markers). The old renderer painted every scanned source and item, so a full scan produced a 131-line frame in a 24-row terminal — the alt-screen scrolled and the title plus the bottom border disappeared. Every frame is now exactly the terminal height from 40×15 up to 200×50, and the cursor row is always visible. `PgUp`/`PgDn`/`Home`/`End` page through the real viewport instead of past a list clipped to a hardcoded 6–36 lines
- TUI details and help no longer overflow: the item-detail overlay scrolls long update logs, and the shortcut reference fits a 24-row terminal (blank spacing is dropped first, the footer stays pinned). `ConfirmStyle` lost its vertical margins, which used to inject newlines and shift content inside the frame
- TUI list order is severity-first (`outdated`/`cleanable`, then errors/unverified, then informational inventory) so a 25-package source can no longer push the two real updates below the fold. The `/` filter now hides non-matching rows instead of only skipping them while navigating — previously the cursor could highlight a row it was not actually on
- TUI Logs tab scrolls (`↑/↓`, `PgUp`/`PgDn`, `Home`/`End`) and log lines carry their timestamp; `←`/`→` switch tabs; the footer hints are compact and advertise `?` help
- Pasting several characters into the TUI filter or password field keeps every character: Bubble Tea delivers a paste (and batched input from conhost or a high-latency SSH session) as one `KeyMsg` with multiple runes, which the single-character handlers used to drop
- TUI sudo dialog copy is platform-specific. It used to say "Your Mac login password (for sudo). MAS uses the system sudo cache" on Linux and Windows; the text now comes from the detected platform (macOS, sudo, or the Windows UAC note)
- The TUI spinner tick runs only while a scan/update/clean is in flight. Idle dashboards were re-rendering ~8 times per second forever (120 ms tick chain)

## [0.6.1] - 2026-07-18

### Added
- Homebrew tap (`brew install lgldsilva/tap/updash`)
- Scoop bucket (`scoop install updash`)
- Linux packages: `.deb`, `.rpm`, `.apk` via GoReleaser nfpms
- Docker image published to `ghcr.io/lgldsilva/updash` (multi-arch: amd64 + arm64)
- SLSA L3 provenance attestation on release artifacts
- Coverage gate (≥90%) expanded to `upgrade`, `updater`, `elevate` packages
- `make test-gate` and `make coverage` targets
- Docker builder prune mode `age|all` + safe self-upgrade extract
- OpenCode plugins scanning, homelab retention cleanup, agent updates, `--json` output
- Build version banner on startup with auto-upgrade from release
- CLI modes: headless updates with verify report, macOS native sudo dialog
- Brew failure diagnostics instead of silent skip
- TUI rescan after update with post-upgrade verification
- Auto-upgrade from configurable release URL (Gitea/GitHub compatible)

### Fixed
- GoReleaser archive name matching on self-update
- Flatpak 1.18 compatibility + clearer TUI scan errors
- Manjaro scan hang on GUI agent CLIs
- Brew upgrade: only selected packages, skip Microsoft casks
- Flaky `TestNpmScan` (map iteration order + mutex)
- Various SonarQube smells (S1192, S3776, S107) and gosec findings

## [0.6.0] - 2026-07-16

### Added
- Docker builder prune mode `age|all` + safe self-upgrade extract

### Fixed
- Extract docker filter/until constants (S1192)
- Drop deprecated `tar.TypeRegA` (staticcheck SA1019)

## [0.5.0] - 2026-07-15

### Added
- OpenCode plugins, homelab retention cleanup, agent updates, `--json`

## [0.4.6] - 2026-07-15

### Fixed
- Sonar security hotspots (Dockerfile + TLS)
- Gitleaks history false positive

## [0.4.5] - 2026-07-15

### Fixed
- Sonar S1192/S3776 smells across scanner, cli, tui
- Enforce 90% coverage on gate packages

## [0.4.4] - 2026-07-15

### Changed
- Lower Sonar cognitive complexity in CLI batches and reports

## [0.4.3] - 2026-07-15

### Fixed
- Sonar new_violations and CRITICAL smells
- Reduce cognitive complexity and string duplication

## [0.4.2] - 2026-07-15

### Fixed
- Deflake `EnsureSudoReady_NoSession` under CI `-race`

## [0.4.1] - 2026-07-15

### Fixed
- Stable full-width TUI frame and column layout

## [0.4.0] - 2026-07-15

### Added
- Initial public release structure

## [0.3.0] - 2026-07-15

### Added
- Sonar Community PR scans via ephemeral project

## [0.2.0] - 2026-07-15

### Added
- Env retention defaults and gh-ext update wiring

### Fixed
- Local validate gates (lint, gosec, coverage)

## [0.1.0] - 2026-07-14

### Added
- Initial release: TUI dashboard, multi-source scanner, headless CLI modes

[Unreleased]: https://github.com/lgldsilva/updash/compare/v0.6.1...HEAD
[0.6.1]: https://github.com/lgldsilva/updash/compare/v0.6.0...v0.6.1
[0.6.0]: https://github.com/lgldsilva/updash/compare/v0.5.1...v0.6.0
[0.5.0]: https://github.com/lgldsilva/updash/compare/v0.4.6...v0.5.0
[0.4.6]: https://github.com/lgldsilva/updash/compare/v0.4.5...v0.4.6
[0.4.5]: https://github.com/lgldsilva/updash/compare/v0.4.4...v0.4.5
[0.4.4]: https://github.com/lgldsilva/updash/compare/v0.4.3...v0.4.4
[0.4.3]: https://github.com/lgldsilva/updash/compare/v0.4.2...v0.4.3
[0.4.2]: https://github.com/lgldsilva/updash/compare/v0.4.1...v0.4.2
[0.4.1]: https://github.com/lgldsilva/updash/compare/v0.4.0...v0.4.1
[0.4.0]: https://github.com/lgldsilva/updash/compare/v0.3.0...v0.4.0
[0.3.0]: https://github.com/lgldsilva/updash/compare/v0.2.0...v0.3.0
[0.2.0]: https://github.com/lgldsilva/updash/compare/v0.1.0...v0.2.0
[0.1.0]: https://github.com/lgldsilva/updash/releases/tag/v0.1.0
