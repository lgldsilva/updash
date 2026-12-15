package scanner

import (
	"strings"

	"github.com/lgldsilva/updash/internal/sizefmt"
)

// dockerReclaimIsZero reports whether a `docker system df` Reclaimable value
// is numerically zero. Docker prints "<size> (<pct>%)", so "0B (0%)", "0B"
// and "0.0B (0%)" are all zero. An unparseable value is not proven zero and
// is kept as a candidate, as before.
func dockerReclaimIsZero(reclaim string) bool {
	size := strings.TrimSpace(reclaim)
	if i := strings.Index(size, "("); i >= 0 {
		size = strings.TrimSpace(size[:i])
	}
	n, err := sizefmt.Parse(size)
	if err != nil {
		return false
	}
	return n == 0
}
