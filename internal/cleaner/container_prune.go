package cleaner

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/lgldsilva/updash/internal/config"
	"github.com/lgldsilva/updash/internal/model"
)

var fullContainerID = regexp.MustCompile("^[a-f0-9]{64}$")

func cleanWithoutPrune(ctx context.Context, item *model.Item) *Result {
	if !strings.Contains(item.Name, "container") {
		return optOutResult(item, config.DockerResourceKeepPolicy(item.Name))
	}
	p := config.ContainerPrunePolicy()
	if p.Skip {
		return optOutResult(item, p.Description())
	}
	result := &Result{Item: item}
	err := p.Err
	if err == nil {
		err = removeStopped(ctx, p, result)
	}
	if err != nil {
		item.Status = model.StatusError
		result.Error = err.Error()
		return result
	}
	item.Status = model.StatusCleaned
	result.Success = true
	return result
}

func dockerOutput(ctx context.Context, args ...string) ([]byte, error) {
	if err := gateErr(ctx); err != nil {
		return nil, err
	}
	out, err := commandContext(ctx, cleanerDocker, args...).Output()
	if err != nil {
		return nil, fmt.Errorf("docker %s: %w", strings.Join(args, " "), err)
	}
	return out, nil
}

func removeStopped(ctx context.Context, p config.ContainerPolicy, result *Result) error {
	var log strings.Builder
	defer func() { result.Output = log.String() }()
	clock, err := dockerOutput(ctx, "info", "--format", "{{.SystemTime}}")
	if err != nil {
		return err
	}
	now, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(string(clock)))
	if err != nil {
		return fmt.Errorf("docker daemon time: %w", err)
	}
	ids, err := dockerOutput(ctx, "ps", "-aq", "--no-trunc", "--filter", "status=exited", "--filter", "status=dead", "--filter", "status=created")
	if err != nil {
		return err
	}
	cutoff := now.Add(-p.Duration)
	for _, id := range strings.Fields(string(ids)) {
		eligible, err := inspectStopped(ctx, id, cutoff, p)
		if err != nil {
			return err
		}
		if !eligible {
			continue
		}
		// No -f: Docker must refuse if the container has started since inspect.
		if _, err := dockerOutput(ctx, "rm", id); err != nil {
			return err
		}
		result.RemovedContainers++
		fmt.Fprintln(&log, id)
	}
	return nil
}

type containerInspection struct {
	ID      string `json:"Id"`
	Created time.Time
	State   struct{ Status string }
	Config  struct{ Labels json.RawMessage }
}

func inspectStopped(ctx context.Context, id string, cutoff time.Time, p config.ContainerPolicy) (bool, error) {
	if !fullContainerID.MatchString(id) {
		return false, fmt.Errorf("invalid Docker container ID")
	}
	raw, err := dockerOutput(ctx, "container", "inspect", id)
	if err != nil {
		return false, err
	}
	var rows []containerInspection
	if err := json.Unmarshal(raw, &rows); err != nil || len(rows) != 1 || rows[0].ID != id || rows[0].Created.IsZero() {
		return false, fmt.Errorf("invalid docker inspect result for %s", id)
	}
	c := rows[0]
	switch c.State.Status {
	case "running", "paused", "restarting", "removing":
		return false, nil
	case "created", "exited", "dead":
	default:
		return false, fmt.Errorf("unknown state for %s", id)
	}
	var labels map[string]string
	if err := json.Unmarshal(c.Config.Labels, &labels); err != nil {
		return false, fmt.Errorf("invalid labels for %s: %w", id, err)
	}
	return c.Created.Before(cutoff) && !p.Protects(labels), nil
}
