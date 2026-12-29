package pluginhost

import (
	"fmt"
	"path"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	"github.com/frontseat-dev/frontseat/build/engine/pattern"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
)

// checkResultSource holds where an action's tool says what its plugin
// reads to a file written plainly beneath the project, never in its home,
// never in its .frontseat and none of the action's outputs, which it
// leaves and which are no one's to read but what reads them, or the
// command's standard output: one of them.
func checkResultSource(what func() string, action *pluginv1.Action, source *pluginv1.ResultSource) error {
	switch kind := source.GetSource().(type) {
	case *pluginv1.ResultSource_Stdout:
		return nil
	case *pluginv1.ResultSource_File:
		if strings.HasPrefix(kind.File, "~/") || strings.HasSuffix(kind.File, "/") || !plainOutput(kind.File) {
			return fmt.Errorf("%s says %q, which is not a plain file beneath the project", what(), kind.File)
		}
		if slices.ContainsFunc(action.GetOutputs(), func(output *pluginv1.Output) bool { return strings.TrimSuffix(output.GetPath(), "/") == kind.File }) {
			return fmt.Errorf("%s says %q, which is one of its outputs: what its tool says its plugin reads is not left", what(), kind.File)
		}
		return nil
	}
	return fmt.Errorf("%s says neither a file nor its standard output", what())
}

// Leaves are the places an action leaves, relative to its project, each
// once and with no slash at its end: its outputs, its exports' paths, and
// every file a result source of it names (its evaluation's result, its
// test's report, an export's report). None of them is source an action
// is given, and none is in the checkout's place for it.
func Leaves(action *pluginv1.Action) []string {
	var out []string
	// An action may leave thousands of places (a Go module's gathered
	// modules): each is told from those before it by a set, and not by
	// looking through them.
	seen := make(map[string]struct{}, len(action.GetOutputs()))
	add := func(at string) {
		if at = strings.TrimSuffix(at, "/"); at != "" {
			if _, again := seen[at]; !again {
				seen[at] = struct{}{}
				out = append(out, at)
			}
		}
	}
	for _, output := range action.GetOutputs() {
		add(output.GetPath())
	}
	for _, file := range ResultFiles(action) {
		add(file)
	}
	for _, export := range action.GetExports() {
		add(export.GetPath())
	}
	return out
}

// ResultFiles are the files, relative to its project, where an action's
// tool says what its plugin reads (ResultSources), those it prints left
// out.
func ResultFiles(action *pluginv1.Action) []string {
	var out []string
	for _, source := range ResultSources(action) {
		if file := source.GetFile(); file != "" {
			out = append(out, file)
		}
	}
	return out
}

// ResultSources are the places an action's tool says what its plugin
// reads: its evaluation's result and its directory (Evaluate.directory),
// its test's report and each report of what it exports, in that order.
func ResultSources(action *pluginv1.Action) []*pluginv1.ResultSource {
	var out []*pluginv1.ResultSource
	if result := action.GetEvaluate().GetResult(); result != nil {
		out = append(out, result)
	}
	// What its tool fills for its Plan beside the result is cleared,
	// asked of the grid and guarded as a result's file is.
	if directory := action.GetEvaluate().GetDirectory(); directory != "" {
		out = append(out, &pluginv1.ResultSource{Source: &pluginv1.ResultSource_File{File: directory}})
	}
	if report := action.GetTest().GetReport().GetSource(); report != nil {
		out = append(out, report)
	}
	for _, export := range action.GetExports() {
		if report := export.GetReported().GetReport(); report != nil {
			out = append(out, report)
		}
	}
	for _, dep := range action.GetDepfiles() {
		out = append(out, depfileSource(dep))
	}
	return out
}

func depfileSource(d *pluginv1.Depfile) *pluginv1.ResultSource {
	return &pluginv1.ResultSource{Source: &pluginv1.ResultSource_File{File: d.GetFile()}}
}

