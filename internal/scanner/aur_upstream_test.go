package scanner

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/lgldsilva/updash/internal/model"
)

// withAURHead swaps the aurHTTPHead seam for a canned responder and counts
// calls behind a mutex (the probes run concurrently under probeBounded, and
// the suite runs under -race). Tests touching the seam vars never run in
// parallel.
func withAURHead(t *testing.T, fn func(ctx context.Context, rawURL string) (string, int, error)) *int {
	t.Helper()
	var mu sync.Mutex
	calls := 0
	orig := aurHTTPHead
	aurHTTPHead = func(ctx context.Context, rawURL string) (string, int, error) {
		mu.Lock()
		calls++
		mu.Unlock()
		return fn(ctx, rawURL)
	}
	t.Cleanup(func() { aurHTTPHead = orig })
	return &calls
}

func headCalls(calls *int) int {
	if calls == nil {
		return 0
	}
	return *calls
}

func upstreamFixture(n int) ([]aurInfoResult, map[string]string) {
	results := make([]aurInfoResult, 0, n)
	foreign := make(map[string]string, n)
	for i := 0; i < n; i++ {
		name := fmt.Sprintf("pkg%02d", i)
		results = append(results, aurInfoResult{Name: name, Version: "1.0-1", URL: "https://github.com/owner/repo"})
		foreign[name] = "1.0-1"
	}
	return results, foreign
}

// --- pure helpers ---

func TestGithubOwnerRepo_table(t *testing.T) {
	cases := []struct {
		rawURL      string
		owner, repo string
		ok          bool
	}{
		{"https://github.com/l0ng-ai/openidea", "l0ng-ai", "openidea", true},
		{"https://github.com/owner/repo.git", "owner", "repo", true},
		{"https://github.com/owner/repo/issues/1", "owner", "repo", true}, // deeper paths ignored
		{"https://github.com/owner/repo/", "owner", "repo", true},
		{"https://www.github.com/owner/repo", "", "", false},
		{"https://raw.githubusercontent.com/owner/repo", "", "", false},
		{"https://gitlab.com/owner/repo", "", "", false},
		{"https://antigravity.google/", "", "", false},
		{"", "", "", false},
		{"not a url", "", "", false},
		{"https://github.com/owner", "", "", false}, // one segment only
		{"https://github.com/o wner/repo", "", "", false},
		{"https://github.com/o;wner/repo", "", "", false},
		// Dots-only path segments must be rejected: a crafted URL such as
		// github.com/../other/repo would otherwise escape the host root.
		{"https://github.com/../other/repo", "", "", false},
		{"https://github.com/owner/..", "", "", false},
		{"https://github.com/./repo", "", "", false},
	}
	for _, tc := range cases {
		owner, repo, ok := githubOwnerRepo(tc.rawURL)
		if ok != tc.ok || owner != tc.owner || repo != tc.repo {
			t.Errorf("githubOwnerRepo(%q) = (%q, %q, %v), want (%q, %q, %v)",
				tc.rawURL, owner, repo, ok, tc.owner, tc.repo, tc.ok)
		}
	}
}

func TestReleaseTagFromURL_table(t *testing.T) {
	cases := []struct {
		rawURL string
		want   string
		ok     bool
	}{
		{"https://github.com/o/r/releases/tag/v0.1.58", "v0.1.58", true},
		{"https://github.com/o/r/releases/tag/0.19.2", "0.19.2", true},
		{"https://github.com/o/r/releases/tag/release-2%2E6", "release-2.6", true},
		{"https://github.com/o/r/releases/latest", "", false},
		{"https://github.com/o/r", "", false},
		{"https://github.com/o/r/releases/tag/", "", false},
		{"https://github.com/o/r/releases/tag/v1%000Ax", "", false}, // encoded control char
		{"https://github.com/o/r/releases/tag/a%2Fb", "", false},    // path separator in tag
		{"not a url", "", false},
	}
	for _, tc := range cases {
		got, ok := releaseTagFromURL(tc.rawURL)
		if ok != tc.ok || got != tc.want {
			t.Errorf("releaseTagFromURL(%q) = (%q, %v), want (%q, %v)", tc.rawURL, got, ok, tc.want, tc.ok)
		}
	}
}

