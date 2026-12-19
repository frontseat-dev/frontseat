package pluginhost

import (
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/frontseat-dev/frontseat/build/engine/pattern"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
)

// CheckChanges holds an action that generates source in place (changes)
// to what the contract says of one: a build, of no outputs, exports or
// platform, whose patterns select something beneath its project and are
// none of them in .git or .frontseat, and whose configuration, where it
// names one, is a file of the repository written plainly. What is the
// action, as a mistake names it. An action without changes is not
// looked at.
func CheckChanges(what string, action *pluginv1.Action) error {
	changes := action.GetChanges()
	if changes == nil {
		return nil
	}
	switch {
	case action.GetBuild() == nil:
		return fmt.Errorf("%s says what it changes in place and is no build: only a build generates source in place", what)
	case len(action.GetOutputs()) > 0:
		return fmt.Errorf("%s says what it changes in place and leaves %q: what it leaves is what it changed, and nothing else", what, action.GetOutputs()[0].GetPath())
	case len(action.GetExports()) > 0:
		return fmt.Errorf("%s says what it changes in place and exports %q: nothing reads what it leaves", what, action.GetExports()[0].GetName())
	case action.GetPlatform() != "":
		return fmt.Errorf("%s says what it changes in place and a platform %q: it runs on the grid's workers that give it its root to write", what, action.GetPlatform())
	case action.GetVersioned():
		return fmt.Errorf("%s says what it changes in place and is versioned: what it writes into the source is the same from one release to the next", what)
	}
	if err := CheckGeneratedPatterns(what+"'s changes", changes.GetPatterns()); err != nil {
		return err
	}
	for _, selection := range changes.GetPatterns() {
		if strings.HasPrefix(selection, "!") {
			continue
		}
		if parts := strings.Split(ChangedDirectory(selection), "/"); slices.Contains(parts, ".git") || slices.Contains(parts, ".frontseat") {
			return fmt.Errorf("%s changes %q, which is in .git or .frontseat: neither is the action's to change", what, selection)
		}
	}
	if configuration := changes.GetConfiguration(); configuration != "" && !plainDirectory(configuration) {
		return fmt.Errorf("%s names the configuration %q, which is not a file of the repository written plainly", what, configuration)
	}
	return nil
}

// ChangedDirectory is the directory a pattern of changes selects beneath,
// relative to the project, "." where it may select anything of it: what
// it names before its first character that stands for more than itself,
// to the last "/" before that, or the whole of it where it names one path.
func ChangedDirectory(selection string) string {
	selection, _ = pattern.IsAll(strings.TrimPrefix(selection, "!"))
	literal := pattern.Literal(selection)
	if literal == "" {
		return "."
	}
	return path.Clean(literal)
}