func checkDepfiles(a *pluginv1.Action) error {
	if len(a.GetDepfiles()) == 0 {
		return nil
	}
	if len(a.GetDepfiles()) > 64 {
		return fmt.Errorf("action %q declares more than 64 depfiles", a.GetName())
	}
	if a.GetBuild() == nil || a.GetChanges() != nil {
		return fmt.Errorf("only an ordinary build may declare depfiles: %q", a.GetName())
	}
	what := func() string { return fmt.Sprintf("the depfile of %q", a.GetName()) }
	places := Leaves(&pluginv1.Action{Outputs: a.GetOutputs(), Exports: a.GetExports()})
	for _, d := range a.GetDepfiles() {
		if err := checkResultSource(what, a, depfileSource(d)); err != nil {
			return err
		}
		target := d.GetTarget()
		if !plainOutput(target) || strings.HasPrefix(target, "~/") || strings.HasSuffix(target, "/") {
			return fmt.Errorf("%s has invalid target %q", what(), target)
		}
		places = append(places, target)
	}
	for _, d := range a.GetDepfiles() {
		file := d.GetFile()
		for _, other := range places {
			if file == other || strings.HasPrefix(file, other+"/") || strings.HasPrefix(other, file+"/") {
				return fmt.Errorf("%s at %q overlaps %q", what(), file, other)
			}
		}
		places = append(places, file)
	}
	return nil
}

// checkTestReport holds what a test says of its runner's report: where
// it is, and the code by which its runner ends a run of none, 1 to 255
// and only on a test that leaves nothing.
func checkTestReport(action *pluginv1.Action) error {
	report := action.GetTest().GetReport()
	if report == nil {
		return nil
	}
	n := action.GetName()
	if err := checkResultSource(func() string { return fmt.Sprintf("the test %q's report", n) }, action, report.GetSource()); err != nil {
		return err
	}
	code := report.GetNoTestsExitCode()
	switch {
	case code == 0:
		return nil
	case code < 1 || code > 255:
		return fmt.Errorf("the test %q says its runner ends a run of no tests %d: a process exits with 1 to 255", n, code)
	case len(action.GetOutputs()) > 0:
		return fmt.Errorf("the test %q says the code its runner ends a run of no tests by, and says it leaves something: a run of no tests leaves nothing", n)
	}
	return nil
}

// checkExports holds what an action exports: only a build and a package
// export; each export has a name of its own in the project (named), a
// path written plainly beneath the project that is none of the action's
// outputs, or the files its tool's report names beneath a directory the
// action is sure to leave. A reported export's directory is its own: no
// other output or export of the action is beneath it, so what is beneath
// it is the export's alone.
func checkExports(action *pluginv1.Action, named map[string]bool) error {
	n := action.GetName()
	if len(action.GetExports()) == 0 {
		return nil
	}
	switch action.GetKind().(type) {
	case *pluginv1.Action_Build, *pluginv1.Action_Package:
	default:
		return fmt.Errorf("the action %q exports, and is no build or package: only a build and a package export", n)
	}
	outputs := map[string]*pluginv1.Output{}
	for _, output := range action.GetOutputs() {
		outputs[strings.TrimSuffix(output.GetPath(), "/")] = output
	}
	var places []string
	for _, export := range action.GetExports() {
		e := export.GetName()
		switch {
		case !pattern.Name(e):
			return fmt.Errorf("the action %q exports %q, which is not lower-case words of [a-z0-9] joined by single hyphens", n, e)
		case named[e]:
			return fmt.Errorf("the action %q exports %q, which its project exports already: an export is named once in its project", n, e)
		}
		named[e] = true
		switch contents := export.GetContents().(type) {
		case *pluginv1.Export_Path:
			at := contents.Path
			if strings.HasPrefix(at, "~/") || !plainOutput(at) {
				return fmt.Errorf("the action %q exports %q, which is not a plain path beneath the project", n, at)
			}
			if _, is := outputs[strings.TrimSuffix(at, "/")]; is {
				return fmt.Errorf("the action %q exports %q, which is one of its outputs: an export is asked of the grid as one, and named once", n, at)
			}
			places = append(places, strings.TrimSuffix(at, "/"))
		case *pluginv1.Export_Reported:
			if err := checkResultSource(func() string { return fmt.Sprintf("the report of what the action %q exports as %s", n, e) }, action, contents.Reported.GetReport()); err != nil {
				return err
			}
			within := strings.TrimSuffix(contents.Reported.GetWithin(), "/")
			if output := outputs[within]; output == nil || output.GetOptional() || !strings.HasSuffix(output.GetPath(), "/") {
				return fmt.Errorf("the action %q exports what its report names within %q, which is no directory it is sure to leave", n, contents.Reported.GetWithin())
			}
			places = append(places, within)
		default:
			return fmt.Errorf("the action %q exports %q, which says neither a path nor what a report names", n, e)
		}
	}
	// What is beneath a reported export's directory is the export's: no
	// other place the action leaves is there or above it.
	for _, export := range action.GetExports() {
		within := strings.TrimSuffix(export.GetReported().GetWithin(), "/")
		if within == "" {
			continue
		}
		for _, at := range slices.Concat(places, Leaves(action)) {
			if at != within && (strings.HasPrefix(at, within+"/") || strings.HasPrefix(within, at+"/")) {
				return fmt.Errorf("the action %q exports what its report names within %q, and leaves %q there too: the directory is the export's alone", n, within, at)
			}
		}
		if twice := slices.Index(places[slices.Index(places, within)+1:], within); twice >= 0 {
			return fmt.Errorf("the action %q exports twice within %q: the directory is one export's alone", n, within)
		}
	}
	return nil
}

