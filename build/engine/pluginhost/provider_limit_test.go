//go:build !race

package pluginhost_test

import (
	"strings"
	"testing"

	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
)

// Go reads provider output instead of the raw manifest. The race detector
// instruments every WASM loop cancellation check. Run this deadline test
// separately in check:provider with the production runtime.
func TestGoMetadataAtTheReadLimit(t *testing.T) {
	padded := func(size int) string {
		return goMod + "//" + strings.Repeat("x", size-len(goMod)-3) + "\n"
	}
	checkReadLimit(t, load(t), "go.mod", files{}, padded, &pluginv1.AnalyzeRequest{Context: goContext()})
}
