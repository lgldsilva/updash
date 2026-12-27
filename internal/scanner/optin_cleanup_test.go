package scanner

import (
	"context"
	"errors"
	"os/exec"
	"reflect"
	"strings"
	"testing"

	"github.com/lgldsilva/updash/internal/model"
)

// exitStatusErr returns a real *exec.ExitError with the given code. The
// fixture is a shell one-liner, never a package manager.
func exitStatusErr(t *testing.T, code string) error {
	t.Helper()
	err := exec.CommandContext(t.Context(), "sh", "-c", "exit "+code).Run()
	if err == nil {
		t.Fatal("expected a non-zero exit fixture")
	}
	return err
}

func captureEnvExec(t *testing.T) *[]string {
	t.Helper()
	enableMocks()
	t.Cleanup(disableMocks)
	var seen []string
	execCommandEnv = func(ctx context.Context, env []string, name string, args ...string) ([]byte, error) {
		seen = env
		return mockExecCommand(ctx, name, args...)
	}
	return &seen
}

func TestAptAutoremove_OptOutListsNothing(t *testing.T) {
	enableMocks()
	defer disableMocks()
	t.Setenv("UPDASH_PACKAGE_REMOVAL", "")
	setMock("apt-get", []string{"-s", "autoremove"}, "Remv foo [1.0]\n", nil)

	if it := aptAutoremoveItem(t.Context()); it != nil {
		t.Fatalf("apt-autoremove must not be listed without UPDASH_PACKAGE_REMOVAL: %+v", it)
	}
}

func TestAptAutoremove_ListsExactSimulatedNames(t *testing.T) {
	seenEnv := captureEnvExec(t)
	t.Setenv("UPDASH_PACKAGE_REMOVAL", "1")
	setMock("apt-get", []string{"-s", "autoremove"},
		"Reading package lists...\nThe following packages will be REMOVED:\n  foo bar\n"+
			"Remv foo [1.0] (1.1 Ubuntu:24.04)\nRemv bar [2.0]\n", nil)

	it := aptAutoremoveItem(t.Context())
	if it == nil {
		t.Fatal("expected an apt-autoremove item")
	}
	if it.Name != "apt-autoremove" || it.Category != model.CatCache || it.Status != model.StatusCleanCandidate {
		t.Fatalf("unexpected item: %+v", it)
	}
	if want := []string{"foo", "bar"}; !reflect.DeepEqual(it.Details, want) {
		t.Fatalf("Details = %v, want %v", it.Details, want)
	}
	if it.RemoveCount != 2 {
		t.Fatalf("RemoveCount = %d, want 2", it.RemoveCount)
	}
	if !containsEnv(*seenEnv, "LC_ALL=C") {
		t.Fatalf("apt-get simulation must run with LC_ALL=C, env=%v", *seenEnv)
	}
}

func TestAptAutoremove_NothingToRemoveIsNil(t *testing.T) {
	enableMocks()
	defer disableMocks()
	t.Setenv("UPDASH_PACKAGE_REMOVAL", "1")
	setMock("apt-get", []string{"-s", "autoremove"}, "0 upgraded, 0 newly installed, 0 to remove\n", nil)

	if it := aptAutoremoveItem(t.Context()); it != nil {
		t.Fatalf("no Remv lines must mean no item: %+v", it)
	}
}

func TestAptAutoremove_SimulationFailureIsUnverified(t *testing.T) {
	enableMocks()
	defer disableMocks()
	t.Setenv("UPDASH_PACKAGE_REMOVAL", "1")
	setMock("apt-get", []string{"-s", "autoremove"}, "", errors.New("dpkg lock busy"))

	it := aptAutoremoveItem(t.Context())
	if it == nil || it.Status != model.StatusUnverified {
		t.Fatalf("a failed simulation must be unverified, got %+v", it)
	}
	if len(it.Details) != 0 {
		t.Fatalf("unverified item must not carry removable names: %v", it.Details)
	}
}

func TestPacmanOrphans_OptOutScansNothing(t *testing.T) {
	enableMocks()
	defer disableMocks()
	t.Setenv("UPDASH_PACKAGE_REMOVAL", "")
	setMock("pacman", []string{"-Qtdq"}, "leftover-lib\n", nil)

	if it := (&PacmanCleanSource{}).scanOrphans(t.Context()); it != nil {
		t.Fatalf("pacman-orphans must not be listed without UPDASH_PACKAGE_REMOVAL: %+v", it)
	}
}

func TestPacmanOrphans_DetailsIncludeRecursiveClosure(t *testing.T) {
	enableMocks()
	defer disableMocks()
	t.Setenv("UPDASH_PACKAGE_REMOVAL", "1")
	setMock("pacman", []string{"-Qtdq"}, "orphan-a\n", nil)
	setMock("pacman", []string{"-Rs", "--print", "--print-format", "%n", "orphan-a"}, "orphan-a\ndep-b\n", nil)

	it := (&PacmanCleanSource{}).scanOrphans(t.Context())
	if it == nil || it.Name != "pacman-orphans" || it.Status != model.StatusCleanCandidate {
		t.Fatalf("unexpected pacman-orphans item: %+v", it)
	}
	if want := []string{"orphan-a", "dep-b"}; !reflect.DeepEqual(it.Details, want) {
		t.Fatalf("Details = %v, want the real -Rs closure %v", it.Details, want)
	}
}

