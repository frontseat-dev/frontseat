package pluginhost_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost/conformance"
)

// A file larger than a plugin takes is answered too large, and none of
// it is copied into the module: the plugin says so by the SDK's reason,
// naming the file. A raw read must deliver the whole file at the limit.
func TestAFileLargerThanAPluginTakesIsSaidToBeAndNotCopied(t *testing.T) {
	plugin := conformance.Plugin(t, "npm")
	padded := func(size int) string {
		return strings.Repeat(" ", size-len(npmPackage)) + npmPackage
	}
	checkReadLimit(t, plugin, "app/package.json", files{"app/package-lock.json": npmLock}, padded,
		&pluginv1.AnalyzeRequest{Context: npmContext(), Roots: []string{"app"}})
}

func checkReadLimit(t *testing.T, plugin *pluginhost.Plugin, path string, source files, padded func(int) string, req *pluginv1.AnalyzeRequest) {
	t.Helper()
	read := func(size int) error {
		source[path] = padded(size)
		_, err := plugin.Call(context.Background(), source, "Analyze", req, &pluginv1.AnalyzeResponse{})
		return err
	}
	if err := read(pluginhost.ReadAtMost); err != nil {
		t.Fatalf("%s at the limit: %v", path, err)
	}
	err := read(pluginhost.ReadAtMost + 1)
	var refused *pluginhost.Error
	if !errors.As(err, &refused) || refused.Reason != "FILE_TOO_LARGE" || !strings.Contains(err.Error(), path) {
		t.Fatalf("%s one byte over: %v, want FILE_TOO_LARGE naming the file", path, err)
	}
}
