package cleaner

import (
	"context"
	"strings"

	"github.com/lgldsilva/updash/internal/model"
	"github.com/lgldsilva/updash/internal/sizefmt"
)

// cleanDiskPressure replaces `docker system prune -af` (C9). It prunes unused
// images and the build cache only. Stopped containers, networks and volumes
// are not touched, and a failed step stops the rest.
func cleanDiskPressure(ctx context.Context, item *model.Item, opts Options) *Result {
	var out strings.Builder
	var freed int64
	for i, argv := range diskPressureSteps {
		if err := gateErr(ctx); err != nil {
			item.Status = model.StatusError
			out.WriteString(cancelledLeft(len(diskPressureSteps)-i) + "\n")
			return &Result{Item: item, Success: false, Error: err.Error(), Output: out.String(), BytesFreed: freed}
		}
		step := executeCmd(ctx, item, commandContext(ctx, cleanerDocker, argv...), opts)
		out.WriteString(step.Output)
		if !step.Success {
			return &Result{Item: item, Success: false, Error: step.Error, Output: out.String(), BytesFreed: freed}
		}
		freed += sizefmt.ParseDockerFreed(step.Output)
	}
	item.Status = model.StatusCleaned
	item.Freed = FormatBytes(freed)
	return &Result{Item: item, Success: true, Output: out.String(), BytesFreed: freed}
}
