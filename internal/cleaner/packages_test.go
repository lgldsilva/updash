package cleaner

import (
	"context"
	"strings"
	"testing"

	"github.com/lgldsilva/updash/internal/model"
)

// C5/C7: package removal runs only for approved names, behind the opt-in, after
// a listing without sudo, and never removes a package the scan did not show.

func withPackageRemoval(t *testing.T) {
	t.Helper()
	t.Setenv("UPDASH_PACKAGE_REMOVAL", "1")
}

func aptItem(details ...string) *model.Item {
	return &model.Item{Name: "apt-autoremove", Category: model.CatCache, Details: details}
}

func pacmanOrphansItem(details ...string) *model.Item {
	return &model.Item{Name: "pacman-orphans", Category: model.CatCache, Details: details}
}

func TestAptAutoremove_RemovesOnlyApprovedNames(t *testing.T) {
	withPackageRemoval(t)
	log := recordExec(t)
	setFakeReplies(t, map[string]fakeReply{
		"apt-get -s autoremove": {Out: "Remv libfoo [1.0]\nRemv libbar [2.0]\n"},
		"apt-get -s remove":     {Out: "Remv libfoo [1.0]\nRemv libbar [2.0]\n"},
	})
	item := aptItem("libfoo", "libbar")
	r := cleanCache(context.Background(), item, SilentOptions())
	want := "apt-get -s autoremove\n" +
		"apt-get -s remove -- libfoo libbar\n" +
		"sudo apt-get remove -y -- libfoo libbar\n"
	if !r.Success || log.joined() != want {
		t.Fatalf("apt-autoremove: success=%v error=%q\ngot:\n%s\nwant:\n%s", r.Success, r.Error, log.joined(), want)
	}
}

func TestAptAutoremove_RefusesWhenFreshStateDiffers(t *testing.T) {
	cases := map[string]map[string]fakeReply{
		"package appeared after the scan": {
			"apt-get -s autoremove": {Out: "Remv libfoo\nRemv newpkg\n"},
			"apt-get -s remove":     {Out: "Remv libfoo\nRemv newpkg\n"},
		},
		"simulated remove also takes a dependent": {
			"apt-get -s autoremove": {Out: "Remv libfoo\n"},
			"apt-get -s remove":     {Out: "Remv libfoo\nRemv dependent\n"},
		},
		"invalid package name in listing": {
			"apt-get -s autoremove": {Out: "Remv -o=Dir\n"},
		},
	}
	for name, replies := range cases {
		t.Run(name, func(t *testing.T) {
			withPackageRemoval(t)
			log := recordExec(t)
			setFakeReplies(t, replies)
			item := aptItem("libfoo")
			r := cleanCache(context.Background(), item, SilentOptions())
			if r.Success || item.Status != model.StatusError {
				t.Fatalf("must refuse, got success=%v status=%s", r.Success, item.Status)
			}
			if strings.Contains(log.joined(), "sudo") {
				t.Fatalf("no privileged removal may run, log:\n%s", log.joined())
			}
		})
	}
}

// A simulated removal that would also install packages changes the system
// beyond the approved list, so it is refused with the reason.
func TestAptAutoremove_RefusesSimulationThatInstalls(t *testing.T) {
	withPackageRemoval(t)
	log := recordExec(t)
	setFakeReplies(t, map[string]fakeReply{
		"apt-get -s autoremove": {Out: "Remv libfoo [1.0]\n"},
		"apt-get -s remove":     {Out: "Remv libfoo [1.0]\nInst libssl3 [3.0] (3.0.2 Ubuntu:24.04)\n"},
	})
	item := aptItem("libfoo")
	r := cleanCache(context.Background(), item, SilentOptions())
	if r.Success || !strings.Contains(r.Error, "install") {
		t.Fatalf("must refuse with an install reason, got success=%v error=%q", r.Success, r.Error)
	}
	if strings.Contains(log.joined(), "sudo") {
		t.Fatalf("no privileged removal may run, log:\n%s", log.joined())
	}
}

