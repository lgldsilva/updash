package main

import (
	"os"
	"testing"

	"github.com/lgldsilva/updash/internal/tui"
)

// TestMain makes every cleaner, scanner, updater and sudo seam panic when a
// test reaches it unmocked; no test in this package may touch the host.
func TestMain(m *testing.M) {
	tui.SetSeams(tui.UnmockedSeams())
	os.Exit(m.Run())
}
