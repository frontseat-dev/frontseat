package evaluate

import (
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/frontseat-dev/frontseat/build/engine/model"
	"github.com/frontseat-dev/frontseat/build/engine/pattern"
	"github.com/frontseat-dev/frontseat/build/engine/plan"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
)

// wholeRepository is what an action given the whole of a repository
// (pluginv1.WholeRepository) is given of it: every file of it a run
// sees, as any other action sees it (the repository's own ignore file
// applies, IgnoreFile), but the repository's .frontseat, every place an
// action of the repository Analyze declared leaves and every generated
// region, which an evaluation is given as its producer left it where
// the producer can be built before planning (wholeGenerated).
type wholeRepository struct {
	// left are the places, relative to the repository, the actions
	// Analyze declared leave, and generated the generated regions: each
	// left out whole.
	left, generated []string
	// leaves is left as a set.
	leaves map[string]bool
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
	w.leaves = make(map[string]bool, len(w.left))
	for _, place := range w.left {
		w.leaves[place] = true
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
		patterns = append(patterns, "!"+pattern.Escaped(place), "!"+pattern.Escaped(place)+"/**")
	}
	return pattern.Group{Patterns: patterns}
}

// repositorySelection replaces the initial ** of wholeRepository.group
// while keeping every exclusion, including those added after planning.
func repositorySelection(group pattern.Group, input *pluginv1.WholeRepository) pattern.Group {
	if input.GetOnlyReads() {
		group.Patterns = slices.Concat(input.GetReads(), group.Patterns[1:])
	}
	return group
}

// wholeFor is the repository selection an action is given,
// with the files its declaration has given as their excerpt
// (WholeRepository.excerpted) taken so.
func wholeFor(group pattern.Group, declared *pluginv1.Action) pattern.Group {
	input := pluginhost.WholeRepositoryOf(declared)
	group = repositorySelection(group, input)
	if excerpted := input.GetExcerpted(); len(excerpted)+len(input.GetPlaceholders()) > 0 {
		group.Takings = []pattern.Taking{{Within: pattern.Selection{slices.Clone(group.Patterns)}, Excerpted: slices.Clone(excerpted), Placeholders: slices.Clone(input.GetPlaceholders())}}
	}
	return group
}

// givenWhole gives each action of a repository that is given the whole of
// it what it is given (wholeRepository.group).
func givenWhole(repository string, out *Evaluation) {
	var whole *wholeRepository
	var left *placesLeft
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
			action.Sources = append(action.Sources, wholeFor(whole.group(), action.Declared))
			if action.Declared.GetEvaluate() != nil {
				if left == nil {
					left = placesLeftOf(out.Actions, out.Evaluations)
				}
				whole.hold(action, out, left)
			}
		}
	}
}

