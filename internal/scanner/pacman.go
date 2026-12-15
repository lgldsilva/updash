package scanner

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"

	"github.com/lgldsilva/updash/internal/model"
)

// PacmanSource scans Arch-family packages (Arch, CachyOS, Manjaro).
type PacmanSource struct{}

func (s *PacmanSource) Category() model.Category { return model.CatPacman }
func (s *PacmanSource) Label() string            { return binPacman }
func (s *PacmanSource) Icon() string             { return "🐧" }

func (s *PacmanSource) Scan(ctx context.Context, plat model.PlatformInfo) ([]*model.Item, error) {
	if plat.HasYay {
		return s.scanYay(ctx)
	}
	return s.scanPacman(ctx)
}

func (s *PacmanSource) scanYay(ctx context.Context) ([]*model.Item, error) {
	// `yay -Qua` restricts the check to AUR packages only, so official-repo
	// (core/extra/multilib) upgrades would go unnoticed. Combine both probes:
	// checkupdates for official repos (copies the sync db, so no root and no
	// db lock needed) and `yay -Qua` for AUR foreign packages. The AUR
	// freshness probes start after `pacman -Qm` and overlap both.
	foreign := listForeignPackages(ctx)
	freshness := startAURFreshness(ctx, foreign)

	official, probe := pacmanOfficialRepoUpdates(ctx)
	out, err := execCommand(ctx, binYay, "-Qua")

	return combineYayScan(ctx, official, probe, out, err, freshness.join()), nil
}

// listForeignPackages lists the foreign (AUR / locally built) packages as
// name -> installed "<ver>-<rel>". LC_ALL=C keeps the parsing independent
// of the host locale. A failing listing (missing pacman, non-zero exit,
// empty output) skips the freshness work silently: no rows, no error row.
func listForeignPackages(ctx context.Context) map[string]string {
	out, err := execCommandEnv(ctx, append(os.Environ(), "LC_ALL=C"), binPacman, "-Qm")
	if err != nil || len(strings.TrimSpace(string(out))) == 0 {
		return nil
	}
	return parseForeignPackages(string(out))
}

// parseForeignPackages parses `pacman -Qm` output ("<name> <ver>-<rel>"
// lines); anything else is skipped.
func parseForeignPackages(out string) map[string]string {
	foreign := make(map[string]string)
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(strings.TrimSpace(line))
		if len(fields) != 2 {
			continue
		}
		foreign[fields[0]] = fields[1]
	}
	return foreign
}

func combineYayScan(ctx context.Context, official []*model.Item, probe *model.Item, out []byte, err error, flagged []*model.Item) []*model.Item {
	aur := parsePacmanArrowLines(string(out), true)
	items := dedupePacmanItems(append(append([]*model.Item{}, official...), aur...))
	if probe != nil {
		items = append(items, probe)
	}
	if err != nil && len(aur) == 0 && len(strings.TrimSpace(string(out))) != 0 {
		items = append(items, errItem(binYay, model.CatPacman, err))
	}
	items = appendPacmanInfoRows(items, flagged)
	items = appendPacmanInfoRows(items, runShadowAudit(ctx))
	return okOrOutdated(binYay, model.CatPacman, items)
}

// appendPacmanInfoRows appends informational rows (AUR flagged / upstream
// ahead / shadow audit) after dedupePacmanItems and the probe/error items,
// skipping any name already present: dedupe is first-wins by Name, so an
// earlier info row would silently drop an outdated row — outdated wins.
// The shadow audit rows take the same path (the last append in
// combineYayScan, before okOrOutdated), so a lone shadow row replaces the
// yay StatusOK item like the flagged rows do.
func appendPacmanInfoRows(items, info []*model.Item) []*model.Item {
	if len(info) == 0 {
		return items
	}
	seen := make(map[string]struct{}, len(items))
	for _, it := range items {
		seen[it.Name] = struct{}{}
	}
	for _, it := range info {
		if _, dup := seen[it.Name]; dup {
			continue
		}
		seen[it.Name] = struct{}{}
		items = append(items, it)
	}
	return items
}

