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

// Keep the real Go provider under its production deadline. The WASI fixture
// in TestEmbeddedProviderIsolatedPerManifest exercises the split under -race.
func TestEmbeddedWarmupSplitsLargeReplies(t *testing.T) {
	plugin := load(t)
	src := files{}
	// Each ampersand in the local directory becomes six bytes of JSON.
	replacements := "a => ./" + strings.Repeat("&", 360000) + "\n"
	for _, root := range []string{"a", "b"} {
		src[root+"/go.mod"] = "module example.org/" + root + "\nreplace (\n" + replacements + ")\n"
	}
	if err := plugin.WarmMetadata(t.Context(), src, "modfile", []string{"a/go.mod", "b/go.mod"}); err != nil {
		t.Fatal(err)
	}
}