func TestGithubReleasesURL_baseDefaultAndOverride(t *testing.T) {
	t.Setenv(envGitHubBase, "")
	if got, want := githubReleasesURL("owner", "repo"), "https://github.com/owner/repo/releases/latest"; got != want {
		t.Fatalf("wrong default releases URL: %q, want %q", got, want)
	}
	t.Setenv(envGitHubBase, "http://127.0.0.1:8080")
	if got, want := githubReleasesURL("owner", "repo"), "http://127.0.0.1:8080/owner/repo/releases/latest"; got != want {
		t.Fatalf("wrong overridden releases URL: %q, want %q", got, want)
	}
}

func TestAURUpstreamEnabled_env(t *testing.T) {
	cases := []struct {
		val  string
		want bool
	}{
		{"", true}, // default on
		{"1", true},
		{"anything", true},
		{"0", false},
		{"off", false},
		{"false", false},
		{"no", false},
	}
	for _, tc := range cases {
		t.Setenv(envAURUpstream, tc.val)
		if got := aurUpstreamEnabled(); got != tc.want {
			t.Errorf("aurUpstreamEnabled(%q) = %v, want %v", tc.val, got, tc.want)
		}
	}
}

// --- classifyNetworkDown: only connect/DNS/TLS errors arm fast-fail ---

func TestClassifyNetworkDown(t *testing.T) {
	down := []error{
		&net.OpError{Op: "dial", Err: errors.New("connection refused")},
		errors.New("dial tcp: lookup github.com: no such host"),
		errors.New("Get \"https://github.com/x\": dial tcp 1.2.3.4:443: connect: connection refused"),
		errors.New("tls: failed to verify certificate"),
		errors.New("x509: certificate signed by unknown authority"),
		// Typed cases: errors.As must see through the wrapper chains the real
		// client produces (url.Error, net.OpError, tls wrap).
		&net.DNSError{Err: "no such host", Name: "github.com"},
		&url.Error{Op: "Head", URL: "https://github.com/x", Err: &net.OpError{Op: "dial", Err: errors.New("connection refused")}},
		&url.Error{Op: "Head", URL: "https://github.com/x", Err: &net.DNSError{Err: "no such host", Name: "github.com"}},
		&url.Error{Op: "Head", URL: "https://github.com/x", Err: &tls.CertificateVerificationError{Err: x509.UnknownAuthorityError{}}},
		&tls.CertificateVerificationError{Err: x509.CertificateInvalidError{Reason: x509.Expired}},
		x509.CertificateInvalidError{Reason: x509.Expired},
		x509.HostnameError{Certificate: &x509.Certificate{DNSNames: []string{"example.com"}}, Host: "github.com"},
	}
	for _, err := range down {
		if !classifyNetworkDown(err) {
			t.Errorf("classifyNetworkDown(%v) = false, want true", err)
		}
	}
	notDown := []error{
		nil,
		context.DeadlineExceeded,
		context.Canceled,
		errors.New("HEAD https://github.com/x: context deadline exceeded (Client.Timeout exceeded while awaiting headers)"),
		errors.New("HEAD https://github.com/x: stopped after 3 redirects"),
		errors.New("no AUR http client installed"),
		// A non-dial OpError (read/write/reset) is not a connect failure: the
		// miss only costs extra probes inside the 6 s budget.
		&net.OpError{Op: "read", Err: errors.New("connection reset by peer")},
		&url.Error{Op: "Head", URL: "https://github.com/x", Err: errors.New("HEAD https://github.com/x: stopped after 3 redirects")},
	}
	for _, err := range notDown {
		if classifyNetworkDown(err) {
			t.Errorf("classifyNetworkDown(%v) = true, want false", err)
		}
	}
}

// --- fetchAURUpstream ---

func upstreamHappyHead(_ context.Context, rawURL string) (string, int, error) {
	// One hop: /releases/latest → /releases/tag/…, like the real redirect.
	if want := "https://github.com/owner/repo/releases/latest"; rawURL != want {
		return "", 0, fmt.Errorf("unexpected probe URL %q, want %q", rawURL, want)
	}
	return "https://github.com/owner/repo/releases/tag/v2.0.0", 200, nil
}

