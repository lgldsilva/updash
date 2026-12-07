package scanner

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

// recordedBody is a response body that records whether it was closed.
type recordedBody struct {
	closed atomic.Bool
}

func (b *recordedBody) Read([]byte) (int, error) { return 0, io.EOF }
func (b *recordedBody) Close() error             { b.closed.Store(true); return nil }

// stubTransport answers every request with a canned response and records
// the outgoing request; CloseIdleConnections is instrumented so the test
// can prove the install/restore lifecycle closes idle connections.
type stubTransport struct {
	req        *http.Request
	resp       *http.Response
	err        error
	idleClosed atomic.Bool
}

func (t *stubTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	t.req = req
	if t.err != nil {
		return nil, t.err
	}
	// net/http's send() normally sets resp.Request on the final response;
	// emulate it so the seam's final-URL read has a realistic shape.
	t.resp.Request = req
	return t.resp, nil
}

func (t *stubTransport) CloseIdleConnections() { t.idleClosed.Store(true) }

// installStubClient installs a client over the stub transport through the
// production seam and restores the previous state (including the
// CloseIdleConnections call) when the test ends.
func installStubClient(t *testing.T, transport *stubTransport) {
	t.Helper()
	client := &http.Client{Transport: transport}
	restore := installAURHTTPClient(client)
	t.Cleanup(restore)
}

func TestRealAURHTTPGet_stubTransport(t *testing.T) {
	body := &recordedBody{}
	transport := &stubTransport{resp: &http.Response{
		StatusCode:    http.StatusOK,
		Body:          body,
		ContentLength: 3,
		Header:        make(http.Header),
	}}
	installStubClient(t, transport)

	data, err := realAURHTTPGet(context.Background(), "http://127.0.0.1:1/rpc/v5/info", 10)
	if err != nil {
		t.Fatalf("realAURHTTPGet: %v", err)
	}
	if len(data) != 0 {
		t.Fatalf("an EOF body must read as empty, got %q", data)
	}
	if transport.req == nil || transport.req.Method != http.MethodGet {
		t.Fatalf("expected a GET request, got %+v", transport.req)
	}
	if got := transport.req.URL.String(); got != "http://127.0.0.1:1/rpc/v5/info" {
		t.Fatalf("request URL = %q", got)
	}
	if !body.closed.Load() {
		t.Fatal("the response body must be closed")
	}
}

// The declared Content-Length over the limit fails closed (the
// HTTPGetLimited contract the real seam inherits).
func TestRealAURHTTPGet_limitFailClosed(t *testing.T) {
	transport := &stubTransport{resp: &http.Response{
		StatusCode:    http.StatusOK,
		Body:          io.NopCloser(nil),
		ContentLength: 10,
		Header:        make(http.Header),
	}}
	installStubClient(t, transport)

	if _, err := realAURHTTPGet(context.Background(), "http://127.0.0.1:1/x", 4); err == nil {
		t.Fatal("a declared body over the limit must fail closed")
	}
}

func TestRealAURHTTPGet_noClientInstalled(t *testing.T) {
	if _, err := realAURHTTPGet(context.Background(), "http://127.0.0.1:1/x", 10); err == nil {
		t.Fatal("no installed client must fail closed")
	}
	if _, _, err := realAURHTTPHead(context.Background(), "http://127.0.0.1:1/x"); err == nil {
		t.Fatal("no installed client must fail closed")
	}
}

// realAURHTTPHead must issue a HEAD, never read a body, pass the status
// through and report the final URL from resp.Request.URL — one redirect
// hop proves the URL is the post-redirect one, not the request input.
func TestRealAURHTTPHead_stubTransport(t *testing.T) {
	body := &recordedBody{}
	// No Location header: the client must treat the 302 as final instead
	// of following a redirect against the stub. The redirect behaviour is
	// covered by the loopback server test below.
	transport := &stubTransport{resp: &http.Response{
		StatusCode:    http.StatusFound,
		Body:          body,
		ContentLength: 0,
		Header:        make(http.Header),
	}}
	installStubClient(t, transport)

	got, status, err := realAURHTTPHead(context.Background(), "http://127.0.0.1:1/owner/repo/releases/latest")
	if err != nil {
		t.Fatalf("realAURHTTPHead: %v", err)
	}
	if status != http.StatusFound {
		t.Fatalf("status = %d, want the transport's status passthrough", status)
	}
	if transport.req == nil || transport.req.Method != http.MethodHead {
		t.Fatalf("expected a HEAD request, got %+v", transport.req)
	}
	// The stub answers without following Location, so resp.Request.URL is
	// the requested URL; the redirect case is covered by the loopback
	// server test below.
	if got != "http://127.0.0.1:1/owner/repo/releases/latest" {
		t.Fatalf("final URL = %q, want the requested URL", got)
	}
	if !body.closed.Load() {
		t.Fatal("the HEAD response body must be closed")
	}
}

