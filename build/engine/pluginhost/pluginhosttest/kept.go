package pluginhosttest

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
	"github.com/frontseat-dev/frontseat/internal/testing/testmodule"
)

// KeepCompiled tells this test program to keep what it compiles of the
// plugins beside the sets of modules a gate prepared for it
// (testmodule.Artifacts), and to load from there what another test
// program compiled: under the race detector a plugin is compiled in
// about a second, by every program that loads it, and a gate runs many.
// It is called from a TestMain, before any host is made.
//
// What is kept is found by the module's content, wazero's version and
// how its runtime is configured (pluginhost.Compiled), so a plugin
// built again, or another wazero, finds nothing of the one before; and
// it is kept where the sets are, in the directory of what Cargo built,
// which goes when that is cleared. Programs that keep there at once
// each write a file of their own and move it into place.
//
// Where no gate prepared the modules, as in a test action, which reads
// them where its build left them, or where the directory cannot be
// kept in, the program compiles in memory, as it did, and says why.
func KeepCompiled() {
	set := os.Getenv(testmodule.Artifacts)
	if set == "" {
		return
	}
	if err := pluginhost.Compiled(filepath.Join(filepath.Dir(set), "compiled")); err != nil {
		fmt.Fprintln(os.Stderr, err)
	}
}