func TestFetchAURUpstream_happyPath(t *testing.T) {
	results, foreign := upstreamFixture(1)
	foreign["pkg00"] = "1.0-1" // installed <v-rel>
	withAURHead(t, upstreamHappyHead)

	items := fetchAURUpstream(context.Background(), results, foreign, nil)
	if len(items) != 1 {
		t.Fatalf("exactly one upstream row expected, got %+v", items)
	}
	it := items[0]
	if it.Name != "pkg00" || it.Category != model.CatPacman || it.Status != model.StatusInfo {
		t.Fatalf("wrong row header: %+v", it)
	}
	if it.CurrentVer != "1.0-1" {
		t.Fatalf("CurrentVer must be the installed version, got %q", it.CurrentVer)
	}
	want := "upstream v2.0.0 is ahead of installed 1.0 (AUR may lag; not fixable by -Syu)"
	if it.Log != want {
		t.Fatalf("wrong Log:\n got %q\nwant %q", it.Log, want)
	}
}

// Only upstream > installed produces a row.
func TestFetchAURUpstream_equalOrBehindNoRow(t *testing.T) {
	for _, tc := range []struct {
		installed, tag string
	}{
		{"2.0-1", "v2.0.0"}, // equal (missing components = 0)
		{"2.1-1", "v2.0.0"}, // installed ahead
	} {
		results, foreign := upstreamFixture(1)
		foreign["pkg00"] = tc.installed
		withAURHead(t, func(_ context.Context, _ string) (string, int, error) {
			return "https://github.com/owner/repo/releases/tag/" + tc.tag, 200, nil
		})
		if items := fetchAURUpstream(context.Background(), results, foreign, nil); len(items) != 0 {
			t.Fatalf("installed %q vs tag %q must produce no row, got %+v", tc.installed, tc.tag, items)
		}
	}
}

// Non-GitHub hosts are never probed.
func TestFetchAURUpstream_ignoresNonGithubURLs(t *testing.T) {
	results, foreign := upstreamFixture(1)
	results[0].URL = "https://antigravity.google/l0ng-ai/openidea"
	calls := withAURHead(t, upstreamHappyHead)

	if items := fetchAURUpstream(context.Background(), results, foreign, nil); len(items) != 0 {
		t.Fatalf("non-GitHub hosts must be ignored, got %+v", items)
	}
	if headCalls(calls) != 0 {
		t.Fatalf("no HEAD may be issued for a non-GitHub URL, got %d calls", headCalls(calls))
	}
}

// Names already rowed (flagged rows, outdated rows) are skipped before any
// request: one row per package.
func TestFetchAURUpstream_skipsTakenNames(t *testing.T) {
	results, foreign := upstreamFixture(2)
	calls := withAURHead(t, upstreamHappyHead)

	items := fetchAURUpstream(context.Background(), results, foreign, map[string]struct{}{"pkg00": {}})
	if len(items) != 1 || items[0].Name != "pkg01" {
		t.Fatalf("the taken name must be skipped, got %+v", items)
	}
	if headCalls(calls) != 1 {
		t.Fatalf("only the untaken package may be probed, got %d calls", headCalls(calls))
	}
}

// Silence on every failure: 404 (no releases), other statuses, redirect-cap
// errors, untrusted tags.
func TestFetchAURUpstream_silentOnFailures(t *testing.T) {
	cases := []struct {
		name string
		fn   func(ctx context.Context, rawURL string) (string, int, error)
	}{
		{"404 no releases", func(_ context.Context, _ string) (string, int, error) {
			return "", 404, nil
		}},
		{"500", func(_ context.Context, _ string) (string, int, error) {
			return "", 500, nil
		}},
		{"redirect cap exceeded", func(_ context.Context, _ string) (string, int, error) {
			return "", 0, errors.New("HEAD https://github.com/owner/repo/releases/latest: stopped after 3 redirects")
		}},
		{"final URL without /releases/tag/", func(_ context.Context, _ string) (string, int, error) {
			return "https://github.com/owner/repo/releases/latest", 200, nil
		}},
		{"untrusted tag", func(_ context.Context, _ string) (string, int, error) {
			return "https://github.com/owner/repo/releases/tag/v2%0Aevil", 200, nil
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			results, foreign := upstreamFixture(1)
			withAURHead(t, tc.fn)
			if items := fetchAURUpstream(context.Background(), results, foreign, nil); len(items) != 0 {
				t.Fatalf("failures must stay silent, got %+v", items)
			}
		})
	}
}

