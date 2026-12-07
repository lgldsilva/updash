package upgrade

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// clearNoticeEnv makes an unsuppressed case hermetic: a shell that exports
// UPDASH_SKIP_AUTO_UPGRADE=1 or UPDASH_JUST_UPGRADED=1 must not silence the
// notice under test (same convention as TestShouldAutoUpgradeVariants).
func clearNoticeEnv(t *testing.T) {
	t.Helper()
	t.Setenv(envSkipAutoUpgrade, "")
	t.Setenv(envJustUpgraded, "")
}

// stubResolver replaces the package resolver seam for one test and restores
// the previous value afterwards. It returns a counter of resolver invocations.
func stubResolver(t *testing.T, fn func(context.Context, Config, string) (string, bool, error)) *callCounter {
	t.Helper()
	prev := resolveLatestRelease
	resolveLatestRelease = fn
	t.Cleanup(func() { resolveLatestRelease = prev })
	return &callCounter{}
}

// callCounter is an atomic counter so resolver stubs can prove they were
// (or were never) invoked.
type callCounter struct {
	calls atomic.Int32
}

func (c *callCounter) add() { c.calls.Add(1) }

func (c *callCounter) value() int32 { return c.calls.Load() }

// ── Decision matrix ───────────────────────────────────────────────────────

// TestReleaseNoticeDecisionMatrix walks the ten modes of
// ModeSkipsStartupUpgrade against every suppressor. A suppressed notice must
// return nil before the resolver is ever invoked (no network call); the four
// headless modes with no suppressor must start the check and print the line.
func TestReleaseNoticeDecisionMatrix(t *testing.T) {
	modes := []struct {
		name   string
		notice bool
	}{
		{"version", false},
		{"help", false},
		{"upgrade", false},
		{"check-upgrade", false},
		{"update-self", false},
		{"env-defaults", false},
		{"check", true},
		{"update", true},
		{"clean", true},
		{"all", true},
	}
	suppressors := []struct {
		name  string
		json  bool
		skip  bool
		envKV [2]string
	}{
		{"none", false, false, [2]string{"", ""}},
		{"--json", true, false, [2]string{"", ""}},
		{"--skip-auto-upgrade", false, true, [2]string{"", ""}},
		{"UPDASH_SKIP_AUTO_UPGRADE=1", false, false, [2]string{envSkipAutoUpgrade, "1"}},
		{"UPDASH_JUST_UPGRADED=1", false, false, [2]string{envJustUpgraded, "1"}},
	}

	for _, m := range modes {
		for _, s := range suppressors {
			t.Run(m.name+"/"+s.name, func(t *testing.T) {
				runDecisionCase(t, m.name, m.notice, s.name, s.json, s.skip, s.envKV)
			})
		}
	}
}

// runDecisionCase drives one (mode, suppressor) combination: the notice must
// start exactly when the mode prints one and the "none" suppressor applies,
// and a suppressed notice must never invoke the resolver.
func runDecisionCase(t *testing.T, mode string, noticeWanted bool, suppressor string, jsonMode, skip bool, envKV [2]string) {
	t.Helper()
	if envKV[0] != "" {
		t.Setenv(envKV[0], envKV[1])
	} else {
		clearNoticeEnv(t)
	}
	var callsPtr *callCounter
	callsPtr = stubResolver(t, func(context.Context, Config, string) (string, bool, error) {
		callsPtr.add()
		return "v0.19.2", true, nil
	})
	n := StartReleaseNotice(context.Background(), mode, jsonMode, skip, "0.0.1")

	startWanted := noticeWanted && suppressor == "none"
	if startWanted != (n != nil) {
		t.Fatalf("mode %s suppressor %s: started = %v, want %v", mode, suppressor, n != nil, startWanted)
	}
	if n == nil {
		if got := callsPtr.value(); got != 0 {
			t.Fatalf("mode %s suppressor %s: resolver invoked %d time(s) despite suppression", mode, suppressor, got)
		}
		return
	}
	var buf bytes.Buffer
	n.Finish(&buf)
	if want := "updash 0.0.1 → v0.19.2 available — run `updash upgrade`\n"; buf.String() != want {
		t.Fatalf("mode %s: line = %q, want %q", mode, buf.String(), want)
	}
	if got := callsPtr.value(); got != 1 {
		t.Fatalf("mode %s: resolver invoked %d time(s), want 1", mode, got)
	}
}

// ── Formatting ────────────────────────────────────────────────────────────

func TestReleaseNoticeLine(t *testing.T) {
	line, ok := releaseNoticeLine("0.0.1", "v0.19.2")
	if !ok {
		t.Fatal("v0.19.2 must pass the tag guard")
	}
	want := "updash 0.0.1 → v0.19.2 available — run `updash upgrade`"
	if line != want {
		t.Fatalf("line = %q, want %q", line, want)
	}
}

