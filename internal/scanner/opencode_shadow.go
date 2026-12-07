package scanner

import (
	"context"
	"os"
	"path/filepath"

	"github.com/lgldsilva/updash/internal/model"
)

// openCodeStat is a seam like the other OpenCode I/O vars: tests build real
// temp layouts, so the default stays os.Stat.
var openCodeStat = os.Stat

// shadow status gate. An outdated/error/unverified item already carries a
// stronger conclusion than the shadow fact, so it wins without any probe.
func shadowCheckAllowed(st model.Status) bool {
	switch st {
	case model.StatusOutdated, model.StatusError, model.StatusUnverified:
		return false
	}
	return true
}

// openCodeShadowPaths resolves the two install candidates: the opencode on
// PATH exactly as PATH resolves it (that entry is what the row shows, never
// symlink-resolved) and the canonical curl-installer file
// $HOME/.opencode/bin/opencode.
func openCodeShadowPaths() (pathEntry, canonical string, ok bool) {
	entry, err := openCodeLookPath(binOpenCode)
	if err != nil || entry == "" {
		return "", "", false
	}
	home, err := openCodeUserHome()
	if err != nil || home == "" {
		return "", "", false
	}
	return entry, filepath.Join(home, ".opencode", "bin", "opencode"), true
}

// sameOpenCodeInstall reports whether the PATH entry and the canonical file
// are one install, so a symlink switch pointing at the canonical file never
// reads as a shadow. EvalSymlinks resolves the common case; os.SameFile
// still matches when a link could not be resolved.
func sameOpenCodeInstall(pathEntry, canonical string) (same, bothReadable bool) {
	resolvedEntry, errEntry := openCodeEvalSymlinks(pathEntry)
	resolvedCanonical, errCanonical := openCodeEvalSymlinks(canonical)
	if errEntry == nil && errCanonical == nil && resolvedEntry == resolvedCanonical {
		return true, true
	}
	stEntry, statEntry := openCodeStat(pathEntry)
	stCanonical, statCanonical := openCodeStat(canonical)
	if statEntry != nil || statCanonical != nil {
		return false, false
	}
	return os.SameFile(stEntry, stCanonical), true
}

// classifyOpenCodeShadow returns the shadow log for the OpenCode item, or ""
// when there is no shadow (or nothing may be claimed). Cost order: PATH
// lookup + the two stats + the same-file compare run before anything execs —
// the default install (PATH opencode = the canonical file) probes nothing.
// The canonical --version probe runs only when the files differ, and both
// versions must parse with releaseTuple: unknown on either side is silence.
func classifyOpenCodeShadow(ctx context.Context, it *model.Item) string {
	if it == nil || !shadowCheckAllowed(it.Status) {
		return ""
	}
	pathEntry, canonical, ok := openCodeShadowPaths()
	if !ok {
		return ""
	}
	same, bothReadable := sameOpenCodeInstall(pathEntry, canonical)
	if same || !bothReadable {
		return ""
	}
	canonicalVer, ok := probeAgentVersionOK(ctx, []string{canonical, flagVersion})
	if !ok {
		return ""
	}
	// releaseNewer is releaseTuple-based and conservative: older, equal or
	// unparseable on either side produces no row.
	if !releaseNewer(canonicalVer, it.CurrentVer) {
		return ""
	}
	return "shadowed: " + pathEntry +
		" (v" + it.CurrentVer + ") on PATH hides the newer v" + canonicalVer +
		" at ~/.opencode/bin/opencode"
}

// applyOpenCodeShadow is the post-pass at the very end of AgentSource.Scan,
// after the registry pass: that pass turns a StatusInfo item back to OK when
// latest == current, which would overwrite an inline shadow row. The pass
// never upgrades: the item stays informational and out of every update plan.
//
// The target item is matched through the catalog entry whose binary is
// opencode — not a literal display name — so a catalog rename cannot
// silently disable the pass (the row is the same item, whatever it is
// called).
func applyOpenCodeShadow(ctx context.Context, items []*model.Item) {
	for _, it := range items {
		if it == nil || !isCatalogOpenCodeItem(it.Name) {
			continue
		}
		if log := classifyOpenCodeShadow(ctx, it); log != "" {
			it.Log = log
			it.Status = model.StatusInfo
		}
		return
	}
}

// isCatalogOpenCodeItem reports whether name is the display name of the
// agent-catalog entry whose binary is opencode.
func isCatalogOpenCodeItem(name string) bool {
	for _, a := range agentCatalog() {
		if a.binary == binOpenCode {
			return a.name == name
		}
	}
	return false
}
