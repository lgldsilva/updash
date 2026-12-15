package cleaner

import (
	"context"
	"testing"

	"github.com/lgldsilva/updash/internal/model"
)

// C5/C8/C9: exact-name routing, opt-ins for volumes and snap-retain, and the
// disk-pressure prune that spares containers, networks and volumes.

func TestCacheMeasurePaths_PackageItemsMeasureNothing(t *testing.T) {
	for _, name := range []string{"apt-autoremove", "pacman-orphans", "snap-retain"} {
		if got := cacheMeasurePaths(&model.Item{Name: name}); got != nil {
			t.Fatalf("%s must not measure a cache directory, got %v", name, got)
		}
	}
}

func TestSnapRetain_NeedsOptIn(t *testing.T) {
	t.Setenv("UPDASH_SNAP_RETAIN", "")
	log := recordExec(t)
	item := &model.Item{Name: "snap-retain", Category: model.CatCache}
	r := cleanCache(context.Background(), item, SilentOptions())
	if !r.Success || item.Status != model.StatusInfo || log.joined() != "" {
		t.Fatalf("snap-retain without opt-in must not run: success=%v status=%s log=%q", r.Success, item.Status, log.joined())
	}
}

func TestSnapRetain_RunsWithOptIn(t *testing.T) {
	t.Setenv("UPDASH_SNAP_RETAIN", "1")
	log := recordExec(t)
	item := &model.Item{Name: "snap-retain", Category: model.CatCache}
	r := cleanCache(context.Background(), item, SilentOptions())
	if !r.Success || log.joined() != "sudo snap set system refresh.retain=2\n" {
		t.Fatalf("snap-retain with opt-in: success=%v log=%q", r.Success, log.joined())
	}
}

func TestDockerVolumes_NeedOptIn(t *testing.T) {
	t.Setenv("UPDASH_DOCKER_VOLUME_PRUNE", "")
	log := recordExec(t)
	item := &model.Item{Name: "docker local volumes", Category: model.CatDockerClean}
	r := cleanDocker(context.Background(), item, SilentOptions())
	if !r.Success || item.Status != model.StatusInfo || log.joined() != "" {
		t.Fatalf("volumes without opt-in must not be pruned: success=%v status=%s log=%q", r.Success, item.Status, log.joined())
	}
}

func TestDockerVolumes_PruneWithOptIn(t *testing.T) {
	t.Setenv("UPDASH_DOCKER_VOLUME_PRUNE", "1")
	log := recordExec(t)
	item := &model.Item{Name: "docker local volumes", Category: model.CatDockerClean}
	r := cleanDocker(context.Background(), item, SilentOptions())
	if !r.Success || log.joined() != "docker volume prune -f\n" {
		t.Fatalf("volumes with opt-in: success=%v log=%q", r.Success, log.joined())
	}
}

func TestDiskPressure_PrunesImagesAndBuilderOnly(t *testing.T) {
	log := recordExec(t)
	item := &model.Item{Name: "disk-pressure", Category: model.CatHomelabClean}
	r := cleanHomelab(context.Background(), item, SilentOptions())
	want := "docker image prune -af\ndocker builder prune -af\n"
	if !r.Success || log.joined() != want {
		t.Fatalf("disk-pressure: success=%v error=%q\ngot:\n%s\nwant:\n%s", r.Success, r.Error, log.joined(), want)
	}
}

func TestDiskPressure_StopsAfterFailedStep(t *testing.T) {
	t.Setenv(fakeFailEnv, "image")
	log := recordExec(t)
	item := &model.Item{Name: "disk-pressure", Category: model.CatHomelabClean}
	r := cleanHomelab(context.Background(), item, SilentOptions())
	if r.Success || item.Status != model.StatusError {
		t.Fatalf("failed image prune must fail the item, got success=%v status=%s", r.Success, item.Status)
	}
	if log.joined() != "docker image prune -af\n" {
		t.Fatalf("builder prune must not run after a failed step, log=%q", log.joined())
	}
}
