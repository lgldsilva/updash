package scanner

import "path/filepath"

// removedExtensionPaths returns the extension directories that the cleaner
// would delete: every scanned directory not kept, joined to extDir. Keeping
// the set here keeps the scan's Paths identical to what the cleaner keeps.
func removedExtensionPaths(extDir string, scanned, keep []string) []string {
	kept := make(map[string]bool, len(keep))
	for _, d := range keep {
		kept[d] = true
	}
	var out []string
	for _, d := range scanned {
		if !kept[d] {
			out = append(out, filepath.Join(extDir, d))
		}
	}
	return out
}
