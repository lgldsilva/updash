# updash

[![CI](https://github.com/lgldsilva/updash/actions/workflows/ci.yml/badge.svg)](https://github.com/lgldsilva/updash/actions/workflows/ci.yml)
[![release](https://img.shields.io/github/v/release/lgldsilva/updash)](https://github.com/lgldsilva/updash/releases/latest)
[![go](https://img.shields.io/badge/go-1.25%2B-blue.svg)](go.mod)
[![license](https://img.shields.io/badge/license-MIT-lightgrey.svg)](LICENSE)

**System Update Dashboard** for macOS, Linux, and Windows — one binary for package updates, AI tools, and smart cleanup.

```sh
updash              # interactive TUI
updash --check      # headless scan
updash --all        # update + clean
```

## Install

### Homebrew (macOS / Linux)

```sh
brew install lgldsilva/tap/updash
```

### Scoop (Windows)

```sh
scoop bucket add lgldsilva https://github.com/lgldsilva/scoop-bucket
scoop install updash
```

### Linux packages (.deb / .rpm / .apk)

Download from [GitHub Releases](https://github.com/lgldsilva/updash/releases):

```sh
# Debian / Ubuntu
sudo dpkg -i updash_*_linux_amd64.deb

# RHEL / Fedora
sudo rpm -i updash_*_linux_amd64.rpm

# Alpine
sudo apk add --allow-untrusted updash_*_linux_amd64.apk
```

### Docker

```sh
docker run --rm ghcr.io/lgldsilva/updash:latest --check
```

### From source

```sh
go install github.com/lgldsilva/updash/cmd/updash@latest
# or
make install        # → $HOME/.local/bin/updash
```

### Prebuilt binary (curl)

```sh
./install.sh binary   # downloads latest release with SHA-256 verification
```

### Self-update

```sh
updash --upgrade      # download + verify + replace binary in-place
```

The self-update path is **fail-closed**: it verifies the release archive
against the SHA-256 published in `checksums.txt` and refuses to install when
the digest is missing, malformed, ambiguous, or does not match. TLS
verification is never disabled — a self-signed mirror is supported only by
adding its CA through `UPDASH_TLS_CA_CERT`, and a redirect that downgrades
`https` to plaintext is refused. Downloads and archive extraction are bounded
(64 MiB archive, 192 MiB decompressed) and archive members with absolute or
`..` paths are rejected. The new binary is staged in the install directory,
fsynced, and swapped in with an atomic rename that preserves the current file
permissions; the running binary is never truncated in place. `install.sh`
stages the same way, so neither path can be redirected by a symlink planted at
a predictable staging name.

Release binaries and native Linux packages are published on GitHub. See the
[distribution model](docs/DISTRIBUTION.md) for `.deb`, `.rpm`, `.apk`, Arch,
AUR, and Snap availability. `updash --upgrade` is reserved for a binary
installed in `~/.local/bin` (plus the documented Windows user locations);
package-manager installations are detected and left alone so that their manager
keeps ownership of updates, signatures, and rollback.

| Variable | Purpose |
|----------|---------|
| `UPDASH_UPDATE_API` | Release API base URL (GitHub-compatible mirror) |
| `UPDASH_UPDATE_URL` | Release asset download prefix |
| `UPDASH_UPDATE_TOKEN` | Token for a private releases host |
| `UPDASH_TLS_CA_CERT` | Extra CA certificate for a self-signed host |
| `UPDASH_ALLOW_SELF_UPDATE` | `1` overrides the package-manager ownership guard |
| `UPDASH_SKIP_AUTO_UPGRADE` | `1` disables the startup upgrade check and the end-of-run release notice |
| `UPDASH_AUR_RPC` | AUR RPC v5 base URL (default `https://aur.archlinux.org/rpc/v5`) |
| `UPDASH_AUR_UPSTREAM` | `0`/`off`/`false`/`no` disables the upstream GitHub release check for AUR packages |
| `UPDASH_GITHUB_BASE` | GitHub base for the upstream release check (default `https://github.com`) |
| `UPDASH_SHADOW_AUDIT` | `1`/`true`/`on`/`yes` enables the opt-in PATH shadow audit: an unmanaged binary in a PATH directory before `/usr/bin` that hides a pacman-owned one gets an informational row (off by default; never executes the shadowing file) |

### Headless release notice

In the headless modes `--check`, `--update`, `--clean` and `--all`, updash
checks the GitHub release API in the background while it runs. After the
report is written, a newer release adds exactly one line to **stderr**:

```sh
updash 0.19.1 → v0.19.2 available — run `updash upgrade`
```

The check is suppressed **before any network call** by `--json`,
`--skip-auto-upgrade`, `UPDASH_SKIP_AUTO_UPGRADE=1` or
`UPDASH_JUST_UPGRADED=1`. The end-of-run wait is capped at 1 s; network
errors and timeouts stay silent. A dev/snapshot build whose version does not
parse as a version (dev, snapshot) never gets a notice at all — no network
call is made; a dirty git-describe build is compared by
its numeric base, so it notices exactly when that base is older than the
latest release. A misconfigured `UPDASH_TLS_CA_CERT` may add its existing
"custom CA file contains no certificates" warning line to stderr; the notice
(if any) follows it — a CA file with no certificates falls back to the system
pool, so the request still succeeds. Known cost: each such run spends one unauthenticated
GitHub API request (rate limit 60/h per IP) — cron users past the limit just
get silence.

## CLI

| Flag | Description |
|------|-------------|
| `--check`, `-c` | Scan outdated + cleanable |
| `--check --json` | Machine-readable report (cron / monitoring) |
| `--update` | Update outdated items |
| `--clean` | Run cleanup |
| `--all`, `-a` | Update then clean (`--update --clean` is the same) |
| `--only <cat>` | Limit the run to one canonical category (see below) |
| `--update --item <agent>` | Update exactly one AI agent by catalog name (see below) |
| `--dry-run` | Print the per-item plan (paths, details, commands, kept entries) without executing |
| `--strict` | Non-zero exit if anything remains outdated/cleanable |
| `--skip-password` | Skip sudo-needing batches; in `--clean`, items that need sudo are omitted with a warning when passwordless sudo is unavailable (exit code unchanged) |
| `--skip-auto-upgrade` | Skip release self-update on startup (also suppresses the end-of-run release notice) |
| `--env-defaults` | Print effective `UPDASH_*` retention and hold vars |
| `--upgrade` | Self-update from latest release |

### `--only <category>`

`--only` takes exactly one **canonical category** (case-insensitive) and is
validated **before** anything is scanned or executed: an unknown category, a
blank value, or `--only` given to a mode other than `--check`, `--update`,
`--clean` or `--all` (TUI, `--upgrade`) exits `2` without touching the system.
It filters `--check`, `--update`, `--clean`, and `--all` alike, and each run
scans only the sources of its own scope. `--all` rejects `--only` only when it
matches neither its update nor its cleanup sources. A filtered mutable run can
never widen its scope back to the other sources.

```sh
updash --check --only brew
updash --update --only npm
updash --clean  --only docker
updash --clean  --only homelab-clean
updash --only nope        # exit 2: invalid or unavailable --only category
```

### `--update --item <agent>`

`--item` narrows `--update` to **one AI agent** — the copy that actually runs.
It is validated before anything is scanned or executed, and it is exclusive
to a plain `--update`: combined with `--only`, `--clean`/`--all`, `--check`,
`--upgrade` or `--json`, or given to the TUI, the invocation exits `2`. Mode order makes no difference. A repeated
`--item` or an option in place of its value also exits `2`.

```sh
updash --update --item codex --dry-run   # show the exact command, run nothing
updash --update --item "claude code"      # names are exact, case-insensitive
updash --update --item CODEX
updash --update --item codx              # exit 2: unknown agent — the error lists every accepted name
```

**Accepted names** are the agent catalog entries, matched exactly and
without regard to case: `Claude Code`, `OpenCode`, `Grok`, `Antigravity`, `Agy`,
`MimoCode`, `Codex`, `Gemini CLI`, `Copilot CLI`, `Crush`, `Cursor`, `pi`,
`Qwen Code`, `Aider`, `Amazon Q`, `Windsurf` (the same list `--help` prints
from the catalog). Prefixes and package names are not accepted (`cod`,
`claude`, `@openai/codex` are unknown).

What the run does:

1. Scans **only the agent source** and looks **only at the named row** — another
   agent's broken probe neither blocks the run nor is hidden by it.
2. Identifies the installation before judging or touching it: which `PATH`
   entry resolves, what it links to, and which npm prefix owns it. The
   installation is printed as `Install identified: …` (`npm global (active
   prefix)`, `npm global prefix <path>` for a legacy `~/.npm-global` or nvm
   copy, or `its own updater (<command>)`). An npm-managed agent is updated
   **inside the prefix that owns the copy on `PATH`**, never by installing a
   second copy elsewhere. `--dry-run` prints that exact command.
3. Rechecks the launcher before execution and scans again afterwards. A
   missing or changed installation, or an inconclusive result, exits `2`
   without a verification claim. A still-outdated agent exits `1` even
   without `--strict`. Agy has no freshness channel. A successful
   `agy update` exits `0` without claiming the version was verified.

**Without `--item`**, the TUI, `--update`, `--all` and `--update --only agent`
keep using the built-in updaters for OpenCode, Claude Code, Gemini CLI,
MimoCode, Grok and Agy even when the installation layout is unfamiliar.
For example, a regular pnpm launcher can still run `opencode upgrade -m pnpm`.
The usual version checks apply, including `npm outdated` for listed packages
and `npm view` otherwise. A copy run from a project's
`node_modules/.bin`, an inactive store, a system-owned
OpenCode package or a shadowed copy stays out of the update. A changed or
missing launcher prevents verification, even if the replacement is current.
OpenCode still requires a known upgrade method and uses curl only for the
current user's `~/.opencode/bin/opencode`.

**With `--item`**, an unconfirmed installation exits `2` with its path and
a suggestion to use the normal agent update. Global npm installs always
require a matching package manifest and launcher, including Windows shims.
An npm-only agent never falls back to a different installer. Declining
elevation still lets user-owned agent plans run.

**Refusals — exit `2`, nothing executed:** an unknown name; an agent that is
not installed (no `PATH` entry: `Codex is not installed (not found on PATH)`);
a version that could not be read (`the installed version could not be verified`);
an agent whose freshness is unknown (`freshness not verified`); a shadowed
OpenCode copy (the scan's `shadowed: …` note is repeated, since updating the
`PATH` entry would not fix it); and an agent whose only update channel is npm
but whose binary is **not** an npm installation (Homebrew, a standalone
download, bun/pnpm) — `--item` refuses with the path instead of adding a
parallel copy. Update such a copy with its own installer.

**Reported, not executed — exit `0`:** an agent that is already up to date
(`✓ Codex 1.3.0 is up to date`), an agent held by `UPDASH_HOLD` (shown with its
hold reason), and a **manual agent** (`Antigravity`, `Cursor`, `Aider`, `Amazon Q`,
`Windsurf`), for which the manual step is printed:
`ℹ Cursor requires a manual update — manual reinstall / app update`.

A failed update is exit `1` (`1 update(s) failed`); exit-code precedence is
unchanged (`2 > 1 > 0`).

### Exit codes

| Code | Meaning |
|------|---------|
| `0` | Everything the run could verify is fine |
| `1` | Operational failure, or `--strict` with something still outdated/cleanable |
| `2` | The scan is **inconclusive** (errors or unverified sources), or the invocation is invalid |

Precedence is `2 > 1 > 0`. Exit `2` wins over `--strict` and over failures:
a run with a failed item and an inconclusive one exits `2`, since an
inconclusive scan cannot honestly answer "is anything pending?". When `--json`
is used, the report is written to stdout **before** the non-zero exit, so
automation always gets a parseable document.

Headless stdout is byte-identical to the base behaviour (except the reworded
`--skip-auto-upgrade` help line): the end-of-run
release notice (see [Headless release notice](#headless-release-notice)) goes
to **stderr** only, and `--json` suppresses it entirely, so `--check --json`
keeps its stdout document and its stderr unchanged. A non-JSON headless run
(`--check`, `--update`, `--clean`, `--all`) may add at most one stderr notice
line (plus the existing `UPDASH_TLS_CA_CERT` warning line when that variable
is misconfigured); exit codes never change because of either.

Mutable modes (`--update`, `--clean`, `--all`) act on conclusive items and
skip inconclusive ones visibly: each skipped problem is listed as `⊘` with its
error, and the run exits `2` (precedence preserved). A single broken item
inside a source (e.g. gcloud in AI Infra) does not hostage siblings.
Nothing inconclusive is ever executed or reported as up to date. `--all`
still runs cleanup after a partial update, but a failed update aborts `--all`
before the cleanup phase. Use `--check --json` `problems[]`
to inspect the culprits, or `--only <category>` to scope a run.

In the TUI, `Esc` during a cleanup cancels it: the running command or removal
finishes, nothing new starts, and the current item may be left partly cleaned.
`q` or `Ctrl+C` cancels it and exits once that step finishes, and a second press forces
the exit. The cleanup confirmation lists every item and scrolls.

### Status semantics

| Status | Meaning |
|--------|---------|
| `ok` | Affirmatively verified as up to date |
| `outdated` | An update is available |
| `held` | An update is available (or, for an agent without a version check, possible), but you keep it back (see [Holding packages](#holding-packages)) — listed, never updated, not counted as outdated |
| `error` | The check failed |
| `unverified` | The source could not establish a trustworthy state — **skipped by mutation, listed visibly**. A failing `gcloud components list`, `gh extension list` or `checkupdates` probe lands here |
| `info` | Informational: a shadowed install, an AUR flag or an upstream release ahead, or no affirmative freshness check was possible |

`ok` is reserved for affirmative verification. Inventory-only sources (a
package manager that can list what is installed but not what is current) report
`info`, never `ok`, and the CLI/TUI never print success copy for an
`info`-only summary. `unverified` and `error` are counted separately in the
JSON report (`unverified`, `errors`, `info`) and both drive exit code `2`.

`--update` remains the CLI update workflow. When Oh My Zsh is installed, its
updater child process is non-interactive: it is executed directly as `zsh -f`
with an absolute script path, so
`.zshrc` and tmux auto-attach hooks are not loaded. Headless modes, including
`--update`, skip the startup release self-upgrade/re-exec; `--skip-auto-upgrade`
remains available as an explicit guard for modes that do perform the startup
check, and also suppresses the end-of-run release notice.

### JSON check (automation)

```sh
updash --check --json | jq '.outdated, .cleanable'
# exit 1 when something is pending:
updash --check --json --strict
# exit 2 when the scan itself is inconclusive:
updash --check --json | jq '.errors, .unverified, .info'
# updates you are holding back, and why:
updash --check --json | jq '.held_packages[]? | {name, current, available, hold_reason}'
```

Held packages are counted in `held` (total and per source), not in `outdated`.
These fields appear only when something is held. Held packages do not change the exit code, with or without `--strict`.

### Pending reboot

On Linux, `--check`, `--update` and `--all` end with a notice when the machine
is waiting for a reboot:

```text
⚠ Reboot pending: requested by the system
  Packages: linux-image-7.0.0-56-generic, linux-base, libc6

⚠ NVIDIA driver mismatch: 580.178.04 loaded, 580.196.11 installed
  The GPU may stop working until the installed driver is loaded, normally at the next reboot
```

updash only informs: it never restarts the machine, and the exit code does not
change. The request may be older than the current run. It reads files only:

- `/run/reboot-required` and `/run/reboot-required.pkgs` (Debian, Ubuntu and
  derivatives). The text shows at most 5 packages. The JSON lists every package
  in the first 64 KiB of the file; anything beyond that is ignored.
- The version of the loaded NVIDIA module against the installed driver library.
  Nothing is said when more than one installed version is found. In a
  recognizable container (Docker, Podman, systemd-nspawn, LXC) the text only says
  that the versions differ, and the JSON leaves it out: the module belongs to the
  host, so a reboot may not be the answer.

| What you see | Meaning |
|--------------|---------|
| `⚠ Reboot pending` | The system asked for a reboot |
| `ℹ Reboot status unknown` | A system with apt where no enabled hook records these requests (or they cannot be read). Hidden by `--quiet` |
| No line, with apt | No reboot was requested |
| No line, without apt | updash has no source for this there |

With `--only`, the notice appears only for `apt`, `dnf`, `zypper`, `pacman` and
`apk`. It is not shown with `--dry-run`, in `--clean` or in the TUI.

In `--check --json`, `reboot_pending` exists only when something is pending, so
its absence does not prove that no reboot is needed. Inside it,
`requested_by_system` is missing when the system cannot tell:

```sh
updash --check --json | jq '.reboot_pending // empty'
# {"requested_by_system": true, "packages": ["linux-base"],
#  "nvidia": {"loaded": "580.178.04", "installed": "580.196.11"}}
```

## Holding packages

`UPDASH_HOLD` lists packages updash must never update by itself. It is empty by
default. For a cron job, set it in the crontab, before the entry:

```sh
UPDASH_HOLD=apt:nvidia-*,apt:linux-*,docker-ce
```

- Entries are separated by commas. Each one is a glob (`*`, `?`, `[a-z]`,
  `[^a-z]`), matched against the whole name or package ID, case-sensitive.
  `*` also matches `/`, so `*codex*` holds `@openai/codex`.
- `category:glob` limits the entry to one update category (the names of
  `--only`, plus `gh-ext`). Without a prefix it applies to all of them.
- For apt, `name:arch` as printed by dpkg is accepted and holds the package in
  every architecture. `apt:*:i386` is an error, not a way to hold an architecture.
- A name with spaces needs its category: `agent:Claude Code`.
- A malformed glob, an unknown category, braces, `;` or a stray space is an error: updash exits with code 2
  before scanning.
- Packages held with `apt-mark hold` or `snap refresh --hold` are respected
  without any configuration.

Held packages stay in `--check` and in the TUI with the new version and what
holds them. They are never part of `--update`, `--all` or update-all, and the
report after an update does not count them as failed or still outdated. To
update one, remove the entry (or run `apt-mark unhold`).

apt simulations take at most 10 minutes, and never more than half of the time
left for the batch. After that, only what was already proven safe is installed;
the rest is named in the report and counts as failed. They run with the
privileges and options of the install, unless sudo would ask for the password
again. Another program changing apt's state between the simulation and the
install can still change the result: updash does not check the transaction a
second time.

A package that is not held itself but was skipped to protect a held one is
reported as such. It is not a failure, but it is still outdated, so
`--update --strict` exits non-zero.

An entry without a category applies everywhere, so these managers use the
commands below even when nothing of theirs is held.

| Manager | How the held package is kept out |
|---------|----------------------------------|
| apt | Not named. The install is simulated first (`apt-get -s`); packages that would change a held one are skipped, the rest is updated. Every `apt-mark hold` counts here, listed by the scan or not |
| dnf/yum, pacman/yay | `--exclude=` / `--ignore`. If another package requires the new version of a held one, the manager may refuse the whole transaction; that is reported as a failure |
| apk | `--ignore`, after a `--simulate` run. If a held package would still change, nothing is updated. Needs apk-tools 2.12 or newer |
| zypper | There is no exclusion for one run. If a held package has an update, the whole category is refused; `zypper addlock <name>` lets the others update |
| flatpak | The other apps are named. Runtimes and extensions are not listed by the scan, so before updating, the pending ones are checked: if a held one is among them, no app is updated |
| snap, pipx, `gup`, rustup, cargo | The other packages are named one by one. If they cannot be named, the category is refused |
| brew | Not named. Formulas that depend on a held outdated one are skipped |
| gh extensions | Updated all at once, so an entry that matches one extension holds them all, as does any `gh-ext:` entry |
| mas, winget, choco, scoop, npm, pnpm, bun, OpenCode plugins, AI agents | Not named. Dependencies these managers may pull in are not checked |

An AI agent and its npm, pnpm or bun package are held together. The same program
installed by another manager (for example a brew formula) needs its own entry.
Cleanup is not affected. A manager that updates by itself, such as snapd, is
outside updash's control.

## What it covers

**Updates:** Homebrew, MAS, apt, dnf/yum, zypper, pacman/yay, flatpak, snap, winget, chocolatey, scoop, npm (global), pnpm (global), bun (global), OpenCode plugins (`~/.config/opencode`), pipx, Go (`gup`), rustup/cargo, SDKMAN (cleanup), nvm/omz (presence), Docker disk summary, AI agents (Claude, OpenCode, Grok, Codex, Gemini, pi, Qwen, …), AI infra (ai-memory, semidx, gh extensions, gcloud).

Agent outdated detection merges `npm outdated -g` with a direct npm-registry latest lookup, so agents installed via native installer, Homebrew, pnpm or bun are flagged too.

**Cleanup:** brew/apt/go/npm/snap caches, Docker prune (age-filtered images/containers; builder mode configurable), SDKMAN superseded versions per major (keeps the newest and your `sdk default`), Antigravity/VS Code extension dupes (keeps the version the editor's `extensions.json` marks active), Windows TEMP, **homelab retention** (maven/gradle caches, AI tool outputs, superseded AI CLI releases, host logs, container log truncate, disk-pressure prune).

## Retention env vars

```sh
updash --env-defaults
```

| Variable | Default | Used for |
|----------|---------|----------|
| `UPDASH_HOLD` | empty | Packages never updated, comma-separated `[category:]glob` (see [Holding packages](#holding-packages)) |
| `UPDASH_DOCKER_IMAGE_MAX_AGE` | `336h` | `docker image prune` |
| `UPDASH_DOCKER_BUILDER_MODE` | `age` | `age` = `until=<max>`; **`all`** = `builder prune -af` (no until) |
| `UPDASH_DOCKER_BUILDER_MAX_AGE` | `336h` | builder prune `until=` (**only when mode=`age`**) |
| `UPDASH_DOCKER_CONTAINER_MAX_AGE` | `336h` | container prune |
| `UPDASH_DOCKER_PRESERVE_SABLIER` | `true` | Keep stopped containers labeled `sablier.enable=true` |
| `UPDASH_DOCKER_EXCLUDE_LABELS` | empty | Comma-separated label keys or exact `key=value` pairs |
| `UPDASH_DOCKER_EXCLUDE_PROJECTS` | empty | Comma-separated Compose project names |
| `UPDASH_DOCKER_SKIP_CONTAINER_PRUNE` | `false` | Disable stopped-container cleanup entirely |
| `UPDASH_CONTAINER_LOG_MAX_MB` | `50` | truncate large container logs |
| `UPDASH_HOST_LOG_MAX_DAYS` | `30` | user/host log age |
| `UPDASH_DISK_PRESSURE_PCT` | `85` | aggressive docker prune when disk full |
| `UPDASH_DEV_CACHE_MAX_DAYS` | `90` | maven/gradle cache age |
| `UPDASH_AI_OUTPUT_MAX_DAYS` | `7` | AI tool output/cache age |
| `UPDASH_DEV_PROJECTS_CLEAN` | *(unset)* | **Opt-in** switch for project build cleanup |
| `UPDASH_DEV_PROJECTS_DIR` | `~/Projetos` → `~/Projects` | Root scanned for project build dirs |
| `UPDASH_PACKAGE_REMOVAL` | `false` | **Opt-in**: `apt-get autoremove` and pacman orphan removal |
| `UPDASH_DOCKER_VOLUME_PRUNE` | `false` | **Opt-in**: list Docker local volumes for removal |
| `UPDASH_SNAP_RETAIN` | `false` | **Opt-in**: `snap set system refresh.retain=2` (runs with sudo) |
| `UPDASH_GROK_SESSIONS_CLEAN` | `false` | **Opt-in**: include `~/.grok/sessions` (conversation history) in the AI output cleanup |

Each switch gates the scan; package removal, volume prune and snap retain are
checked again by the cleaner before running. With the switch off, Docker volumes and snap retain show as `info`
naming the variable; package removal produces no row.

### Cleanup safety rules

- **Host logs** remove only `*.log`, `*.log.N`, `*.log.gz` and `*.log.N.gz`
  older than `UPDASH_HOST_LOG_MAX_DAYS`. Digit-only stems (LevelDB files such as
  `000003.log`) and other files are never candidates.
- **Superseded releases** are never removed without a valid `current` link,
  because nothing is known to be in use.
- **`_npx`** entries are removed only when older than `UPDASH_DEV_CACHE_MAX_DAYS`.
- **brew cleanup** runs with `HOMEBREW_NO_AUTOREMOVE=1`, so dependents are not removed.
- **pacman orphans** are removed with `pacman -R` (no `-s` cascade, no `-n`) and
  only the names listed by the scan.
- **Disk pressure** prunes unused images and build cache only; stopped
  containers, networks and volumes are untouched.
- **Container logs** are measured first. Only logs above
  `UPDASH_CONTAINER_LOG_MAX_MB` become candidates and only those are truncated;
  if they cannot be measured, the row is informational.
- **Scoped cleanups remove only what the scan approved.** Path-based items
  (retention, releases, npx, SDKMAN versions, host logs) remove only their
  approved paths; package items (apt autoremove, pacman orphans) remove only
  their listed names. An item with no approved paths or names removes nothing.
  **Tool-command cleanups have no path list** and run the tool's own scope:
  `npm cache clean --force`, `go clean -cache`, `brew cleanup -s`,
  `docker image/builder prune`, `paccache -rk2`, `yay -Sc`, `apt-get autoclean`
  and the Windows `%TEMP%` delete.
- `--dry-run` and the cleanup confirmation print each item's paths, details,
  commands and any `kept <path>: <reason>` entries the scan deliberately kept.

### Stopped Docker containers

Updash keeps a container if **any** exclusion matches. For Sablier services
selected through `?names=` without a Sablier label, list their Compose projects.

```sh
export UPDASH_DOCKER_EXCLUDE_PROJECTS=corp-platform,frankmd
export UPDASH_DOCKER_EXCLUDE_LABELS=keep,owner=ops
updash --clean --only docker --dry-run
```

Each project adds `com.docker.compose.project=<name>`. Lists ignore surrounding
spaces, empty entries and duplicates. Labels also accept a leading `label!=`.
A key alone matches any value. Set `UPDASH_DOCKER_PRESERVE_SABLIER=false` to
remove only the built-in exclusion. Both switches accept true/false, yes/no,
on/off or 1/0. Invalid switches or malformed keys/projects block container cleanup.

With zero or one exclusion, updash uses native container prune. Docker combines
[multiple negative filters](https://docs.docker.com/engine/cli/filter/#multiple-negated-filters)
so that only containers matching **all** labels would survive. With multiple
exclusions, updash instead checks creation time against the daemon clock and
inspects labels per full ID. This requires a positive Go duration such as
`168h`. Only older created, exited or dead containers qualify for `docker rm`
without force. Probe errors stop further removals. The dry run shows the policy,
not a list of IDs. Docker's reclaimable estimate includes protected containers.
Disk pressure cleans images and builder cache only. The separate opt-in reap
of running ephemeral containers is unchanged.

### Project build cleanup (opt-in)

The `dev-cache:projects-builds` item is **off by default**. It is only scanned
and only cleaned when `UPDASH_DEV_PROJECTS_CLEAN` is `1`/`true`/`on`/`yes`; the
cleaner independently refuses the item without it, so an opt-out run removes
nothing.

```sh
export UPDASH_DEV_PROJECTS_CLEAN=1
export UPDASH_DEV_PROJECTS_DIR="$HOME/Projetos"
updash --check --only homelab-clean
```

Build directories (`target`, `build`, `dist`, `.next`, `out`, `.turbo`,
`__pycache__`, `.pytest_cache`) are collected only when provably disposable:

- **Inside a git repository:** no tracked files, no untracked files that are not
  ignored, and no nested `.git`.
- **Outside git:** a valid `CACHEDIR.TAG`, or (for `__pycache__`) bytecode only,
  or (for `node_modules`) a `package.json` plus lockfile beside it.

`node_modules` is only collected when the project shows **no activity newer than**
`UPDASH_DEV_CACHE_MAX_DAYS`, measured as the newest mtime among the project
directory and its first-level entries. Kept directories are listed with their reason.

Guardrails: the walk never follows symlinks, never collects the projects root
itself, stays inside the canonicalized root, and rejects a root that is the
filesystem root, the user home, or shallower than two path components. Per
project walk/stat failures are reported as partial errors and the project is
treated as active; when nothing trustworthy could be collected the item is
`unverified`, which blocks mutation and exits `2`.

### CI / homelab Docker builder

On busy CI/build hosts, `until=` filters often reclaim **0B** because build layers stay "recent". For those machines:

```sh
export UPDASH_DOCKER_BUILDER_MODE=all
# optional: tighten image/container retention
export UPDASH_DOCKER_IMAGE_MAX_AGE=168h
export UPDASH_DOCKER_CONTAINER_MAX_AGE=168h
updash --clean --only docker
```

`mode=all` only drops **unused** build cache (`docker builder prune -af`). Images/containers still honor their age filters. Laptop default remains `age` (conservative).

## Development

```sh
make build
make test          # race tests on all packages
make test-gate     # race + coverage on gate packages (≥90%)
make coverage      # full coverage report
```

Coverage gate packages (`≥90%`): `model`, `config`, `sizefmt`, `cli`, `retention`, `upgrade`.
I/O packages (`scanner`, `tui`, `cleaner`, `updater`, `elevate`, `platform`, `cmd/updash`) are race-tested without the 90% floor.

Tests that touch the real network are gated behind `UPDASH_LIVE=1` and skipped
otherwise: `TestAURInfoLive` (the real AUR RPC v5 `info` endpoint) and
`TestAURUpstreamLive` (the real GitHub `/releases/latest` redirect), both in
`internal/scanner`; the default suite stays hermetic behind strict exec/HTTP
mocks.

Architecture notes: see [AGENTS.md](./AGENTS.md). CI: [`.github/workflows/`](./.github/workflows/).

## License

MIT — see [LICENSE](./LICENSE).
