package cleaner

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/lgldsilva/updash/internal/model"
)

const (
	projectsEnv   = "UPDASH_DOCKER_EXCLUDE_PROJECTS"
	skipEnv       = "UPDASH_DOCKER_SKIP_CONTAINER_PRUNE"
	inspectPrefix = "docker container inspect "
	oldTime       = "2020-01-01T00:00:00Z"
)

func containerItem(t *testing.T) *model.Item {
	t.Helper()
	for _, key := range []string{"UPDASH_DOCKER_EXCLUDE_LABELS", "UPDASH_DOCKER_PRESERVE_SABLIER", projectsEnv, skipEnv} {
		t.Setenv(key, "")
	}
	t.Setenv("UPDASH_DOCKER_CONTAINER_MAX_AGE", "24h")
	return &model.Item{Name: "docker containers", Category: model.CatDockerClean}
}

func inspection(id, state, created, labels string) fakeReply {
	return fakeReply{Out: fmt.Sprintf(`[{"Id":"%s","Created":"%s","State":{"Status":"%s"},"Config":{"Labels":%s}}]`, id, created, state, labels)}
}

func TestStoppedSelection(t *testing.T) {
	item := containerItem(t)
	t.Setenv(projectsEnv, "a,b")
	replies := map[string]fakeReply{"docker info": {Out: "2026-01-02T00:00:00Z"}}
	var ids, want []string
	for i, tc := range []struct {
		state, created, labels string
		remove                 bool
	}{
		{"created", oldTime, "null", true}, {"dead", oldTime, "{}", true}, {"exited", oldTime, "{}", true},
		{"exited", oldTime, `{"sablier.enable":"true"}`, false},
		{"exited", oldTime, `{"com.docker.compose.project":"a"}`, false},
		{"exited", oldTime, `{"com.docker.compose.project":"b"}`, false},
		{"running", oldTime, "{}", false}, {"paused", oldTime, "{}", false}, {"restarting", oldTime, "{}", false}, {"removing", oldTime, "{}", false},
		{"exited", "2026-01-01T00:00:00Z", "{}", false}, {"exited", "2026-01-01T00:00:01Z", "{}", false},
	} {
		id := fmt.Sprintf("%064x", i)
		ids = append(ids, id)
		replies[inspectPrefix+id] = inspection(id, tc.state, tc.created, tc.labels)
		if tc.remove {
			want = append(want, id)
		}
	}
	replies["docker ps"] = fakeReply{Out: strings.Join(ids, "\n")}
	setFakeReplies(t, replies)
	log := recordExec(t)
	if plan := Describe(item); len(plan) != 1 || !strings.Contains(plan[0], "keep any match") {
		t.Fatal(plan)
	}
	r := cleanDocker(t.Context(), item, SilentOptions())
	if !r.Success || r.Output != strings.Join(want, "\n")+"\n" || strings.Contains(log.joined(), "prune") || strings.Count(log.joined(), "docker rm ") != len(want) {
		t.Fatalf("%+v %s", r, log.joined())
	}
	for _, id := range want {
		if !strings.Contains(log.joined(), "docker rm "+id+"\n") {
			t.Fatal(log.joined())
		}
	}
}

func TestContainerProbeFailures(t *testing.T) {
	item := containerItem(t)
	t.Setenv(projectsEnv, "a")
	id := strings.Repeat("a", 64)
	for _, tc := range []struct {
		cmd   string
		reply fakeReply
	}{
		{"docker info", fakeReply{Exit: 1}}, {"docker info", fakeReply{Out: "?"}},
		{"docker ps", fakeReply{Exit: 1}}, {"docker ps", fakeReply{Out: "-f"}},
		{inspectPrefix, fakeReply{Exit: 1}}, {inspectPrefix, fakeReply{Out: "[]"}},
		{inspectPrefix, inspection("other", "exited", oldTime, "{}")},
		{inspectPrefix, inspection(id, "unknown", oldTime, "{}")},
		{inspectPrefix, inspection(id, "exited", oldTime, "[]")},
		{"docker rm", fakeReply{Exit: 1}},
	} {
		replies := map[string]fakeReply{"docker info": {Out: "2026-01-02T00:00:00Z"}, "docker ps": {Out: id}, inspectPrefix: inspection(id, "exited", oldTime, "{}")}
		replies[tc.cmd] = tc.reply
		setFakeReplies(t, replies)
		log := recordExec(t)
		r := cleanDocker(t.Context(), item, SilentOptions())
		if r.Success || r.Error == "" || strings.Contains(log.joined(), "prune") || (tc.cmd != "docker rm" && strings.Contains(log.joined(), "docker rm")) {
			t.Fatalf("%+v %s", tc, log.joined())
		}
	}
}

func TestContainerSkipAndCancel(t *testing.T) {
	item := containerItem(t)
	log := recordExec(t)
	t.Setenv(skipEnv, "true")
	if !cleanDocker(t.Context(), item, SilentOptions()).Success || !strings.Contains(Describe(item)[0], "disabled") {
		t.Fatal("skip")
	}
	item.Name = "docker misc"
	if !cleanDocker(t.Context(), item, SilentOptions()).Success {
		t.Fatal("unknown")
	}
	item.Name = "docker containers"
	t.Setenv(skipEnv, "typo")
	if cleanDocker(t.Context(), item, SilentOptions()).Success {
		t.Fatal("invalid")
	}
	gate, stop := context.WithCancel(t.Context())
	ctx, cancel := runContext(gate, time.Minute)
	defer cancel()
	stop()
	if _, err := dockerOutput(ctx, "rm", strings.Repeat("a", 64)); err == nil || len(log.calls()) != 0 {
		t.Fatal(log.joined())
	}
	t.Setenv(skipEnv, "on")
	for _, name := range []string{"docker images", "docker build cache"} {
		item.Name = name
		if !cleanDocker(t.Context(), item, SilentOptions()).Success {
			t.Fatal(name)
		}
	}
	if len(log.calls()) != 2 {
		t.Fatal(log.joined())
	}
}

func TestStoppedRemovalCount(t *testing.T) {
	item := containerItem(t)
	t.Setenv(projectsEnv, "a")
	protected, first, last := strings.Repeat("a", 64), strings.Repeat("b", 64), strings.Repeat("c", 64)
	for _, partial := range []bool{false, true} {
		ids := protected
		if partial {
			ids += "\n" + first + "\n" + last
		}
		setFakeReplies(t, map[string]fakeReply{
			"docker info":             {Out: "2026-01-02T00:00:00Z"},
			"docker ps":               {Out: ids},
			inspectPrefix + protected: inspection(protected, "exited", oldTime, `{"sablier.enable":"true"}`),
			inspectPrefix + first:     inspection(first, "exited", oldTime, "{}"),
			inspectPrefix + last:      inspection(last, "exited", oldTime, "{}"),
			"docker rm " + last:       {Exit: 1},
		})
		log := recordExec(t)
		r := cleanDocker(t.Context(), item, SilentOptions())
		if strings.Contains(log.joined(), "docker rm "+protected) || r.Success == partial {
			t.Fatalf("%+v %s", r, log.joined())
		}
		if partial && (r.RemovedContainers != 1 || r.Output != first+"\n" || r.Error == "") {
			t.Fatalf("partial: %+v", r)
		}
		if !partial && (r.RemovedContainers != 0 || r.Output != "") {
			t.Fatalf("protected: %+v", r)
		}
	}
}