// pacmanOfficialRepoUpdates lists pending official-repo upgrades via
// checkupdates (pacman-contrib). Exit 2 + empty stdout is "none pending".
// A missing binary falls back to `pacman -Qu`. Any other empty failure is a
// probe item (never StatusOK): claiming "up to date" would skip `-Syu`.
func pacmanOfficialRepoUpdates(ctx context.Context) ([]*model.Item, *model.Item) {
	out, err := execCommand(ctx, binCheckupdates)
	switch {
	case err == nil:
		return parsePacmanArrowLines(string(out), false), nil
	case isNonePending(err, out):
		return nil, nil
	case isMissingBinary(err):
		return pacmanQuOfficial(ctx)
	case len(out) > 0:
		// Stdout from a failed run is partial: neither its rows nor an
		// "up to date" verdict can be trusted.
		return nil, unverifiedPacmanProbe(err)
	default:
		return nil, errItem(binPacman, model.CatPacman, err)
	}
}

func pacmanQuOfficial(ctx context.Context) ([]*model.Item, *model.Item) {
	out, err := execCommand(ctx, binPacman, "-Qu")
	if err == nil || len(out) > 0 {
		return parsePacmanArrowLines(string(out), false), nil
	}
	it := &model.Item{
		Name:       binPacman,
		Category:   model.CatPacman,
		Status:     model.StatusUnverified,
		CurrentVer: "checkupdates missing",
		Error:      errCause(err),
	}
	return nil, it
}

// unverifiedPacmanProbe is the probe row for an official-repo listing that
// could not be trusted (stdout of a failed checkupdates).
func unverifiedPacmanProbe(err error) *model.Item {
	return &model.Item{
		Name:       binPacman,
		Category:   model.CatPacman,
		Status:     model.StatusUnverified,
		CurrentVer: "checkupdates failed",
		Error:      errCause(err),
	}
}

func isNonePending(err error, out []byte) bool {
	if err == nil || len(out) != 0 {
		return false
	}
	if isExitCode(err, 2) {
		return true
	}
	msg := err.Error()
	return msg == "exit status 2" || strings.HasPrefix(msg, "exit status 2 ")
}

func isMissingBinary(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, exec.ErrNotFound) {
		return true
	}
	var pe *exec.Error
	if errors.As(err, &pe) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "executable file not found")
}

func dedupePacmanItems(items []*model.Item) []*model.Item {
	seen := make(map[string]struct{}, len(items))
	out := items[:0]
	for _, it := range items {
		if _, dup := seen[it.Name]; dup {
			continue
		}
		seen[it.Name] = struct{}{}
		out = append(out, it)
	}
	return out
}

func (s *PacmanSource) scanPacman(ctx context.Context) ([]*model.Item, error) {
	out, err := execCommand(ctx, binPacman, "-Qu")
	if err != nil {
		return []*model.Item{errItem(binPacman, model.CatPacman, err)}, nil
	}
	return okOrOutdated(binPacman, model.CatPacman, parsePacmanArrowLines(string(out), false)), nil
}

// parsePacmanArrowLines parses "name 1.0 -> 2.0" or "repo/name 1.0 -> 2.0" lines.
func parsePacmanArrowLines(output string, stripRepo bool) []*model.Item {
	var items []*model.Item
	for _, line := range strings.Split(strings.TrimSpace(output), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || !strings.Contains(line, "->") {
			continue
		}
		if it := parsePacmanArrowLine(line, stripRepo); it != nil {
			items = append(items, it)
		}
	}
	return items
}

func parsePacmanArrowLine(line string, stripRepo bool) *model.Item {
	parts := strings.Split(line, " -> ")
	if len(parts) < 2 {
		return nil
	}
	left := strings.Fields(parts[0])
	if len(left) < 1 {
		return nil
	}
	name := left[0]
	if stripRepo {
		if idx := strings.Index(name, "/"); idx >= 0 {
			name = name[idx+1:]
		}
	}
	cur := ""
	if len(left) >= 2 {
		cur = left[1]
	}
	return &model.Item{
		Name:         name,
		Category:     model.CatPacman,
		CurrentVer:   cur,
		AvailableVer: strings.TrimSpace(parts[1]),
		Status:       model.StatusOutdated,
	}
}
