package upgrade

import (
	"context"
	"fmt"
	"net/http"
)

// BoundedClient builds an HTTP client with the upgrade trust model,
// parameterised by the redirect cap so scanner probes can use a shorter
// chain than the release download: TLS 1.2+ with the system trust store
// (UPDASH_TLS_CA_CERT only adds a CA), a redirect policy that stops after
// maxRedirects hops and refuses an https → non-https downgrade, and the
// same 120 s client timeout as the self-update client.
func BoundedClient(cfg Config, maxRedirects int) *http.Client {
	return &http.Client{
		Timeout:       clientTimeout,
		Transport:     &http.Transport{TLSClientConfig: tlsConfigFor(cfg)},
		CheckRedirect: boundedCheckRedirect(maxRedirects),
	}
}

// BoundedClientWithProxy is BoundedClient plus proxy-environment support
// (HTTPS_PROXY and friends), for probes that must traverse the same proxies
// as the user's own tools (yay, curl). The self-update client stays
// proxy-less by construction: it is built only from BoundedClient.
func BoundedClientWithProxy(cfg Config, maxRedirects int) *http.Client {
	client := BoundedClient(cfg, maxRedirects)
	client.Transport.(*http.Transport).Proxy = http.ProxyFromEnvironment
	return client
}

// boundedCheckRedirect is the existing release-download redirect policy,
// parameterised by the hop cap. The downgrade refusal keeps a probe on a
// verified transport: an https URL must never redirect to a plaintext
// scheme (which would expose the request to a network attacker).
func boundedCheckRedirect(max int) func(*http.Request, []*http.Request) error {
	return func(req *http.Request, via []*http.Request) error {
		if len(via) >= max {
			return fmt.Errorf("stopped after %d redirects", max)
		}
		prev := via[len(via)-1]
		if prev.URL.Scheme == "https" && req.URL.Scheme != "https" {
			return fmt.Errorf("refusing redirect from https to %s", req.URL.Scheme)
		}
		return nil
	}
}

// HTTPGetLimited is the exported bounded GET used by scanner probes: the
// request is built with http.NewRequestWithContext, a declared
// Content-Length over the limit fails closed, and the streamed body is cut
// by io.LimitReader(limit+1) with overflow detection. No retries.
func HTTPGetLimited(ctx context.Context, hc *http.Client, url, token string, limit int64) ([]byte, error) {
	return httpGetLimited(ctx, hc, url, token, limit)
}
