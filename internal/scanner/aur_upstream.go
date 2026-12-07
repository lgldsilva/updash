package scanner

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync/atomic"
	"time"

	"github.com/lgldsilva/updash/internal/model"
)

const (
	// envAURUpstream opts out of the upstream-ahead phase (P3); any other
	// value (or none) keeps it enabled. The RPC call still runs for the
	// flagged rows (P2).
	envAURUpstream = "UPDASH_AUR_UPSTREAM"
	// envGitHubBase overrides the GitHub base for the /releases/latest
	// redirect resolution — a mirror override in the spirit of
	// UPDASH_UPDATE_API; a plain http:// base is accepted for test
	// fixtures and the redirect policy still applies.
	envGitHubBase = "UPDASH_GITHUB_BASE"
	// githubDefaultBase is the public GitHub host.
	githubDefaultBase = "https://github.com"
	// githubHost is the only project-URL host the phase probes.
	githubHost = "github.com"
	// releaseProbeTimeout is the per-request HEAD timeout; the effective
	// deadline is min(releaseProbeTimeout, remaining shared budget).
	releaseProbeTimeout = 4 * time.Second
)

// safeGitHubName guards the URL path built from AUR-maintainer-controlled
// input: owner and repo must each match, or the package is ignored.
var safeGitHubName = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

// safeGitHubSegment is safeGitHubName plus a dots-only rejection: "." and
// ".." match the charset but are path-navigation segments, so a crafted
// project URL such as github.com/../other/repo must be ignored.
func safeGitHubSegment(s string) bool {
	return s != "." && s != ".." && safeGitHubName.MatchString(s)
}

// aurUpstreamEnabled reports whether the upstream-ahead phase runs: on by
// default, disabled by UPDASH_AUR_UPSTREAM=0|off|false|no (zero HEAD
// requests; the RPC call still runs for P2).
func aurUpstreamEnabled() bool {
	switch strings.ToLower(os.Getenv(envAURUpstream)) {
	case "0", "off", "false", "no":
		return false
	default:
		return true
	}
}

// githubBase returns the releases host base: UPDASH_GITHUB_BASE or the
// public GitHub default.
func githubBase() string {
	if base := os.Getenv(envGitHubBase); base != "" {
		return base
	}
	return githubDefaultBase
}

// githubReleasesURL builds <base>/<owner>/<repo>/releases/latest. owner and
// repo are validated by githubOwnerRepo before this is ever called, so no
// untrusted string reaches the URL unescaped.
func githubReleasesURL(owner, repo string) string {
	return strings.TrimSuffix(githubBase(), "/") + "/" + owner + "/" + repo + "/releases/latest"
}

// githubOwnerRepo extracts the (owner, repo) pair from a project URL: only
// an exact github.com host is probed, the repo is the second path segment
// (a .git suffix stripped, deeper paths ignored), and both must match the
// safe-name pattern — the URL is AUR-maintainer-controlled input.
func githubOwnerRepo(rawURL string) (owner, repo string, ok bool) {
	u, err := url.Parse(rawURL)
	if err != nil || u.Host != githubHost {
		return "", "", false
	}
	segs := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(segs) < 2 {
		return "", "", false
	}
	owner, repo = segs[0], strings.TrimSuffix(segs[1], ".git")
	if !safeGitHubSegment(owner) || !safeGitHubSegment(repo) {
		return "", "", false
	}
	return owner, repo, true
}

// releaseTagFromURL extracts the release tag from a final redirect URL: the
// path must contain "/releases/tag/" and the tag is its last path segment,
// percent-decoded and matched against the safe-character set (a control
// character or separator in the tag drops it). The escaped path is read so
// an encoded separator (%2F) cannot silently become the tag's last segment.
func releaseTagFromURL(rawURL string) (string, bool) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return "", false
	}
	path := u.EscapedPath()
	if !strings.Contains(path, "/releases/tag/") {
		return "", false
	}
	tag, err := url.PathUnescape(path[strings.LastIndex(path, "/")+1:])
	if err != nil || !safeAURVersion.MatchString(tag) {
		return "", false
	}
	return tag, true
}

// classifyNetworkDown reports whether err is a connect/DNS/TLS failure —
// the only errors that arm the fast-fail flag. HTTP statuses (a 404
// included), request timeouts and redirect-cap errors never do.
func classifyNetworkDown(err error) bool {
	if err == nil || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return false
	}
	var opErr *net.OpError
	if errors.As(err, &opErr) && opErr.Op == "dial" {
		return true
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return true
	}
	var tlsErr *tls.CertificateVerificationError
	if errors.As(err, &tlsErr) {
		return true
	}
	return containsNetworkDownMarker(err.Error())
}

