package config

import (
	"slices"
	"strings"
	"testing"

	"github.com/lgldsilva/updash/internal/model"
)

func TestParseHold_Matches(t *testing.T) {
	for _, tc := range []struct {
		raw, name string
		cat       model.Category
		want      bool
	}{
		{"", "nvidia-driver-580", model.CatApt, false},
		{" , ,", "nvidia-driver-580", model.CatApt, false},
		{"nvidia-*", "nvidia-driver-580", model.CatApt, true},
		{"nvidia-*", "nvidia-utils", model.CatDnf, true},
		{"nvidia-*", "libnvidia-gl", model.CatApt, false},
		{"apt:nvidia-*", "nvidia-driver-580", model.CatApt, true},
		{"apt:nvidia-*", "nvidia-driver-580", model.CatDnf, false},
		{" APT : nvidia-* ", "nvidia-driver-580", model.CatApt, true},
		{"foo,docker-ce", "docker-ce", model.CatApt, true},
		{"docker-ce", "docker-ce-cli", model.CatApt, false},
		{"agent:Claude Code", "Claude Code", model.CatAgent, true},
		{"*codex*", "@openai/codex", model.CatNpm, true},
		{"@openai/*", "@openai/codex", model.CatNpm, true},
		{"python3.1[0-2]", "python3.11", model.CatApt, true},
		{"python3.1[0-2]", "python3.13", model.CatApt, false},
		{"apt:libnvidia-compute-580:amd64", "libnvidia-compute-580", model.CatApt, true},
		{"apt:libnvidia-*:*", "libnvidia-compute-580", model.CatApt, true},
		{"apt:libnvidia-*:i386", "curl", model.CatApt, false},
		{"NVIDIA-*", "nvidia-driver", model.CatApt, false},
		{"*", "", model.CatApt, false},
	} {
		rules, err := ParseHold(tc.raw)
		if err != nil {
			t.Fatalf("ParseHold(%q): %v", tc.raw, err)
		}
		if _, got := rules.Match(tc.cat, tc.name); got != tc.want {
			t.Errorf("%q holds %s:%s = %v, want %v", tc.raw, tc.cat, tc.name, got, tc.want)
		}
	}
}

func TestParseHold_InvalidEntryIsAnError(t *testing.T) {
	for raw, want := range map[string]string{
		"nvidia-[":                 "malformed glob",
		"ok,abc[z-a":               "malformed glob",
		"linux-{image,headers}-*":  "unsupported character",
		"apt:nvidia-*;docker-ce":   "unsupported character",
		"apt:foo:":                 "malformed architecture",
		"apt:foo:amd64 docker-ce":  "malformed architecture",
		"apt:foo:amd64;docker-ce":  "malformed architecture",
		"apt:foo:amd64\ndocker-ce": "malformed architecture",
		"apt:foo:{amd64":           "malformed architecture",
		"apt:foo:amd64:x":          "malformed architecture",
		"apt:*:i386":               "whole architecture",
		"nvidia-* docker-ce":       "unexpected space",
		"apt:[!a]*":                "negate a class",
		"ok,apt:":                  "empty package pattern",
		"aptt:nvidia-*":            `unknown update category "aptt"`,
		":nvidia-*":                "unknown update category",
		"homelab-clean:foo":        "unknown update category",
	} {
		rules, err := ParseHold(raw)
		if err == nil || rules != nil {
			t.Fatalf("ParseHold(%q) = %v, %v; want an error and no rules", raw, rules, err)
		}
		if !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), EnvHold) {
			t.Errorf("ParseHold(%q) error %q misses %q or the variable name", raw, err, want)
		}
	}
}

func TestHoldRules_PatternsScopedAndString(t *testing.T) {
	rules, err := ParseHold("nvidia-*,apt:linux-*,gh-ext:gh-dash")
	if err != nil {
		t.Fatal(err)
	}
	if got := rules.Patterns(model.CatApt); !slices.Equal(got, []string{"nvidia-*", "linux-*"}) {
		t.Errorf("apt patterns = %v", got)
	}
	if got := rules.Patterns(model.CatSnap); !slices.Equal(got, []string{"nvidia-*"}) {
		t.Errorf("snap patterns = %v", got)
	}
	if rule, ok := rules.Scoped(model.CatGHExt); !ok || rule.String() != "gh-ext:gh-dash" {
		t.Errorf("scoped gh-ext = %v, %v", rule, ok)
	}
	if _, ok := rules.Scoped(model.CatSnap); ok {
		t.Error("an unscoped rule is not scoped to snap")
	}
	if rules[0].String() != "nvidia-*" {
		t.Errorf("String() = %q", rules[0])
	}
}

func TestHold_EnvAndDefaultsListing(t *testing.T) {
	t.Setenv(EnvHold, "")
	if rules, err := Hold(); err != nil || len(rules) != 0 {
		t.Fatalf("default must hold nothing: %v, %v", rules, err)
	}
	if !strings.Contains(EnvDefaults(), "UPDASH_HOLD=  #") {
		t.Error("--env-defaults must list UPDASH_HOLD")
	}
	t.Setenv(EnvHold, "apt:nvidia-*")
	if rules, err := Hold(); err != nil || len(rules) != 1 {
		t.Fatalf("rules=%v err=%v", rules, err)
	}
	if !strings.Contains(EnvDefaults(), "UPDASH_HOLD=apt:nvidia-*  #") {
		t.Error("--env-defaults must show the effective value")
	}
}

// A name without glob characters always holds itself and only itself.
func FuzzHoldGlobMatch_LiteralName(f *testing.F) {
	f.Add("libstdc++6", "@scope/pkg")
	f.Fuzz(func(t *testing.T, a, b string) {
		if a == "" || strings.ContainsAny(a, `*?[]\,:`) || strings.ContainsRune(a+b, 0) {
			t.Skip()
		}
		if !HoldGlobMatch(a, a) || HoldGlobMatch(a, b) != (a == b) {
			t.Fatalf("literal %q vs %q", a, b)
		}
	})
}
