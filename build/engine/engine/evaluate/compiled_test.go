package evaluate_test

import (
	"os"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/pluginhost/pluginhosttest"
)

// The plugins these tests load are compiled once for every test program
// of a gate, and not by each.
func TestMain(m *testing.M) {
	pluginhosttest.KeepCompiled()
	os.Exit(m.Run())
}