func TestAptAutoremove_NeedsOptIn(t *testing.T) {
	t.Setenv("UPDASH_PACKAGE_REMOVAL", "")
	log := recordExec(t)
	item := aptItem("libfoo")
	r := cleanCache(context.Background(), item, SilentOptions())
	if !r.Success || item.Status != model.StatusInfo || log.joined() != "" {
		t.Fatalf("without opt-in nothing may run: success=%v status=%s log=%q", r.Success, item.Status, log.joined())
	}
}

func TestAptAutoremove_NothingLeftToRemove(t *testing.T) {
	withPackageRemoval(t)
	log := recordExec(t)
	setFakeReplies(t, map[string]fakeReply{"apt-get -s autoremove": {Out: ""}})
	r := cleanCache(context.Background(), aptItem("libfoo"), SilentOptions())
	if !r.Success || log.joined() != "apt-get -s autoremove\n" {
		t.Fatalf("empty listing must remove nothing, got %q", log.joined())
	}
}

func TestPacmanOrphans_RemovesApprovedClosureWithoutCascade(t *testing.T) {
	withPackageRemoval(t)
	log := recordExec(t)
	setFakeReplies(t, map[string]fakeReply{
		"pacman -Qtdq":       {Out: "a\n"},
		"pacman -Rs --print": {Out: "a\ndep\n"},
	})
	r := cleanCache(context.Background(), pacmanOrphansItem("a", "dep"), SilentOptions())
	want := "pacman -Qtdq\n" +
		"pacman -Rs --print --print-format %n a\n" +
		"sudo pacman -R --noconfirm -- a dep\n"
	if !r.Success || log.joined() != want {
		t.Fatalf("pacman-orphans: success=%v error=%q\ngot:\n%s\nwant:\n%s", r.Success, r.Error, log.joined(), want)
	}
}

func TestPacmanOrphans_RefusesWhenFreshStateDiffers(t *testing.T) {
	cases := map[string]map[string]fakeReply{
		"orphan appeared after the scan": {
			"pacman -Qtdq":       {Out: "a\nnew\n"},
			"pacman -Rs --print": {Out: "a\ndep\nnew\n"},
		},
		"closure grew since the scan": {
			"pacman -Qtdq":       {Out: "a\n"},
			"pacman -Rs --print": {Out: "a\ndep\nextra\n"},
		},
		"name starting with a dash": {
			"pacman -Qtdq":       {Out: "-x\n"},
			"pacman -Rs --print": {Out: "-x\n"},
		},
		"name with a space": {
			"pacman -Qtdq":       {Out: "a b\n"},
			"pacman -Rs --print": {Out: "a b\n"},
		},
	}
	for name, replies := range cases {
		t.Run(name, func(t *testing.T) {
			withPackageRemoval(t)
			log := recordExec(t)
			setFakeReplies(t, replies)
			item := pacmanOrphansItem("a", "dep")
			r := cleanCache(context.Background(), item, SilentOptions())
			if r.Success || item.Status != model.StatusError {
				t.Fatalf("must refuse, got success=%v status=%s", r.Success, item.Status)
			}
			if strings.Contains(log.joined(), "sudo") {
				t.Fatalf("no privileged removal may run, log:\n%s", log.joined())
			}
		})
	}
}

func TestPacmanOrphans_NoOrphansIsExitOneWithoutOutput(t *testing.T) {
	withPackageRemoval(t)
	log := recordExec(t)
	setFakeReplies(t, map[string]fakeReply{"pacman -Qtdq": {Out: "", Exit: 1}})
	r := cleanCache(context.Background(), pacmanOrphansItem(), SilentOptions())
	if !r.Success || log.joined() != "pacman -Qtdq\n" {
		t.Fatalf("no orphans must be a clean no-op, success=%v log=%q", r.Success, log.joined())
	}
}

func TestPacmanOrphans_NeedsOptIn(t *testing.T) {
	t.Setenv("UPDASH_PACKAGE_REMOVAL", "")
	log := recordExec(t)
	item := pacmanOrphansItem("a")
	r := cleanCache(context.Background(), item, SilentOptions())
	if !r.Success || item.Status != model.StatusInfo || log.joined() != "" {
		t.Fatalf("without opt-in nothing may run: success=%v status=%s log=%q", r.Success, item.Status, log.joined())
	}
}
