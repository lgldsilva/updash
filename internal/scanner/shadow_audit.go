package scanner

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/lgldsilva/updash/internal/model"
)

// envShadowAudit opts in to the PATH shadow audit (P4b); default off. It
// follows the positive-switch precedent DevProjectsCleanEnabled
// (internal/config/env.go). Never listed in --env-defaults (retention-only).
const envShadowAudit = "UPDASH_SHADOW_AUDIT"

// shadowAuditSystemBin is the managed reference directory the audit compares
// the PATH against. Var so tests point it at a fixture tree under t.TempDir()
// instead of the real /usr/bin.
var shadowAuditSystemBin = "/usr/bin"

// shadowAuditEnabled reports whether the opt-in PATH shadow audit runs: only
// 1|true|on|yes enables it (case-insensitive), anything else — including an
// unset variable — keeps the default run silent about generic shadows.
func shadowAuditEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(envShadowAudit))) {
	case "1", "true", "on", "yes":
		return true
	default:
		return false
	}
}

// shadowAuditDirs returns the PATH entries that precede the reference dir,
// in PATH order. Relative entries are skipped: pacman -Qo on a cwd-relative
// path would query whatever the run's cwd happens to be, and a relative dir
// can never be audited against an absolute /usr/bin. When the reference dir
// is absent from PATH or is its first entry the list is empty: no audit, no
// row, no error.
func shadowAuditDirs() []string {
	entries := filepath.SplitList(os.Getenv("PATH"))
	var out []string
	for _, dir := range entries {
		dir = filepath.Clean(dir)
		if !filepath.IsAbs(dir) {
			continue
		}
		if dir == shadowAuditSystemBin {
			return out
		}
		out = append(out, dir)
	}
	return nil
}

// shadowCandidate is one PATH entry that shadows a managed binary: its
// directory precedes the reference dir on PATH, it is a regular executable
// file or a symlink whose /usr/bin/<name> counterpart exists, and it does
// not resolve to that same counterpart file.
type shadowCandidate struct {
	name    string
	entry   string // the PATH entry path, as PATH resolves it
	refPath string // the managed counterpart (e.g. /usr/bin/<name>)
}

// shadowAuditCandidates lists the shadow candidates across the given PATH
// dirs. Listing never recurses; unreadable dirs are skipped silently. A
// symlink pointing at the managed binary is one install, never a shadow, and
// is skipped before any pacman call. The first candidate per name wins.
func shadowAuditCandidates(dirs []string) []shadowCandidate {
	var out []shadowCandidate
	seen := make(map[string]struct{})
	for _, dir := range dirs {
		dirEntries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range dirEntries {
			name := e.Name()
			if _, dup := seen[name]; dup {
				continue
			}
			if !shadowIsCandidateEntry(e) {
				continue
			}
			entry := filepath.Join(dir, name)
			refPath := filepath.Join(shadowAuditSystemBin, name)
			if !shadowIsDifferentFile(entry, refPath) {
				continue
			}
			seen[name] = struct{}{}
			out = append(out, shadowCandidate{name: name, entry: entry, refPath: refPath})
		}
	}
	return out
}

// shadowIsCandidateEntry reports whether the directory entry is a regular
// executable file or a symlink — the only file kinds that can shadow a
// binary on PATH.
func shadowIsCandidateEntry(e os.DirEntry) bool {
	if e.Type()&os.ModeSymlink != 0 {
		return true
	}
	if !e.Type().IsRegular() {
		return false
	}
	info, err := e.Info()
	if err != nil {
		return false
	}
	return info.Mode()&0o111 != 0
}

// shadowIsDifferentFile reports whether the PATH entry resolves to a
// runnable file other than the managed counterpart: EvalSymlinks resolves
// both paths (its error also proves the managed counterpart exists), a
// symlink in ~/.local/bin or /usr/local/bin pointing at it compares equal,
// and a hard link of it stats as the same file.
//
// The resolved entry must be an executable regular file: a symlink whose
// target is a non-executable file or a directory cannot shadow anything
// through execve, so dropping it here also saves the pacman -Qo call and
// the row it would produce.
func shadowIsDifferentFile(entryPath, targetPath string) bool {
	resolvedEntry, errEntry := filepath.EvalSymlinks(entryPath)
	resolvedTarget, errTarget := filepath.EvalSymlinks(targetPath)
	if errEntry != nil || errTarget != nil {
		return false
	}
	if resolvedEntry == resolvedTarget {
		return false
	}
	stEntry, errE := os.Stat(resolvedEntry)
	stTarget, errT := os.Stat(resolvedTarget)
	if errE != nil || errT != nil {
		return false
	}
	if !stEntry.Mode().IsRegular() || stEntry.Mode()&0o111 == 0 {
		return false
	}
	// Same-file is inode-based, not path-string-based: a hard link of the
	// managed binary is one install, never a shadow.
	return !os.SameFile(stEntry, stTarget)
}

// pacmanOwner is the parsed answer of `pacman -Qo <path>`: the owning
// package and its "<ver>-<rel>" version. A path absent from the parsed
// output is unmanaged.
type pacmanOwner struct {
	pkg     string
	version string
}

