package scanner

import (
	"context"
	"errors"
	"testing"

	"github.com/lgldsilva/updash/internal/model"
)

// A checkupdates failure with stdout is a partial, untrustworthy listing:
// it must not be reported as outdated rows (nor as "up to date").
func TestPacmanOfficialRepoUpdates_FailureWithStdoutIsUnverified(t *testing.T) {
	cases := []struct {
		name string
		err  error
	}{
		{"exit 1 with partial stdout", errors.New("exit status 1")},
		{"exit 2 with stdout is not none-pending", errors.New("exit status 2")},
		{"other exit with stdout", errors.New("exit status 3")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			enableMocks()
			defer disableMocks()
			setMock("checkupdates", nil, "btop 1.3.0 -> 1.5.0\n", tc.err)

			items, probe := pacmanOfficialRepoUpdates(context.Background())
			if len(items) != 0 {
				t.Fatalf("partial checkupdates must not yield outdated rows, got %+v", items)
			}
			if probe == nil || probe.Status != model.StatusUnverified {
				t.Fatalf("want an unverified probe item, got %+v", probe)
			}
		})
	}
}

func TestPacmanOfficialRepoUpdates_NoneLeftIsNotAnItem(t *testing.T) {
	enableMocks()
	defer disableMocks()
	setMock("checkupdates", nil, "", errors.New("exit status 2"))

	items, probe := pacmanOfficialRepoUpdates(context.Background())
	if len(items) != 0 || probe != nil {
		t.Fatalf("exit 2 without output means nothing pending, got items=%+v probe=%+v", items, probe)
	}
}

func TestPacmanOfficialRepoUpdates_MissingBinaryFallsBackToQu(t *testing.T) {
	enableMocks()
	defer disableMocks()
	setMock("checkupdates", nil, "btop 1.3.0 -> 1.5.0\n", errors.New("executable file not found"))
	setMock("pacman", []string{"-Qu"}, "btop 1.3.0 -> 1.5.0\n", nil)

	items, probe := pacmanOfficialRepoUpdates(context.Background())
	if probe != nil || len(items) != 1 || items[0].Status != model.StatusOutdated {
		t.Fatalf("missing checkupdates must still fall back to pacman -Qu, got items=%+v probe=%+v", items, probe)
	}
}

func TestPacmanScan_CheckupdatesPartialStdoutIsUnverifiedInSource(t *testing.T) {
	enableMocks()
	defer disableMocks()
	setMock("checkupdates", nil, "btop 1.3.0 -> 1.5.0\n", errors.New("exit status 1"))
	setMock("yay", []string{"-Qua"}, "", nil)

	items, err := (&PacmanSource{}).Scan(context.Background(), model.PlatformInfo{HasYay: true})
	if err != nil {
		t.Fatalf("Scan failed: %v", err)
	}
	for _, it := range items {
		if it.Status == model.StatusOutdated {
			t.Fatalf("partial checkupdates leaked an outdated row: %+v", it)
		}
	}
	if len(items) != 1 || items[0].Status != model.StatusUnverified {
		t.Fatalf("want a single unverified row, got %+v", items)
	}
}
