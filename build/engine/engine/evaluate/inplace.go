package evaluate

import (
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"

	"google.golang.org/genproto/googleapis/rpc/status"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	"github.com/frontseat-dev/frontseat/build/engine/engine/plan"
	"github.com/frontseat-dev/frontseat/build/engine/pattern"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
	"github.com/frontseat-dev/frontseat/sdk/go/entity"
)

// inPlace holds what each action that generates source in place may
// change (Action.changes) to what is theirs: what is generated into a
// directory (a GeneratedSource) is its producer's, and a Component's
// directory is its own, so where its patterns select within one of them
// that is beneath its project it changes nothing there
// (plan.Action.Unchangeable): a change there fails it when it runs, and
// no build that does not run it is refused for it. Two actions whose
// patterns could name one path are each refused (a refused action, which
// fails generate, the one build that runs it, naming the other): each
// would change what the other was worked out from. Could is said of what the patterns name before
// their first wildcard: two that name one directory, or one within the
// other, could, unless what one names is left out of the other by a
// pattern of it ("!dir/**") or is a directory it changes nothing of;
// where one of them names a path whole, it could only where the other's
// patterns select that path.
func inPlace(out *Evaluation) error {
	var changing []int
	for i := range out.Actions {
		if out.Actions[i].InPlace() {
			changing = append(changing, i)
		}
	}
	if len(changing) == 0 {
		return nil
	}
	owners := map[string][]string{}
	for _, located := range out.Entities {
		if located.Ref.Kind == entity.KindComponent {
			owners[located.Repository] = append(owners[located.Repository], path.Clean(located.Root))
		}
	}
	for _, i := range changing {
		action := &out.Actions[i]
		project := path.Clean(action.ProjectRoot)
		var theirs []string
		for _, claim := range out.Generated {
			if claim.Repository == action.Repository && beneath(path.Clean(claim.Directory), project) {
				theirs = append(theirs, path.Clean(claim.Directory))
			}
		}
		for _, root := range owners[action.Repository] {
			if root != project && root != "." && strictlyBeneath(root, project) {
				theirs = append(theirs, root)
			}
		}
		slices.Sort(theirs)
		theirs = slices.Compact(theirs)
		action.Unchangeable = theirs
	}
	// Two that could change one path are each refused, naming the other:
	// what refuses them is generate, which alone runs them, and no other
	// build is failed for it.
	refused := map[int][]string{}
	for n, i := range changing {
		for _, j := range changing[n+1:] {
			one, other := out.Actions[i], out.Actions[j]
			if one.Repository != other.Repository {
				continue
			}
			if at, could := couldChangeOne(one, other); could {
				first, second := one.Label.String(), other.Label.String()
				if second < first {
					first, second = second, first
				}
				why := fmt.Sprintf("%s and %s could each change %s in place: one action changes a path in place, so that neither changes what the other was worked out from", first, second, path.Join(one.Repository, at))
				refused[i] = append(refused[i], why)
				refused[j] = append(refused[j], why)
			}
		}
	}
	for i, why := range refused {
		action := &out.Actions[i]
		declared := proto.CloneOf(action.Declared)
		declared.Refusal = &status.Status{Code: int32(codes.FailedPrecondition), Message: strings.Join(why, "; ")}
		action.Declared = declared
	}
	return nil
}

// couldChangeOne says whether two actions of a repository that generate
// source in place could each change one path, and where.
func couldChangeOne(one, other plan.Action) (string, bool) {
	for _, mine := range one.Declared.GetChanges().GetPatterns() {
		if strings.HasPrefix(mine, "!") {
			continue
		}
		for _, theirs := range other.Declared.GetChanges().GetPatterns() {
			if strings.HasPrefix(theirs, "!") {
				continue
			}
			if at, could := couldMeet(one, mine, other, theirs); could {
				return at, true
			}
		}
	}
	return "", false
}

// couldMeet says whether a pattern of one action and one of another
// could select one path, and where.
func couldMeet(one plan.Action, mine string, other plan.Action, theirs string) (string, bool) {
	here := path.Join(path.Clean(one.ProjectRoot), pluginhost.ChangedDirectory(mine))
	there := path.Join(path.Clean(other.ProjectRoot), pluginhost.ChangedDirectory(theirs))
	// A pattern that names one path whole could meet another only where
	// the other's patterns select it.
	if namesOne(mine) {
		return here, selects(other, here)
	}
	if namesOne(theirs) {
		return there, selects(one, there)
	}
	switch {
	case beneath(here, there):
		return here, !unchanged(other, here)
	case beneath(there, here):
		return there, !unchanged(one, there)
	}
	return "", false
}

// namesOne says whether a pattern names one path, with no wildcard.
func namesOne(selection string) bool {
	selection, _ = pattern.IsAll(selection)
	return pattern.Literal(selection) == selection && !strings.ContainsAny(selection, `*?[{\`)
}

// selects says whether an action's patterns of changes select a path of
// its repository, and it may change it.
func selects(action plan.Action, at string) bool {
	return pattern.Within(path.Clean(action.ProjectRoot), at, action.Declared.GetChanges().GetPatterns()) && !unchanged(action, at)
}

// unchanged says whether an action that generates source in place changes
// nothing at or beneath a directory of its repository: one it changes
// nothing of (Unchangeable), or one a pattern of it leaves out whole
// ("!dir/**").
func unchanged(action plan.Action, at string) bool {
	for _, unchangeable := range action.Unchangeable {
		if beneath(at, unchangeable) {
			return true
		}
	}
	// The last pattern that speaks of the directory decides, as the last
	// to match a path does: one left out whole and selected again beneath
	// by a pattern after it is not left out.
	project := path.Clean(action.ProjectRoot)
	left := false
	for _, selection := range action.Declared.GetChanges().GetPatterns() {
		excluded, negated := strings.CutPrefix(selection, "!")
		if !negated {
			again := path.Join(project, pluginhost.ChangedDirectory(selection))
			if left && (beneath(again, at) || beneath(at, again)) {
				left = false
			}
			continue
		}
		directory, all := strings.CutSuffix(excluded, "/**")
		if all && !strings.ContainsAny(directory, `*?[{\`) && beneath(at, path.Join(project, directory)) {
			left = true
		}
	}
	return left
}

// beneath says whether a clean path of a repository is a directory or
// within it, "." holding every other.
func beneath(at, directory string) bool {
	return directory == "." || at == directory || strings.HasPrefix(at, directory+"/")
}

// strictlyBeneath says whether a clean path is within a directory, and
// not it.
func strictlyBeneath(at, directory string) bool {
	return at != directory && beneath(at, directory)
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