// exportOf is the export of an action of a project an ExportRef names, or
// nil where it names none: an action that may be read, and an export of
// it.
func exportOf(project *pluginv1.Project, ref *pluginv1.ExportRef) (*pluginv1.Action, *pluginv1.Export) {
	for _, action := range project.GetActions() {
		if action.GetName() != ref.GetAction() || IsShared(action) || action.GetProgram() != nil || action.GetPublish() != nil {
			continue
		}
		for _, export := range action.GetExports() {
			if export.GetName() == ref.GetExport() {
				return action, export
			}
		}
	}
	return nil, nil
}

// checkExportRefs holds what a project's actions and what it provides
// name of its exports to exports of its own actions that may be read. An
// evaluation, which reads none, is refused one before (checkEvaluation).
func checkExportRefs(project *pluginv1.Project) error {
	for _, action := range project.GetActions() {
		for _, input := range action.GetInputs() {
			ref := input.GetExport()
			if ref == nil {
				continue
			}
			if _, export := exportOf(project, ref); export == nil {
				return fmt.Errorf("the action %q reads the export %s of %s, which no finite action of its project exports", action.GetName(), ref.GetExport(), ref.GetAction())
			}
		}
	}
	for _, provide := range project.GetProvides() {
		for _, ref := range provide.GetExports() {
			if _, export := exportOf(project, ref); export == nil {
				return fmt.Errorf("it provides the export %s of %s, which no finite action of its project exports", ref.GetExport(), ref.GetAction())
			}
		}
	}
	return nil
}

// Lowered is a project as a build runs it, once it is held to the
// contract: each path an action exports one of its outputs, which it is
// sure to leave; and what it provides of an export an artifact of the
// same, or, for a reported export, of the directory it is within, which
// may come to hold nothing. An action's read of an export stays one,
// read of its action by where the export sits (ExportedAt), and never
// looked up by a name. What a reported export's directory holds is, once
// its action has passed, the files its tool's report names, and nothing
// else of it. A project that exports nothing is returned as it is.
func Lowered(project *pluginv1.Project) *pluginv1.Project {
	if !slices.ContainsFunc(project.GetActions(), func(action *pluginv1.Action) bool { return len(action.GetExports()) > 0 }) {
		return project
	}
	out := proto.CloneOf(project)
	for _, action := range out.GetActions() {
		for _, export := range action.GetExports() {
			if at := export.GetPath(); at != "" {
				action.Outputs = append(action.Outputs, &pluginv1.Output{Path: at})
			}
		}
	}
	for _, provide := range out.GetProvides() {
		for _, ref := range provide.GetExports() {
			provide.Artifacts = append(provide.Artifacts, &pluginv1.OutputRef{Action: ref.GetAction(), Output: ExportedAt(project, ref)})
		}
		provide.Exports = nil
	}
	return out
}

