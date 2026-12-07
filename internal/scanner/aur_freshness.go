package scanner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/lgldsilva/updash/internal/model"
	"github.com/lgldsilva/updash/internal/upgrade"
)

const (
	// envAURRPCBase overrides the AUR RPC v5 base URL (a plain http:// base
	// is accepted for test fixtures, exactly like UPDASH_UPDATE_API).
	envAURRPCBase = "UPDASH_AUR_RPC"
	// aurRPCDefaultBase is the official AUR RPC v5 endpoint.
	aurRPCDefaultBase = "https://aur.archlinux.org/rpc/v5"
	// aurRPCBatchSize caps the names per info call: one call per run sits
	// well inside the AUR GET URI limits (ArchWiki: ~8 KiB URI) and the
	// daily per-IP request budget.
	aurRPCBatchSize = 40
	// aurRPCBodyLimit caps how much of an RPC response is read into memory.
	aurRPCBodyLimit = int64(1 << 20) // 1 MiB
	// aurProbeMaxRedirects bounds redirect chains for freshness probes
	// (P2's RPC answers directly; P3's GitHub HEAD follows hops).
	aurProbeMaxRedirects = 3
)

// aurFreshnessDeadline is the shared P2+P3 budget: the freshness work runs
// concurrently with checkupdates/`yay -Qua` under this deadline, derived
// from the scan ctx. Var so hermetic tests can shrink it.
var aurFreshnessDeadline = 6 * time.Second

// safeAURVersion guards untrusted strings printed in a row's Log: a Version
// outside this set (control characters included) drops the row.
var safeAURVersion = regexp.MustCompile(`^[A-Za-z0-9._+-]+$`)

// Seams for the AUR freshness HTTP probes, real by default. TestMain
// (mock_test.go) replaces both with strict mocks, so no unit test reaches
// the network; the live test restores the real implementations.
var (
	aurHTTPGet  = realAURHTTPGet
	aurHTTPHead = realAURHTTPHead
)

// The real seam implementations share one client per scan (never one
// transport per request). Only the pacman source runs freshness probes,
// one scan at a time; the mutex keeps even an accidental overlap safe.
var (
	aurClientMu   sync.Mutex
	aurHTTPClient *http.Client
)

func currentAURClient() (*http.Client, bool) {
	aurClientMu.Lock()
	defer aurClientMu.Unlock()
	if aurHTTPClient == nil {
		return nil, false
	}
	return aurHTTPClient, true
}

// installAURHTTPClient installs the shared per-scan client and returns a
// restore func that hands back any previous client and closes this scan
// client's idle connections when the freshness work ends.
func installAURHTTPClient(client *http.Client) func() {
	aurClientMu.Lock()
	prev := aurHTTPClient
	aurHTTPClient = client
	aurClientMu.Unlock()
	return func() {
		aurClientMu.Lock()
		if aurHTTPClient == client {
			aurHTTPClient = prev
		}
		aurClientMu.Unlock()
		client.CloseIdleConnections()
	}
}

// newAURClient builds the shared bounded probe client: the upgrade trust
// model (TLS 1.2+, UPDASH_TLS_CA_CERT honoured, redirect cap, never a zero
// Config) plus proxy-environment support, with the shared freshness budget
// as the client timeout.
func newAURClient() *http.Client {
	client := upgrade.BoundedClientWithProxy(upgrade.EffectiveConfig(), aurProbeMaxRedirects)
	client.Timeout = aurFreshnessDeadline
	return client
}

func realAURHTTPGet(ctx context.Context, rawURL string, limit int64) ([]byte, error) {
	client, ok := currentAURClient()
	if !ok {
		return nil, errors.New("no AUR http client installed")
	}
	return upgrade.HTTPGetLimited(ctx, client, rawURL, "", limit)
}

