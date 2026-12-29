package scanner

import (
	"context"
	"slices"
	"strings"

	"github.com/lgldsilva/updash/internal/model"
)

// SnapSource scans Snap packages.
type SnapSource struct{}

func (s *SnapSource) Category() model.Category { return model.CatSnap }
func (s *SnapSource) Label() string            { return "Snap" }
func (s *SnapSource) Icon() string             { return "📦" }

func (s *SnapSource) Scan(ctx context.Context, plat model.PlatformInfo) ([]*model.Item, error) {
	// snap refresh --list shows available updates
	out, err := execCommand(ctx, binSnap, "refresh", "--list")
	if err != nil {
		return []*model.Item{
			{Name: binSnap, Category: model.CatSnap, Status: model.StatusError, CurrentVer: "error"},
		}, nil
	}

	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) <= 1 {
		return []*model.Item{
			{Name: binSnap, Category: model.CatSnap, Status: model.StatusOK, CurrentVer: statusUpToDate},
		}, nil
	}

	var items []*model.Item
	header := true
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" || header {
			header = false
			continue
		}
		// Format: "Name    Version   Rev   Tracking  Publisher  Notes"
		// Just extract the name and version
		fields := strings.Fields(line)
		if len(fields) >= 4 {
			name := fields[0]
			// The second field is the new version, but we don't have "current" easily
			items = append(items, &model.Item{
				Name:         name,
				Category:     model.CatSnap,
				CurrentVer:   "?",
				AvailableVer: fields[1],
				Status:       model.StatusOutdated,
			})
		}
	}

	if len(items) == 0 {
		items = append(items, &model.Item{
			Name: binSnap, Category: model.CatSnap, Status: model.StatusOK, CurrentVer: statusUpToDate,
		})
	}
	markSnapHolds(ctx, items)

	return items, nil
}

// markSnapHolds holds the snaps frozen with `snap refresh --hold`. A plain
// `snap refresh` skips them, but naming one overrides its hold, so the
// scanner has to know about them before any command names snaps.
func markSnapHolds(ctx context.Context, items []*model.Item) {
	if !hasStatus(items, model.StatusOutdated) {
		return
	}
	out, err := execCommand(ctx, binSnap, cmdList)
	if err != nil {
		return
	}
	held := ParseSnapHeld(string(out))
	for _, it := range items {
		if it.Status == model.StatusOutdated && held[it.Name] {
			markHeld(it, "snap refresh --hold")
		}
	}
}

// ParseSnapHeld reads the Notes column (the last one) of `snap list`.
func ParseSnapHeld(output string) map[string]bool {
	held := make(map[string]bool)
	for _, line := range strings.Split(output, scannerNL) {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		if slices.Contains(strings.Split(fields[len(fields)-1], ","), "held") {
			held[fields[0]] = true
		}
	}
	return held
}
