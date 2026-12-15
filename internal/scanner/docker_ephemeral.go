package scanner

import (
	"context"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/lgldsilva/updash/internal/config"
	"github.com/lgldsilva/updash/internal/model"
)

const (
	nameEphemeralReap = "docker ephemeral-reap"
	dockerPSRunFormat = "{{.ID}}\t{{.Names}}\t{{.RunningFor}}"
)

// ephemeralReapItem lists running containers that match the opt-in name
// patterns and are past the TTL. Details holds "name (id)" for each one, so the
// cleaner can act on exactly that set. Returns nil when nothing matches.
func ephemeralReapItem(ctx context.Context) *model.Item {
	patterns := config.DockerEphemeralPatterns()
	if len(patterns) == 0 {
		return nil
	}
	policy := fmt.Sprintf("reap running ephemeral containers matching %s after %dh",
		strings.Join(patterns, ","), config.DockerEphemeralMaxHours())
	out, err := execCommand(ctx, binDocker, "ps", "--filter", "status=running", "--format", dockerPSRunFormat)
	if err != nil {
		return &model.Item{Name: nameEphemeralReap, Category: model.CatDockerClean, Status: model.StatusInfo,
			Log: "docker unavailable: " + errCause(err), KeepPolicy: policy}
	}
	maxAge := time.Duration(config.DockerEphemeralMaxHours()) * time.Hour
	matches := ephemeralMatches(string(out), patterns, maxAge)
	if len(matches) == 0 {
		return nil
	}
	return &model.Item{
		Name:        nameEphemeralReap,
		Category:    model.CatDockerClean,
		Status:      model.StatusCleanCandidate,
		Reclaimable: "leaked test/CI containers",
		RemoveCount: len(matches),
		Details:     matches,
		KeepPolicy:  policy,
	}
}

// ephemeralMatches parses "<id>\t<name>\t<running-for>" lines and keeps the
// containers whose name matches a pattern and whose uptime reaches maxAge.
// Unknown uptime formats are spared, as the cleaner does.
func ephemeralMatches(psOut string, patterns []string, maxAge time.Duration) []string {
	var out []string
	for _, line := range strings.Split(strings.TrimSpace(psOut), "\n") {
		parts := strings.Split(line, "\t")
		if len(parts) != 3 || !ephemeralNameMatches(parts[1], patterns) {
			continue
		}
		age, err := parseDockerRunningFor(parts[2])
		if err != nil || age < maxAge {
			continue
		}
		out = append(out, fmt.Sprintf("%s (%s)", parts[1], parts[0]))
	}
	return out
}

// ephemeralNameMatches matches glob patterns case-insensitively, like docker names.
func ephemeralNameMatches(name string, patterns []string) bool {
	lower := strings.ToLower(name)
	for _, p := range patterns {
		if ok, err := filepath.Match(strings.ToLower(p), lower); err == nil && ok {
			return true
		}
	}
	return false
}

// parseDockerRunningFor converts docker's human RunningFor ("2 days", "3
// hours", "About a minute") into a duration. Unknown units are an error, which
// spares the container.
func parseDockerRunningFor(s string) (time.Duration, error) {
	s = strings.TrimSuffix(strings.TrimPrefix(strings.ToLower(strings.TrimSpace(s)), "about "), " ago")
	fields := strings.Fields(s)
	if len(fields) < 2 {
		return 0, fmt.Errorf("unparsable running-for %q", s)
	}
	value, err := runningForValue(fields[0])
	if err != nil {
		return 0, err
	}
	switch strings.TrimSuffix(fields[1], "s") {
	case "second":
		return time.Duration(value) * time.Second, nil
	case "minute":
		return time.Duration(value) * time.Minute, nil
	case "hour":
		return time.Duration(value) * time.Hour, nil
	case "day":
		return time.Duration(value) * 24 * time.Hour, nil
	case "week", "month", "year":
		// Far beyond any ephemeral TTL, so treated as large.
		return 365 * 24 * time.Hour, nil
	default:
		return 0, fmt.Errorf("unknown running-for unit %q", fields[1])
	}
}

func runningForValue(tok string) (int64, error) {
	if tok == "a" || tok == "an" {
		return 1, nil
	}
	return strconv.ParseInt(tok, 10, 64)
}