// ExportedAt is where, relative to its project, an export an ExportRef
// names sits (PlaceOf).
func ExportedAt(project *pluginv1.Project, ref *pluginv1.ExportRef) string {
	_, export := exportOf(project, ref)
	return PlaceOf(export)
}

// PlaceOf is where, relative to its project, an export sits: its path,
// or the directory its tool reports it within, clean.
func PlaceOf(export *pluginv1.Export) string {
	at := export.GetPath()
	if at == "" {
		at = export.GetReported().GetWithin()
	}
	if at == "" {
		return ""
	}
	return path.Clean(at)
}

// ExportAt is the export of an action that sits at a place of its
// project, however the place is spelled, or nil where none does.
func ExportAt(action *pluginv1.Action, place string) *pluginv1.Export {
	place = path.Clean(place)
	for _, export := range action.GetExports() {
		if PlaceOf(export) == place {
			return export
		}
	}
	return nil
}

// Reported says whether an action's output, as a provided artifact names
// it, is the directory a reported export of it is within: one its tool
// may report nothing of, which hands nothing.
func Reported(action *pluginv1.Action, output string) bool {
	return ExportAt(action, output).GetReported() != nil
}

// GivenToPlan is whether a file an evaluation's tool left beneath the
// directory it fills for its Plan, by its path relative to that
// directory, is given to the Plan: whether its patterns select it
// (Evaluate.files).
func GivenToPlan(action *pluginv1.Action, file string) bool {
	return pattern.Select(action.GetEvaluate().GetFiles(), file)
}

// checkEvaluationDirectory holds the directory an evaluation's tool
// fills for its Plan (Evaluate.directory): a plain directory beneath its
// project, not in its home, and neither where its result or an output
// is, nor beneath or above either; and the patterns of the files of it
// Plan is given (Evaluate.files), there exactly where it is, each a
// pattern of files beneath it.
func checkEvaluationDirectory(what string, action *pluginv1.Action) error {
	directory := action.GetEvaluate().GetDirectory()
	files := action.GetEvaluate().GetFiles()
	if directory == "" {
		if len(files) > 0 {
			return fmt.Errorf("%s selects files of a directory for its Plan, and fills none", what)
		}
		return nil
	}
	if len(files) == 0 {
		return fmt.Errorf("%s fills %q for its Plan, and says no pattern of the files it gives it", what, directory)
	}
	for _, each := range files {
		if !pattern.Valid(each) {
			return fmt.Errorf("%s gives its Plan the files of %q that %q selects, which is no pattern of files beneath it", what, directory, each)
		}
	}
	if strings.HasPrefix(directory, "~/") || strings.HasSuffix(directory, "/") || !plainOutput(directory) {
		return fmt.Errorf("%s fills %q for its Plan, which is not a plain directory beneath the project", what, directory)
	}
	clash := func(at string) bool {
		at = strings.TrimSuffix(at, "/")
		return at == directory || strings.HasPrefix(at, directory+"/") || strings.HasPrefix(directory, at+"/")
	}
	if file := action.GetEvaluate().GetResult().GetFile(); file != "" && clash(file) {
		return fmt.Errorf("%s fills %q for its Plan, where its result %q is", what, directory, file)
	}
	for _, output := range action.GetOutputs() {
		if clash(output.GetPath()) {
			return fmt.Errorf("%s fills %q for its Plan, where it leaves %q", what, directory, output.GetPath())
		}
	}
	return nil
}
