package scanner

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lgldsilva/updash/internal/model"
)

// Real-shaped AUR RPC v5 multiinfo fixture (ai-jail-bin flagged out-of-date,
// openidea-bin not flagged, locally built names simply absent from results).
const aurInfoFixture = `{"version":5,"type":"multiinfo","resultcount":2,"results":[` +
	`{"Name":"ai-jail-bin","Version":"3.5.0-1","OutOfDate":1796577935,"URL":null,"Maintainer":null},` +
	`{"Name":"openidea-bin","Version":"0.1.57-1","OutOfDate":null,"URL":"https://github.com/l0ng-ai/openidea","Maintainer":"someone"}]}`

func aurForeignFixture() map[string]string {
	return map[string]string{
		"ai-jail-bin":  "3.5.0-1",
		"openidea-bin": "0.1.57-1",
	}
}

// withAURGet swaps the aurHTTPGet seam for a canned response (or error) and
// restores it when the test ends. Tests touching the seam vars never run in
// parallel (suite runs under -race).
func withAURGet(t *testing.T, body []byte, err error) *int {
	t.Helper()
	calls := 0
	orig := aurHTTPGet
	aurHTTPGet = func(_ context.Context, _ string, _ int64) ([]byte, error) {
		calls++
		return body, err
	}
	t.Cleanup(func() { aurHTTPGet = orig })
	return &calls
}

func TestParseForeignPackages(t *testing.T) {
	foreign := parseForeignPackages("ai-jail-bin 3.7.1-1\nopenidea-bin 0.1.57-1\n\n  \n")
	if len(foreign) != 2 {
		t.Fatalf("expected 2 foreign packages, got %+v", foreign)
	}
	if foreign["ai-jail-bin"] != "3.7.1-1" || foreign["openidea-bin"] != "0.1.57-1" {
		t.Fatalf("wrong installed versions: %+v", foreign)
	}
	if got := parseForeignPackages(""); len(got) != 0 {
		t.Fatalf("empty output must produce no packages, got %+v", got)
	}
	if got := parseForeignPackages("garbage-line\n"); len(got) != 0 {
		t.Fatalf("unparseable lines must be skipped, got %+v", got)
	}
}

// `pacman -Qm` runs with LC_ALL=C so the listing never depends on the host
// locale. The TestMain mock discards the env argument, so the assertion uses
// a test-local execCommandEnv closure.
func TestListForeignPackages_runsQmWithLCAllC(t *testing.T) {
	enableMocks()
	defer disableMocks()

	var gotName string
	var gotArgs []string
	var gotEnv []string
	orig := execCommandEnv
	execCommandEnv = func(_ context.Context, env []string, name string, args ...string) ([]byte, error) {
		gotName, gotArgs, gotEnv = name, args, env
		return []byte("ai-jail-bin 3.5.0-1\n"), nil
	}
	t.Cleanup(func() { execCommandEnv = orig })

	foreign := listForeignPackages(context.Background())
	if gotName != binPacman || len(gotArgs) != 1 || gotArgs[0] != "-Qm" {
		t.Fatalf("expected `pacman -Qm`, got %s %v", gotName, gotArgs)
	}
	foundLC := false
	for _, kv := range gotEnv {
		if kv == "LC_ALL=C" {
			foundLC = true
		}
	}
	if !foundLC {
		t.Fatalf("pacman -Qm must run with LC_ALL=C, env: %v", gotEnv)
	}
	if foreign["ai-jail-bin"] != "3.5.0-1" {
		t.Fatalf("wrong foreign listing: %+v", foreign)
	}
}

func TestListForeignPackages_failureSkipsFreshness(t *testing.T) {
	enableMocks()
	defer disableMocks()

	cases := []struct {
		name string
		out  string
		err  error
	}{
		{"missing binary", "", errors.New("exec: no such file or directory")},
		{"non-zero exit", "", errors.New("exit status 1")},
		{"empty output", "", nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			orig := execCommandEnv
			execCommandEnv = func(_ context.Context, _ []string, _ string, _ ...string) ([]byte, error) {
				return []byte(tc.out), tc.err
			}
			t.Cleanup(func() { execCommandEnv = orig })

			calls := withAURGet(t, []byte(aurInfoFixture), nil)
			if got := listForeignPackages(context.Background()); len(got) != 0 {
				t.Fatalf("a failing pacman -Qm must skip the freshness work, got %+v", got)
			}
			f := startAURFreshness(context.Background(), nil)
			if f.join() != nil {
				t.Fatal("no freshness work must be started")
			}
			if *calls != 0 {
				t.Fatalf("the AUR RPC must not be called, got %d calls", *calls)
			}
		})
	}
}

