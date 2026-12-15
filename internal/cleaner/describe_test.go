package cleaner

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/lgldsilva/updash/internal/model"
)

// C10: Describe lists the commands the executor really runs. For each item the
// test runs CleanOne through the fake exec and compares the recorded argv with
// the Describe lines, after dropping the measurement calls (du, go env) that
// are not part of the cleanup.

func describeFixtures() []struct {
	name    string
	item    *model.Item
	replies map[string]fakeReply
} {
	return []struct {
		name    string
		item    *model.Item
		replies map[string]fakeReply
	}{
		{"apt-cache", &model.Item{Name: "apt-cache", Category: model.CatCache}, nil},
		{"apt-autoremove", &model.Item{Name: "apt-autoremove", Category: model.CatCache, Details: []string{"libfoo", "libbar"}},
			map[string]fakeReply{
				"apt-get -s autoremove": {Out: "Remv libfoo\nRemv libbar\n"},
				"apt-get -s remove":     {Out: "Remv libfoo\nRemv libbar\n"},
			}},
		{"pacman-orphans", &model.Item{Name: "pacman-orphans", Category: model.CatCache, Details: []string{"a", "dep"}},
			map[string]fakeReply{
				"pacman -Qtdq":       {Out: "a\n"},
				"pacman -Rs --print": {Out: "a\ndep\n"},
			}},
		{"pacman-cache", &model.Item{Name: "pacman-cache", Category: model.CatCache}, nil},
		{"snap-retain", &model.Item{Name: "snap-retain", Category: model.CatCache}, nil},
		{"brew-cache", &model.Item{Name: "brew-cache", Category: model.CatCache}, nil},
		{"go-cache", &model.Item{Name: "go-cache", Category: model.CatCache}, nil},
		{"npm-cache", &model.Item{Name: "npm-cache", Category: model.CatCache}, nil},
		{"docker local volumes", &model.Item{Name: "docker local volumes", Category: model.CatDockerClean}, nil},
		{"disk-pressure", &model.Item{Name: "disk-pressure", Category: model.CatHomelabClean}, nil},
	}
}

func TestDescribe_MatchesWhatRuns(t *testing.T) {
	t.Setenv("UPDASH_PACKAGE_REMOVAL", "1")
	t.Setenv("UPDASH_SNAP_RETAIN", "1")
	t.Setenv("UPDASH_DOCKER_VOLUME_PRUNE", "1")
	for _, tc := range describeFixtures() {
		t.Run(tc.name, func(t *testing.T) {
			want := Describe(tc.item)
			if len(want) == 0 {
				t.Fatal("Describe returned nothing for an enabled item")
			}
			log := recordExec(t)
			setFakeReplies(t, tc.replies)
			CleanOne(context.Background(), tc.item, SilentOptions())
			got := removalCalls(log.calls())
			if !slices.Equal(got, normalizeDescribed(want, tc.item)) {
				t.Fatalf("Describe does not match execution\ndescribed: %q\nexecuted:  %q", want, got)
			}
		})
	}
}

// removalCalls keeps the argv lines that change the system: measurements (du,
// `go env`) are not cleanup commands.
func removalCalls(calls [][]string) []string {
	var out []string
	for _, argv := range calls {
		if argv[0] == "du" || (argv[0] == "go" && len(argv) > 1 && argv[1] == "env") {
			continue
		}
		out = append(out, strings.Join(argv, " "))
	}
	return out
}

// normalizeDescribed drops the environment override (not part of argv) and
// fills the <orphans> placeholder with the fixture's orphan name.
func normalizeDescribed(lines []string, item *model.Item) []string {
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		line = strings.TrimPrefix(line, envBrewNoAutoremove+" ")
		if item.Name == namePacmanOrphans {
			line = strings.ReplaceAll(line, "<orphans>", "a")
		}
		out = append(out, line)
	}
	return out
}

func TestDescribe_NothingRunsWithoutOptIn(t *testing.T) {
	t.Setenv("UPDASH_PACKAGE_REMOVAL", "")
	t.Setenv("UPDASH_SNAP_RETAIN", "")
	t.Setenv("UPDASH_DOCKER_VOLUME_PRUNE", "")
	for _, item := range []*model.Item{
		{Name: "apt-autoremove", Category: model.CatCache, Details: []string{"libfoo"}},
		{Name: "pacman-orphans", Category: model.CatCache, Details: []string{"a"}},
		{Name: "snap-retain", Category: model.CatCache},
		{Name: "docker local volumes", Category: model.CatDockerClean},
	} {
		if got := Describe(item); got != nil {
			t.Errorf("%s without opt-in must describe no command, got %q", item.Name, got)
		}
	}
}

func TestDescribe_EmptyDetailsDescribesNothing(t *testing.T) {
	t.Setenv("UPDASH_PACKAGE_REMOVAL", "1")
	for _, name := range []string{"apt-autoremove", "pacman-orphans"} {
		if got := Describe(&model.Item{Name: name, Category: model.CatCache}); got != nil {
			t.Errorf("%s with no approved names must describe no removal, got %q", name, got)
		}
	}
}

func TestDescribe_NilAndUnknown(t *testing.T) {
	if Describe(nil) != nil {
		t.Fatal("nil item must describe nothing")
	}
	if got := Describe(&model.Item{Name: "misc", Category: model.CatCache}); got != nil {
		t.Fatalf("unknown cache item must describe nothing, got %q", got)
	}
}

func TestBrewCleanCmd_DisablesAutoremove(t *testing.T) {
	cmd := brewCleanCmd(context.Background())
	if !slices.Contains(cmd.Env, envBrewNoAutoremove) {
		t.Fatalf("brew cleanup must run with %s, env has none of it", envBrewNoAutoremove)
	}
	if len(cmd.Env) < 2 {
		t.Fatal("brew cleanup must keep the inherited environment")
	}
}

func TestRootNote_SuggestsDaemonLimitNotSudo(t *testing.T) {
	note := rootNote(2)
	if strings.Contains(note, "sudo") || !strings.Contains(note, "max-size") {
		t.Fatalf("permission note must point at the daemon max-size, got %q", note)
	}
}
