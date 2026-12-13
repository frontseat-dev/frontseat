package evaluate

import (
	"bytes"
	"fmt"
	"maps"
	"path"
	"reflect"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	"github.com/frontseat-dev/frontseat/build/engine/engine/plan"
	"github.com/frontseat-dev/frontseat/build/engine/model"
	"github.com/frontseat-dev/frontseat/build/engine/pattern"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
)

// merged makes one action of the builds of one project that plugins
// each declared running the same command, by one name: a package whose
// build script runs tsc and Vite is compiled by `npm run build` for
// each, and that runs once. The one is the first plugin's by name, and
// answers to the others' labels too (plan.Action.Also). It reads what
// any of them reads, is handed and arranged what any of them is, runs
// with every tool any of them names, and leaves what any of them
// leaves, a place beneath another still one of its own, and the one
// above it required where it is. What reads one of the others reads it, and what was
// handed or generated of one is the one's.
//
// Refused by name, naming both plugins: the same command with another
// environment, or another directory, versioned or exporting otherwise;
// one that leaves a file where the other leaves a directory; and a file
// both arrange, or are given (Action.files), otherwise. Each is a command that would run twice and
// write over itself, or one action that is two.
func merged(out *Evaluation) error {
	// By where and what first, which costs nothing of an action that
	// shares its name with no other build of its project, as nearly
	// every one does; then, among those that do, by their arguments.
	type named struct {
		repository, root, name string
	}
	type key struct {
		named
		command string
	}
	var builds map[named]int
	var shared []int
	for i, action := range out.Actions {
		if action.Declared.GetBuild() == nil || action.Declared.GetCommand() == nil {
			continue
		}
		if builds == nil {
			builds = make(map[named]int, len(out.Actions))
		}
		n := named{action.Repository, action.ProjectRoot, action.Name()}
		first, again := builds[n]
		switch {
		case !again:
			builds[n] = i
		case first >= 0:
			shared = append(shared, first, i)
			builds[n] = -1
		default:
			shared = append(shared, i)
		}
	}
	if len(shared) == 0 {
		return nil
	}
	slices.Sort(shared)
	groups := map[key][]int{}
	var order []key
	for _, i := range shared {
		action := out.Actions[i]
		arguments, err := proto.Marshal(&pluginv1.Command{Arguments: action.Declared.GetCommand().GetArguments()})
		if err != nil {
			return err
		}
		k := key{named{action.Repository, action.ProjectRoot, action.Name()}, string(arguments)}
		if groups[k] == nil {
			order = append(order, k)
		}
		groups[k] = append(groups[k], i)
	}
	renamed := map[model.Label]model.Label{}
	gone := map[int]bool{}
	for _, k := range order {
		group := groups[k]
		if len(group) < 2 {
			continue
		}
		slices.SortFunc(group, func(a, b int) int {
			return strings.Compare(out.Actions[a].Label.Plugin, out.Actions[b].Label.Plugin)
		})
		one := group[0]
		for _, other := range group[1:] {
			renamed[out.Actions[other].Label] = out.Actions[one].Label
			gone[other] = true
		}
	}
	if len(renamed) == 0 {
		return nil
	}
	rename := func(label *model.Label) {
		if to, is := renamed[*label]; is {
			*label = to
		}
	}
	// What was resolved of the other already, before its project was
	// planned, is the one's: each label once.
	renamedAll := func(labels []model.Label) []model.Label {
		if len(labels) == 0 {
			return labels
		}
		var out []model.Label
		for _, label := range labels {
			rename(&label)
			if !slices.Contains(out, label) {
				out = append(out, label)
			}
		}
		return out
	}
	renamedReads := func(reads []plan.Read) []plan.Read {
		if len(reads) == 0 {
			return reads
		}
		var out []plan.Read
		for _, read := range reads {
			rename(&read.From)
			if !slices.Contains(out, read) {
				out = append(out, read)
			}
		}
		return out
	}
	for _, actions := range [][]plan.Action{out.Actions, out.Evaluations} {
		for i := range actions {
			action := &actions[i]
			for j := range action.Handed {
				action.Handed[j].Artifacts = renamedReads(action.Handed[j].Artifacts)
			}
			action.Reads, action.IdleWithout = renamedReads(action.Reads), renamedReads(action.IdleWithout)
			action.Needs, action.ArtifactOnly, action.WholeOnly = renamedAll(action.Needs), renamedAll(action.ArtifactOnly), renamedAll(action.WholeOnly)
		}
	}
	for i := range out.Generated {
		rename(&out.Generated[i].Producer)
	}
	declared := declaredBy(out.Actions)
	exporters := map[string]map[exporter]*pluginv1.Action{}
	for _, k := range order {
		group := groups[k]
		if len(group) < 2 {
			continue
		}
		one := &out.Actions[group[0]]
		exporting, known := exporters[one.Repository]
		if !known {
			exporting = exportersOf(one.Repository, out.Actions)
			exporters[one.Repository] = exporting
		}
		places := guarded(*one, exporting)
		one.Declared = proto.CloneOf(one.Declared)
		for _, other := range group[1:] {
			places = append(places, guarded(out.Actions[other], exporting)...)
			if err := merge(one, out.Actions[other]); err != nil {
				return err
			}
		}
		// What any of them selected is the one's: each group holds
		// nothing at a place any of them guards or is handed, whoever's
		// group it was.
		filter(one, append(places, handedPlaces(*one, declared)...), nil)
		one.Sources = distinctGroups(one.Sources)
	}
	kept := out.Actions[:0]
	for i, action := range out.Actions {
		if !gone[i] {
			kept = append(kept, action)
		}
	}
	out.Actions = kept
	return nil
}

