package tui

import (
	"context"
	"slices"
	"testing"
	"testing/quick"

	"github.com/lgldsilva/updash/internal/model"
	"github.com/lgldsilva/updash/internal/scanner"
)

func TestRetryCleanupSelection(t *testing.T) {
	for _, tc := range []struct {
		name           string
		paths, details []string
		keep           bool
	}{
		{"path replaced", []string{"/a", "/c"}, []string{"one", "two"}, false},
		{"detail replaced", []string{"/a", "/b"}, []string{"one", "three"}, false},
		{"paths removed", nil, []string{"one", "two"}, false},
		{"duplicate hides missing detail", []string{"/a", "/b"}, []string{"one", "one"}, false},
		{"reordered", []string{"/b", "/a"}, []string{"two", "one"}, true},
		{"repeated target", []string{"/a", "/a", "/b"}, []string{"one", "two"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, fresh := retryCleanup(t, tc.paths, tc.details)
			if s.CleanItems[0].Items[0] != fresh || s.CurrentItems()[s.Cursor] != fresh {
				t.Fatal("re-check did not replace and focus the cleanup row")
			}
			if fresh.Selected != tc.keep {
				t.Errorf("selected = %v, want %v", fresh.Selected, tc.keep)
			}
			if dropped := logContains(s, "container-logs deselected after re-check: cleanup targets changed"); dropped == tc.keep {
				t.Errorf("unexpected selection log: %+v", s.Logs)
			}
			s.HandleAction(s.HandleKey("C"))
			if s.ShowConfirm != tc.keep || (len(s.PendingCleanItems) > 0) != tc.keep {
				t.Errorf("cleanup confirmation does not match the approved targets: %v", s.PendingCleanItems)
			}
		})
	}
}

func retryCleanup(t *testing.T, paths, details []string) (*State, *model.Item) {
	t.Helper()
	src := &scanner.HomelabCleanSource{}
	item := &model.Item{Name: "container-logs", Category: src.Category(), Status: model.StatusCleanCandidate,
		Paths: []string{"/a", "/b"}, Details: []string{"one", "two"}}
	fresh := item.Clone()
	fresh.Paths, fresh.Details = paths, details
	overrideSeams(t, func(mock *Seams) {
		mock.EnabledSources = func(model.PlatformInfo, bool) []scanner.Source { return []scanner.Source{src} }
		mock.ScanSource = func(context.Context, scanner.Source, model.PlatformInfo) *model.SourceSummary {
			return &model.SourceSummary{Category: src.Category(), Label: src.Label(), Items: []*model.Item{fresh}}
		}
	})
	s := NewWithVersion("", "")
	s.ActiveTab = model.TabCleanup
	s.CleanItems = []*model.SourceSummary{{Category: src.Category(), Label: src.Label(), Items: []*model.Item{
		item, {Name: "other", Status: model.StatusUnverified},
	}}}
	s.HandleAction(s.HandleKey(" "))
	if !item.Selected {
		t.Fatal("expected a selected cleanup candidate before F5")
	}
	retryAndWait(t, s)
	return s, fresh
}

func TestSameTargetSet(t *testing.T) {
	if !sameTargetSet(nil, []string{}) || sameTargetSet(nil, []string{"added"}) {
		t.Fatal("an empty target list must match only another empty list")
	}
	check := func(values []string, extra string) bool {
		reversed := slices.Clone(values)
		slices.Reverse(reversed)
		withExtra := append(slices.Clone(reversed), extra)
		return sameTargetSet(values, reversed) &&
			sameTargetSet(values, withExtra) == slices.Contains(values, extra) &&
			sameTargetSet(withExtra, values) == slices.Contains(values, extra)
	}
	if err := quick.Check(check, nil); err != nil {
		t.Fatal(err)
	}
}