// pacmanQoLine matches pacman's ownership lines. Only \S+ tokens are
// captured, so a hostile owner string cannot carry whitespace — the safe
// character check in shadowAuditRows still applies before printing.
var pacmanQoLine = regexp.MustCompile(`^(\S+) is owned by (\S+) (\S+)$`)

// parsePacmanQo parses `pacman -Qo` stdout into path -> owner. Unparseable
// lines (pacman's "error: No package owns …" goes to stderr) are skipped.
func parsePacmanQo(out string) map[string]pacmanOwner {
	owners := make(map[string]pacmanOwner)
	for _, line := range strings.Split(out, "\n") {
		m := pacmanQoLine.FindStringSubmatch(strings.TrimSpace(line))
		if m == nil {
			continue
		}
		owners[m[1]] = pacmanOwner{pkg: m[2], version: m[3]}
	}
	return owners
}

// pacmanOwners asks pacman who owns the given paths — one batched
// `pacman -Qo -- <paths…>` call with LC_ALL=C so parsing is locale-proof.
// pacman exits 1 when any path is unowned but still prints the owned lines,
// so stdout is parsed regardless of the exit status; a failing or missing
// pacman simply yields no owners (silence, never a wrong "shadowed").
func pacmanOwners(ctx context.Context, paths []string) map[string]pacmanOwner {
	if len(paths) == 0 {
		return nil
	}
	args := append([]string{"-Qo", "--"}, paths...)
	out, _ := execCommandEnv(ctx, append(os.Environ(), "LC_ALL=C"), binPacman, args...)
	return parsePacmanQo(string(out))
}

// entryIsManaged reports whether pacman owns the PATH entry. The owners map
// is keyed by the raw query paths, but pacman answers with each path's
// realpath (its directory part canonicalised), so a PATH dir reached through
// a symlink makes the owned line arrive under a key the raw entry never
// matches. The canonical EvalSymlinks(dir)+base key is consulted on a raw
// miss only — it never overrides a raw hit.
func entryIsManaged(owners map[string]pacmanOwner, entry string) bool {
	if _, ok := owners[entry]; ok {
		return true
	}
	dir, base := filepath.Split(entry)
	real, err := filepath.EvalSymlinks(filepath.Clean(dir))
	if err != nil {
		return false
	}
	_, ok := owners[filepath.Join(real, base)]
	return ok
}

// shadowAuditRows builds one informational row per candidate whose managed
// counterpart is package-owned while the PATH entry is unmanaged. Strings
// from pacman output (<pkg>, <ver>-<rel>) must match the safe character set
// or the row is dropped — no control character reaches the terminal.
func shadowAuditRows(candidates []shadowCandidate, targetOwners, entryOwners map[string]pacmanOwner) []*model.Item {
	var items []*model.Item
	for _, c := range candidates {
		owner, owned := targetOwners[c.refPath]
		if !owned {
			continue
		}
		if entryIsManaged(entryOwners, c.entry) {
			continue
		}
		if !safeAURVersion.MatchString(owner.pkg) || !safeAURVersion.MatchString(owner.version) {
			continue
		}
		items = append(items, &model.Item{
			Name:       c.name,
			Category:   model.CatPacman,
			CurrentVer: owner.version,
			Status:     model.StatusInfo,
			Log: fmt.Sprintf("shadowed: %s (unmanaged) hides %s from %s %s",
				c.entry, c.refPath, owner.pkg, owner.version),
		})
	}
	return items
}

// runShadowAudit runs the opt-in audit: list the PATH dirs that precede
// /usr/bin, find their executables that shadow a managed binary (same-file
// entries skipped before any pacman call), then resolve owners with at most
// two batched `pacman -Qo` calls — the second (PATH entries) only when at
// least one target came back owned. It never executes a shadowing file
// (--version on arbitrary tools can launch GUIs) and every failure stays
// silent: no audit, no row, no error.
func runShadowAudit(ctx context.Context) []*model.Item {
	if !shadowAuditEnabled() {
		return nil
	}
	dirs := shadowAuditDirs()
	if len(dirs) == 0 {
		return nil
	}
	candidates := shadowAuditCandidates(dirs)
	if len(candidates) == 0 {
		return nil
	}
	targetPaths := make([]string, len(candidates))
	entryPaths := make([]string, len(candidates))
	for i, c := range candidates {
		targetPaths[i] = c.refPath
		entryPaths[i] = c.entry
	}
	targetOwners := pacmanOwners(ctx, targetPaths)
	// The entries call is lazy: each -Qo process loads the local db, so it
	// only runs when at least one /usr/bin/<name> target is owned — an
	// unowned target can never produce a row (shadowAuditRows' !owned
	// branch), regardless of who owns the PATH entry.
	for _, c := range candidates {
		if _, owned := targetOwners[c.refPath]; owned {
			return shadowAuditRows(candidates, targetOwners, pacmanOwners(ctx, entryPaths))
		}
	}
	return nil
}
