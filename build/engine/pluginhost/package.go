package pluginhost

import (
	"fmt"

	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
)

// CheckPackage holds an action of the kind Package to what the contract
// says of one: each file it leaves, and each file within a directory it
// leaves, is an artifact of a release, so it leaves at least one thing,
// each a file or a directory it is sure to leave. What is the action, as
// a mistake names it.
func CheckPackage(what string, action *pluginv1.Action) error {
	if action.GetPackage() == nil {
		return nil
	}
	if len(action.GetOutputs()) == 0 {
		return fmt.Errorf("%s is a package and leaves nothing: what it leaves is what ships", what)
	}
	for _, output := range action.GetOutputs() {
		if output.GetOptional() {
			return fmt.Errorf("%s is a package and may not leave %q: what ships is left, or the package failed", what, output.GetPath())
		}
	}
	return nil
}
