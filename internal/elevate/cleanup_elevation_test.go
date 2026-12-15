package elevate

import (
	"testing"

	"github.com/lgldsilva/updash/internal/model"
)

// C6: every cleanup that runs privileged commands asks for elevation up front.
// yay runs as the user and must not.
func TestItemNeedsElevation_PackageAndSystemCleanups(t *testing.T) {
	cases := []struct {
		name string
		want bool
	}{
		{"apt-cache", true},
		{"apt-autoremove", true},
		{"snap-retain", true},
		{"pacman-cache", true},
		{"pacman-orphans", true},
		{"yay-cache", false},
		{"brew-cache", false},
	}
	for _, tc := range cases {
		item := &model.Item{Category: model.CatCache, Name: tc.name}
		if got := ItemNeedsElevation(item); got != tc.want {
			t.Errorf("ItemNeedsElevation(%q) = %v, want %v", tc.name, got, tc.want)
		}
	}
}
