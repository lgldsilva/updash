package upgrade

import (
	"context"
	"fmt"
	"io"
	"regexp"
	"time"
)

// releaseNoticeWait bounds the end-of-run wait for the concurrent release
// check started by StartReleaseNotice. Bounded cost: a headless run adds at
// most this much wall time after its report is fully written.
const releaseNoticeWait = time.Second

// releaseTagRE guards the tag echoed in the notice. parseTag anchors only at
// the start of the tag, so a crafted "1.2.3 <anything>" still parses as a
// newer release; the notice must never print such a string to stderr.
var releaseTagRE = regexp.MustCompile(`^[A-Za-z0-9._+-]+$`)

// resolveLatestRelease is the seam unit tests replace to stay off the network.
var resolveLatestRelease = Check

// noticeResult carries the resolver outcome to the end-of-run wait.
type noticeResult struct {
	latest    string
	available bool
	err       error
}

// ReleaseNotice is one in-flight headless release check. A nil *ReleaseNotice
// is valid for every method: the notice was suppressed before any network
// call.
type ReleaseNotice struct {
	current string
	cancel  context.CancelFunc
	// result is buffered(1) so an abandoned goroutine never blocks on send.
	result chan noticeResult
}

// StartReleaseNotice starts the concurrent newer-release check for a headless
// run (modes check, update, clean, all). It returns nil — before any network
// call — when the mode never prints a notice, when --json,
// --skip-auto-upgrade, UPDASH_SKIP_AUTO_UPGRADE=1 or UPDASH_JUST_UPGRADED=1
// suppress it, or when current does not parse as a version (a dev or
// snapshot build: Check's isNewer can never report newer, so the check and
// its rate-limited API call are pointless).
func StartReleaseNotice(parent context.Context, mode string, jsonMode, skipFlag bool, current string) *ReleaseNotice {
	if !releaseNoticeMode(mode) || releaseNoticeSuppressed(jsonMode, skipFlag) {
		return nil
	}
	if _, ok := parseTag(current); !ok {
		return nil
	}
	// The notice ctx is cancel-only by design: it carries no deadline
	// because the resolver's HTTP client is already bounded per request by
	// clientTimeout (120 s, http_client.go), and Finish is always reached —
	// the headless paths write their report and call Finish before any
	// os.Exit — so the deferred cancel always releases the goroutine.
	// releaseNoticeWait bounds the end-of-run wait, not the request.
	ctx, cancel := context.WithCancel(parent)
	n := &ReleaseNotice{current: current, cancel: cancel, result: make(chan noticeResult, 1)}
	go func() {
		latest, available, err := resolveLatestRelease(ctx, EffectiveConfig(), current)
		n.result <- noticeResult{latest: latest, available: available, err: err}
	}()
	return n
}

// Finish waits up to releaseNoticeWait for the check and prints exactly one
// line to w (the process stderr) when a newer release exists. An unfinished
// check is abandoned: its context is cancelled so the goroutine exits, and
// nothing is printed. Resolver errors and timeouts are silent. Finish never
// writes to stdout and never changes an exit code.
func (n *ReleaseNotice) Finish(w io.Writer) {
	if n == nil {
		return
	}
	defer n.cancel()
	timer := time.NewTimer(releaseNoticeWait)
	defer timer.Stop()
	select {
	case res := <-n.result:
		printReleaseNotice(w, n.current, res)
	case <-timer.C:
		// Abandoned: the deferred cancel unblocks the goroutine.
	}
}

// printReleaseNotice writes the single notice line, or nothing at all: no
// error, not available, or a tag that fails the safe-charset guard.
func printReleaseNotice(w io.Writer, current string, res noticeResult) {
	if res.err != nil || !res.available {
		return
	}
	if line, ok := releaseNoticeLine(current, res.latest); ok {
		// The notice is best-effort by contract: Finish never reports the
		// write error and never changes an exit code.
		_, _ = fmt.Fprintln(w, line)
	}
}

// releaseNoticeLine formats the single stderr line; ok is false when the
// latest tag fails the safe-charset guard.
func releaseNoticeLine(current, latest string) (string, bool) {
	if !releaseTagRE.MatchString(latest) {
		return "", false
	}
	return fmt.Sprintf("updash %s → %s available — run `updash upgrade`", current, latest), true
}

// releaseNoticeMode reports the headless modes that print the end-of-run
// notice. The other modes of ModeSkipsStartupUpgrade (version, help, upgrade,
// check-upgrade, update-self, env-defaults) and the TUI stay stderr-silent.
func releaseNoticeMode(mode string) bool {
	switch mode {
	case "check", "update", "clean", "all":
		return true
	default:
		return false
	}
}

// releaseNoticeSuppressed reports the flag/env combinations that suppress the
// notice without any network call. It reuses the shared auto-upgrade gate so
// the notice and the startup self-update never disagree.
func releaseNoticeSuppressed(jsonMode, skipFlag bool) bool {
	return jsonMode || autoUpgradeSuppressed(skipFlag)
}