func TestFinishSilent(t *testing.T) {
	cases := []struct {
		name    string
		latest  string
		avail   bool
		err     error
		current string
	}{
		{"not available", "v0.19.2", false, nil, "0.0.1"},
		{"resolver error", "", false, errors.New("boom"), "0.0.1"},
		{"unsafe tag", "v0.19.2 extra", true, nil, "0.0.1"},
		{"empty tag", "", true, nil, "0.0.1"},
	}
	for _, tc := range cases {
		clearNoticeEnv(t)
		stubResolver(t, func(context.Context, Config, string) (string, bool, error) {
			return tc.latest, tc.avail, tc.err
		})
		n := StartReleaseNotice(context.Background(), "check", false, false, tc.current)
		if n == nil {
			t.Fatalf("%s: notice unexpectedly suppressed", tc.name)
		}
		var buf bytes.Buffer
		n.Finish(&buf)
		if buf.Len() != 0 {
			t.Fatalf("%s: stderr = %q, want silence", tc.name, buf.String())
		}
	}
}

// TestFinishNil is a no-op guard: the suppressed case must be safe to finish.
func TestFinishNil(t *testing.T) {
	var n *ReleaseNotice
	n.Finish(io.Discard) // must not panic
}

// ── Abandonment ───────────────────────────────────────────────────────────

// TestFinishAbandonsStalledCheck: a resolver that never answers must not hold
// the run — Finish returns within ~1 s, the resolver's context is cancelled
// and its goroutine exits.
func TestFinishAbandonsStalledCheck(t *testing.T) {
	clearNoticeEnv(t)
	started := make(chan struct{})
	released := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	stubResolver(t, func(ctx context.Context, _ Config, _ string) (string, bool, error) {
		defer wg.Done()
		close(started)
		<-ctx.Done()
		close(released)
		return "", false, ctx.Err()
	})

	n := StartReleaseNotice(context.Background(), "check", false, false, "0.0.1")
	if n == nil {
		t.Fatal("notice unexpectedly suppressed")
	}
	<-started // the check is in flight

	begin := time.Now()
	n.Finish(io.Discard)
	if elapsed := time.Since(begin); elapsed > 1500*time.Millisecond {
		t.Fatalf("Finish blocked %v, want ≤ ~1s", elapsed)
	}

	// The deferred cancel must unblock the goroutine.
	select {
	case <-released:
	case <-time.After(2 * time.Second):
		t.Fatal("stalled resolver goroutine did not observe cancellation")
	}
	wg.Wait() // -race verifies the goroutine really exited
}

// ── Real Check wiring and the isNewer path (hermetic httptest server) ──────

// noticeAPIServer returns an httptest server answering /releases/latest with
// the given tag, and points UPDASH_UPDATE_API at it.
func noticeAPIServer(t *testing.T, tag string) {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/releases/latest", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"tag_name":"` + tag + `"}`))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	t.Setenv("UPDASH_UPDATE_API", srv.URL)
	stubResolver(t, Check) // the real resolver, against the local server
}

// TestFinishPrintsExactLineThroughRealCheck pins the full wiring —
// StartReleaseNotice → real Check → isNewer → tag guard → Finish — that the
// live smoke exercises: a parseable, older current version against an API
// answering with a higher tag prints exactly one line.
func TestFinishPrintsExactLineThroughRealCheck(t *testing.T) {
	clearNoticeEnv(t)
	noticeAPIServer(t, "v9.9.9")

	n := StartReleaseNotice(context.Background(), "check", false, false, "0.0.1")
	if n == nil {
		t.Fatal("notice unexpectedly suppressed")
	}
	var buf bytes.Buffer
	n.Finish(&buf)
	want := "updash 0.0.1 → v9.9.9 available — run `updash upgrade`\n"
	if buf.String() != want {
		t.Fatalf("stderr = %q, want %q", buf.String(), want)
	}
}

// TestFinishDevBuildNeverNotices: Check's isNewer returns false for an
// unparseable current version, so a dev build gets no notice even when the
// API answers with a higher tag.
func TestFinishDevBuildNeverNotices(t *testing.T) {
	clearNoticeEnv(t)
	noticeAPIServer(t, "v9.9.9")

	for _, current := range []string{"dev", ""} {
		n := StartReleaseNotice(context.Background(), "check", false, false, current)
		if n == nil {
			t.Fatalf("current %q: notice unexpectedly suppressed", current)
		}
		var buf bytes.Buffer
		n.Finish(&buf)
		if buf.Len() != 0 {
			t.Fatalf("current %q: stderr = %q, want silence", current, buf.String())
		}
	}
}

// TestFinishCurrentVsLatest pins the isNewer semantics for git-describe style
// current versions: parseTag keeps only the numeric base, so the dirty
// describe is silent only when that base is newer than the latest release.
func TestFinishCurrentVsLatest(t *testing.T) {
	clearNoticeEnv(t)
	noticeAPIServer(t, "v0.19.2")

	cases := []struct {
		current string
		want    string // exact stderr; empty = silence
	}{
		// Base 1.2.3 is above the latest release: never a (downgrade) notice.
		{"1.2.3-5-gabc", ""},
		// Base 0.19.0 is below v0.19.2: the describe parses, so the notice prints.
		{"0.19.0-3-gabc", "updash 0.19.0-3-gabc → v0.19.2 available — run `updash upgrade`\n"},
	}
	for _, tc := range cases {
		n := StartReleaseNotice(context.Background(), "check", false, false, tc.current)
		if n == nil {
			t.Fatalf("current %q: notice unexpectedly suppressed", tc.current)
		}
		var buf bytes.Buffer
		n.Finish(&buf)
		if buf.String() != tc.want {
			t.Fatalf("current %q: stderr = %q, want %q", tc.current, buf.String(), tc.want)
		}
	}
}