// networkDownMarkers are the lowercase substrings of connect/DNS/TLS
// failures the typed checks above can miss.
var networkDownMarkers = []string{
	"dial ", "connect: ", "no such host", "tls:", "x509:", "certificate",
}

// containsNetworkDownMarker applies the substring fallback; a per-request
// client timeout is not a network-down signal and wins over the markers.
func containsNetworkDownMarker(msg string) bool {
	lower := strings.ToLower(msg)
	if strings.Contains(lower, "client.timeout") {
		return false
	}
	for _, marker := range networkDownMarkers {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

// upstreamCandidate is one foreign package worth a HEAD probe: it was
// listed by `pacman -Qm`, is not already rowed, lives on github.com, and
// its installed pkgver parses as a release tuple (otherwise no row is
// possible, so no request is spent on it).
type upstreamCandidate struct {
	name      string
	owner     string
	repo      string
	installed string // "<ver>-<rel>" from pacman -Qm
	pkgver    string // installed <ver> without pkgrel and epoch
}

// upstreamCandidates filters the RPC results into probed packages.
func upstreamCandidates(results []aurInfoResult, foreign map[string]string, skip map[string]struct{}) []upstreamCandidate {
	var out []upstreamCandidate
	for _, res := range results {
		installed, requested := foreign[res.Name]
		if !requested {
			continue
		}
		if _, taken := skip[res.Name]; taken {
			continue
		}
		owner, repo, ok := githubOwnerRepo(res.URL)
		if !ok {
			continue
		}
		pkgver, ok := stripPacmanVersion(installed)
		if !ok {
			continue
		}
		if _, parses := releaseTuple(pkgver); !parses {
			continue
		}
		out = append(out, upstreamCandidate{
			name:      res.Name,
			owner:     owner,
			repo:      repo,
			installed: installed,
			pkgver:    pkgver,
		})
	}
	return out
}

// fetchAURUpstream resolves the latest GitHub release tag for each
// candidate — one bounded HEAD per package, at most releaseProbeConcurrency
// in flight, sharing the P2+P3 budget through ctx — and returns one
// informational row per package whose upstream release is strictly newer
// than its installed pkgver. Every failure (network, non-200, redirect cap,
// untrusted tag, deadline) stays silent for that package; a connect/DNS/TLS
// error fast-fails the rest of this run.
func fetchAURUpstream(ctx context.Context, results []aurInfoResult, foreign map[string]string, skip map[string]struct{}) []*model.Item {
	candidates := upstreamCandidates(results, foreign, skip)
	if len(candidates) == 0 {
		return nil
	}
	tags := make([]string, len(candidates))
	var down atomic.Bool
	probeBounded(len(candidates), releaseProbeConcurrency, func(i int) {
		tags[i] = probeUpstreamTag(ctx, &down, candidates[i].owner, candidates[i].repo)
	})
	return upstreamRows(candidates, tags)
}

// probeUpstreamTag issues the phase's single HEAD and returns the release
// tag from the final redirect URL ("" = ignore this package).
func probeUpstreamTag(ctx context.Context, down *atomic.Bool, owner, repo string) string {
	if down.Load() || ctx.Err() != nil {
		return ""
	}
	// context.WithTimeout already takes the min of the remaining budget
	// and releaseProbeTimeout.
	headCtx, cancel := context.WithTimeout(ctx, releaseProbeTimeout)
	defer cancel()
	finalURL, status, err := aurHTTPHead(headCtx, githubReleasesURL(owner, repo))
	if err != nil {
		if classifyNetworkDown(err) {
			down.Store(true)
		}
		return ""
	}
	if status != http.StatusOK {
		return "" // 404 = no releases; any other status: ignore
	}
	tag, _ := releaseTagFromURL(finalURL)
	return tag
}

// upstreamRows builds the informational rows: only upstream > installed
// produces one; a non-release or untrusted upstream tag was already dropped
// by releaseTagFromURL.
func upstreamRows(candidates []upstreamCandidate, tags []string) []*model.Item {
	var items []*model.Item
	for i, c := range candidates {
		tag := tags[i]
		if tag == "" || !releaseNewer(tag, c.pkgver) {
			continue
		}
		items = append(items, &model.Item{
			Name:       c.name,
			Category:   model.CatPacman,
			CurrentVer: c.installed, // "<ver>-<rel>" from pacman -Qm
			Status:     model.StatusInfo,
			Log: fmt.Sprintf("upstream %s is ahead of installed %s (AUR may lag; not fixable by -Syu)",
				tag, c.pkgver),
		})
	}
	return items
}
