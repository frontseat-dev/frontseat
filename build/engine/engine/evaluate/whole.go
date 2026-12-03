package evaluate

import (
	"path"
	"slices"
	"strings"

	"github.com/frontseat-dev/frontseat/build/engine/engine/plan"
	"github.com/frontseat-dev/frontseat/build/engine/pattern"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
)

// wholeRepository is what an action given the whole of a repository
// (pluginv1.WholeRepository) is given of it: every file of it a run
// sees, as any other action sees it (the repository's own ignore file
// applies, IgnoreFile), but the repository's .frontseat, every place an
// action of the repository Analyze declared leaves and every generated
// region.
type wholeRepository struct {
	// left are the places, relative to the repository, the actions
	// Analyze declared leave, and generated the generated regions: each
	// left out whole.
	left, generated []string
}

// wholeOf reads what a repository holds for the actions given the whole
// of it, as out holds the repository's actions now.
func wholeOf(repository string, out *Evaluation) *wholeRepository {
	w := &wholeRepository{}
	for _, actions := range [][]plan.Action{out.Actions, out.Evaluations} {
		for _, action := range actions {
			if action.Repository != repository {
				continue
			}
			w.left = leftBy(w.left, action)
		}
	}
	for _, generated := range out.Generated {
		if generated.Repository == repository {
			w.generated = append(w.generated, path.Clean(generated.Directory))
		}
	}
	return w
}

// group is what an action given the whole repository is given of it, as
// a selection of the repository's files: everything, but what is left
// out, and the places more says, relative to the repository.
func (w *wholeRepository) group(more ...string) pattern.Group {
	patterns := []string{"**", "!.frontseat/**", "!.frontseat"}
	for _, place := range slices.Concat(w.left, w.generated, more) {
		patterns = append(patterns, "!"+literal(place), "!"+literal(place)+"/**")
	}
	return pattern.Group{Patterns: patterns}
}

// literal is a path written as a pattern that selects it alone: what a
// pattern reads as more than itself is escaped.
func literal(at string) string {
	if !strings.ContainsAny(at, `*?[]{}\!`) {
		return at
	}
	var b strings.Builder
	for _, c := range at {
		if strings.ContainsRune(`*?[]{}\!`, c) {
			b.WriteByte('\\')
		}
		b.WriteRune(c)
	}
	return b.String()
}

// givenWhole gives each action of a repository that is given the whole of
// it what it is given (wholeRepository.group).
func givenWhole(repository string, out *Evaluation) {
	var whole *wholeRepository
	for _, actions := range [][]plan.Action{out.Actions, out.Evaluations} {
		for i := range actions {
			action := &actions[i]
			if action.Repository != repository || action.IsShared() {
				continue
			}
			if pluginhost.WholeRepositoryOf(action.Declared) == nil {
				continue
			}
			if whole == nil {
				whole = wholeOf(repository, out)
				out.planningState().wholes[repository] = whole
			}
			action.Sources = append(action.Sources, whole.group())
		}
	}
}

// leftBy is places, with each place an action leaves, but in its home,
// relative to the repository.
func leftBy(places []string, action plan.Action) []string {
	for _, at := range pluginhost.Leaves(action.Declared) {
		if !strings.HasPrefix(at, "~/") {
			places = append(places, path.Join(action.ProjectRoot, at))
		}
	}
	return places
}

// leftOut gives each action of a repository that is no evaluation what
// it is given once every action of the repository is known, Plans' too:
// given the whole repository, everything but every place any action of
// it leaves (wholeRepository.group, more than Analyze's alone); and of
// what its patterns select, nothing at a place an action exports or
// beneath a directory a reported export is within, so that no copy the
// checkout holds there is given to it or joins what an export hands. An
// evaluation is given what it was, so that it is the evaluation it was.
// What it changes it changes in copies: an evaluation's actions may share
// what they are given with another's.
func leftOut(repository string, out *Evaluation, whole *wholeRepository) {
	var exported []string
	var more []string
	known := map[string]bool{}
	if whole != nil {
		for _, place := range whole.left {
			known[place] = true
		}
	}
	for _, actions := range [][]plan.Action{out.Actions, out.Evaluations} {
		for _, action := range actions {
			if action.Repository != repository {
				continue
			}
			for _, export := range action.Declared.GetExports() {
				at := export.GetPath()
				if at == "" {
					at = export.GetReported().GetWithin()
				}
				exported = append(exported, path.Join(action.ProjectRoot, strings.TrimSuffix(at, "/")))
			}
			for _, source := range pluginhost.ResultSources(action.Declared) {
				if file := source.GetFile(); file != "" {
					exported = append(exported, path.Join(action.ProjectRoot, file))
				}
			}
			if whole != nil {
				for _, place := range leftBy(nil, action) {
					if !known[place] {
						known[place] = true
						more = append(more, place)
					}
				}
			}
		}
	}
	if len(exported) == 0 && len(more) == 0 {
		return
	}
	var plain, wider pattern.Group
	if whole != nil {
		plain, wider = whole.group(), whole.group(more...)
	}
	for i := range out.Actions {
		action := &out.Actions[i]
		if action.Repository != repository || action.IsShared() || action.Declared.GetEvaluate() != nil {
			continue
		}
		sources := slices.Clone(action.Sources)
		for j, group := range sources {
			if whole != nil && group.Directory == "" && slices.Equal(group.Patterns, plain.Patterns) {
				sources[j] = wider
				continue
			}
			sources[j].Patterns = withoutPlaces(group, exported)
		}
		action.Sources = sources
	}
}

// withoutPlaces is what a group's patterns select, less each place, each
// relative to the repository, that is beneath the group's directory: each
// written once.
func withoutPlaces(group pattern.Group, places []string) []string {
	patterns := group.Patterns
	if !slices.ContainsFunc(patterns, func(each string) bool { return !strings.HasPrefix(each, "!") }) {
		// It selects nothing to leave anything out of.
		return patterns
	}
	for _, place := range places {
		rel := place
		if group.Directory != "" {
			var beneath bool
			if rel, beneath = strings.CutPrefix(place, group.Directory+"/"); !beneath {
				continue
			}
		}
		for _, excluded := range []string{"!" + literal(rel), "!" + literal(rel) + "/**"} {
			if !slices.Contains(patterns, excluded) {
				patterns = append(slices.Clip(patterns), excluded)
			}
		}
	}
	return patterns
}
