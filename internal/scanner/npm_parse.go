package scanner

import (
	"encoding/json"
	"errors"
	"strings"

	"github.com/lgldsilva/updash/internal/model"
)

// npmOutdatedEntry is one package from `npm outdated --json`.
type npmOutdatedEntry struct {
	Current string `json:"current"`
	Wanted  string `json:"wanted"`
	Latest  string `json:"latest"`
}

// ParseNpmOutdatedJSON converts `npm outdated --json` output into Item list.
// Empty or "{}" yields no items (caller adds an OK placeholder when needed).
func ParseNpmOutdatedJSON(out []byte, cat model.Category) []*model.Item {
	items, _ := parseNpmOutdatedJSON(out, cat)
	return items
}

func parseNpmOutdatedJSON(out []byte, cat model.Category) ([]*model.Item, error) {
	var data map[string]npmOutdatedEntry
	if err := json.Unmarshal(out, &data); err != nil {
		return nil, err
	}
	if len(data) == 0 {
		return nil, nil
	}
	items := make([]*model.Item, 0, len(data))
	for name, pkg := range data {
		avail := pkg.Latest
		if avail == "" {
			avail = pkg.Wanted
		}
		items = append(items, &model.Item{
			Name:         name,
			Category:     cat,
			CurrentVer:   pkg.Current,
			AvailableVer: avail,
			Status:       model.StatusOutdated,
		})
	}
	return items, nil
}

// npmLsGlobal is the shape of `npm ls -g --json --depth=0`.
type npmLsGlobal struct {
	Dependencies map[string]struct {
		Version string `json:"version"`
	} `json:"dependencies"`
}

// ParseNpmLsGlobalVersions returns package → installed version from
// `npm ls -g --json --depth=0` (nil on invalid or dependency-less output).
func ParseNpmLsGlobalVersions(out []byte) map[string]string {
	var data npmLsGlobal
	if err := json.Unmarshal(out, &data); err != nil || len(data.Dependencies) == 0 {
		return nil
	}
	m := make(map[string]string, len(data.Dependencies))
	for name, dep := range data.Dependencies {
		m[name] = dep.Version
	}
	return m
}

// parseNpmOutdatedObject parses `npm outdated --json`. Empty stdout and `{}`
// are a successful empty result. Invalid JSON is an error.
func parseNpmOutdatedObject(out []byte) (map[string]npmOutdatedEntry, error) {
	if strings.TrimSpace(string(out)) == "" {
		return map[string]npmOutdatedEntry{}, nil
	}
	var data map[string]npmOutdatedEntry
	if err := json.Unmarshal(out, &data); err != nil {
		return nil, err
	}
	if data == nil {
		data = map[string]npmOutdatedEntry{}
	}
	return data, nil
}

// parseNpmOutdatedLatest maps a successful outdated payload to package → latest
// (falling back to wanted). An empty map means nothing is outdated.
func parseNpmOutdatedLatest(out []byte) (map[string]string, error) {
	data, err := parseNpmOutdatedObject(out)
	if err != nil {
		return nil, err
	}
	latest := make(map[string]string, len(data))
	for name, pkg := range data {
		avail := pkg.Latest
		if avail == "" {
			avail = pkg.Wanted
		}
		if !publishedVersion.MatchString(avail) || name == "error" {
			return nil, errors.New("invalid npm outdated entry")
		}
		latest[name] = avail
	}
	return latest, nil
}