// realAURHTTPHead issues a bounded HEAD request and reads no body. Declared
// now because P3 (GitHub /releases/latest redirect resolution) reuses the
// same client and deadline; the RPC GET never issues one.
func realAURHTTPHead(ctx context.Context, rawURL string) (string, int, error) {
	client, ok := currentAURClient()
	if !ok {
		return "", 0, errors.New("no AUR http client installed")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, rawURL, nil)
	if err != nil {
		return "", 0, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	final := ""
	if resp.Request != nil && resp.Request.URL != nil {
		final = resp.Request.URL.String()
	}
	return final, resp.StatusCode, nil
}

// aurFreshness runs the AUR probes concurrently with the yay probes and is
// joined after `yay -Qua` returns.
type aurFreshness struct {
	done chan []*model.Item
}

// startAURFreshness launches the freshness work for the foreign packages
// listed by `pacman -Qm`. An empty listing starts nothing.
func startAURFreshness(ctx context.Context, foreign map[string]string) *aurFreshness {
	if len(foreign) == 0 {
		return nil
	}
	f := &aurFreshness{done: make(chan []*model.Item, 1)}
	go func() {
		f.done <- fetchAURFlagged(ctx, foreign)
	}()
	return f
}

// join waits for the freshness work; a nil work returns no rows.
func (f *aurFreshness) join() []*model.Item {
	if f == nil {
		return nil
	}
	return <-f.done
}

// fetchAURFlagged asks the AUR RPC v5 info endpoint, in batches, which
// foreign packages are flagged out-of-date, then (unless opted out) runs
// the upstream release phase over the same results. Every failure is
// silent: a failing batch produces no rows (earlier batches keep theirs —
// partial coverage), and the `yay -Qua` result stays the only pacman truth.
// P3 consumes the results of the batches that succeeded — a failed RPC
// leaves no results, so no HEAD probes happen either.
func fetchAURFlagged(ctx context.Context, foreign map[string]string) []*model.Item {
	if len(foreign) == 0 {
		return nil
	}
	freshCtx, cancel := context.WithTimeout(ctx, aurFreshnessDeadline)
	defer cancel()
	if freshCtx.Err() != nil {
		return nil // the scan ctx died first: no client install (no CA read, no warning), no RPC
	}
	restore := installAURHTTPClient(newAURClient())
	defer restore()

	var rows []*model.Item
	var results []aurInfoResult
	names := sortedAURNames(foreign)
	for _, batch := range splitAURBatches(names, aurRPCBatchSize) {
		if freshCtx.Err() != nil {
			break // deadline or cancelled scan ctx: silence for the rest
		}
		got, batchResults, err := aurInfoBatch(freshCtx, batch, foreign)
		if err != nil {
			break // the failing batch contributes no rows; earlier ones stay
		}
		results = append(results, batchResults...)
		rows = append(rows, got...)
	}
	if aurUpstreamEnabled() {
		// Priority flagged > upstream: skip names already rowed.
		rows = append(rows, fetchAURUpstream(freshCtx, results, foreign, rowNames(rows))...)
	}
	return rows
}

// rowNames collects the names already present in a row list, for the
// one-row-per-package priority rules.
func rowNames(items []*model.Item) map[string]struct{} {
	seen := make(map[string]struct{}, len(items))
	for _, it := range items {
		seen[it.Name] = struct{}{}
	}
	return seen
}

// aurInfoBatch queries one batch of names and returns its flagged rows
// together with the raw results (the P3 upstream phase consumes the URL
// and Version fields of the same response — no second RPC call).
func aurInfoBatch(ctx context.Context, names []string, foreign map[string]string) ([]*model.Item, []aurInfoResult, error) {
	raw, err := aurInfoURL(aurRPCBase(), names)
	if err != nil {
		return nil, nil, err
	}
	body, err := aurHTTPGet(ctx, raw, aurRPCBodyLimit)
	if err != nil {
		return nil, nil, err
	}
	resp, err := parseAURInfoResponse(body)
	if err != nil {
		return nil, nil, err
	}
	return aurFlaggedItems(resp.Results, foreign), resp.Results, nil
}

func aurRPCBase() string {
	if base := os.Getenv(envAURRPCBase); base != "" {
		return base
	}
	return aurRPCDefaultBase
}

// aurInfoURL builds <base>/info?arg[]=<name>… with net/url — package names
// are never concatenated into the query string by hand.
func aurInfoURL(base string, names []string) (string, error) {
	u, err := url.Parse(base)
	if err != nil {
		return "", fmt.Errorf("parse AUR RPC base: %w", err)
	}
	u.Path = strings.TrimSuffix(u.Path, "/") + "/info"
	q := u.Query()
	for _, name := range names {
		q.Add("arg[]", name)
	}
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// splitAURBatches chops the names into batches of at most size entries.
func splitAURBatches(names []string, size int) [][]string {
	var batches [][]string
	for start := 0; start < len(names); start += size {
		end := start + size
		if end > len(names) {
			end = len(names)
		}
		batches = append(batches, names[start:end])
	}
	return batches
}

// sortedAURNames makes the batch composition deterministic (map iteration
// order is random), so a partial-coverage run is reproducible.
func sortedAURNames(foreign map[string]string) []string {
	names := make([]string, 0, len(foreign))
	for name := range foreign {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// aurInfoResult is the slice of an RPC result updash needs. OutOfDate stays
// raw so a non-numeric flag fails closed for that package only, instead of
// failing the whole response.
type aurInfoResult struct {
	Name      string          `json:"Name"`
	Version   string          `json:"Version"`
	URL       string          `json:"URL"`
	OutOfDate json.RawMessage `json:"OutOfDate"`
}

type aurInfoResponse struct {
	Version     int             `json:"version"`
	Type        string          `json:"type"`
	ResultCount int             `json:"resultcount"`
	Results     []aurInfoResult `json:"results"`
}

func parseAURInfoResponse(body []byte) (*aurInfoResponse, error) {
	var resp aurInfoResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("decode AUR RPC response: %w", err)
	}
	return &resp, nil
}

// parseAURFlagTime decodes the flexible OutOfDate field: a unix timestamp,
// integral or float (both 1796577935 and 1796577935.0 parse); null (not
// flagged), anything else, a negative value (raw -1 would render as 1969)
// and a value past the int64 range (float conversion would silently
// saturate) fail closed — no row for that package.
func parseAURFlagTime(raw json.RawMessage) (time.Time, bool) {
	s := strings.TrimSpace(string(raw))
	if s == "" || s == "null" {
		return time.Time{}, false
	}
	if secs, err := strconv.ParseInt(s, 10, 64); err == nil {
		if secs < 0 {
			return time.Time{}, false
		}
		return time.Unix(secs, 0).UTC(), true
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(f) || f < 0 || f > float64(math.MaxInt64) {
		return time.Time{}, false
	}
	return time.Unix(int64(f), 0).UTC(), true
}

// aurFlaggedItems builds one info row per requested foreign package present
// in the RPC results under exactly its requested Name with a non-null
// OutOfDate. Results under other names (AUR-side mismatch) and packages
// pacman -Qm never listed (locally built) are ignored.
func aurFlaggedItems(results []aurInfoResult, foreign map[string]string) []*model.Item {
	var items []*model.Item
	for _, res := range results {
		installed, requested := foreign[res.Name]
		if !requested {
			continue
		}
		if it := aurFlaggedItem(res, installed); it != nil {
			items = append(items, it)
		}
	}
	return items
}

// aurFlaggedItem renders one flagged row, or nil when the package is not
// flagged (null OutOfDate), the flag does not parse, or the RPC Version
// carries characters the terminal must never see.
func aurFlaggedItem(res aurInfoResult, installed string) *model.Item {
	when, ok := parseAURFlagTime(res.OutOfDate)
	if !ok {
		return nil
	}
	if !safeAURVersion.MatchString(res.Version) {
		return nil
	}
	return &model.Item{
		Name:       res.Name,
		Category:   model.CatPacman,
		CurrentVer: installed, // from pacman -Qm, never from the RPC
		Status:     model.StatusInfo,
		Log: fmt.Sprintf("flagged out-of-date in AUR since %s (AUR %s; not fixable by -Syu)",
			when.Format("2006-01-02"), res.Version),
	}
}
