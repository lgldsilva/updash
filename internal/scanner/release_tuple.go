package scanner

import (
	"strconv"
	"strings"
)

// releaseTuple parses a release tag into its numeric version tuple. It is
// shared by the AUR upstream phase (P3) and the OpenCode shadow pass (P4a)
// and is deliberately conservative: one leading non-numeric prefix is
// stripped ("v", "release-", product names such as "OpenIDEA_"), at least
// two dot-separated all-numeric components are required, and a trailing
// suffix ("-rc.1", "-beta", "_preview", "+build") is rejected — such tags
// are pre-releases or metadata, not releases, so no row is produced from
// them. A numeric-tuple compare cannot detect a scheme mismatch (a calendar
// tag such as "2026.1" against a semver pkgver); a row built from a tuple
// compare is therefore informational only.
func releaseTuple(s string) ([]int, bool) {
	i := 0
	for i < len(s) && (s[i] < '0' || s[i] > '9') {
		i++
	}
	s = s[i:]
	if s == "" {
		return nil, false
	}
	parts := strings.Split(s, ".")
	if len(parts) < 2 {
		return nil, false
	}
	tuple := make([]int, 0, len(parts))
	for _, p := range parts {
		if !allDigits(p) {
			return nil, false
		}
		n, err := strconv.Atoi(p)
		if err != nil {
			return nil, false // numeric overflow: treat as unparseable
		}
		tuple = append(tuple, n)
	}
	return tuple, true
}

// allDigits reports whether s is a non-empty string of ASCII digits.
func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// releaseNewer reports whether the upstream tag is strictly newer than the
// installed version, both parsed by releaseTuple and compared component
// by component with missing components counted as 0. An unknown format on
// either side is silence, never a claim of "ahead": only upstream > installed
// produces a row. Neither existing comparer fits this contract:
// compareAgentVersions maps unknown formats to -1 ("newer" — the opposite
// of conservative) and upgrade.isNewer is unexported and requires three
// numeric components.
func releaseNewer(upstream, installed string) bool {
	up, okUp := releaseTuple(upstream)
	ins, okIns := releaseTuple(installed)
	if !okUp || !okIns {
		return false
	}
	n := len(up)
	if len(ins) > n {
		n = len(ins)
	}
	for i := 0; i < n; i++ {
		a, b := 0, 0
		if i < len(up) {
			a = up[i]
		}
		if i < len(ins) {
			b = ins[i]
		}
		if a != b {
			return a > b
		}
	}
	return false
}

// stripPacmanVersion reduces a pacman version "<epoch>:<pkgver>-<pkgrel>"
// ("0.1.57-1", "2:1.0-1") to its bare pkgver ("0.1.57", "1.0"). The pkgrel
// is everything from the last "-"; a non-numeric epoch fails closed. The
// pkgver itself (e.g. a VCS "r2345.abcdef") is validated later by
// releaseTuple — a non-numeric pkgver simply produces no row.
func stripPacmanVersion(full string) (string, bool) {
	if i := strings.LastIndex(full, "-"); i >= 0 {
		full = full[:i]
	}
	if i := strings.Index(full, ":"); i >= 0 {
		if !allDigits(full[:i]) {
			return "", false
		}
		full = full[i+1:]
	}
	return full, true
}
