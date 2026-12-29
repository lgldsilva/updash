package config

import (
	"fmt"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/lgldsilva/updash/internal/model"
)

// EnvHold lists the packages updash must never update by itself.
const EnvHold = "UPDASH_HOLD"

// DefaultHold holds nothing: without an explicit list every outdated item
// stays an update target.
const DefaultHold = ""

// HoldRule is one entry of UPDASH_HOLD: a glob, optionally limited to one
// update category ("" = every category).
type HoldRule struct {
	Category model.Category
	Pattern  string
}

// String renders the rule the way the user writes it.
func (r HoldRule) String() string {
	if r.Category == "" {
		return r.Pattern
	}
	return string(r.Category) + ":" + r.Pattern
}

// HoldRules is a parsed UPDASH_HOLD value.
type HoldRules []HoldRule

// Hold parses UPDASH_HOLD. A malformed entry is an error, never skipped: a
// typo that silently stopped protecting a package is the failure this option
// exists to prevent.
func Hold() (HoldRules, error) {
	return ParseHold(envOr(EnvHold, DefaultHold))
}

// ParseHold parses a comma-separated list of `glob` or `category:glob`.
func ParseHold(raw string) (HoldRules, error) {
	var rules HoldRules
	for _, entry := range strings.Split(raw, ",") {
		if entry = strings.TrimSpace(entry); entry == "" {
			continue
		}
		rule, err := parseHoldRule(entry)
		if err != nil {
			return nil, fmt.Errorf("invalid %s entry %q: %w", EnvHold, entry, err)
		}
		rules = append(rules, rule)
	}
	return rules, nil
}

// spacedNames are the categories whose names may contain spaces. Anywhere else
// a space is most likely a forgotten comma, which would protect nothing.
var spacedNames = []model.Category{model.CatAgent, model.CatAI, model.CatGHExt, model.CatMAS, model.CatWinget}

func parseHoldRule(entry string) (HoldRule, error) {
	rule := HoldRule{Pattern: entry}
	if cat, pattern, scoped := strings.Cut(entry, ":"); scoped {
		rule.Category = model.Category(strings.ToLower(strings.TrimSpace(cat)))
		rule.Pattern = strings.TrimSpace(pattern)
		if !slices.Contains(model.UpdateCategories(), rule.Category) {
			return HoldRule{}, fmt.Errorf("unknown update category %q (valid: %s)", cat, categoryList())
		}
	}
	if rule.Pattern == "" {
		return HoldRule{}, fmt.Errorf("empty package pattern")
	}
	if rule.Category == model.CatApt {
		var err error
		if rule.Pattern, err = dropAptArch(rule.Pattern); err != nil {
			return HoldRule{}, err
		}
	}
	if strings.ContainsAny(rule.Pattern, "{};") {
		return HoldRule{}, fmt.Errorf("unsupported character (separate entries with a comma; braces are not expanded)")
	}
	if strings.ContainsAny(rule.Pattern, " \t\n") && !slices.Contains(spacedNames, rule.Category) {
		return HoldRule{}, fmt.Errorf("unexpected space (separate entries with a comma; for a name with spaces add its category, like agent:Claude Code)")
	}
	if strings.Contains(rule.Pattern, "[!") {
		// path.Match would read "!" as a literal and hold the wrong packages.
		return HoldRule{}, fmt.Errorf("malformed glob (negate a class with [^a-z], not [!a-z])")
	}
	if !holdGlobValid(rule.Pattern) {
		return HoldRule{}, fmt.Errorf("malformed glob (use *, ? and [a-z])")
	}
	return rule, nil
}

// aptArch is strict so that a forgotten comma after the architecture cannot
// make the next entry disappear.
var aptArch = regexp.MustCompile(`\A[a-z0-9*?-]+\z`)

// dropAptArch removes the architecture of a dpkg identifier ("libfoo:amd64").
// updash works with plain names and the architectures of a package move
// together, so the rule holds all of them.
func dropAptArch(pattern string) (string, error) {
	name, arch, qualified := strings.Cut(pattern, ":")
	if !qualified {
		return pattern, nil
	}
	if !aptArch.MatchString(arch) {
		return "", fmt.Errorf("malformed architecture (use name or name:arch, and separate entries with a comma)")
	}
	if strings.Trim(name, "*?") == "" {
		return "", fmt.Errorf("cannot hold a whole architecture (a rule holds every architecture of a package)")
	}
	return name, nil
}

func categoryList() string {
	cats := model.UpdateCategories()
	names := make([]string, len(cats))
	for i, c := range cats {
		names[i] = string(c)
	}
	return strings.Join(names, ", ")
}

// Patterns returns the globs that apply to cat, without the category prefix.
func (r HoldRules) Patterns(cat model.Category) []string {
	var out []string
	for _, rule := range r {
		if rule.Category == "" || rule.Category == cat {
			out = append(out, rule.Pattern)
		}
	}
	return out
}

// Match returns the first rule that holds name in cat. Matching is
// case-sensitive, like the globs of the package managers themselves.
func (r HoldRules) Match(cat model.Category, name string) (HoldRule, bool) {
	if name == "" {
		return HoldRule{}, false
	}
	for _, rule := range r {
		if (rule.Category == "" || rule.Category == cat) && HoldGlobMatch(rule.Pattern, name) {
			return rule, true
		}
	}
	return HoldRule{}, false
}

// Scoped returns the first rule written explicitly for cat.
func (r HoldRules) Scoped(cat model.Category) (HoldRule, bool) {
	for _, rule := range r {
		if rule.Category == cat {
			return rule, true
		}
	}
	return HoldRule{}, false
}

// HoldGlobMatch matches one glob against one package name. "*" also crosses
// "/", so "*codex*" holds the scoped npm package "@openai/codex".
func HoldGlobMatch(pattern, name string) bool {
	ok, err := path.Match(flattenSlash(pattern), flattenSlash(name))
	return err == nil && ok
}

func holdGlobValid(pattern string) bool {
	_, err := path.Match(flattenSlash(pattern), "")
	return err == nil
}

func flattenSlash(s string) string { return strings.ReplaceAll(s, "/", "\x00") }

// holdSetting is the effective value shown by --env-defaults. The raw text is
// kept so an invalid entry is visible next to the error the caller reports.
func holdSetting() string { return strings.TrimSpace(os.Getenv(EnvHold)) }
