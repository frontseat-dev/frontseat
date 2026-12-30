package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/frontseat-dev/frontseat/build/engine/evaluate"
	"github.com/frontseat-dev/frontseat/build/engine/model"
	"github.com/frontseat-dev/frontseat/build/engine/plan"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
	"github.com/frontseat-dev/frontseat/build/engine/source"
	"github.com/frontseat-dev/frontseat/build/execution"
	runexec "github.com/frontseat-dev/frontseat/build/execution/run"
	"github.com/frontseat-dev/frontseat/build/execution/tools"
	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"
)

// toolsOfBuild is the key of where a build's tools are, in the context
// its evaluations run in.
type toolsOfBuild struct{}

// withTools has the evaluations a build runs in ctx hold the build's
// answer of where its tools are (held), which its actions hold after
// them: one build asks the grid once for each tool.
func withTools(ctx context.Context, held *tools.Shared) context.Context {
	return context.WithValue(ctx, toolsOfBuild{}, held)
}

// toolsOf is where the tools are of the build ctx is of; nil, for
// evaluations no build runs (a query's), which ask the grid themselves.
func toolsOf(ctx context.Context) *tools.Shared {
	held, _ := ctx.Value(toolsOfBuild{}).(*tools.Shared)
	return held
}

func (bs *builds) executionPlatform() string {
	return tools.ExecutionPlatform(bs.platform)
}

func (bs *builds) sharedTools() *tools.Shared {
	return &tools.Shared{Executor: bs.executor, Answers: bs.answered, Platform: bs.platform, Platforms: bs.platforms, Root: bs.executionRoot}
}

// evaluationEnded is how an evaluation ended on the grid, as the runner says it.
type evaluationEnded struct {
	projections plan.ProjectionCheck
	result      *buildv1.ActionResult
	done        execution.Result
	left        map[string]execution.Held
}

// evaluations runs a workspace's evaluations on the grid, as a run runs
// its actions, with what each needs of the actions given (a fetch), over
// the snapshot of the workspace's files a request reads, and says what
// each left: the file it leaves for its own project, and the file it
// leaves for each project it covers, each read whole from the grid. One that did not pass, or did not run, failed, and says
// why with an excerpt of its diagnostic output. Nothing of it is
// kept (evaluate.Evaluated). What the worker saw it read of its own
// repository is said too (Evaluated.Touched): what a Plan's requirements
// of the repository's projects are held to.
func (bs *builds) evaluations(ctx context.Context, src evaluate.Source, run, evaluations []plan.Action) map[model.Label]evaluate.Evaluated {
	out := make(map[model.Label]evaluate.Evaluated, len(evaluations))
	failAll := func(why error) map[model.Label]evaluate.Evaluated {
		for _, evaluation := range evaluations {
			out[evaluation.Label] = evaluate.Evaluated{Failed: why, Unrun: true}
		}
		return out
	}
	snapshot, ok := src.(*source.Snapshot)
	if !ok {
		return failAll(errors.New("an evaluation runs of a snapshot of the workspace's files, and was given none"))
	}
	var mu sync.Mutex
	ended := map[model.Label]evaluationEnded{}
	// How every action of the run ended, and what each printed, by its
	// digest: what an evaluation that did not run says of the action
	// that stopped it, which no build lists.
	finished := map[string]*buildv1.ActionResult{}
	printed := map[string][]byte{}
	// A graph or release evaluates outside a build. It still uses the
	// configured worker platforms and requests observation only if enabled.
	held := toolsOf(ctx)
	if held == nil {
		held = bs.sharedTools()
		defer held.Join()
	}
	runner := runexec.Runner{
		Executor: bs.executor, Answers: bs.answered, Downloads: bs.downloads, Platform: bs.platform, Platforms: bs.platforms, Kept: bs.tools,
		Tools: held, Excerpts: bs.excerpts,
		Evaluated: func(action plan.Action, result *buildv1.ActionResult, done execution.Result, left map[string]execution.Held, projections plan.ProjectionCheck) {
			mu.Lock()
			defer mu.Unlock()
			ended[action.Label] = evaluationEnded{result: result, done: done, left: left, projections: projections}
		},
	}
	quiet := runexec.Events{
		Planned: func() {}, Restarted: func(string, string) {}, Started: func(string) {},
		Tested: bs.tested, Exported: bs.exported,
		Entity: func(string) *typev1.EntityRef { return nil }, Patched: func(string, []string) {},
		Finished: func(result *buildv1.ActionResult) {
			mu.Lock()
			defer mu.Unlock()
			finished[result.GetLabel()] = result
		},
		Print: func(output []byte) *buildv1.Digest {
			if len(output) == 0 {
				return nil
			}
			hash := digest(output)
			mu.Lock()
			defer mu.Unlock()
			printed[hash] = output
			return &buildv1.Digest{Hash: hash, SizeBytes: int64(len(output))}
		},
	}
	// What runs on a platform the settings name no workers of is refused
	// by name before anything of it runs, as a build's actions are.
	if err := plan.Served(run, bs.platforms); err != nil {
		return failAll(err)
	}
	if err := runner.Run(ctx, snapshot, run, quiet); err != nil {
		return failAll(err)
	}
	for _, evaluation := range evaluations {
		evaluated := bs.evaluated(ctx, runner, snapshot.Tree, evaluation, ended[evaluation.Label])
		evaluated.Projections = ended[evaluation.Label].projections
		if _, ran := ended[evaluation.Label]; !ran {
			evaluated.Failed = unrunBecause(evaluation.Label.String(), finished, printed)
			for _, need := range evaluation.Needs {
				if result := finished[need.String()]; result != nil && result.GetOutcome() != buildv1.Outcome_OUTCOME_PASSED {
					evaluated.Blocked = append(evaluated.Blocked, need)
				}
			}
		}
		out[evaluation.Label] = evaluated
	}
	return out
}

