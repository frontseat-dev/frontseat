package run

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path"
	"strings"

	"github.com/frontseat-dev/frontseat/build/engine/plan"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/source"
	"github.com/frontseat-dev/frontseat/build/execution"
	"github.com/frontseat-dev/frontseat/build/execution/stage"
)

// tested is what a test's runner's report said of a run, as its plugin
// read it: that it ran none, or why the test failed though its exit
// code did not say so. The zero value says nothing: a test that says no
// report, or one whose run ended otherwise than 0 or by its runner's
// code for a run of none, whose exit code alone says how it ended.
type tested struct {
	none bool
	why  string
}

func (t tested) failed() bool { return t.why != "" }

// tested reads a test's runner's report of a run (Test.report) where the
// run ended 0, or by the code its runner ends a run of none by: the
// report, and not the code, says whether tests ran. A run with no report,
// one over what a plugin is given, one whose report says it did not
// finish, and one that ended by the code for none whose report says tests
// ran, failed, saying which.
func (runner Runner) tested(ctx context.Context, events Events, action plan.Action, done execution.Result) (tested, error) {
	report := action.Declared.GetTest().GetReport()
	if report == nil {
		return tested{}, nil
	}
	noTests := int(report.GetNoTestsExitCode())
	if done.ExitCode != 0 && (noTests == 0 || done.ExitCode != noTests) {
		return tested{}, nil
	}
	content, why, err := runner.reported(ctx, action, report.GetSource(), done, "its runner left no report of the run")
	if err != nil || why != "" {
		return tested{why: why}, err
	}
	if events.Tested == nil {
		return tested{why: "its runner's report is read by no plugin"}, nil
	}
	said, why, err := events.Tested(ctx, action, done.ExitCode, content)
	switch {
	case err != nil:
		return tested{}, err
	case why != "":
		// What its plugin could not read, or would not, fails the test:
		// it said its runner reports, and nothing else says what ran.
		return tested{why: why}, nil
	case !said.GetComplete():
		return tested{why: "its runner's report says the run did not finish"}, nil
	case said.GetExecuted() == 0:
		return tested{none: true}, nil
	case done.ExitCode != 0:
		return tested{why: fmt.Sprintf("it ended %d, which its plugin says is a run of none, and its runner's report says %d tests ran", done.ExitCode, said.GetExecuted())}, nil
	}
	return tested{}, nil
}

// exported puts, in place of the directory each export its tool reports
// (Export.reported) is within, what the action left there that its
// plugin reads of the report: each a file the grid holds beneath that
// directory, reached through no link, named once, by where it sits in the
// workspace. What else the tool left there is the export's no more, and
// is read by no one: only what the report names is looked at. It says
// why the action failed where the report could not be read or named
// anything else.
func (runner Runner) exported(ctx context.Context, events Events, tree source.Tree, action plan.Action, done execution.Result, left map[string]execution.Held) (string, error) {
	for _, export := range action.Declared.GetExports() {
		reported := export.GetReported()
		if reported == nil {
			continue
		}
		name := export.GetName()
		content, why, err := runner.reported(ctx, action, reported.GetReport(), done, "its tool left no report of what it exports as "+name)
		if err != nil || why != "" {
			return why, err
		}
		if events.Exported == nil {
			return "what it exports as " + name + " is read by no plugin", nil
		}
		files, why, err := events.Exported(ctx, action, name, content)
		if err != nil || why != "" {
			return why, err
		}
		within := strings.TrimSuffix(reported.GetWithin(), "/")
		at := stage.Place(tree.Paths[action.Repository], action.ProjectRoot, within)
		directory, there := left[at]
		if !there {
			return "it left no " + within + ", within which it exports " + name, nil
		}
		named, seen := make([]string, 0, len(files)), make(map[string]bool, len(files))
		for _, said := range files {
			rel, inside := strings.CutPrefix(said, within+"/")
			switch {
			case !inside || rel == "" || path.Clean(rel) != rel || rel == ".." || strings.HasPrefix(rel, "../"):
				return fmt.Sprintf("its tool's report names %q as what it exports as %s, which is not a file beneath %s", said, name, within), nil
			case seen[rel]:
				return fmt.Sprintf("its tool's report names %q twice as what it exports as %s", said, name), nil
			}
			named, seen[rel] = append(named, rel), true
		}
		held := map[string]execution.Held{}
		if len(named) > 0 {
			if held, err = runner.Answers.Find(ctx, directory, named); err != nil {
				return "", err
			}
		}
		delete(left, at)
		for _, rel := range named {
			file, ok := held[rel]
			if !ok {
				return fmt.Sprintf("its tool's report names %q as what it exports as %s, which it did not leave as a file", path.Join(within, rel), name), nil
			}
			left[path.Join(at, rel)] = file
		}
	}
	return "", nil
}

