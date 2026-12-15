package cli

import (
	"strings"
	"testing"
)

// Precedence is 2 > 1 > 0: an inconclusive (skipped) problem must win over
// operational failures, while the failure message is kept.
func TestCleanResultErr_SkippedWinsOverFailures(t *testing.T) {
	err := cleanResultErr(2, 1)
	if got := ExitCode(err); got != 2 {
		t.Fatalf("ExitCode = %d, want 2 (err %v)", got, err)
	}
	if !strings.Contains(err.Error(), "2 clean(s) failed") {
		t.Fatalf("failure message lost: %v", err)
	}
}

func TestCleanResultErr_FailuresAloneExit1(t *testing.T) {
	err := cleanResultErr(2, 0)
	if got := ExitCode(err); got != 1 {
		t.Fatalf("ExitCode = %d, want 1 (err %v)", got, err)
	}
	if !strings.Contains(err.Error(), "2 clean(s) failed") {
		t.Fatalf("failure message lost: %v", err)
	}
}

func TestUpdateOutcomeErr_SkippedWinsOverFailures(t *testing.T) {
	err := updateOutcomeErr(Config{}, verifyStats{failed: 1}, 1)
	if got := ExitCode(err); got != 2 {
		t.Fatalf("ExitCode = %d, want 2 (err %v)", got, err)
	}
	if !strings.Contains(err.Error(), "1 update(s) failed") {
		t.Fatalf("failure message lost: %v", err)
	}
}

func TestUpdateOutcomeErr_SkippedWinsOverStrictRemaining(t *testing.T) {
	err := updateOutcomeErr(Config{Strict: true}, verifyStats{remaining: 1}, 2)
	if got := ExitCode(err); got != 2 {
		t.Fatalf("ExitCode = %d, want 2 (err %v)", got, err)
	}
	if !strings.Contains(err.Error(), "1 item(s) still outdated") {
		t.Fatalf("strict message lost: %v", err)
	}
}

func TestUpdateOutcomeErr_FailuresAloneExit1(t *testing.T) {
	err := updateOutcomeErr(Config{}, verifyStats{failed: 1}, 0)
	if got := ExitCode(err); got != 1 {
		t.Fatalf("ExitCode = %d, want 1 (err %v)", got, err)
	}
}
