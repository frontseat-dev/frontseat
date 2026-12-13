package pluginhost

import (
	"fmt"
	"slices"

	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
)

// CheckPlatform holds the platform an action says it runs on
// (Action.platform) to what the contract says of one in itself: only a
// build, a test, a check, a fetch and a package say one, and it is one
// of the platforms its project is shipped for, which the plugin was told
// (Context.platforms). What is the action, as a mistake names it.
func CheckPlatform(what string, action *pluginv1.Action, shipped []string) error {
	named := action.GetPlatform()
	if named == "" {
		return nil
	}
	switch action.GetKind().(type) {
	case *pluginv1.Action_Build, *pluginv1.Action_Test, *pluginv1.Action_Check, *pluginv1.Action_Fetch, *pluginv1.Action_Package:
	default:
		return fmt.Errorf("%s says the platform it runs on, and is %s: only a build, a test, a check, a fetch or a package says one", what, kindOf(action))
	}
	if !slices.Contains(shipped, named) {
		if len(shipped) == 0 {
			return fmt.Errorf("%s runs on %q, and its project is shipped for no platform: an action runs on one its project is shipped for (spec.frontseat.platforms)", what, named)
		}
		return fmt.Errorf("%s runs on %q, and its project is shipped for %v alone: an action runs on one its project is shipped for (spec.frontseat.platforms)", what, named, shipped)
	}
	return nil
}
