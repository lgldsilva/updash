package upgrade

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// ── Bounded clients for scanner probes ────────────────────────────────────

// redirectingServer answers every request with a 302 back to itself,
// counting the hops it served.
func redirectingServer(t *testing.T) (*httptest.Server, *int) {
	t.Helper()
	hops := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hops++
		http.Redirect(w, r, srvURL(r), http.StatusFound)
	}))
	t.Cleanup(srv.Close)
	return srv, &hops
}

func srvURL(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	return scheme + "://" + r.Host + "/next"
}

func TestBoundedClient_boundsRedirectChainAt3(t *testing.T) {
	srv, hops := redirectingServer(t)
	client := BoundedClient(Config{}, 3)
	_, err := client.Get(srv.URL)
	if err == nil || !strings.Contains(err.Error(), "stopped after 3 redirects") {
		t.Fatalf("expected the redirect cap at 3 hops, got %v", err)
	}
	// The refused request is never sent: the server sees exactly 3 requests.
	if *hops != 3 {
		t.Fatalf("expected 3 served requests, got %d", *hops)
	}
}

func TestBoundedClient_boundsRedirectChainAt5(t *testing.T) {
	srv, hops := redirectingServer(t)
	client := BoundedClient(Config{}, 5)
	_, err := client.Get(srv.URL)
	if err == nil || !strings.Contains(err.Error(), "stopped after 5 redirects") {
		t.Fatalf("expected the redirect cap at 5 hops, got %v", err)
	}
	if *hops != 5 {
		t.Fatalf("expected 5 served requests, got %d", *hops)
	}
}

func TestBoundedClient_checkRedirectRefusesHTTPSDowngrade(t *testing.T) {
	client := BoundedClient(Config{}, 3)
	via := []*http.Request{mustRequest(t, "https://example.test/a")}
	err := client.CheckRedirect(mustRequest(t, "http://example.test/b"), via)
	if err == nil {
		t.Fatal("https -> http redirect must be refused")
	}
}

func TestBoundedClientWithProxy_onlyAddsProxyField(t *testing.T) {
	plain := BoundedClient(Config{}, 3).Transport.(*http.Transport)
	withProxy := BoundedClientWithProxy(Config{}, 3).Transport.(*http.Transport)
	if plain.Proxy != nil {
		t.Fatal("BoundedClient must stay proxy-less (self-update parity)")
	}
	if withProxy.Proxy == nil {
		t.Fatal("BoundedClientWithProxy must honour proxy environment variables")
	}
}

func TestBoundedClient_appliesCAFile(t *testing.T) {
	caFile := writeTestCAPEM(t)
	transport := BoundedClient(Config{CAFile: caFile}, 3).Transport.(*http.Transport)
	if transport.TLSClientConfig == nil || transport.TLSClientConfig.RootCAs == nil {
		t.Fatal("the CA file must be installed as the trust pool")
	}
}

func TestBoundedClient_minTLSVersion(t *testing.T) {
	transport := BoundedClient(Config{}, 3).Transport.(*http.Transport)
	if transport.TLSClientConfig == nil || transport.TLSClientConfig.MinVersion != tls.VersionTLS12 {
		t.Fatal("bounded clients must keep the TLS 1.2+ floor")
	}
}

// httpClient must stay behaviour-identical for self-update: same timeout, a
// redirect policy, a proxy-less transport.
func TestHTTPClient_behaviourUnchangedByBoundedClient(t *testing.T) {
	hc := httpClient(Config{})
	if hc.Timeout != 120*time.Second {
		t.Fatalf("client timeout changed: %v", hc.Timeout)
	}
	if hc.CheckRedirect == nil {
		t.Fatal("upgrade http client must install a redirect policy")
	}
	transport, ok := hc.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("transport type changed: %T", hc.Transport)
	}
	if transport.Proxy != nil {
		t.Fatal("the self-update client must stay proxy-less")
	}
}

func TestHTTPGetLimited_exportedWrapperMatchesInternal(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `{"resultcount":1}`)
	}))
	defer srv.Close()

	body, err := HTTPGetLimited(context.Background(), srv.Client(), srv.URL, "", 1<<20)
	if err != nil {
		t.Fatalf("bounded GET must succeed: %v", err)
	}
	if !strings.Contains(string(body), "resultcount") {
		t.Fatalf("unexpected body: %s", body)
	}
}

// writeTestCAPEM generates a throwaway self-signed CA and returns its PEM file.
func writeTestCAPEM(t *testing.T) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "updash-test-ca"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	caFile := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(caFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	return caFile
}