// Transport-level errors pass through unchanged so classifyNetworkDown
// sees the real error shape.
func TestRealAURHTTP_seamErrorPassthrough(t *testing.T) {
	sentinel := errors.New("dial tcp: connection refused")
	installStubClient(t, &stubTransport{err: sentinel})

	if _, err := realAURHTTPGet(context.Background(), "http://127.0.0.1:1/x", 10); !errors.Is(err, sentinel) {
		t.Fatalf("GET error = %v, want the transport error", err)
	}
	if _, _, err := realAURHTTPHead(context.Background(), "http://127.0.0.1:1/x"); !errors.Is(err, sentinel) {
		t.Fatalf("HEAD error = %v, want the transport error", err)
	}
}

// loopback server end-to-end: the production client shape (newAURClient)
// over httptest, proving GET parses the body and HEAD follows the redirect
// to the final tag URL — no network beyond loopback.
func TestRealAURHTTP_loopbackServer(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/rpc/v5/info", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"version":5,"type":"multiinfo","resultcount":0,"results":[]}`))
	})
	mux.HandleFunc("/owner/repo/releases/latest", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/owner/repo/releases/tag/v2.0.0", http.StatusFound)
	})
	mux.HandleFunc("/owner/repo/releases/tag/v2.0.0", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodHead {
			http.Error(w, "HEAD only", http.StatusMethodNotAllowed)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	// The production client shape (bounded redirects, system TLS pool) with
	// the freshness deadline; plain http is accepted for fixtures.
	client := newAURClient()
	client.Timeout = aurFreshnessDeadline
	restore := installAURHTTPClient(client)
	t.Cleanup(restore)

	resp, err := parseAURInfoResponse(mustAURGet(t, srv.URL+"/rpc/v5/info"))
	if err != nil {
		t.Fatalf("loopback GET must parse: %v", err)
	}
	if resp.Version != 5 || resp.ResultCount != 0 {
		t.Fatalf("wrong parsed envelope: %+v", resp)
	}

	final, status, err := realAURHTTPHead(context.Background(), srv.URL+"/owner/repo/releases/latest")
	if err != nil {
		t.Fatalf("loopback HEAD: %v", err)
	}
	if status != http.StatusOK {
		t.Fatalf("status after redirect = %d, want 200", status)
	}
	if want := srv.URL + "/owner/repo/releases/tag/v2.0.0"; final != want {
		t.Fatalf("final URL = %q, want %q (resp.Request.URL after the redirect)", final, want)
	}
}

func mustAURGet(t *testing.T, rawURL string) []byte {
	t.Helper()
	data, err := realAURHTTPGet(context.Background(), rawURL, aurRPCBodyLimit)
	if err != nil {
		t.Fatalf("realAURHTTPGet(%q): %v", rawURL, err)
	}
	return data
}

// restore() must close the scan client's idle connections exactly once and
// hand back any previous client.
func TestInstallAURHTTPClient_restoreLifecycle(t *testing.T) {
	first := &stubTransport{}
	prev := installAURHTTPClient(&http.Client{Transport: first})

	second := &stubTransport{}
	restore := installAURHTTPClient(&http.Client{Transport: second})
	if second.idleClosed.Load() {
		t.Fatal("idle connections must not close before restore")
	}
	restore()
	if !second.idleClosed.Load() {
		t.Fatal("restore must close the scan client's idle connections")
	}

	// After restore, the previous client is back.
	if _, ok := currentAURClient(); !ok {
		t.Fatal("the previous client must be reinstalled")
	}
	prev()
	if !first.idleClosed.Load() {
		t.Fatal("the outer restore must close the first client's idle connections")
	}
}