// merge makes one of an action and another plugin's that runs the same
// command (merged).
func merge(one *plan.Action, other plan.Action) error {
	refused := func(differ string) error {
		return &model.Mistake{Repository: one.Repository, Message: fmt.Sprintf("%s and %s run the same command, %q, with %s: a command run once is one action. Give one of them a command of its own",
			one.Label, other.Label, strings.Join(one.Declared.GetCommand().GetArguments(), " "), differ)}
	}
	ours, theirs := one.Declared, other.Declared
	switch {
	case !maps.Equal(ours.GetCommand().GetEnvironment(), theirs.GetCommand().GetEnvironment()) || !maps.Equal(one.Environment, other.Environment):
		return refused("another environment")
	case ours.GetCommand().GetDirectory() != theirs.GetCommand().GetDirectory():
		return refused("another directory")
	case ours.GetVersioned() != theirs.GetVersioned():
		return refused("one versioned and the other not")
	case ours.GetPlatform() != theirs.GetPlatform():
		return refused("another platform to run on")
	case len(ours.GetExports())+len(theirs.GetExports()) > 0 && !exportsEqual(ours.GetExports(), theirs.GetExports()):
		return refused("other exports")
	}
	one.Also = append(one.Also, other.Label)
	one.Also = append(one.Also, other.Also...)
	for _, input := range theirs.GetInputs() {
		if !slices.ContainsFunc(ours.GetInputs(), func(had *pluginv1.Input) bool { return proto.Equal(had, input) }) {
			ours.Inputs = append(ours.Inputs, input)
		}
	}
	for _, tool := range theirs.GetTools() {
		if !slices.Contains(ours.GetTools(), tool) {
			ours.Tools = append(ours.Tools, tool)
		}
	}
	outputs, clash := leftByEither(ours.GetOutputs(), theirs.GetOutputs())
	if clash != "" {
		return refused(fmt.Sprintf("%s left as a file by one and as a directory by the other", clash))
	}
	ours.Outputs = outputs
	one.Sources = union(one.Sources, other.Sources)
	one.References = union(one.References, other.References)
	one.WorkspaceFiles = union(one.WorkspaceFiles, other.WorkspaceFiles)
	one.Handed = union(one.Handed, other.Handed)
	for _, file := range other.Arranged {
		at := slices.IndexFunc(one.Arranged, func(had plan.Arranged) bool { return had.Path == file.Path })
		switch {
		case at < 0:
			one.Arranged = append(one.Arranged, file)
		case !bytes.Equal(one.Arranged[at].Content, file.Content) || one.Arranged[at].Executable != file.Executable:
			return refused(fmt.Sprintf("%s arranged otherwise for each", file.Path))
		}
	}
	for _, file := range theirs.GetFiles() {
		at := slices.IndexFunc(ours.GetFiles(), func(had *pluginv1.File) bool { return path.Clean(had.GetPath()) == path.Clean(file.GetPath()) })
		switch {
		case at < 0:
			ours.Files = append(ours.Files, file)
		case !bytes.Equal(ours.GetFiles()[at].GetContent(), file.GetContent()) || ours.GetFiles()[at].GetExecutable() != file.GetExecutable():
			return refused(fmt.Sprintf("%s given otherwise to each", path.Clean(file.GetPath())))
		}
	}
	// What either is told is held together: one's file is not where
	// the other's is a directory, nor where either leaves anything.
	if len(ours.GetFiles()) > 0 {
		if err := pluginhost.CheckFiles(ours); err != nil {
			return refused(fmt.Sprintf("files told together that cannot be: %v", err))
		}
	}
	return nil
}

