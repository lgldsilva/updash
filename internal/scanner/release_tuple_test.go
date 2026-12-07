package scanner

import "testing"

// Table for the shared release-tag normaliser: a leading non-numeric prefix
// is stripped (v, release-, product names), at least two dot-separated
// all-numeric components are required, and a trailing suffix (-rc.1, -beta,
// _preview, +build) is rejected — such tags are not releases.
func TestReleaseTuple_table(t *testing.T) {
	cases := []struct {
		in     string
		want   []int
		wantOK bool
	}{
		{"v0.1.58", []int{0, 1, 58}, true},
		{"0.19.2", []int{0, 19, 2}, true},
		{"OpenIDEA_0.1.58", []int{0, 1, 58}, true},
		{"release-2.6", []int{2, 6}, true},
		{"1.2", []int{1, 2}, true},
		{"v1.0.0-rc.1", nil, false},
		{"1.2.3-beta", nil, false},
		{"1.2.3_preview", nil, false},
		{"1.2.3+build", nil, false},
		{"gpu-passthrough", nil, false},
		{"v1", nil, false},
		{"", nil, false},
		{"alpha", nil, false},
	}
	for _, tc := range cases {
		got, ok := releaseTuple(tc.in)
		if ok != tc.wantOK {
			t.Errorf("releaseTuple(%q) ok = %v, want %v", tc.in, ok, tc.wantOK)
			continue
		}
		if !ok {
			continue
		}
		if len(got) != len(tc.want) {
			t.Errorf("releaseTuple(%q) = %v, want %v", tc.in, got, tc.want)
			continue
		}
		for i := range got {
			if got[i] != tc.want[i] {
				t.Errorf("releaseTuple(%q) = %v, want %v", tc.in, got, tc.want)
				break
			}
		}
	}
}

// Compare table: equal → no row; missing components count as 0; upstream
// behind or unknown formats on either side → no row.
func TestReleaseNewer_table(t *testing.T) {
	cases := []struct {
		upstream, installed string
		want                bool
	}{
		{"v0.1.58", "0.1.57", true},
		{"0.19.2", "0.19.2", false},
		{"v0.1.57", "0.1.58", false},
		{"1.3", "1.2.5", true},           // missing components = 0: [1,3] > [1,2,5]
		{"1.2", "1.2.0", false},          // missing components = 0: [1,2] == [1,2,0]
		{"2.0", "1.9.9", true},           // shorter upstream still wins component-wise
		{"v1", "1.0", false},             // unknown upstream format
		{"1.0.0-rc.1", "0.9", false},     // non-release upstream tag
		{"v1.0", "not-a-version", false}, // unknown installed format
	}
	for _, tc := range cases {
		if got := releaseNewer(tc.upstream, tc.installed); got != tc.want {
			t.Errorf("releaseNewer(%q, %q) = %v, want %v", tc.upstream, tc.installed, got, tc.want)
		}
	}
}

// pkgver stripping: the installed version from `pacman -Qm` is
// "<epoch>:<pkgver>-<pkgrel>"; the upstream compare uses the bare pkgver.
func TestStripPacmanVersion(t *testing.T) {
	cases := []struct {
		in     string
		want   string
		wantOK bool
	}{
		{"0.1.57-1", "0.1.57", true},
		{"2:1.0-1", "1.0", true},
		{"3.5.0-1", "3.5.0", true},
		{"1.0-2", "1.0", true},
		{"r2345.abcdef-1", "r2345.abcdef", true}, // caller feeds it to releaseTuple
		{"x:1.0-1", "", false},                   // non-numeric epoch fails closed
	}
	for _, tc := range cases {
		got, ok := stripPacmanVersion(tc.in)
		if ok != tc.wantOK || got != tc.want {
			t.Errorf("stripPacmanVersion(%q) = (%q, %v), want (%q, %v)", tc.in, got, ok, tc.want, tc.wantOK)
		}
	}
}

// A VCS pkgver never parses as a release tuple → no row.
func TestStripPacmanVersion_nonNumericPkgverNoRow(t *testing.T) {
	pkgver, ok := stripPacmanVersion("r2345.abcdef-1")
	if ok && func() bool { _, parsed := releaseTuple(pkgver); return parsed }() {
		t.Fatalf("a VCS pkgver must not parse as a release, got %q", pkgver)
	}
}
