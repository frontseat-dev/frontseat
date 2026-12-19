package evaluate

import (
	"maps"
	"path"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	"github.com/frontseat-dev/frontseat/build/engine/engine/plan"
	"github.com/frontseat-dev/frontseat/build/engine/pattern"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/sdk/go/entity"
)

// inPlace holds what each action that generates source in place may
// change (Action.changes) to what is theirs: what is generated into a
// directory (a GeneratedSource) is its producer's, and a Component's
// directory is its own, so where its patterns select within one of them
// that is beneath its project it changes nothing there
// (plan.Action.Unchangeable): a change there fails it when it runs, and
// no build that does not run it is refused for it. Two that could change
// one path are refused by the build that generates and runs both
// (plan.Overlapping), and by no other.
func inPlace(out *Evaluation) error {
	if !slices.ContainsFunc(out.Actions, plan.Action.InPlace) {
		return nil
	}
	owners := map[string][]string{}
	for _, located := range out.Entities {
		if located.Ref.Kind == entity.KindComponent {
			owners[located.Repository] = append(owners[located.Repository], path.Clean(located.Root))
		}
	}
	for i := range out.Actions {
		action := &out.Actions[i]
		if !action.InPlace() {
			continue
		}
		project := path.Clean(action.ProjectRoot)
		var theirs []string
		for _, claim := range out.Generated {
			if claim.Repository == action.Repository && plan.Beneath(path.Clean(claim.Directory), project) {
				theirs = append(theirs, path.Clean(claim.Directory))
			}
		}
		for _, root := range owners[action.Repository] {
			if root != project && root != "." && plan.Beneath(root, project) {
				theirs = append(theirs, root)
			}
		}
		slices.Sort(theirs)
		theirs = slices.Compact(theirs)
		action.Unchangeable = theirs
	}
	return nil
}

// inPlaceOf is a project as it is built, where a generator of it writes
// a directory of the project whose files neither its plugin nor the
// Component that owns the directory says (spec.frontseat.generated,
// files): nobody has drawn the line there between what is generated and
// what people write, so it is run in place, among them, as it is run by
// hand, and its result is what it changed (Action.changes). It is so
// where every directory it is said to generate is one it writes as it is
// in the checkout (its output is the directory), and it leaves nothing
// else; otherwise it is as it was, and refused for want of its files
// (ownedBy).
func (out *Evaluation) inPlaceOf(repository string, project *pluginv1.Project) *pluginv1.Project {
	unsaid := map[string][]*pluginv1.GeneratedSource{}
	said := map[string]bool{}
	for _, generated := range project.GetGeneratedSources() {
		at := path.Join(project.GetRoot(), generated.GetDirectory())
		if len(generated.GetPatterns()) > 0 || generated.GetDestination() != "" || out.saysFilesOf(repository, at) {
			said[generated.GetAction()] = true
			continue
		}
		unsaid[generated.GetAction()] = append(unsaid[generated.GetAction()], generated)
	}
	var changed *pluginv1.Project
	for _, name := range slices.Sorted(maps.Keys(unsaid)) {
		if said[name] {
			continue
		}
		claims := unsaid[name]
		var patterns, outputs []string
		configuration := claims[0].GetConfiguration()
		fits := true
		for _, claim := range claims {
			directory := path.Clean(claim.GetDirectory())
			fits = fits && strings.TrimSuffix(claim.GetOutput(), "/") == directory && claim.GetConfiguration() == configuration
			outputs = append(outputs, claim.GetOutput())
			if directory == "." {
				patterns = append(patterns, "**")
			} else {
				patterns = append(patterns, pattern.Escaped(directory)+"/**")
			}
		}
		i := slices.IndexFunc(project.GetActions(), func(a *pluginv1.Action) bool { return a.GetName() == name })
		if !fits || i < 0 || len(project.GetActions()[i].GetExports()) > 0 || project.GetActions()[i].GetBuild() == nil {
			continue
		}
		for _, output := range project.GetActions()[i].GetOutputs() {
			fits = fits && slices.Contains(outputs, output.GetPath())
		}
		if !fits {
			continue
		}
		if changed == nil {
			changed = proto.CloneOf(project)
		}
		action := changed.GetActions()[i]
		action.Outputs = nil
		action.Changes = &pluginv1.Changes{Patterns: patterns, Configuration: configuration}
		changed.GeneratedSources = slices.DeleteFunc(changed.GeneratedSources, func(g *pluginv1.GeneratedSource) bool { return g.GetAction() == name })
	}
	if changed == nil {
		return project
	}
	return changed
}

// saysFilesOf says whether the Component that owns a directory of a
// repository says which of its files are generated.
func (out *Evaluation) saysFilesOf(repository, directory string) bool {
	for _, said := range out.said[repository] {
		if said.Directory == path.Clean(directory) && len(said.Files) > 0 {
			return true
		}
	}
	return false
}
