package cleaner

import (
	"fmt"

	"github.com/lgldsilva/updash/internal/model"
)

// ContainerRemovalSummary reports confirmed removals, independent of measured space.
func ContainerRemovalSummary(count int) string {
	if count == 1 {
		return "removed 1 container"
	}
	return fmt.Sprintf("removed %d containers", count)
}

// Summary describes one cleanup result for both the CLI and TUI.
func (r *Result) Summary(formatBytes func(int64) string) string {
	if !r.Success {
		msg := r.Error
		if msg == "" {
			msg = "failed"
		}
		if r.RemovedContainers > 0 {
			return fmt.Sprintf("%s before failure: %s", ContainerRemovalSummary(r.RemovedContainers), msg)
		}
		return msg
	}
	switch {
	case r.BytesFreed > 0:
		return "freed " + formatBytes(r.BytesFreed)
	case r.RemovedContainers > 0:
		return ContainerRemovalSummary(r.RemovedContainers)
	case r.Item.Category == model.CatDockerClean:
		return "completed"
	default:
		return "nothing to remove"
	}
}