// hold holds an evaluation given the whole repository as an action given
// it is held (leftOut), of what the workspace's actions leave (left),
// where what it is given leaves the checkout out: what its own source
// and what it says it reads of the repository select
// (WholeRepository.reads) is refused before it runs at each place an
// action Analyze declared leaves, and in each generated region not bound
// into it (stage). It is given the checkout at a place only a Plan's
// action leaves, as it was before that Plan.
// Its own source groups are given nothing of the checkout at those
// places either, as the whole repository is not, so that what they
// select there is refused and not read as it is.
func (w *wholeRepository) hold(evaluation *plan.Action, out *Evaluation, left *placesLeft) {
	plain := repositorySelection(w.group(), pluginhost.WholeRepositoryOf(evaluation.Declared))
	own := ownGroups(evaluation.Sources, plain, evaluation.Declared)
	evaluation.Unexcluded = own
	evaluation.Shadowed = slices.DeleteFunc(left.shadowed(*evaluation, own, guarded(*evaluation, exportersOf(evaluation.Repository, out.Actions))), func(shadow plan.Shadow) bool {
		return !w.leaves[shadow.Place]
	})
	var places []string
	for _, shadow := range evaluation.Shadowed {
		places = append(places, shadow.Place)
	}
	filter(evaluation, places, func(group pattern.Group) (pattern.Group, bool) {
		return group, path.Clean(group.Directory) == "." && slices.Equal(group.Patterns, plain.Patterns)
	})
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
// it leaves (wholeRepository.group, more than Analyze's alone), and by
// any other pattern of it none of those places either; and of
// what its patterns select, nothing at a place it exports, nor at the
// place of an export it is handed, nor at a file its tool says its
// plugin reads (guarded), so that no copy the checkout holds there poses
// as what its run left. Every other action reads the checkout there as
// it is, as its tool would on its own, and is kept by what it read. An
// evaluation is given what it was, so that it is the evaluation it was.
// What it changes it changes in copies: an evaluation's actions may share
// what they are given with another's.
func leftOut(repository string, out *Evaluation, whole *wholeRepository) {
	var more []string
	known := map[string]bool{}
	if whole != nil {
		for _, place := range whole.left {
			known[place] = true
		}
		for _, actions := range [][]plan.Action{out.Actions, out.Evaluations} {
			for _, action := range actions {
				if action.Repository != repository {
					continue
				}
				for _, place := range leftBy(nil, action) {
					if !known[place] {
						known[place] = true
						more = append(more, place)
					}
				}
			}
		}
	}
	var plain, wider pattern.Group
	if whole != nil {
		plain, wider = whole.group(), whole.group(more...)
	}
	exporting := exportersOf(repository, out.Actions)
	var left *placesLeft
	for i := range out.Actions {
		action := &out.Actions[i]
		if action.Repository != repository || action.IsShared() || action.Declared.GetEvaluate() != nil {
			continue
		}
		places := guarded(*action, exporting)
		// An action given the whole repository is given nothing of the
		// checkout where an action leaves by any other pattern of it
		// either (a package's own files, read to accept what is generated
		// into it), so that no copy there poses as what a run left.
		selected, final := plain, wider
		if input := pluginhost.WholeRepositoryOf(action.Declared); whole != nil && input != nil {
			selected = repositorySelection(plain, input)
			final = repositorySelection(wider, input)
			own := ownGroups(action.Sources, selected, action.Declared)
			action.Unexcluded = own
			if left == nil {
				left = placesLeftOf(out.Actions, out.Evaluations)
			}
			action.Shadowed = left.shadowed(*action, own, places)
			places = slices.Concat(places, whole.left, more)
		}
		if len(places) == 0 && len(more) == 0 {
			continue
		}
		filter(action, places, func(group pattern.Group) (pattern.Group, bool) {
			instead := final
			instead.Takings = group.Takings
			return instead, whole != nil && path.Clean(group.Directory) == "." && slices.Equal(group.Patterns, selected.Patterns)
		})
	}
}

// exporter names an action of a repository that exports, by its project
// and plugin and its own name, as an Input.export names it.
type exporter struct{ root, plugin, name string }

// exportersOf are the actions of a repository that export, by what names
// each.
func exportersOf(repository string, actions []plan.Action) map[exporter]*pluginv1.Action {
	out := map[exporter]*pluginv1.Action{}
	for _, action := range actions {
		if action.Repository == repository && len(action.Declared.GetExports()) > 0 {
			out[exporter{action.ProjectRoot, action.Label.Plugin, action.Declared.GetName()}] = action.Declared
		}
	}
	return out
}

// guarded are the places, relative to the repository, where the
// checkout's copy would pose as what a run left to an action: each place
// it exports, the place of each export it is handed (Input.export, of an
// action of its project), and each file its tool says its plugin reads.
func guarded(action plan.Action, exporting map[exporter]*pluginv1.Action) []string {
	var places []string
	for _, export := range action.Declared.GetExports() {
		places = append(places, path.Join(action.ProjectRoot, pluginhost.PlaceOf(export)))
	}
	for _, file := range pluginhost.ResultFiles(action.Declared) {
		places = append(places, path.Join(action.ProjectRoot, file))
	}
	for _, input := range action.Declared.GetInputs() {
		ref := input.GetExport()
		if ref == nil {
			continue
		}
		for _, export := range exporting[exporter{action.ProjectRoot, action.Label.Plugin, ref.GetAction()}].GetExports() {
			if export.GetName() == ref.GetExport() {
				places = append(places, path.Join(action.ProjectRoot, pluginhost.PlaceOf(export)))
			}
		}
	}
	return places
}

// filter gives an action what its patterns select less each place,
// relative to its repository (withoutPlaces), and a group replaced says
// stands in its place where it says so. What it changes it changes in
// copies: an evaluation's actions may share what they are given with
// another's.
func filter(action *plan.Action, places []string, replaced func(pattern.Group) (pattern.Group, bool)) {
	if action.IsShared() || len(places) == 0 && replaced == nil {
		return
	}
	sources := slices.Clone(action.Sources)
	for j, group := range sources {
		if replaced != nil {
			if instead, is := replaced(group); is {
				sources[j] = instead
				continue
			}
		}
		sources[j].Patterns = withoutPlaces(group, places)
	}
	action.Sources = sources
}

// handedPlaces are the places, relative to its repository, where an
// export an action is handed of another project sits (Handed.Into): what
// is handed wins over what the checkout holds there, whichever way it
// was handed. declared is what each action declared, by its label.
func handedPlaces(action plan.Action, declared map[model.Label]*pluginv1.Action) []string {
	var places []string
	for _, handed := range action.Handed {
		for _, read := range handed.Artifacts {
			if pluginhost.ExportAt(declared[read.From], read.Output) != nil {
				places = append(places, handedAt(action.ProjectRoot, handed.Into, read.Output))
			}
		}
	}
	return places
}

// handedAt is where, relative to its repository, what an action of the
// project at root is handed sits: the output of the provider, placed in
// the directory into of the project (Handed.Into).
func handedAt(root, into, output string) string {
	return path.Join(root, into, output)
}

// withoutPlaces is what a group's patterns select, less each place, each
// relative to the repository, that is beneath the group's directory, or
// holds it: each written once.
func withoutPlaces(group pattern.Group, places []string) []string {
	patterns := group.Patterns
	if !slices.ContainsFunc(patterns, func(each string) bool { return !strings.HasPrefix(each, "!") }) {
		// It selects nothing to leave anything out of.
		return patterns
	}
	// One directory, however it is spelled, as pattern.Within reads it.
	directory := path.Clean(group.Directory)
	for _, place := range places {
		rel, beneath := strings.CutPrefix(place, directory+"/")
		var excluding []string
		switch {
		case directory == ".":
			excluding = []string{"!" + pattern.Escaped(place), "!" + pattern.Escaped(place) + "/**"}
		case beneath:
			excluding = []string{"!" + pattern.Escaped(rel), "!" + pattern.Escaped(rel) + "/**"}
		case place == directory || strings.HasPrefix(directory, place+"/"):
			// The group is at the place, or beneath it: all of it.
			excluding = []string{"!**"}
		default:
			continue
		}
		for _, excluded := range excluding {
			if !slices.Contains(patterns, excluded) {
				patterns = append(slices.Clip(patterns), excluded)
			}
		}
	}
	return patterns
}

// declaredBy is what each action declared, by its label.
func declaredBy(actions []plan.Action) map[model.Label]*pluginv1.Action {
	declared := make(map[model.Label]*pluginv1.Action, len(actions))
	for _, action := range actions {
		declared[action.Label] = action.Declared
	}
	return declared
}

// bindEvaluations gives each evaluation what a producer generates where
// an input set it reads accepts it (plan.BindEvaluations), and then each
// evaluation given the whole of its repository each region generated in
// that repository, as its producer left it, where the producer can be
// built before anything is planned (wholeGenerated).
func bindEvaluations(out *Evaluation) error {
	if err := plan.BindEvaluations(out.Evaluations, out.Generated); err != nil {
		return err
	}
	return wholeGenerated(out)
}

// wholeGenerated gives each evaluation given the whole of its repository
// each region generated in it whose producer can be built before
// anything is planned (Evaluate): an action Analyze declared, of a
// project no evaluation covers, as an input set that accepts generated
// source is given it (generatedBeforePlanning). What the checkout holds
// there is never read: the region stays left out of what the evaluation
// reads of the checkout (wholeRepository.group), and the producer's files
// are placed there in its stead. A region whose producer cannot be built
// before planning stays left out and is not given, as it is of every
// action given the whole repository; one bound already is bound once.
func wholeGenerated(out *Evaluation) error {
	if len(out.Evaluations) == 0 || len(out.Generated) == 0 {
		return nil
	}
	var byLabel map[model.Label]plan.Action
	var generators map[model.Label]bool
	for i := range out.Evaluations {
		evaluation := &out.Evaluations[i]
		// A restricted selection keeps only its explicit generated bindings.
		if input := pluginhost.WholeRepositoryOf(evaluation.Declared); input == nil || input.GetOnlyReads() {
			continue
		}
		for _, claim := range out.Generated {
			if claim.Repository != evaluation.Repository {
				continue
			}
			// Where it is bound already at the region itself, by an input
			// set that accepts generated source, that binding may select
			// part of it alone: the whole of it takes its place. One that
			// places it elsewhere (handed into another directory) stays.
			at := path.Clean(claim.Directory)
			whole := slices.ContainsFunc(evaluation.Artifacts, func(bound plan.ArtifactInput) bool {
				return bound.Source.Producer == claim.Producer && bound.Source.Directory == claim.Directory && wholly(bound) && path.Join(evaluation.ProjectRoot, bound.Into, bound.Within) == at
			})
			if whole {
				continue
			}
			if byLabel == nil {
				byLabel, generators = declared(out)
			}
			if coveredBy(out.Evaluations, claim.Repository, claim.ProjectRoot, claim.Producer.Plugin) || unbuilt(out, byLabel, generators, claim.Producer, true) != "" {
				continue
			}
			// The repository's root, from the evaluation's project.
			into, err := filepath.Rel(filepath.FromSlash("/"+evaluation.ProjectRoot), filepath.FromSlash("/"))
			if err != nil {
				return err
			}
			evaluation.Artifacts = slices.DeleteFunc(evaluation.Artifacts, func(bound plan.ArtifactInput) bool {
				return bound.Source.Producer == claim.Producer && bound.Source.Directory == claim.Directory && path.Join(evaluation.ProjectRoot, bound.Into, bound.Within) == at
			})
			evaluation.Artifacts = append(evaluation.Artifacts, plan.ArtifactInput{Source: claim, Into: filepath.ToSlash(into), Within: at, Patterns: []string{"**"}, Generated: []pattern.Selection{{{"**"}}}})
			if !slices.Contains(evaluation.Needs, claim.Producer) {
				evaluation.Needs = append(evaluation.Needs, claim.Producer)
				evaluation.ArtifactOnly = append(evaluation.ArtifactOnly, claim.Producer)
				evaluation.WholeOnly = append(evaluation.WholeOnly, claim.Producer)
			}
		}
	}
	return nil
}

// wholly is whether a binding is the one wholeGenerated makes: every
// file of the region, at its place from the repository's root.
func wholly(bound plan.ArtifactInput) bool {
	return slices.Equal(bound.Patterns, []string{"**"}) && len(bound.Generated) == 1 && len(bound.Generated[0]) == 1 && slices.Equal(bound.Generated[0][0], []string{"**"})
}

// withoutFailedProducers is each evaluation that did not run for want of
// producers wholeGenerated gave it, which it needed for nothing else
// before (Action.WholeOnly), and of nothing else, without them:
// their regions left out, as a region whose producer cannot be built
// before planning is. So a generator that fails fails no evaluation of
// the whole repository that it is given to: what it would have
// generated is not there, which the evaluation's tool says as it says
// any file that is not there. One a producer failed that it is given
// otherwise too, or that did not run for another reason, is not run
// again.
func withoutFailedProducers(due []plan.Action, left map[model.Label]Evaluated) []plan.Action {
	var again []plan.Action
	for _, evaluation := range due {
		blocked := left[evaluation.Label].Blocked
		if len(blocked) == 0 || pluginhost.WholeRepositoryOf(evaluation.Declared) == nil {
			continue
		}
		wholeOnly := func(producer model.Label) bool {
			given := false
			for _, bound := range evaluation.Artifacts {
				if bound.Source.Producer == producer {
					if !wholly(bound) {
						return false
					}
					given = true
				}
			}
			return given && slices.Contains(evaluation.WholeOnly, producer)
		}
		if !slices.ContainsFunc(blocked, func(label model.Label) bool { return !wholeOnly(label) }) {
			stripped := plan.CloneActions([]plan.Action{evaluation})[0]
			failed := func(label model.Label) bool { return slices.Contains(blocked, label) }
			stripped.Artifacts = slices.DeleteFunc(stripped.Artifacts, func(bound plan.ArtifactInput) bool { return failed(bound.Source.Producer) })
			stripped.Needs = slices.DeleteFunc(stripped.Needs, failed)
			stripped.ArtifactOnly = slices.DeleteFunc(stripped.ArtifactOnly, failed)
			stripped.WholeOnly = slices.DeleteFunc(stripped.WholeOnly, failed)
			// It goes without those regions, and is held to nothing of the
			// checkout there, nor where a producer that failed leaves
			// (hold): what it would have made is not there. Everywhere
			// else it is held as it was.
			var regions []string
			for _, claim := range stripped.GeneratedSources {
				if failed(claim.Producer) && claim.Repository == stripped.Repository {
					regions = append(regions, path.Clean(claim.Directory))
				}
			}
			stripped.Shadowed = slices.DeleteFunc(stripped.Shadowed, func(shadow plan.Shadow) bool { return failed(shadow.By) })
			for i := range stripped.Unexcluded {
				stripped.Unexcluded[i].Patterns = withoutPlaces(stripped.Unexcluded[i], regions)
			}
			again = append(again, stripped)
		}
	}
	return again
}

// ownGroups are an action's own source groups, as it declared them and
// before anything is left out of them, without the group of the whole
// repository.
func ownGroups(sources []pattern.Group, whole pattern.Group, declared *pluginv1.Action) []pattern.Group {
	var out []pattern.Group
	for _, group := range sources {
		if path.Clean(group.Directory) == "." && slices.Equal(group.Patterns, whole.Patterns) {
			continue
		}
		out = append(out, group)
	}
	out = pattern.CloneGroups(out)
	// What it says it reads of the whole repository, which no pattern of
	// its project names (WholeRepository.reads), is held as its own.
	if reads := pluginhost.WholeRepositoryOf(declared).GetReads(); len(reads) > 0 {
		out = append(out, pattern.Group{Directory: ".", Patterns: slices.Clone(reads)})
	}
	return out
}

// shadowed are the places another action of the repository leaves, and by
// which action, that an action given the whole repository is given
// nothing of the checkout at and that its own source groups may select
// (plan.Action.Shadowed), but those where what it is handed or exports
// sits (guarded), which it is given otherwise. What its own groups do
// select there is refused before it runs (stage). They are in the order
// of the actions and of what each leaves (leftBy), as the places each
// action leaves are looked through; what each leaves is read of the
// index made once for all of them (placesLeft), and only the places its own
// groups may reach are looked at, so that a repository of many actions
// that each leave thousands of places is not looked through for each.
func (l *placesLeft) shadowed(action plan.Action, own []pattern.Group, guarded []string) []plan.Shadow {
	in := l.repositories[action.Repository]
	if len(own) == 0 || in == nil {
		return nil
	}
	reached := map[string]bool{}
	for _, group := range own {
		directory := path.Clean(group.Directory)
		// What the group may select beneath a place it holds, beneath
		// the group's directory: the places that begin with it and a
		// slash, which are together among the places sorted.
		from, to := 0, len(in.sorted)
		if directory != "." {
			from = sort.SearchStrings(in.sorted, directory+"/")
			to = from
			for to < len(in.sorted) && strings.HasPrefix(in.sorted[to], directory+"/") {
				to++
			}
		}
		for _, place := range in.sorted[from:to] {
			if reached[place] {
				continue
			}
			if within, beneath := holds(directory, place); beneath && (within == "" || !pattern.Excludes(group.Patterns, within)) {
				reached[place] = true
			}
		}
		// A group at a place, or beneath it, may select something of it:
		// the place is the group's directory, one above it, or the top.
		if _, there := in.at["."]; there {
			reached["."] = true
		}
		if _, there := in.at[directory]; there {
			reached[directory] = true
		}
		for i := range len(directory) {
			if directory[i] == '/' && i > 0 {
				if _, there := in.at[directory[:i]]; there {
					reached[directory[:i]] = true
				}
			}
		}
	}
	var picked []int
	for place := range reached {
		if slices.Contains(guarded, place) {
			continue
		}
		picked = append(picked, in.at[place]...)
	}
	slices.Sort(picked)
	var out []plan.Shadow
	for _, i := range picked {
		if shadow := in.entries[i]; shadow.By != action.Label {
			out = append(out, shadow)
		}
	}
	return out
}

// placesLeft is, of each repository, every place an action of it leaves,
// and by which action (leftBy), in the order of the actions and of what
// each leaves: what shadowed looks places up in, made once of the
// actions there are and not for each action given the whole repository.
type placesLeft struct {
	repositories map[string]*leftIn
}

// leftIn is what the actions of one repository leave: each place, by the
// action that leaves it, in order (entries); where each place is among
// them (at); and the places, each once, sorted.
type leftIn struct {
	entries []plan.Shadow
	at      map[string][]int
	sorted  []string
}

// placesLeftOf is what the actions of groups leave, read once of each.
func placesLeftOf(groups ...[]plan.Action) *placesLeft {
	l := &placesLeft{repositories: map[string]*leftIn{}}
	var places []string
	for _, actions := range groups {
		for _, action := range actions {
			in := l.repositories[action.Repository]
			if in == nil {
				in = &leftIn{at: map[string][]int{}}
				l.repositories[action.Repository] = in
			}
			places = leftBy(places[:0], action)
			for _, place := range places {
				place = path.Clean(place)
				if _, known := in.at[place]; !known {
					in.sorted = append(in.sorted, place)
				}
				in.at[place] = append(in.at[place], len(in.entries))
				in.entries = append(in.entries, plan.Shadow{Place: place, By: action.Label})
			}
		}
	}
	for _, in := range l.repositories {
		slices.Sort(in.sorted)
	}
	return l
}

// holds reports whether a root holds a place, at it or beneath it, and
// where the place is from the root. A root of "." holds every place.
func holds(root, place string) (string, bool) {
	switch {
	case root == place:
		return "", true
	case root == ".":
		return place, true
	case strings.HasPrefix(place, root+"/"):
		return place[len(root)+1:], true
	}
	return "", false
}
