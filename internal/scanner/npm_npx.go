package scanner

import (
	"os"
	"path/filepath"
	"time"

	"github.com/lgldsilva/updash/internal/config"
)

// staleNpxEntries returns the _npx extraction directories whose modification
// time is older than UPDASH_DEV_CACHE_MAX_DAYS. Recent extractions stay: an
// npx run may be using them right now. Symlinks are never followed.
func staleNpxEntries(npxDir string, now time.Time) []string {
	entries, err := os.ReadDir(npxDir)
	if err != nil {
		return nil
	}
	cutoff := now.Add(-time.Duration(config.DevCacheMaxDays()) * 24 * time.Hour)
	var stale []string
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		info, err := entry.Info()
		if err != nil || !info.ModTime().Before(cutoff) {
			continue
		}
		stale = append(stale, filepath.Join(npxDir, entry.Name()))
	}
	return stale
}
