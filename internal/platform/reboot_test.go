package platform

import (
	"io/fs"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
)

const (
	testHook   = "usr/share/update-notifier/notify-reboot-required"
	testLibDir = "usr/lib/x86_64-linux-gnu/"
)

func fakeRoot(files map[string]string) fstest.MapFS {
	root := fstest.MapFS{}
	for name, content := range files {
		mode := fs.FileMode(0o644)
		if slices.Contains(rebootWriters, name) {
			mode = 0o755
		}
		root[name] = &fstest.MapFile{Data: []byte(content), Mode: mode}
	}
	return root
}

func disabledHook(mode fs.FileMode) fs.FS {
	return fstest.MapFS{testHook: &fstest.MapFile{Mode: mode}}
}

// deniedFS fails every access to one path the way a protected file does.
type deniedFS struct {
	fs.FS
	denied string
}

func (d deniedFS) Open(name string) (fs.File, error) {
	if name == d.denied {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrPermission}
	}
	return d.FS.Open(name)
}

func TestRebootStatus_state(t *testing.T) {
	flagged := map[string]string{testHook: "", rebootFlag: "*** System restart required ***\n"}
	tests := []struct {
		name    string
		root    fs.FS
		want    RebootState
		pending bool
	}{
		{"flag present", fakeRoot(flagged), RebootRequested, true},
		{"flag present without a known hook", fakeRoot(map[string]string{rebootFlag: ""}), RebootRequested, true},
		{"no flag, update-notifier installed", fakeRoot(map[string]string{testHook: ""}), RebootNotRequested, false},
		{"no flag, unattended-upgrades installed", fakeRoot(map[string]string{rebootWriters[1]: ""}), RebootNotRequested, false},
		{"no flag, linux-base hook installed", fakeRoot(map[string]string{rebootWriters[2]: ""}), RebootNotRequested, false},
		{"no flag and nothing that writes it", fakeRoot(nil), RebootUnknown, false},
		{"no flag, hook not executable", disabledHook(0o644), RebootUnknown, false},
		{"no flag, hook is a directory", disabledHook(fs.ModeDir | 0o755), RebootUnknown, false},
		{"flag unreadable", deniedFS{fakeRoot(flagged), rebootFlag}, RebootUnknown, false},
		{"stale package list without the flag", fakeRoot(map[string]string{testHook: "", rebootPackages: "libc6\n"}), RebootNotRequested, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := rebootStatus(tt.root)
			if got.State != tt.want || got.Pending() != tt.pending {
				t.Fatalf("state = %v pending = %v, want %v %v", got.State, got.Pending(), tt.want, tt.pending)
			}
			if !tt.pending && got.Packages != nil {
				t.Fatalf("packages reported without a request: %q", got.Packages)
			}
		})
	}
}

func TestRebootStatus_packages(t *testing.T) {
	long := strings.Repeat("a", maxPackageName+1)
	tests := []struct {
		name, content string
		want          []string
	}{
		{"deduplicated in order", "linux-base\nlibc6\nlinux-base\n", []string{"linux-base", "libc6"}},
		{"empty", "", nil},
		{"blank and unsafe lines", "\n  \n\x1b[2Jevil\nlibssl3t64:amd64\nrm -rf\n" + long + "\n", []string{"libssl3t64:amd64"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := rebootStatus(fakeRoot(map[string]string{rebootFlag: "", rebootPackages: tt.content}))
			if !reflect.DeepEqual(got.Packages, tt.want) {
				t.Fatalf("packages = %q, want %q", got.Packages, tt.want)
			}
		})
	}
}

func TestRebootStatus_packageListProblemsKeepTheRequest(t *testing.T) {
	files := fakeRoot(map[string]string{rebootFlag: "", rebootPackages: "libc6\n"})
	dir := fakeRoot(map[string]string{rebootFlag: "", rebootPackages + "/x": ""})
	for name, root := range map[string]fs.FS{
		"unreadable": deniedFS{files, rebootPackages}, "directory": dir, "absent": fakeRoot(map[string]string{rebootFlag: ""}),
	} {
		got := rebootStatus(root)
		if got.State != RebootRequested || got.Packages != nil {
			t.Errorf("%s: got %+v, want a request without packages", name, got)
		}
	}
}

func TestRebootStatus_oversizedListDropsTheCutLine(t *testing.T) {
	content := "libc6\n" + strings.Repeat("\n", maxRebootFileSize-10) + "linux-image-generic\n"
	got := rebootStatus(fakeRoot(map[string]string{rebootFlag: "", rebootPackages: content}))
	if want := []string{"libc6"}; !reflect.DeepEqual(got.Packages, want) {
		t.Fatalf("packages = %q, want %q", got.Packages, want)
	}
}

func TestRebootStatus_nvidia(t *testing.T) {
	const oldV, newV = "580.178.04", "580.196.11"
	lib := testLibDir + nvidiaLibrary
	tests := []struct {
		name  string
		files map[string]string
		want  bool
	}{
		{"driver updated without a reboot", map[string]string{nvidiaLoadedFile: oldV + "\n", lib + "1": "", lib + newV: ""}, true},
		{"same version", map[string]string{nvidiaLoadedFile: newV + "\n", lib + "1": "", lib + newV: ""}, false},
		{"module not loaded", map[string]string{lib + newV: ""}, false},
		{"only the soname link", map[string]string{nvidiaLoadedFile: oldV, lib + "1": ""}, false},
		{"two installed versions are ambiguous", map[string]string{nvidiaLoadedFile: oldV, lib + newV: "", "usr/lib64/" + nvidiaLibrary + "590.1": ""}, false},
		{"same version in two directories", map[string]string{nvidiaLoadedFile: oldV, lib + newV: "", "usr/lib64/" + nvidiaLibrary + newV: ""}, true},
		{"unexpected module version", map[string]string{nvidiaLoadedFile: "\x1b[2J", lib + newV: ""}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := rebootStatus(fakeRoot(tt.files))
			want := RebootStatus{}
			if tt.want {
				want.NvidiaLoaded, want.NvidiaInstalled = oldV, newV
			}
			if !reflect.DeepEqual(got, want) || got.Pending() != tt.want {
				t.Fatalf("got %+v, want %+v", got, want)
			}
		})
	}
}

func TestRebootStatus_nvidiaInContainer(t *testing.T) {
	for _, marker := range []string{".dockerenv", "run/.containerenv", "run/systemd/container"} {
		got := rebootStatus(fakeRoot(map[string]string{
			marker: "", nvidiaLoadedFile: "580.178.04", testLibDir + nvidiaLibrary + "580.196.11": "",
		}))
		if !got.Container || got.NvidiaLoaded == "" || got.Pending() {
			t.Errorf("%s: got %+v, want the versions without a pending reboot", marker, got)
		}
	}
}
