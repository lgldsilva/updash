package scanner

import (
	"context"
	"testing"

	"github.com/lgldsilva/updash/internal/model"
)

// A source that ignores its context outlives the per-source budget: a hung
// docker daemon would then block the whole scan.
func TestContainerLogProbesRunUnderTheSourceContext(t *testing.T) {
	type key struct{}
	prev := execCommand
	t.Cleanup(func() { execCommand = prev })
	probes, detached := 0, 0
	execCommand = func(ctx context.Context, _ string, args ...string) ([]byte, error) {
		probes++
		if ctx.Value(key{}) == nil {
			detached++
		}
		if len(args) > 0 && args[0] == "ps" {
			return []byte("abc\n"), nil
		}
		return []byte("\n"), nil
	}

	ctx := context.WithValue(context.Background(), key{}, true)
	scanContainerLogItem(ctx, model.PlatformInfo{HasDocker: true})

	if probes == 0 || detached != 0 {
		t.Fatalf("probes=%d, %d of them without the source context", probes, detached)
	}
}