// reported is what an action's tool left where a result source of it
// says, whole: brought from the grid, or what it printed. It says why
// not where there is none (missing), or more than a plugin is given.
func (runner Runner) reported(ctx context.Context, action plan.Action, source *pluginv1.ResultSource, done execution.Result, missing string) (Report, string, error) {
	held, printed, size, there, err := stage.Reported(action, source, done)
	switch {
	case err != nil:
		return Report{}, "", err
	case !there:
		return Report{}, missing, nil
	case size > plan.ReportAtMost:
		return Report{}, fmt.Sprintf("it reported %d bytes, more than the %d its plugin is given; nothing is cut", size, plan.ReportAtMost), nil
	case printed != nil || size == 0:
		sum := sha256.Sum256(printed)
		return Report{Content: printed, SHA256: hex.EncodeToString(sum[:]), Size: int64(len(printed))}, "", nil
	}
	bring := func(ctx context.Context) ([]byte, error) { return runner.Answers.Bring(ctx, held) }
	return Report{SHA256: held.Digest.Hash, Size: held.Digest.Size, bring: bring}, "", nil
}

// EvaluationResult is what an evaluation that passed says of the projects it is
// asked of, whole (Evaluate.result): brought from the grid, or what it
// printed. It says why not where it left none, or more than a Plan is
// given.
func (runner Runner) EvaluationResult(ctx context.Context, action plan.Action, done execution.Result) (Report, string, error) {
	report, why, err := runner.reported(ctx, action, action.Declared.GetEvaluate().GetResult(), done, "it left no "+describe(action.Declared.GetEvaluate().GetResult()))
	if err != nil || why != "" {
		return Report{}, why, err
	}
	content, err := report.Read(ctx)
	return Report{Content: content, SHA256: report.SHA256, Size: report.Size}, "", err
}

// describe is where a result source says its tool says what its plugin
// reads, as a failure names it.
func describe(source *pluginv1.ResultSource) string {
	if file := source.GetFile(); file != "" {
		return file
	}
	return "standard output"
}

// EvaluationDirectory is what an evaluation that passed left at the
// directory its tool fills for its Plan (Evaluate.directory), as the
// grid holds it; there is false where it left nothing there.
func (runner Runner) EvaluationDirectory(action plan.Action, done execution.Result) (execution.Held, bool, error) {
	return stage.Filled(action, done)
}

// Keep only worker and compiler reads staged from this checkout. Generated
// files, installed tools and other actions' outputs have separate identities.
// A report can add a reader, never remove one from the declared selection.
func (runner Runner) confirmedInputs(ctx context.Context, a plan.Action, done execution.Result, inputs []string) (map[string]bool, int) {
	remaining := int64(execution.DepfileLimit)
	var reported map[string]bool
	for _, d := range a.Declared.GetDepfiles() {
		src := &pluginv1.ResultSource{Source: &pluginv1.ResultSource_File{File: d.GetFile()}}
		report, why, err := runner.reported(ctx, a, src, done, "missing depfile")
		if err != nil || why != "" || report.Size <= 0 || report.Size > remaining {
			continue
		}
		remaining -= report.Size
		data, err := report.Read(ctx)
		if err != nil || int64(len(data)) != report.Size {
			continue
		}
		names, ok := execution.DepfileInputs(data, path.Join(a.ProjectRoot, d.GetTarget()))
		if !ok {
			continue
		}
		if reported == nil {
			reported = make(map[string]bool, len(names))
		}
		for _, name := range names {
			reported[name] = true
		}
	}
	var observed, metadata map[string]execution.Entry
	if done.Observation != nil {
		if done.Observation.ExactOnly {
			return nil, 0
		}
		observed, metadata = done.Observation.Files, done.Observation.Metadata
	}
	if len(reported) == 0 && len(observed) == 0 && len(metadata) == 0 {
		return nil, 0
	}
	compilerCount := 0
	kept := make(map[string]bool, len(reported))
	for _, name := range inputs {
		if reported[name] {
			compilerCount++
		}
		_, looked := metadata[name]
		if _, seen := observed[name]; seen || looked || reported[name] {
			kept[name] = true
		}
	}
	return kept, compilerCount
}
