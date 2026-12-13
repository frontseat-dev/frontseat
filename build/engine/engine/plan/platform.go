package plan

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/frontseat-dev/frontseat/build/engine/model"
)

// Served refuses a build that would run an action on a platform
// (Action.platform) whose workers the daemon's settings do not name
// (platforms), before anything of it runs: the action is never run on
// the workers' own in its place, and a build that would fail it halfway
// runs nothing. It names the first such action, and every platform the
// settings name.
func Served(needed []Action, platforms map[string]map[string]string) error {
	for _, action := range needed {
		named := action.Declared.GetPlatform()
		if _, is := platforms[named]; named == "" || is {
			continue
		}
		said := "names none"
		if len(platforms) > 0 {
			said = "names " + strings.Join(slices.Sorted(maps.Keys(platforms)), " and ") + " alone"
		}
		return &model.Mistake{
			Repository: action.Repository,
			Rule:       "settings/platform-not-served",
			Reason:     "PLATFORM_NOT_SERVED",
			Message:    fmt.Sprintf("%s runs on %s, and the daemon's settings name no workers of it (platforms %s)", action.Label, named, said),
			Help:       fmt.Sprintf("name %s under platforms in the build's settings (docs/build-settings.md), with the properties of the grid's workers of it: where platform is of %s already, the same properties; or build where a grid has workers of it", named, named),
		}
	}
	return nil
}
