package retention

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// TestRemovePathsContext_cancelledBeforeFirstPath is the D4 regression: the
// old RemovePaths had no context, so a cancelled clean still deleted all.
func TestRemovePathsContext_cancelledBeforeFirstPath(t *testing.T) {
	dir := t.TempDir()
	a := filepath.Join(dir, "a")
	b := filepath.Join(dir, "b")
	for _, p := range []string{a, b} {
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	freed, errs := RemovePathsContext(ctx, []string{a, b})
	for _, p := range []string{a, b} {
		if _, err := os.Lstat(p); err != nil {
			t.Fatalf("%s removed after cancellation: %v", p, err)
		}
	}
	if freed != 0 || len(errs) == 0 {
		t.Fatalf("freed=%d errs=%v: cancellation must be reported", freed, errs)
	}
}

func TestRemovePathsContext_completesWhenNotCancelled(t *testing.T) {
	dir := t.TempDir()
	a := filepath.Join(dir, "a")
	if err := os.WriteFile(a, []byte("abcd"), 0o600); err != nil {
		t.Fatal(err)
	}
	freed, errs := RemovePathsContext(context.Background(), []string{a})
	if len(errs) != 0 || freed != 4 {
		t.Fatalf("freed=%d errs=%v", freed, errs)
	}
	if _, err := os.Lstat(a); !os.IsNotExist(err) {
		t.Fatalf("file should be gone: %v", err)
	}
}

func TestDirSizeCountsRegularFiles(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "sub"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "a"), []byte("12345"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "sub", "b"), []byte("678"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := DirSize(dir); got != 8 {
		t.Fatalf("DirSize=%d want 8", got)
	}
}