// A command may keep working after an error. Keep the preceding context
// (for example, the package just requested) with its first diagnostic.
func firstError(text []byte) int {
	at := 0
	for line := range bytes.Lines(text) {
		start := bytes.TrimLeft(line, " \t")
		if len(start) >= 6 && bytes.EqualFold(start[:5], []byte("error")) && (start[5] == ':' || start[5] == ' ') {
			return at + len(line) - len(start)
		}
		at += len(line)
	}
	return -1
}

// Prefer stderr unless only stdout has an explicit error. Keep the
// tail when neither stream has a diagnostic marker.
func saidOf(stderr, stdout []byte) string {
	stream, text := "standard error", bytes.TrimSpace(stderr)
	at := firstError(text)
	if at < 0 {
		out := bytes.TrimSpace(stdout)
		if pos := firstError(out); pos >= 0 || len(text) == 0 {
			stream, text, at = "standard output", out, pos
		}
	}
	if len(text) == 0 {
		return ""
	}
	const most = 4 << 10
	if len(text) > most {
		start := len(text) - most
		if at >= 0 {
			start = min(start, max(0, at-most/4))
		}
		end := start + most
		for start < end && !utf8.RuneStart(text[start]) {
			start++
		}
		for end > start && end < len(text) && !utf8.RuneStart(text[end]) {
			end--
		}
		text = text[start:end]
	}
	return ", and printed to " + stream + ": " + string(text)
}

// unrunBecause is why an evaluation did not run: the action it reads that
// did not pass, followed through each that was not run for another, and
// how that one ended, with an excerpt of what it printed, as a failed
// evaluation says it.
func unrunBecause(label string, finished map[string]*buildv1.ActionResult, printed map[string][]byte) error {
	const unsaid = "it did not run: an action it reads did not pass"
	for range len(finished) + 1 {
		result := finished[label]
		if result == nil {
			return errors.New(unsaid)
		}
		if result.GetOutcome() != buildv1.Outcome_OUTCOME_SKIPPED {
			break
		}
		stopper, _, _ := strings.Cut(strings.TrimPrefix(result.GetMessage(), "not run: "), " ")
		if stopper == "" || stopper == label {
			return errors.New(unsaid)
		}
		label = stopper
	}
	result := finished[label]
	if result == nil || result.GetOutcome() == buildv1.Outcome_OUTCOME_SKIPPED {
		return errors.New(unsaid)
	}
	why := result.GetMessage()
	if why == "" {
		why = fmt.Sprintf("it exited %d", result.GetExitCode())
	}
	why = fmt.Sprintf("it did not run: %s, which it reads, did not pass: %s", label, why)
	stderr := printed[result.GetStderr().GetHash()]
	stdout := printed[result.GetStdout().GetHash()]
	return errors.New(why + saidOf(stderr, stdout))
}