// Fast-fail: a connect error on the first HEAD arms the shared flag; the
// remaining packages get no request (at most the in-flight probe bound).
func TestFetchAURUpstream_fastFailOnConnectError(t *testing.T) {
	const n = 40
	results, foreign := upstreamFixture(n)
	calls := withAURHead(t, func(_ context.Context, _ string) (string, int, error) {
		return "", 0, &net.OpError{Op: "dial", Err: errors.New("connection refused")}
	})

	items := fetchAURUpstream(context.Background(), results, foreign, nil)
	if len(items) != 0 {
		t.Fatalf("no rows expected, got %+v", items)
	}
	if got := headCalls(calls); got < 1 || got > releaseProbeConcurrency {
		t.Fatalf("fast-fail must stop after the in-flight probes, got %d calls (bound %d)", got, releaseProbeConcurrency)
	}
}

// An HTTP status never arms the flag: every package is still probed.
func TestFetchAURUpstream_httpStatusesDoNotFastFail(t *testing.T) {
	const n = 40
	results, foreign := upstreamFixture(n)
	cases := []struct {
		name string
		fn   func(ctx context.Context, rawURL string) (string, int, error)
	}{
		{"404", func(_ context.Context, _ string) (string, int, error) { return "", 404, nil }},
		{"500", func(_ context.Context, _ string) (string, int, error) { return "", 500, nil }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			calls := withAURHead(t, tc.fn)
			if items := fetchAURUpstream(context.Background(), results, foreign, nil); len(items) != 0 {
				t.Fatalf("no rows expected, got %+v", items)
			}
			if got := headCalls(calls); got != n {
				t.Fatalf("a %s must not arm fast-fail: got %d calls, want %d", tc.name, got, n)
			}
		})
	}
}

// Per-request timeout = min(4 s, remaining shared budget): the probe ctx
// always carries a deadline bounded by both.
func TestFetchAURUpstream_perRequestTimeout(t *testing.T) {
	results, foreign := upstreamFixture(1)

	t.Run("default budget caps at 4s", func(t *testing.T) {
		var remaining time.Duration
		calls := withAURHead(t, func(ctx context.Context, _ string) (string, int, error) {
			deadline, ok := ctx.Deadline()
			if !ok {
				t.Error("the probe ctx must carry a deadline")
				return "", 0, nil
			}
			remaining = time.Until(deadline)
			return "https://github.com/owner/repo/releases/tag/v2.0.0", 200, nil
		})
		if items := fetchAURUpstream(context.Background(), results, foreign, nil); len(items) != 1 {
			t.Fatalf("expected the upstream row, got %+v", items)
		}
		if headCalls(calls) != 1 || remaining <= 0 || remaining > releaseProbeTimeout+50*time.Millisecond {
			t.Fatalf("per-request deadline must be ≤ 4s, got %v (calls %d)", remaining, headCalls(calls))
		}
	})

	t.Run("remaining budget caps the request", func(t *testing.T) {
		origDeadline := aurFreshnessDeadline
		aurFreshnessDeadline = 300 * time.Millisecond
		t.Cleanup(func() { aurFreshnessDeadline = origDeadline })

		var remaining time.Duration
		withAURHead(t, func(ctx context.Context, _ string) (string, int, error) {
			deadline, _ := ctx.Deadline()
			remaining = time.Until(deadline)
			return "https://github.com/owner/repo/releases/tag/v2.0.0", 200, nil
		})
		// The shared budget comes from the freshness ctx, exactly as the
		// phase receives it from fetchAURFlagged.
		freshCtx, cancel := context.WithTimeout(context.Background(), aurFreshnessDeadline)
		defer cancel()
		if items := fetchAURUpstream(freshCtx, results, foreign, nil); len(items) != 1 {
			t.Fatalf("expected the upstream row, got %+v", items)
		}
		if remaining <= 0 || remaining > 300*time.Millisecond+50*time.Millisecond {
			t.Fatalf("per-request deadline must be bounded by the remaining budget, got %v", remaining)
		}
	})
}