// union is what either holds, each once, in the order it comes.
func union[T any](ours, theirs []T) []T {
	out := slices.Clone(ours)
	for _, each := range theirs {
		if !slices.ContainsFunc(out, func(had T) bool { return reflect.DeepEqual(had, each) }) {
			out = append(out, each)
		}
	}
	return out
}

// distinctGroups are groups less each that selects what one before it
// selects: two alike but for the order of the places their patterns
// leave out at their end, after which no pattern selects again, select
// the same. The first of those alike is kept, where it was.
func distinctGroups(groups []pattern.Group) []pattern.Group {
	out := make([]pattern.Group, 0, len(groups))
	for _, group := range groups {
		if !slices.ContainsFunc(out, func(had pattern.Group) bool { return alike(had, group) }) {
			out = append(out, group)
		}
	}
	return out
}

// alike says whether two groups select the same, read as distinctGroups
// reads them.
func alike(a, b pattern.Group) bool {
	return a.Directory == b.Directory && a.Committed == b.Committed && reflect.DeepEqual(a.Generated, b.Generated) && reflect.DeepEqual(a.Takings, b.Takings) && slices.Equal(canonical(a.Patterns), canonical(b.Patterns))
}

// canonical is patterns with the places they leave out at their end, after
// their last pattern that selects, in order.
func canonical(patterns []string) []string {
	last := len(patterns)
	for last > 0 && strings.HasPrefix(patterns[last-1], "!") {
		last--
	}
	return slices.Concat(patterns[:last], slices.Sorted(slices.Values(patterns[last:])))
}

// leftByEither is what either of two actions leaves, each place once: a
// place beneath a directory another leaves stays a place of its own, as
// one plugin declared it and a reader names it (":dist/types"), and the
// directory above it is required where it is. clash is a place one
// leaves as a file and the other as a directory.
func leftByEither(ours, theirs []*pluginv1.Output) (out []*pluginv1.Output, clash string) {
	all := slices.Concat(ours, theirs)
	beneath := func(inner, outer *pluginv1.Output) bool {
		return strings.HasSuffix(outer.GetPath(), "/") && strings.HasPrefix(inner.GetPath(), outer.GetPath()) && inner.GetPath() != outer.GetPath()
	}
	for _, output := range all {
		place := strings.TrimSuffix(output.GetPath(), "/")
		for _, other := range all {
			if strings.TrimSuffix(other.GetPath(), "/") == place && other.GetPath() != output.GetPath() {
				return nil, place
			}
		}
		at := slices.IndexFunc(out, func(had *pluginv1.Output) bool { return had.GetPath() == output.GetPath() })
		if at < 0 {
			out = append(out, proto.CloneOf(output))
			at = len(out) - 1
		}
		required := !output.GetOptional() || slices.ContainsFunc(all, func(inner *pluginv1.Output) bool {
			return !inner.GetOptional() && beneath(inner, output)
		})
		out[at].Optional = out[at].GetOptional() && !required
	}
	return out, ""
}

// exportsEqual says whether two actions export the same, in the same
// order: one action merged of two exports what each says, or neither.
func exportsEqual(ours, theirs []*pluginv1.Export) bool {
	return slices.EqualFunc(ours, theirs, func(a, b *pluginv1.Export) bool { return proto.Equal(a, b) })
}
