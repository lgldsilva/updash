package retention

import (
	"os"
	"path/filepath"
	"testing"
)

// Git exports GIT_DIR to hooks, and this suite runs from a pre-push hook. A
// fixture that inherits it writes into the repository being pushed instead of
// its temporary directory. The decoy stands in for that repository.
func TestGitFixtureIgnoresInheritedGitDir(t *testing.T) {
	withRealGit(t)
	decoy := t.TempDir()
	gitIn(t, decoy, "init", "-q")
	config := filepath.Join(decoy, ".git", "config")
	before, err := os.ReadFile(config)
	if err != nil {
		t.Fatal(err)
	}

	t.Setenv("GIT_DIR", filepath.Join(decoy, ".git"))
	t.Setenv("GIT_INDEX_FILE", filepath.Join(decoy, ".git", "index"))
	fixture := t.TempDir()
	gitIn(t, fixture, "init", "-q")
	gitIn(t, fixture, "config", "core.fsmonitor", "decoy-probe")

	after, err := os.ReadFile(config)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Errorf("fixture wrote into the inherited repository:\n%s", after)
	}
	if _, err := os.Stat(filepath.Join(fixture, ".git")); err != nil {
		t.Errorf("fixture repository was not created: %v", err)
	}
}