// When the shared budget expires mid-run, coverage may be partial: earlier
// packages get rows, later ones silently none (and their timeout errors
// never arm fast-fail).
func TestFetchAURUpstream_partialCoverageOnBudgetExpiry(t *testing.T) {
	// Exactly releaseProbeConcurrency packages, so probeBounded's semaphore
	// never queues: with more packages than slots, the fast package could
	// lose the slot race and only start after the stalled probes returned
	// at budget expiry — its ctx check then skips it and the test fails
	// nondeterministically (~10% of -race runs at 150 ms, still ~20% at
	// 600 ms). With one package per slot every probe starts immediately:
	// pkg00 rows, the others time out with the shared budget — the
	// partial-coverage behavior under test.
	const n = releaseProbeConcurrency
	results, foreign := upstreamFixture(n)
	results[0].URL = "https://github.com/owner/pkg00" // its own repo, so the mock can tell it apart
	origDeadline := aurFreshnessDeadline
	aurFreshnessDeadline = 300 * time.Millisecond
	t.Cleanup(func() { aurFreshnessDeadline = origDeadline })

	calls := withAURHead(t, func(ctx context.Context, rawURL string) (string, int, error) {
		if _, ok := ctx.Deadline(); !ok {
			return "", 0, errors.New("no deadline on probe ctx")
		}
		// pkg00 answers at once; everything else stalls until the budget
		// expires and then fails with the ctx error (never a status).
		if rawURL == "https://github.com/owner/pkg00/releases/latest" {
			return "https://github.com/owner/pkg00/releases/tag/v2.0.0", 200, nil
		}
		<-ctx.Done()
		return "", 0, ctx.Err()
	})

	ctx, cancel := context.WithTimeout(context.Background(), aurFreshnessDeadline)
	defer cancel()
	items := fetchAURUpstream(ctx, results, foreign, nil)
	if len(items) != 1 || items[0].Name != "pkg00" {
		t.Fatalf("only the fast package may get a row, got %+v", items)
	}
	// Every probe got a slot (no queueing), so each stalled probe is
	// requested exactly once before the shared budget expires the phase.
	if got := headCalls(calls); got != n {
		t.Fatalf("expected %d probe requests, got %d", n, got)
	}
}

// --- fetchAURFlagged integration (RPC results feed the upstream phase) ---

func upstreamInfoFixture() []byte {
	return []byte(`{"version":5,"type":"multiinfo","resultcount":1,"results":[` +
		`{"Name":"openidea-bin","Version":"0.1.57-1","OutOfDate":null,` +
		`"URL":"https://github.com/l0ng-ai/openidea","Maintainer":"someone"}]}`)
}

func upstreamForeignFixture() map[string]string {
	return map[string]string{"openidea-bin": "0.1.57-1"}
}

func openideaHead(_ context.Context, rawURL string) (string, int, error) {
	if want := "https://github.com/l0ng-ai/openidea/releases/latest"; rawURL != want {
		return "", 0, fmt.Errorf("unexpected probe URL %q, want %q", rawURL, want)
	}
	return "https://github.com/l0ng-ai/openidea/releases/tag/v0.1.58", 200, nil
}

func TestFetchAURFlagged_upstreamRowEndToEnd(t *testing.T) {
	withAURGet(t, upstreamInfoFixture(), nil)
	withAURHead(t, openideaHead)

	items := fetchAURFlagged(context.Background(), upstreamForeignFixture())
	if len(items) != 1 {
		t.Fatalf("exactly one upstream row expected, got %+v", items)
	}
	it := items[0]
	want := "upstream v0.1.58 is ahead of installed 0.1.57 (AUR may lag; not fixable by -Syu)"
	if it.Name != "openidea-bin" || it.Status != model.StatusInfo || it.CurrentVer != "0.1.57-1" || it.Log != want {
		t.Fatalf("wrong upstream row: %+v (want log %q)", it, want)
	}
}

