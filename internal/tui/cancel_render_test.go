package tui

import (
	"context"
	"strings"
	"testing"
)

// The running item can take minutes. The screen, not only State, must say the
// keypress was received and that a second q will force the exit.
func TestCancelDuringCleanupIsVisibleOnScreen(t *testing.T) {
	cases := map[string]struct {
		press func(*State)
		want  string
	}{
		"esc": {(*State).cancelCleanup, "Cancelling… waiting for the running step"},
		"q":   {(*State).RequestQuitAfterCleanup, "press q again to force quit"},
	}
	for name, tc := range cases {
		s := NewWithVersion("", "")
		s.Width, s.Height = 58, 14
		s.Ctx, s.Cancel = context.WithCancel(context.Background())
		s.Cleaning, s.CleanTotal, s.OperationLabel = true, 2, "apt-cache"
		tc.press(s)
		if out := s.Render(); !strings.Contains(out, tc.want) {
			t.Errorf("%s: screen does not show %q:\n%s", name, tc.want, out)
		}
	}
}