func TestPacmanOrphans_NoMatchExitOneIsNil(t *testing.T) {
	enableMocks()
	defer disableMocks()
	t.Setenv("UPDASH_PACKAGE_REMOVAL", "1")
	setMock("pacman", []string{"-Qtdq"}, "", exitStatusErr(t, "1"))

	if it := (&PacmanCleanSource{}).scanOrphans(t.Context()); it != nil {
		t.Fatalf("pacman -Qtdq exit 1 with no output means no orphans: %+v", it)
	}
}

func TestPacmanOrphans_QueryFailureIsUnverified(t *testing.T) {
	enableMocks()
	defer disableMocks()
	t.Setenv("UPDASH_PACKAGE_REMOVAL", "1")
	setMock("pacman", []string{"-Qtdq"}, "", exitStatusErr(t, "2"))

	it := (&PacmanCleanSource{}).scanOrphans(t.Context())
	if it == nil || it.Status != model.StatusUnverified {
		t.Fatalf("a failed orphan query must be unverified, got %+v", it)
	}
}

func TestPacmanOrphans_ClosureFailureIsUnverified(t *testing.T) {
	enableMocks()
	defer disableMocks()
	t.Setenv("UPDASH_PACKAGE_REMOVAL", "1")
	setMock("pacman", []string{"-Qtdq"}, "orphan-a\n", nil)
	setMock("pacman", []string{"-Rs", "--print", "--print-format", "%n", "orphan-a"}, "", errors.New("db locked"))

	it := (&PacmanCleanSource{}).scanOrphans(t.Context())
	if it == nil || it.Status != model.StatusUnverified || len(it.Details) != 0 {
		t.Fatalf("a failed closure query must be unverified without names, got %+v", it)
	}
}

func TestDockerVolumes_OptOutIsInformational(t *testing.T) {
	enableMocks()
	defer disableMocks()
	t.Setenv("UPDASH_DOCKER_VOLUME_PRUNE", "")
	t.Setenv("UPDASH_DOCKER_EPHEMERAL_PATTERNS", "")
	setMock("docker", dfArgs(), "Local Volumes\t2GB\t1GB\nImages\t1GB\t500MB\n", nil)

	items, err := (&DockerCleanSource{}).Scan(t.Context(), model.PlatformInfo{})
	if err != nil {
		t.Fatal(err)
	}
	vol := findItem(items, "docker local volumes")
	if vol == nil {
		t.Fatalf("expected a docker local volumes line, got %+v", items)
	}
	if vol.Status == model.StatusCleanCandidate || vol.Log == "" {
		t.Fatalf("volumes must be an informational line with a reason without the opt-in: %+v", vol)
	}
	if img := findItem(items, "docker images"); img == nil || img.Status != model.StatusCleanCandidate {
		t.Fatalf("images must stay a candidate: %+v", items)
	}
}

func TestDockerVolumes_OptInIsCandidate(t *testing.T) {
	enableMocks()
	defer disableMocks()
	t.Setenv("UPDASH_DOCKER_VOLUME_PRUNE", "1")
	t.Setenv("UPDASH_DOCKER_EPHEMERAL_PATTERNS", "")
	setMock("docker", dfArgs(), "Local Volumes\t2GB\t1GB\n", nil)

	items, _ := (&DockerCleanSource{}).Scan(t.Context(), model.PlatformInfo{})
	vol := findItem(items, "docker local volumes")
	if vol == nil || vol.Status != model.StatusCleanCandidate {
		t.Fatalf("volumes must be a candidate with UPDASH_DOCKER_VOLUME_PRUNE: %+v", items)
	}
}

func TestSnapRetain_OptOutIsInformational(t *testing.T) {
	t.Setenv("UPDASH_SNAP_RETAIN", "")
	it := snapRetainItem()
	if it.Status == model.StatusCleanCandidate || it.Log == "" {
		t.Fatalf("snap-retain without opt-in must be informational: %+v", it)
	}
}

func TestSnapRetain_OptInIsCandidate(t *testing.T) {
	t.Setenv("UPDASH_SNAP_RETAIN", "1")
	it := snapRetainItem()
	if it.Name != "snap-retain" || it.Status != model.StatusCleanCandidate {
		t.Fatalf("snap-retain with opt-in must be a candidate: %+v", it)
	}
}

func dfArgs() []string {
	return []string{"system", "df", "--format", "{{.Type}}\t{{.Size}}\t{{.Reclaimable}}"}
}

func containsEnv(env []string, want string) bool {
	for _, kv := range env {
		if strings.TrimSpace(kv) == want {
			return true
		}
	}
	return false
}

func TestDockerSkipContainerCandidates(t *testing.T) {
	enableMocks()
	defer disableMocks()
	t.Setenv("UPDASH_DOCKER_EPHEMERAL_PATTERNS", "")
	setMock("docker", dfArgs(), "Containers\t2GB\t1GB\nImages\t1GB\t500MB\n", nil)
	for _, skip := range []string{"yes", "false"} {
		t.Setenv("UPDASH_DOCKER_SKIP_CONTAINER_PRUNE", skip)
		items, err := (&DockerCleanSource{}).Scan(t.Context(), model.PlatformInfo{})
		if err != nil || len(items) != 2 || items[1].Status != model.StatusCleanCandidate {
			t.Fatalf("skip=%s: %v, %v", skip, items, err)
		}
		it := items[0]
		if skip == "yes" {
			if it.Status != model.StatusInfo || it.Reclaimable != "" || !strings.Contains(it.Log, "disabled") {
				t.Fatalf("disabled container cleanup counted: %+v", it)
			}
		} else if it.Status != model.StatusCleanCandidate || it.Reclaimable != "1GB" {
			t.Fatalf("enabled container cleanup missing: %+v", it)
		}
	}
}