// Priority flagged > upstream: a package with a flagged row gets no
// upstream row (one row per package).
func TestFetchAURFlagged_flaggedWinsOverUpstream(t *testing.T) {
	// openidea-bin flagged in the AUR AND its upstream is ahead.
	body := []byte(`{"version":5,"type":"multiinfo","resultcount":1,"results":[` +
		`{"Name":"openidea-bin","Version":"0.1.57-1","OutOfDate":1796577935,` +
		`"URL":"https://github.com/l0ng-ai/openidea","Maintainer":"someone"}]}`)
	withAURGet(t, body, nil)
	calls := withAURHead(t, openideaHead)

	items := fetchAURFlagged(context.Background(), upstreamForeignFixture())
	if len(items) != 1 || items[0].Name != "openidea-bin" || items[0].Status != model.StatusInfo {
		t.Fatalf("expected only the flagged row, got %+v", items)
	}
	if got := items[0].Log; got == "" || got[:6] != "flagge" {
		t.Fatalf("the surviving row must be the flagged one, got %q", got)
	}
	_ = calls // the probe may run; its row is dropped by the priority rule
}

// Opt-out: UPDASH_AUR_UPSTREAM=0 disables the phase — zero HEAD requests,
// the RPC call still runs for the flagged rows.
func TestFetchAURFlagged_optOutZeroHeadCalls(t *testing.T) {
	t.Setenv(envAURUpstream, "0")
	getCalls := withAURGet(t, upstreamInfoFixture(), nil)
	headCallsVar := withAURHead(t, openideaHead)

	items := fetchAURFlagged(context.Background(), upstreamForeignFixture())
	if len(items) != 0 {
		t.Fatalf("no rows expected without flagged packages, got %+v", items)
	}
	if headCallsVar2 := headCalls(headCallsVar); headCallsVar2 != 0 {
		t.Fatalf("the opt-out must issue zero HEAD requests, got %d", headCallsVar2)
	}
	if *getCalls != 1 {
		t.Fatalf("the RPC call must still run for P2, got %d calls", *getCalls)
	}
}

// Failure isolation: when the RPC call fails, P3 is skipped — no HEADs.
func TestFetchAURFlagged_rpcFailureSkipsUpstream(t *testing.T) {
	withAURGet(t, nil, errors.New("dial tcp: connection refused"))
	calls := withAURHead(t, openideaHead)

	items := fetchAURFlagged(context.Background(), upstreamForeignFixture())
	if len(items) != 0 {
		t.Fatalf("failures must stay silent, got %+v", items)
	}
	if headCalls(calls) != 0 {
		t.Fatalf("a failed RPC must skip the upstream phase, got %d HEAD calls", headCalls(calls))
	}
}

// --- scan-level end to end ---

func TestPacmanScan_upstreamRowEndToEnd(t *testing.T) {
	enableMocks()
	defer disableMocks()

	setMock("pacman", []string{"-Qm"}, "openidea-bin 0.1.57-1\n", nil)
	setMock("checkupdates", nil, "", errors.New("exit status 2"))
	setMock("yay", []string{"-Qua"}, "", nil)
	withAURGet(t, upstreamInfoFixture(), nil)
	withAURHead(t, openideaHead)

	items, err := (&PacmanSource{}).Scan(context.Background(), model.PlatformInfo{HasYay: true})
	if err != nil {
		t.Fatalf("Scan failed: %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("with info rows present the source must not emit its ok item, got %+v", items)
	}
	it := items[0]
	want := "upstream v0.1.58 is ahead of installed 0.1.57 (AUR may lag; not fixable by -Syu)"
	if it.Name != "openidea-bin" || it.Status != model.StatusInfo || it.Category != model.CatPacman ||
		it.CurrentVer != "0.1.57-1" || it.Log != want {
		t.Fatalf("wrong upstream row: %+v (want log %q)", it, want)
	}
}
