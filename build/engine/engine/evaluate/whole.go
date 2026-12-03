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
