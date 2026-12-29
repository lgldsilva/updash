package tui

import (
	"os"
	"testing"

	"github.com/lgldsilva/updash/internal/cleaner"
	"github.com/lgldsilva/updash/internal/model"
)

// TestMain makes every side effect unmocked: a test that reaches a cleaner,
// scanner, updater or sudo call panics instead of touching the host.
func TestMain(m *testing.M) {
	_ = os.Unsetenv("UPDASH_HOLD") // the host may hold packages; tests set their own
	seams = UnmockedSeams()
	os.Exit(m.Run())
}

// TestUnmockedSeamsPanic pins the guard itself: if an unmocked seam quietly
// returned, every hermetic test above would stop being hermetic.
func TestUnmockedSeamsPanic(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("unmocked CleanItem seam must panic")
		}
	}()
	seams.CleanItem(t.Context(), &model.Item{Name: "pkg"}, cleaner.Options{})
}
