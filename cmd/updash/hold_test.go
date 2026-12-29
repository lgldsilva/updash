package main

import (
	"context"
	"testing"

	"github.com/lgldsilva/updash/internal/cli"
	"github.com/lgldsilva/updash/internal/upgrade"
)

func TestInvalidHoldIsRejectedBeforeTheTUI(t *testing.T) {
	t.Setenv("UPDASH_HOLD", "nvidia-[")
	for _, mode := range []string{"tui", "env-defaults"} {
		if code := runModeDispatch(context.Background(), mode, cli.Config{}, upgrade.StartupResult{}); code != 2 {
			t.Errorf("%s: exit %d, want 2", mode, code)
		}
	}
}
