package scanner

import (
	"context"
	"slices"
	"strings"

	"github.com/lgldsilva/updash/internal/model"
)

// AptSource scans Debian/Ubuntu packages via apt.
type AptSource struct{}

func (s *AptSource) Category() model.Category { return model.CatApt }
func (s *AptSource) Label() string            { return binApt }
func (s *AptSource) Icon() string             { return "🐧" }

func (s *AptSource) Scan(ctx context.Context, plat model.PlatformInfo) ([]*model.Item, error) {
	// Fast scan only — apt-get update is slow and may block on sudo.
	// Package lists are refreshed during apt upgrade, not here.
	out, err := execCommand(ctx, binApt, cmdList, "--upgradable", "-q")
	if err != nil {
		return []*model.Item{
			{Name: binApt, Category: model.CatApt, Status: model.StatusError, CurrentVer: "error"},
		}, nil
	}

	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) <= 1 { // first line is "Listing..."
		return []*model.Item{
			{Name: binApt, Category: model.CatApt, Status: model.StatusOK, CurrentVer: statusUpToDate},
		}, nil
	}

	var items []*model.Item
	for _, line := range lines[1:] {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		// Format: "pkg_name/stable 1.2.3 amd64 [upgradable from: 1.2.2]"
		parts := strings.Fields(line)
		if len(parts) < 2 {
			continue
		}
		name := parts[0]
		if idx := strings.Index(name, "/"); idx >= 0 {
			name = name[:idx]
		}
		avail := parts[1]
		cur := ""
		if idx := strings.Index(line, "from:"); idx >= 0 {
			rest := line[idx+5:]
			rest = strings.TrimSpace(rest)
			rest = strings.TrimSuffix(rest, "]")
			cur = rest
		}

		items = append(items, &model.Item{
			Name:         name,
			Category:     model.CatApt,
			CurrentVer:   cur,
			AvailableVer: avail,
			Status:       model.StatusOutdated,
		})
	}

	if len(items) == 0 {
		items = append(items, &model.Item{
			Name: binApt, Category: model.CatApt, Status: model.StatusOK, CurrentVer: statusUpToDate,
		})
	}
	markAptHolds(ctx, items)

	return items, nil
}

// markAptHolds holds the packages the user already froze with `apt-mark hold`.
// `apt list --upgradable` still lists them, and naming a single one makes
// apt-get refuse the whole `install -y` batch. When the holds cannot be read
// the rows stay outdated: apt-get itself still refuses to change them.
func markAptHolds(ctx context.Context, items []*model.Item) {
	if !hasStatus(items, model.StatusOutdated) {
		return
	}
	out, err := execCommand(ctx, "apt-mark", "showhold")
	if err != nil {
		return
	}
	held := ParseAptHolds(string(out))
	for _, it := range items {
		if it.Status == model.StatusOutdated && slices.Contains(held, it.Name) {
			markHeld(it, "apt-mark hold")
		}
	}
}

// ParseAptHolds returns the package names of `apt-mark showhold`. A foreign
// architecture is printed as "name:arch"; multi-arch siblings move in
// lockstep, so a hold on one holds the name.
func ParseAptHolds(output string) []string {
	held := strings.Fields(output)
	for i, id := range held {
		held[i], _, _ = strings.Cut(id, ":")
	}
	return held
}
