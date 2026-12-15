package cleaner

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/lgldsilva/updash/internal/config"
	"github.com/lgldsilva/updash/internal/model"
	"github.com/lgldsilva/updash/internal/retention"
)

// cleanContainerLogs truncates only the json-file logs that the scan listed in
// item.Paths, and only while they are still over the threshold. Empty Paths
// means nothing is approved, so nothing is truncated. Cancellation is checked
// before each listed log.
func cleanContainerLogs(ctx context.Context, item *model.Item, opts Options) *Result {
	maxBytes := int64(config.ContainerLogMaxMB()) * 1024 * 1024
	var freed int64
	failures := 0
	permSkips := 0
	var b strings.Builder
	for i, p := range item.Paths {
		if err := gateErr(ctx); err != nil {
			failures++
			fmt.Fprintf(&b, "%s\n", cancelledLeft(len(item.Paths)-i))
			break
		}
		ok, before, err := retention.TruncateFileIfOver(p, maxBytes)
		if err != nil {
			// Docker's /var/lib/docker is 0700 root: a non-root run can never
			// touch the json-file logs. That is a permission wall, not a broken
			// cleanup — report it and move on instead of failing the item.
			if errors.Is(err, os.ErrPermission) {
				permSkips++
				fmt.Fprintf(&b, "skip %s: root required to truncate (%v)\n", p, err)
				continue
			}
			failures++
			fmt.Fprintf(&b, "skip %s: %v\n", p, err)
			continue
		}
		if ok {
			freed += before
			fmt.Fprintf(&b, "truncated %s (%s)\n", p, FormatBytes(before))
		}
	}
	if opts.Verbose && b.Len() == 0 {
		b.WriteString("no oversized container logs\n")
	}
	return containerLogsResult(item, freed, failures, permSkips, b.String())
}

// containerLogsResult maps the truncation counters onto the item status.
func containerLogsResult(item *model.Item, freed int64, failures, permSkips int, output string) *Result {
	if failures > 0 {
		item.Status = model.StatusError
		item.Freed = FormatBytes(freed)
		return &Result{Item: item, Success: false, Error: "some container logs could not be inspected or truncated", Output: output, BytesFreed: freed}
	}
	if permSkips > 0 {
		// Nothing failed; the permission wall just kept us out. Surface how
		// to actually reclaim the space as information, and let --clean
		// still count as a success.
		output += rootNote(permSkips)
		item.Status = model.StatusInfo
		item.Freed = FormatBytes(freed)
		return &Result{Item: item, Success: true, Output: output, BytesFreed: freed}
	}
	item.Status = model.StatusCleaned
	item.Freed = FormatBytes(freed)
	return &Result{Item: item, Success: true, Output: output, BytesFreed: freed}
}