func TestParseAURInfoResponse(t *testing.T) {
	resp, err := parseAURInfoResponse([]byte(aurInfoFixture))
	if err != nil {
		t.Fatalf("real-shaped fixture must parse: %v", err)
	}
	if resp.Version != 5 || resp.Type != "multiinfo" || resp.ResultCount != 2 {
		t.Fatalf("wrong response envelope: %+v", resp)
	}
	if len(resp.Results) != 2 {
		t.Fatalf("expected 2 results, got %d", len(resp.Results))
	}
	if resp.Results[0].Name != "ai-jail-bin" || resp.Results[0].Version != "3.5.0-1" {
		t.Fatalf("wrong first result: %+v", resp.Results[0])
	}
	if resp.Results[1].OutOfDate == nil {
		t.Fatal("null OutOfDate must decode, not fail")
	}

	if _, err := parseAURInfoResponse([]byte(`not json`)); err == nil {
		t.Fatal("malformed JSON must fail closed")
	}
}

func TestParseAURFlagTime_flexible(t *testing.T) {
	cases := []struct {
		raw    string
		want   time.Time
		wantOK bool
	}{
		{`1796577935`, time.Unix(1796577935, 0).UTC(), true},
		{`1796577935.0`, time.Unix(1796577935, 0).UTC(), true},
		// Negative and out-of-range timestamps fail closed: a raw -1 would
		// render as 1969 and a float past int64 would silently saturate.
		{`-1`, time.Time{}, false},
		{`-1796577935.0`, time.Time{}, false},
		{`1e300`, time.Time{}, false},
		{`99999999999999999999`, time.Time{}, false},
		{`NaN`, time.Time{}, false},
		{`null`, time.Time{}, false},
		{`"soon"`, time.Time{}, false},
		{`{"a":1}`, time.Time{}, false},
		{`true`, time.Time{}, false},
		{``, time.Time{}, false},
	}
	for _, tc := range cases {
		got, ok := parseAURFlagTime([]byte(tc.raw))
		if ok != tc.wantOK {
			t.Errorf("parseAURFlagTime(%s) ok = %v, want %v", tc.raw, ok, tc.wantOK)
			continue
		}
		if ok && !got.Equal(tc.want) {
			t.Errorf("parseAURFlagTime(%s) = %v, want %v", tc.raw, got, tc.want)
		}
	}
}

func TestAURFlaggedItems_matchingAndDate(t *testing.T) {
	resp, err := parseAURInfoResponse([]byte(aurInfoFixture))
	if err != nil {
		t.Fatal(err)
	}
	items := aurFlaggedItems(resp.Results, aurForeignFixture())
	if len(items) != 1 {
		t.Fatalf("exactly one flagged row expected, got %+v", items)
	}
	it := items[0]
	if it.Name != "ai-jail-bin" || it.Category != model.CatPacman || it.Status != model.StatusInfo {
		t.Fatalf("wrong row header: %+v", it)
	}
	// CurrentVer comes from pacman -Qm, never from the RPC.
	if it.CurrentVer != "3.5.0-1" {
		t.Fatalf("CurrentVer must be the installed version, got %q", it.CurrentVer)
	}
	want := "flagged out-of-date in AUR since 2026-12-06 (AUR 3.5.0-1; not fixable by -Syu)"
	if it.Log != want {
		t.Fatalf("wrong Log:\n got %q\nwant %q", it.Log, want)
	}
}

