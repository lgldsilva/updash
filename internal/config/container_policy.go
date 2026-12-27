package config

import (
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"
	"unicode"
)

const (
	envPreserve    = "UPDASH_DOCKER_PRESERVE_SABLIER"
	envSkip        = "UPDASH_DOCKER_SKIP_CONTAINER_PRUNE"
	envLabels      = "UPDASH_DOCKER_EXCLUDE_LABELS"
	envProjects    = "UPDASH_DOCKER_EXCLUDE_PROJECTS"
	negativeLabel  = "label!="
	composeProject = "com.docker.compose.project="
)

var projectName = regexp.MustCompile("^[a-z0-9][a-z0-9_-]*$")

type ContainerPolicy struct {
	Skip       bool
	Err        error
	Age        string
	Duration   time.Duration
	Exclusions []string
}

func boolSetting(key, fallback string) string {
	switch strings.ToLower(envOr(key, fallback)) {
	case "on", "true", "1", "yes":
		return "true"
	case "off", "false", "0", "no":
		return "false"
	default:
		return "invalid"
	}
}

func csvSetting(key string) []string {
	var values []string
	for part := range strings.SplitSeq(os.Getenv(key), ",") {
		if v := strings.TrimSpace(part); v != "" {
			values = append(values, v)
		}
	}
	return values
}

func ContainerPrunePolicy() ContainerPolicy {
	skip, preserve := boolSetting(envSkip, "false"), boolSetting(envPreserve, "true")
	p := ContainerPolicy{Age: DockerContainerMaxAge(), Skip: skip == "true"}
	if skip == "invalid" || preserve == "invalid" {
		p.Err = fmt.Errorf("invalid boolean for %s or %s", envSkip, envPreserve)
		return p
	}
	p.Exclusions, p.Err = containerExclusions(preserve == "true")
	if len(p.Exclusions) > 1 {
		d, err := time.ParseDuration(p.Age)
		if err != nil || d <= 0 {
			p.Err = fmt.Errorf("multiple exclusions require a positive UPDASH_DOCKER_CONTAINER_MAX_AGE duration")
		}
		p.Duration = d
	}
	return p
}

func containerExclusions(preserve bool) ([]string, error) {
	var rules []string
	seen := map[string]bool{}
	add := func(rule string) {
		if !seen[rule] {
			rules = append(rules, rule)
			seen[rule] = true
		}
	}
	if preserve {
		add("sablier.enable=true")
	}
	for _, entry := range csvSetting(envLabels) {
		rule := strings.TrimPrefix(entry, negativeLabel)
		key, _, _ := strings.Cut(rule, "=")
		if key == "" || strings.Contains(key, "!") || strings.IndexFunc(key, unicode.IsSpace) >= 0 || strings.IndexFunc(rule, unicode.IsControl) >= 0 {
			return nil, fmt.Errorf("invalid label in %s", envLabels)
		}
		add(rule)
	}
	for _, project := range csvSetting(envProjects) {
		if !projectName.MatchString(project) {
			return nil, fmt.Errorf("invalid project in %s", envProjects)
		}
		add(composeProject + project)
	}
	return rules, nil
}

// Protects matches any exclusion. Docker combines repeated label!= filters
// into one negated conjunction, which would expose singly matched containers.
func (p ContainerPolicy) Protects(labels map[string]string) bool {
	for _, rule := range p.Exclusions {
		key, value, exact := strings.Cut(rule, "=")
		if got, found := labels[key]; found && (!exact || got == value) {
			return true
		}
	}
	return false
}

func (p ContainerPolicy) Description() string {
	if p.Skip {
		return "container prune disabled by " + envSkip
	}
	if p.Err != nil {
		return "container prune blocked: " + p.Err.Error()
	}
	action := "container prune "
	if len(p.Exclusions) > 1 {
		action = "inspect stopped containers, docker rm by ID (keep any match) "
	}
	s := action + dockerUntilPref + p.Age
	for _, rule := range p.Exclusions {
		s += " " + negativeLabel + rule
	}
	return s
}

func (p ContainerPolicy) PruneArgs() []string {
	if p.Skip || p.Err != nil || len(p.Exclusions) > 1 {
		return nil
	}
	args := append([]string{"container", dockerPruneCommand, dockerForceFlag}, untilFilter(p.Age)...)
	for _, rule := range p.Exclusions {
		args = append(args, dockerFilterFlag, negativeLabel+rule)
	}
	return args
}
