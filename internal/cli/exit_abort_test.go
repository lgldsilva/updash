package cli

import "testing"

// Exit 2 is only the precedence of the process status. It must not turn a
// failed update into a "partial" one, which would let --all go on to clean.
func TestFailedUpdateWithSkipsStillAbortsRunAll(t *testing.T) {
	cases := map[string]error{
		"update failed":         updateOutcomeErr(Config{}, verifyStats{failed: 1}, 1),
		"strict still outdated": updateOutcomeErr(Config{Strict: true}, verifyStats{remaining: 1}, 1),
	}
	for name, err := range cases {
		if ExitCode(err) != 2 {
			t.Errorf("%s: exit=%d, want 2", name, ExitCode(err))
		}
		if !isFatalErr(err) {
			t.Errorf("%s: --all would run cleanup after it (err %v)", name, err)
		}
	}
}

func TestSkippedOnlyUpdateStillContinuesRunAll(t *testing.T) {
	err := updateOutcomeErr(Config{}, verifyStats{}, 1)
	if ExitCode(err) != 2 || isFatalErr(err) {
		t.Fatalf("skips alone must be exit 2 and not abort --all: exit=%d fatal=%v", ExitCode(err), isFatalErr(err))
	}
}
