package run

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path"
	"strings"

	"github.com/frontseat-dev/frontseat/build/engine/engine/plan"
	"github.com/frontseat-dev/frontseat/build/engine/engine/source"
	"github.com/frontseat-dev/frontseat/build/engine/exec"
	"github.com/frontseat-dev/frontseat/build/engine/exec/stage"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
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
func (runner Runner) tested(ctx context.Context, events Events, action plan.Action, done exec.Result) (tested, error) {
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
	said, err := events.Tested(ctx, action, done.ExitCode, content)
	switch {
	case err != nil:
		return tested{}, err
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
// directory, named once, by where it sits in the workspace. What else the
// tool left there is the export's no more, and is read by no one. It
// says why the action failed where the report could not be read or named
// anything else.
func (runner Runner) exported(ctx context.Context, events Events, tree source.Tree, action plan.Action, done exec.Result, left map[string]exec.Held) (string, error) {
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
		files, err := events.Exported(ctx, action, name, content)
		if err != nil {
			return "", err
		}
		within := strings.TrimSuffix(reported.GetWithin(), "/")
		at := stage.Place(tree.Paths[action.Repository], action.ProjectRoot, within)
		directory, there := left[at]
		if !there {
			return "it left no " + within + ", within which it exports " + name, nil
		}
		held, err := runner.Answers.List(ctx, directory)
		if err != nil {
			return fmt.Sprintf("what it left in %s, within which it exports %s, could not be listed: %v", within, name, err), nil
		}
		delete(left, at)
		named := make(map[string]bool, len(files))
		for _, said := range files {
			rel, inside := strings.CutPrefix(said, within+"/")
			file, ok := held[rel]
			switch {
			case !inside || rel == "" || path.Clean(rel) != rel || strings.HasPrefix(rel, "../"):
				return fmt.Sprintf("its tool's report names %q as what it exports as %s, which is not a file beneath %s", said, name, within), nil
			case named[rel]:
				return fmt.Sprintf("its tool's report names %q twice as what it exports as %s", path.Join(within, rel), name), nil
			case !ok || file.Directory:
				return fmt.Sprintf("its tool's report names %q as what it exports as %s, which it did not leave as a file", path.Join(within, rel), name), nil
			}
			named[rel] = true
			left[path.Join(at, rel)] = file
		}
	}
	return "", nil
}

// reported is what an action's tool left where a result source of it
// says, whole: brought from the grid, or what it printed. It says why
// not where there is none (missing), or more than a plugin is given.
func (runner Runner) reported(ctx context.Context, action plan.Action, source *pluginv1.ResultSource, done exec.Result, missing string) (Report, string, error) {
	held, printed, size, there, err := stage.Reported(action, source, done)
	switch {
	case err != nil:
		return Report{}, "", err
	case !there:
		return Report{}, missing, nil
	case size > ReportAtMost:
		return Report{}, fmt.Sprintf("it reported %d bytes, more than the %d (16 MiB) its plugin is given; nothing is cut", size, ReportAtMost), nil
	case printed != nil || size == 0:
		sum := sha256.Sum256(printed)
		return Report{Content: printed, SHA256: hex.EncodeToString(sum[:])}, "", nil
	}
	content, err := runner.Answers.Bring(ctx, held)
	if err != nil {
		return Report{}, "", err
	}
	return Report{Content: content, SHA256: held.Digest.Hash}, "", nil
}

// ReportAtMost is the most a tool's report may hold: what a plugin is
// given whole, and never cut (pluginhost.ReportAtMost).
const ReportAtMost = stage.ReportAtMost

// EvaluationResult is what an evaluation that passed says of the projects it is
// asked of, whole (Evaluate.result): brought from the grid, or what it
// printed. It says why not where it left none, or more than a Plan is
// given.
func (runner Runner) EvaluationResult(ctx context.Context, action plan.Action, done exec.Result) (Report, string, error) {
	return runner.reported(ctx, action, action.Declared.GetEvaluate().GetResult(), done, "it left no "+describe(action.Declared.GetEvaluate().GetResult()))
}

// describe is where a result source says its tool says what its plugin
// reads, as a failure names it.
func describe(source *pluginv1.ResultSource) string {
	if file := source.GetFile(); file != "" {
		return file
	}
	return "standard output"
}
