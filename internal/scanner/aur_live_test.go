package scanner

import (
	"context"
	"os"
	"strings"
	"testing"
)

// Live AUR RPC check — gated behind UPDASH_LIVE=1 so the default suite never
// reaches the network (TestMain keeps the aurHTTPGet/aurHTTPHead seams on
// their strict mocks). The test restores the real seam implementations and
// the real bounded client for its duration, queries the real AUR RPC v5
// info endpoint for one well-known package (yay), and asserts the call
// succeeds and parses (resultcount ≥ 1). It asserts no rows: the live AUR
// flag state changes over time, so only the transport/parse contract is
// checked here.
func TestAURInfoLive(t *testing.T) {
	if os.Getenv("UPDASH_LIVE") != "1" {
		t.Skip("live AUR RPC test (set UPDASH_LIVE=1)")
	}

	restoreClient := installAURHTTPClient(newAURClient())
	defer restoreClient()
	origGet, origHead := aurHTTPGet, aurHTTPHead
	aurHTTPGet, aurHTTPHead = realAURHTTPGet, realAURHTTPHead
	t.Cleanup(func() { aurHTTPGet, aurHTTPHead = origGet, origHead })

	ctx, cancel := context.WithTimeout(context.Background(), aurFreshnessDeadline)
	defer cancel()

	raw, err := aurInfoURL(aurRPCBase(), []string{"yay"})
	if err != nil {
		t.Fatalf("aurInfoURL: %v", err)
	}
	body, err := aurHTTPGet(ctx, raw, aurRPCBodyLimit)
	if err != nil {
		t.Fatalf("live AUR RPC info must succeed: %v", err)
	}
	resp, err := parseAURInfoResponse(body)
	if err != nil {
		t.Fatalf("live AUR RPC body must parse: %v", err)
	}
	if resp.ResultCount < 1 || len(resp.Results) == 0 {
		t.Fatalf("expected resultcount >= 1 for yay, got %d", resp.ResultCount)
	}
	if resp.Results[0].Name != "yay" {
		t.Fatalf("expected the yay result, got %+v", resp.Results[0])
	}
}

// Live GitHub /releases/latest redirect resolution (P3) — the only real-
// GitHub proof of the redirect contract (the hermetic smokes use a local
// fixture server): resolve the latest release tag of lgldsilva/updash
// through the real aurHTTPHead seam and the real bounded client, and assert
// the tag looks like a release (v-prefixed, parseable by releaseTuple).
// Gated behind UPDASH_LIVE=1 like TestAURInfoLive.
func TestAURUpstreamLive(t *testing.T) {
	if os.Getenv("UPDASH_LIVE") != "1" {
		t.Skip("live GitHub redirect test (set UPDASH_LIVE=1)")
	}

	restoreClient := installAURHTTPClient(newAURClient())
	defer restoreClient()
	origGet, origHead := aurHTTPGet, aurHTTPHead
	aurHTTPGet, aurHTTPHead = realAURHTTPGet, realAURHTTPHead
	t.Cleanup(func() { aurHTTPGet, aurHTTPHead = origGet, origHead })

	// The same per-request bound the phase uses: min(4s, remaining budget).
	ctx, cancel := context.WithTimeout(context.Background(), releaseProbeTimeout)
	defer cancel()

	finalURL, status, err := aurHTTPHead(ctx, githubReleasesURL("lgldsilva", "updash"))
	if err != nil {
		t.Fatalf("live /releases/latest HEAD must succeed: %v", err)
	}
	if status != 200 {
		t.Fatalf("expected HTTP 200 after redirects, got %d (final %q)", status, finalURL)
	}
	tag, ok := releaseTagFromURL(finalURL)
	if !ok {
		t.Fatalf("the final URL %q must carry a /releases/tag/ segment", finalURL)
	}
	if !strings.HasPrefix(tag, "v") {
		t.Fatalf("expected a v-prefixed tag, got %q", tag)
	}
	if _, valid := releaseTuple(tag); !valid {
		t.Fatalf("the returned tag %q must parse as a release tuple", tag)
	}
}