func TestAURFlaggedItems_ignoresUnknownAndMismatchedNames(t *testing.T) {
	body := `{"version":5,"type":"multiinfo","resultcount":2,"results":[` +
		`{"Name":"not-requested","Version":"1.0-1","OutOfDate":1796577935},` +
		`{"Name":"ai-jail-bin","Version":"3.5.0-1","OutOfDate":1796577935}]}`
	results, err := parseAURInfoResponse([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	items := aurFlaggedItems(results.Results, map[string]string{"ai-jail-bin": "3.5.0-1"})
	if len(items) != 1 || items[0].Name != "ai-jail-bin" {
		t.Fatalf("results under a name pacman -Qm never listed must be ignored, got %+v", items)
	}
}

func TestAURFlaggedItems_badOutOfDateDropsOnlyThatPackage(t *testing.T) {
	body := `{"version":5,"type":"multiinfo","resultcount":2,"results":[` +
		`{"Name":"openidea-bin","Version":"0.1.57-1","OutOfDate":"soon"},` +
		`{"Name":"ai-jail-bin","Version":"3.5.0-1","OutOfDate":1796577935}]}`
	resp, err := parseAURInfoResponse([]byte(body))
	if err != nil {
		t.Fatalf("a non-numeric OutOfDate must not fail the whole response: %v", err)
	}
	items := aurFlaggedItems(resp.Results, aurForeignFixture())
	if len(items) != 1 || items[0].Name != "ai-jail-bin" {
		t.Fatalf("only the well-formed package may produce a row, got %+v", items)
	}
}

func TestAURFlaggedItems_sanitisesVersion(t *testing.T) {
	body := `{"version":5,"type":"multiinfo","resultcount":1,"results":[` +
		`{"Name":"ai-jail-bin","Version":"3.5.0-1 evil\nnewline","OutOfDate":1796577935}]}`
	resp, err := parseAURInfoResponse([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	if items := aurFlaggedItems(resp.Results, map[string]string{"ai-jail-bin": "3.5.0-1"}); len(items) != 0 {
		t.Fatalf("an unsafe Version must drop the row, got %+v", items)
	}
}

func TestAURRPCBase_defaultAndOverride(t *testing.T) {
	t.Setenv(envAURRPCBase, "")
	if got := aurRPCBase(); got != "https://aur.archlinux.org/rpc/v5" {
		t.Fatalf("wrong default RPC base: %q", got)
	}
	t.Setenv(envAURRPCBase, "http://127.0.0.1:8080/rpc/v5")
	if got := aurRPCBase(); got != "http://127.0.0.1:8080/rpc/v5" {
		t.Fatalf("wrong overridden RPC base: %q", got)
	}
}

func TestAURInfoURL(t *testing.T) {
	for _, base := range []string{"https://aur.archlinux.org/rpc/v5", "http://127.0.0.1:8080/rpc/v5/"} {
		raw, err := aurInfoURL(base, []string{"ai-jail-bin", "openidea-bin"})
		if err != nil {
			t.Fatalf("aurInfoURL(%q): %v", base, err)
		}
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatalf("built URL must parse: %v", err)
		}
		if want := "/rpc/v5/info"; u.Path != want {
			t.Fatalf("wrong endpoint path %q, want %q", u.Path, want)
		}
		if got := u.Query()["arg[]"]; len(got) != 2 || got[0] != "ai-jail-bin" || got[1] != "openidea-bin" {
			t.Fatalf("wrong arg[] query: %v", got)
		}
	}
}

func TestSplitAURBatches(t *testing.T) {
	cases := []struct {
		n, want int
	}{
		{0, 0}, {1, 1}, {40, 1}, {41, 2}, {81, 3},
	}
	for _, tc := range cases {
		names := make([]string, tc.n)
		for i := range names {
			names[i] = fmt.Sprintf("pkg%d", i)
		}
		batches := splitAURBatches(names, aurRPCBatchSize)
		if len(batches) != tc.want {
			t.Fatalf("%d names: got %d batches, want %d", tc.n, len(batches), tc.want)
		}
		for _, b := range batches {
			if len(b) > aurRPCBatchSize {
				t.Fatalf("batch over the %d-name bound: %d", aurRPCBatchSize, len(b))
			}
		}
	}
}

func TestFetchAURFlagged_happyPath(t *testing.T) {
	calls := withAURGet(t, []byte(aurInfoFixture), nil)
	items := fetchAURFlagged(context.Background(), aurForeignFixture())
	if len(items) != 1 || items[0].Name != "ai-jail-bin" {
		t.Fatalf("expected the flagged row, got %+v", items)
	}
	if *calls != 1 {
		t.Fatalf("one RPC batch expected, got %d calls", *calls)
	}
}

func TestFetchAURFlagged_silentOnFailure(t *testing.T) {
	cases := []struct {
		name string
		body []byte
		err  error
	}{
		{"network error", nil, errors.New("dial tcp: connection refused")},
		{"http error", nil, errors.New("GET url: HTTP 500")},
		{"malformed JSON", []byte(`<html>502</html>`), nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withAURGet(t, tc.body, tc.err)
			if items := fetchAURFlagged(context.Background(), aurForeignFixture()); len(items) != 0 {
				t.Fatalf("failures must stay silent, got %+v", items)
			}
		})
	}
}

func TestFetchAURFlagged_cancelledScanContext(t *testing.T) {
	withAURGet(t, []byte(aurInfoFixture), nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if items := fetchAURFlagged(ctx, aurForeignFixture()); len(items) != 0 {
		t.Fatalf("a cancelled scan ctx must abandon the freshness work, got %+v", items)
	}
}

// A scan ctx that is already dead must exit before the client install: the
// install reads UPDASH_TLS_CA_CERT through EffectiveConfig, and a CA file
// without certificates makes tlsConfigFor print its warning to the process
// stderr — a silent abandoned scan must never emit it (nor spend the client
// build). Zero RPC calls and zero stderr bytes prove both.
func TestFetchAURFlagged_cancelledCtxSkipsClientInstall(t *testing.T) {
	caFile := filepath.Join(t.TempDir(), "empty-ca.pem")
	if err := os.WriteFile(caFile, []byte("not a certificate\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("UPDASH_TLS_CA_CERT", caFile)
	calls := withAURGet(t, []byte(aurInfoFixture), nil)

	// Capture whatever reaches the process stderr during the call.
	origStderr := os.Stderr
	devNull, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stderr = w
	t.Cleanup(func() {
		os.Stderr = origStderr
		_ = devNull.Close()
		_ = r.Close()
		_ = w.Close()
	})

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if items := fetchAURFlagged(ctx, aurForeignFixture()); len(items) != 0 {
		t.Fatalf("a cancelled scan ctx must abandon the freshness work, got %+v", items)
	}
	_ = w.Close() // flush the pipe before reading
	captured, _ := io.ReadAll(r)

	if got := *calls; got != 0 {
		t.Fatalf("RPC called %d time(s) despite the cancelled ctx, want 0", got)
	}
	if len(captured) != 0 {
		t.Fatalf("stderr = %q, want silence (no CA warning)", captured)
	}
	if client, installed := currentAURClient(); installed {
		t.Fatalf("no client must stay installed after an abandoned scan, got %v", client != nil)
	}
}

func TestFetchAURFlagged_deadlineSilent(t *testing.T) {
	origDeadline := aurFreshnessDeadline
	aurFreshnessDeadline = 50 * time.Millisecond
	t.Cleanup(func() { aurFreshnessDeadline = origDeadline })

	// The seam honours the freshness ctx, like the real bounded client does.
	orig := aurHTTPGet
	aurHTTPGet = func(ctx context.Context, _ string, _ int64) ([]byte, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	t.Cleanup(func() { aurHTTPGet = orig })

	start := time.Now()
	if items := fetchAURFlagged(context.Background(), aurForeignFixture()); len(items) != 0 {
		t.Fatalf("an expired deadline must produce no rows, got %+v", items)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("the join must not block beyond the budget, took %v", elapsed)
	}
}

func TestFetchAURFlagged_partialCoverageAcrossBatches(t *testing.T) {
	// 40 sorted names + one sentinel that sorts last: the second batch is
	// exactly ["zz-late"], so the mock can fail it unambiguously.
	names := make([]string, 0, aurRPCBatchSize+1)
	foreign := make(map[string]string)
	for i := 0; i < aurRPCBatchSize; i++ {
		name := fmt.Sprintf("pkg%02d", i)
		names = append(names, name)
		foreign[name] = "1.0-1"
	}
	// zz-late is appended to keep the intent explicit (the sentinel sorts
	// last); the slice itself is documentation — fetchAURFlagged derives its
	// own sorted batches from the foreign map.
	_ = append(names, "zz-late")
	foreign["zz-late"] = "1.0-1"
	orig := aurHTTPGet
	aurHTTPGet = func(_ context.Context, rawURL string, _ int64) ([]byte, error) {
		if strings.Contains(rawURL, "zz-late") {
			return nil, errors.New("batch 2 failed")
		}
		return []byte(`{"version":5,"type":"multiinfo","resultcount":1,"results":[` +
			`{"Name":"pkg00","Version":"1.0-1","OutOfDate":1796577935}]}`), nil
	}
	t.Cleanup(func() { aurHTTPGet = orig })

	items := fetchAURFlagged(context.Background(), foreign)
	if len(items) != 1 || items[0].Name != "pkg00" {
		t.Fatalf("rows from completed batches must be kept, got %+v", items)
	}
}

// The freshness work starts after `pacman -Qm` and overlaps `yay -Qua`; the
// join after `yay -Qua` returns must not re-wait beyond what is left.
func TestScanYay_freshnessOverlapsYayQua(t *testing.T) {
	enableMocks()
	defer disableMocks()

	setMock("pacman", []string{"-Qm"}, "ai-jail-bin 3.5.0-1\n", nil)
	setMock("checkupdates", nil, "", errors.New("exit status 2"))

	var mu sync.Mutex
	var events []string
	record := func(e string) {
		mu.Lock()
		events = append(events, e)
		mu.Unlock()
	}

	origExec := execCommand
	execCommand = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		if name == binYay {
			record("yay-start")
			time.Sleep(80 * time.Millisecond)
			record("yay-end")
			return nil, nil
		}
		return mockExecCommand(ctx, name, args...)
	}
	t.Cleanup(func() { execCommand = origExec })

	origGet := aurHTTPGet
	aurHTTPGet = func(_ context.Context, _ string, _ int64) ([]byte, error) {
		record("rpc-start")
		time.Sleep(20 * time.Millisecond)
		record("rpc-end")
		return []byte(aurInfoFixture), nil
	}
	t.Cleanup(func() { aurHTTPGet = origGet })

	items, err := (&PacmanSource{}).Scan(context.Background(), model.PlatformInfo{HasYay: true})
	if err != nil {
		t.Fatalf("Scan failed: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	rpcStart, yayEnd := -1, -1
	for i, e := range events {
		switch e {
		case "rpc-start":
			rpcStart = i
		case "yay-end":
			yayEnd = i
		}
	}
	if rpcStart < 0 || yayEnd < 0 || rpcStart > yayEnd {
		t.Fatalf("the RPC must start while yay -Qua is still running, events: %v", events)
	}
	if len(items) != 1 || items[0].Name != "ai-jail-bin" || items[0].Status != model.StatusInfo {
		t.Fatalf("expected the flagged row, got %+v", items)
	}
}

func TestPacmanScan_flaggedRowEndToEnd(t *testing.T) {
	enableMocks()
	defer disableMocks()

	setMock("pacman", []string{"-Qm"}, "ai-jail-bin 3.5.0-1\nopenidea-bin 0.1.57-1\n", nil)
	setMock("checkupdates", nil, "", errors.New("exit status 2"))
	setMock("yay", []string{"-Qua"}, "", nil)
	withAURGet(t, []byte(aurInfoFixture), nil)

	items, err := (&PacmanSource{}).Scan(context.Background(), model.PlatformInfo{HasYay: true})
	if err != nil {
		t.Fatalf("Scan failed: %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("with info rows present the source must not emit its ok item, got %+v", items)
	}
	it := items[0]
	want := "flagged out-of-date in AUR since 2026-12-06 (AUR 3.5.0-1; not fixable by -Syu)"
	if it.Name != "ai-jail-bin" || it.Status != model.StatusInfo || it.CurrentVer != "3.5.0-1" || it.Log != want {
		t.Fatalf("wrong flagged row: %+v (want log %q)", it, want)
	}
}

// pacman -Qm fails here (non-zero exit, like a broken pacman): mockData
// persists across tests, so the failure is set explicitly instead of relying
// on the strict mock's unmocked error.
func TestPacmanScan_failingQmSkipsFreshnessSilently(t *testing.T) {
	enableMocks()
	defer disableMocks()

	setMock("pacman", []string{"-Qm"}, "", errors.New("exit status 1"))
	setMock("checkupdates", nil, "", errors.New("exit status 2"))
	setMock("yay", []string{"-Qua"}, "", nil)
	calls := withAURGet(t, []byte(aurInfoFixture), nil)

	items, err := (&PacmanSource{}).Scan(context.Background(), model.PlatformInfo{HasYay: true})
	if err != nil {
		t.Fatalf("Scan failed: %v", err)
	}
	if *calls != 0 {
		t.Fatalf("the AUR RPC must not be called, got %d calls", *calls)
	}
	if len(items) != 1 || items[0].Status != model.StatusOK {
		t.Fatalf("expected only the yay ok item, got %+v", items)
	}
}

func TestPacmanScan_flaggedFreshnessErrorStaysSilent(t *testing.T) {
	enableMocks()
	defer disableMocks()

	setMock("pacman", []string{"-Qm"}, "ai-jail-bin 3.5.0-1\n", nil)
	setMock("checkupdates", nil, "", errors.New("exit status 2"))
	setMock("yay", []string{"-Qua"}, "", nil)
	withAURGet(t, nil, errors.New("dial tcp: connection refused"))

	// The yay -Qua result stays the only pacman truth: no error row.
	items, err := (&PacmanSource{}).Scan(context.Background(), model.PlatformInfo{HasYay: true})
	if err != nil {
		t.Fatalf("Scan failed: %v", err)
	}
	if len(items) != 1 || items[0].Status != model.StatusOK {
		t.Fatalf("a failed freshness probe must stay silent, got %+v", items)
	}
}

func TestAURHTTPHeadSeam_strictMockRefusesCalls(t *testing.T) {
	enableMocks()
	defer disableMocks()

	if _, _, err := aurHTTPHead(context.Background(), "https://aur.archlinux.org/x"); err == nil {
		t.Fatal("the strict mock must refuse unmocked HEAD calls (no test reaches the network)")
	}
}