// evaluated is what one evaluation left, as it ended.
func (bs *builds) evaluated(ctx context.Context, runner runexec.Runner, tree source.Tree, evaluation plan.Action, ended evaluationEnded) evaluate.Evaluated {
	switch {
	case ended.result == nil:
		return evaluate.Evaluated{Failed: errors.New("it did not run: an action it reads did not pass")}
	case ended.result.GetOutcome() != buildv1.Outcome_OUTCOME_PASSED:
		why := ended.result.GetMessage()
		if why == "" {
			why = fmt.Sprintf("it exited %d", ended.result.GetExitCode())
		}
		why += saidOf(ended.done.Stderr, nil)
		return evaluate.Evaluated{Failed: errors.New(why)}
	}
	read := func(output string) ([]byte, error) {
		// Where it sits in the workspace, as a run keeps what an action
		// left: an evaluation leaves nothing in its home.
		held, there := ended.left[path.Join(tree.Paths[evaluation.Repository], evaluation.ProjectRoot, strings.TrimSuffix(output, "/"))]
		if !there {
			return nil, fmt.Errorf("it left no %s", output)
		}
		// What its Plan could not be given is not brought.
		if held.Digest.Size > plan.ReportAtMost {
			return nil, fmt.Errorf("it left %d bytes in %s, more than the %d a Plan is given; nothing is cut", held.Digest.Size, output, plan.ReportAtMost)
		}
		return bs.answered.Bring(ctx, held)
	}
	result, why, err := runner.EvaluationResult(ctx, evaluation, ended.done)
	switch {
	case err != nil:
		return evaluate.Evaluated{Failed: err}
	case why != "":
		return evaluate.Evaluated{Failed: errors.New(why)}
	}
	left := evaluate.Evaluated{Content: result.Content, SHA256: result.SHA256}
	// Only observation-capable workers report reads. On plain workers the
	// planner checks the plugin host’s record of direct manifest reads.
	if ended.done.Observation != nil {
		left.Touched = touched(ended.done.Observation)
	} else if bs.executionRoot != "" {
		return evaluate.Evaluated{Failed: fmt.Errorf("the grid kept no record of what it touched: %w", execution.ErrUnobserved), Unrun: true}
	}
	for _, cover := range evaluation.Declared.GetEvaluate().GetCovers() {
		content, err := read(cover.GetOutput())
		if err != nil {
			return evaluate.Evaluated{Failed: err}
		}
		if left.Shards == nil {
			left.Shards = map[string]evaluate.Evaluated{}
		}
		left.Shards[cover.GetRoot()] = evaluate.Evaluated{Content: content, SHA256: digest(content)}
	}
	if directory := evaluation.Declared.GetEvaluate().GetDirectory(); directory != "" {
		files, err := bs.filled(ctx, runner, evaluation, ended, directory, len(result.Content))
		if err != nil {
			return evaluate.Evaluated{Failed: err}
		}
		left.Files = files
	}
	return left
}

// filled is each file an evaluation's tool left beneath the directory
// it fills for its Plan (Evaluate.directory) that its patterns select
// (Evaluate.files), by its path relative to the evaluation's project,
// sorted, brought whole: none where it left nothing there. What they do
// not select is neither brought nor counted. Its result's bytes (given)
// and these hold at most what a Plan is given; more fails it, and
// nothing is cut or brought.
func (bs *builds) filled(ctx context.Context, runner runexec.Runner, evaluation plan.Action, ended evaluationEnded, directory string, given int) ([]evaluate.EvaluatedFile, error) {
	held, there, err := runner.EvaluationDirectory(evaluation, ended.done)
	switch {
	case err != nil:
		return nil, err
	case !there:
		return nil, nil
	case !held.Directory:
		return nil, fmt.Errorf("it left a file at %s, where its tool fills a directory for its Plan", directory)
	}
	listed, err := bs.answered.List(ctx, held)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(listed))
	size := int64(given)
	for name, file := range listed {
		if file.Directory || !pluginhost.GivenToPlan(evaluation.Declared, name) {
			continue
		}
		names = append(names, name)
		size += file.Digest.Size
	}
	if size > plan.ReportAtMost {
		return nil, fmt.Errorf("it left %d bytes in its result and beneath %s, more than the %d a Plan is given; nothing is cut", size, directory, plan.ReportAtMost)
	}
	slices.Sort(names)
	files := make([]evaluate.EvaluatedFile, 0, len(names))
	for _, name := range names {
		content, err := bs.answered.Bring(ctx, listed[name])
		if err != nil {
			return nil, err
		}
		files = append(files, evaluate.EvaluatedFile{Path: path.Join(directory, name), Content: content, SHA256: listed[name].Digest.Hash})
	}
	return files, nil
}

// touched are the files of its own repository the worker saw an
// evaluation read, relative to the repository, sorted: its repository is
// at the top of its root, and what is beneath .frontseat (another
// repository's, its home) is none of its files. Where the
// worker said nothing it read, none.
func touched(seen *execution.Observation) []string {
	out := make([]string, 0, len(seen.Files))
	for file := range seen.Files {
		if top, _, _ := strings.Cut(file, "/"); top == ".frontseat" {
			continue
		}
		out = append(out, file)
	}
	slices.Sort(out)
	return out
}

// digest is the hex sha256 of bytes, as the grid keeps a file by.
func digest(content []byte) string {
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:])
}
