package retention

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"testing"
)

// TestMain replaces the git seam with a strict mock: an unmocked git call
// fails with exec.ErrNotFound, so no unit test runs git on the host. Tests
// that need real git opt in with withRealGit(t) and fully controlled fixtures.
func TestMain(m *testing.M) {
	GitCommand = func(_ context.Context, dir string, args ...string) ([]byte, error) {
		return nil, fmt.Errorf("unmocked git in %s %v: %w", dir, args, exec.ErrNotFound)
	}
	os.Exit(m.Run())
}
