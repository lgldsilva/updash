package cleaner

import (
	"reflect"
	"testing"
)

func TestPacmanCleanCmdForItem(t *testing.T) {
	cases := []struct {
		name string
		want []string
	}{
		{"pacman-cache", []string{"paccache", "-rk2"}},
		{"yay-cache", []string{"yay", "-Sc", "--aur", "--noconfirm"}},
		{"brew-cache", nil},
	}
	for _, tc := range cases {
		got := pacmanCleanCmdForItem(tc.name)
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestPacmanCleanCmdForItem_OrphansAreNotPaccache(t *testing.T) {
	// pacman-orphans removes approved names (packages.go). The cache command
	// must never answer for it, or the orphans would never be removed.
	if got := pacmanCleanCmdForItem("pacman-orphans"); got != nil {
		t.Fatalf("orphans must not route to a cache command, got %v", got)
	}
}

func TestPacmanCleanNeedsRoot(t *testing.T) {
	if pacmanCleanNeedsRoot("yay-cache") {
		t.Fatal("yay-cache is user-owned and must not be elevated")
	}
	if !pacmanCleanNeedsRoot("pacman-cache") {
		t.Fatal("pacman-cache needs root")
	}
	if !pacmanCleanNeedsRoot("pacman-orphans") {
		t.Fatal("pacman-orphans needs root")
	}
}
