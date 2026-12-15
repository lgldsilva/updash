package scanner

import (
	"context"
	"errors"
	"testing"

	"github.com/lgldsilva/updash/internal/model"
)

// Docker prints Reclaimable as "<size> (<pct>%)". A numerically zero value
// (e.g. "0B (0%)") is not a cleanup candidate, however it is spelled.
func TestDockerCleanScan_NumericZeroReclaimIsNotCandidate(t *testing.T) {
	enableMocks()
	defer disableMocks()
	dfArgs := []string{"system", "df", "--format", "{{.Type}}\t{{.Size}}\t{{.Reclaimable}}"}
	setMock("docker", dfArgs, "Images\t2\t0B (0%)\nBuild Cache\t3\t0.0B (0%)\nContainers\t1\t0", nil)

	items, err := (&DockerCleanSource{}).Scan(context.Background(), model.PlatformInfo{})
	if err != nil {
		t.Fatalf("Scan failed: %v", err)
	}
	for _, it := range items {
		if it.Status == model.StatusCleanCandidate {
			t.Fatalf("zero reclaimable must not be a candidate, got %+v", it)
		}
	}
	if len(items) != 1 || items[0].CurrentVer != "nothing to clean" {
		t.Fatalf("expected the nothing-to-clean row, got %+v", items)
	}
}

func TestDockerCleanScan_NonZeroReclaimWithPercentIsCandidate(t *testing.T) {
	enableMocks()
	defer disableMocks()
	dfArgs := []string{"system", "df", "--format", "{{.Type}}\t{{.Size}}\t{{.Reclaimable}}"}
	setMock("docker", dfArgs, "Build Cache\t16GB\t15.2GB (95%)\nImages\t2\t0B (0%)", nil)

	items, _ := (&DockerCleanSource{}).Scan(context.Background(), model.PlatformInfo{})
	if len(items) != 1 || items[0].Status != model.StatusCleanCandidate || items[0].Name != "docker build cache" {
		t.Fatalf("expected only the build cache candidate, got %+v", items)
	}
}

func TestDockerCleanScan_DfErrorStaysInformational(t *testing.T) {
	enableMocks()
	defer disableMocks()
	dfArgs := []string{"system", "df", "--format", "{{.Type}}\t{{.Size}}\t{{.Reclaimable}}"}
	setMock("docker", dfArgs, "", errors.New("exit status 1"))

	items, _ := (&DockerCleanSource{}).Scan(context.Background(), model.PlatformInfo{})
	if len(items) != 1 || items[0].Status != model.StatusInfo {
		t.Fatalf("expected informational row, got %+v", items)
	}
}
