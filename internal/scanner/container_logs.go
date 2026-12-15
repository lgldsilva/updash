package scanner

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/lgldsilva/updash/internal/config"
	"github.com/lgldsilva/updash/internal/model"
	"github.com/lgldsilva/updash/internal/sizefmt"
)

const containerLogsName = "container-logs"

// scanContainerLogItem measures the json-file log of every container. It is a
// candidate only when some log exceeds the threshold, and its Paths are exactly
// those oversized logs. Any failure to measure is an informational item: the
// reason goes in CurrentVer and Log stays empty, so the CLI does not print
// "Nothing to clean" for an unmeasured state.
func scanContainerLogItem(ctx context.Context, plat model.PlatformInfo) []*model.Item {
	if !plat.HasDocker {
		return nil
	}
	maxMB := config.ContainerLogMaxMB()
	paths, reason := containerLogPaths(ctx)
	if reason != "" {
		return []*model.Item{containerLogInfo(reason)}
	}
	over, total, reason := oversizedContainerLogs(paths, int64(maxMB)*1024*1024)
	if reason != "" {
		return []*model.Item{containerLogInfo(reason)}
	}
	if len(over) == 0 {
		return nil
	}
	size := sizefmt.Format(total)
	return []*model.Item{{
		Name:         containerLogsName,
		Category:     model.CatHomelabClean,
		CurrentVer:   size,
		Status:       model.StatusCleanCandidate,
		Reclaimable:  size,
		RemoveCount:  len(over),
		KeepPolicy:   fmt.Sprintf("truncate logs > %dMB", maxMB),
		AvailableVer: fmt.Sprintf("%d log(s)", len(over)),
		Paths:        over,
	}}
}

// containerLogInfo is the informational row for a container-log state that
// could not be measured or does not need cleaning.
func containerLogInfo(reason string) *model.Item {
	return &model.Item{
		Name:       containerLogsName,
		Category:   model.CatHomelabClean,
		Status:     model.StatusInfo,
		CurrentVer: reason,
	}
}

// containerLogPaths lists the json-file log path of every container. A
// container without a file log driver (empty LogPath) has nothing to measure.
// A non-empty reason means the listing itself could not be trusted.
func containerLogPaths(ctx context.Context) ([]string, string) {
	out, err := execCommand(ctx, binDocker, "ps", "-aq")
	if err != nil {
		return nil, containerLogReason("docker unavailable", err)
	}
	var paths []string
	for _, id := range strings.Fields(string(out)) {
		logOut, err := execCommand(ctx, binDocker, "inspect", "--format", "{{.LogPath}}", id)
		if err != nil {
			return nil, containerLogReason("cannot inspect container "+id, err)
		}
		if p := strings.TrimSpace(string(logOut)); p != "" {
			paths = append(paths, p)
		}
	}
	return paths, ""
}

// oversizedContainerLogs stats each log path. It returns the paths above
// maxBytes and their total size, or a reason when any log cannot be measured.
func oversizedContainerLogs(paths []string, maxBytes int64) ([]string, int64, string) {
	var over []string
	var total int64
	for _, p := range paths {
		fi, err := os.Stat(p)
		if err != nil {
			return nil, 0, statReason(p, err)
		}
		if fi.Size() > maxBytes {
			over = append(over, p)
			total += fi.Size()
		}
	}
	return over, total, ""
}

func statReason(path string, err error) string {
	switch {
	case errors.Is(err, os.ErrNotExist):
		return "log path missing on host: " + path
	case errors.Is(err, os.ErrPermission):
		return "permission denied measuring " + path
	default:
		return "cannot measure " + path + ": " + err.Error()
	}
}

func containerLogReason(prefix string, err error) string {
	if msg := errCause(err); msg != "" {
		return prefix + ": " + msg
	}
	return prefix
}
