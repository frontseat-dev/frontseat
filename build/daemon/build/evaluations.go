package build

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/frontseat-dev/frontseat/build/engine/engine/evaluate"
	"github.com/frontseat-dev/frontseat/build/engine/engine/plan"
	"github.com/frontseat-dev/frontseat/build/engine/engine/source"
	"github.com/frontseat-dev/frontseat/build/engine/exec"
	runexec "github.com/frontseat-dev/frontseat/build/engine/exec/run"
	"github.com/frontseat-dev/frontseat/build/engine/model"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"
)

// evaluationEnded is how an evaluation ended on the grid, as the runner says it.
type evaluationEnded struct {
	result         *buildv1.ActionResult
	stdout, stderr []byte
	touched        *exec.Observation
	left           map[string]exec.Held
}

// evaluations runs a workspace's evaluations on the grid, as a run runs
// its actions, with what each needs of the actions given (a fetch), over
// the snapshot of the workspace's files a request reads, and says what
// each left: what it printed, or the file it leaves for its own project,
// and the file it leaves for each project it covers, each read whole
// from the grid. One that did not pass, or did not run, failed, and says
// why with the end of what it printed to standard error; nothing of it is
// kept (evaluate.Evaluated). What the worker saw it read of its own
// repository is said too (Evaluated.Touched): what a Plan's requirements
// of the repository's projects are held to.
func (rs *builds) evaluations(ctx context.Context, src evaluate.Source, actions, evaluations []plan.Action) map[model.Label]evaluate.Evaluated {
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
	runner := runexec.Runner{
		Executor: rs.executor, Answers: rs.answered, Downloads: rs.downloads, Platform: rs.platform, Kept: rs.tools,
		Evaluated: func(action plan.Action, result *buildv1.ActionResult, done exec.Result, left map[string]exec.Held) {
			mu.Lock()
			defer mu.Unlock()
			ended[action.Label] = evaluationEnded{result: result, stdout: done.Stdout, stderr: done.Stderr, touched: done.Observation, left: left}
		},
	}
	quiet := runexec.Events{
		Planned: func() {}, Restarted: func(string, string) {}, Started: func(plan.Action) {}, Finished: func(*buildv1.ActionResult) {},
		Entity: func(string) *typev1.EntityRef { return nil }, Print: func([]byte) *buildv1.Digest { return nil }, Patched: func(string, []string) {},
	}
	if err := runner.Run(ctx, snapshot, plan.With(actions, evaluations), quiet); err != nil {
		return failAll(err)
	}
	for _, evaluation := range evaluations {
		out[evaluation.Label] = rs.evaluated(ctx, snapshot.Tree, evaluation, ended[evaluation.Label])
	}
	return out
}

// evaluated is what one evaluation left, as it ended.
func (rs *builds) evaluated(ctx context.Context, tree source.Tree, evaluation plan.Action, ended evaluationEnded) evaluate.Evaluated {
	switch {
	case ended.result == nil:
		return evaluate.Evaluated{Failed: errors.New("it did not run: an action it reads did not pass")}
	case ended.result.GetOutcome() != buildv1.Outcome_OUTCOME_PASSED:
		why := ended.result.GetMessage()
		if why == "" {
			why = fmt.Sprintf("it exited %d", ended.result.GetExitCode())
		}
		if printed := strings.TrimSpace(string(ended.stderr)); printed != "" {
			const most = 4 << 10
			if len(printed) > most {
				printed = printed[len(printed)-most:]
			}
			why += ", and printed to standard error: " + printed
		}
		return evaluate.Evaluated{Failed: errors.New(why)}
	}
	read := func(output string) ([]byte, error) {
		// Where it sits in the workspace, as a run keeps what an action
		// left: an evaluation leaves nothing in its home.
		held, there := ended.left[path.Join(tree.Paths[evaluation.Repository], evaluation.ProjectRoot, strings.TrimSuffix(output, "/"))]
		if !there {
			return nil, fmt.Errorf("it left no %s", output)
		}
		if held.Digest.Size > evaluate.EvaluatedAtMost {
			return nil, fmt.Errorf("it left %d bytes in %s, more than the 64 MiB a plugin reads; nothing is cut", held.Digest.Size, output)
		}
		return rs.brought(ctx, held)
	}
	var left evaluate.Evaluated
	if evaluation.Declared.GetEvaluate().GetStdout() {
		left.Content = ended.stdout
	} else {
		content, err := read(pluginhost.EvaluationLeaves(evaluation.Declared))
		if err != nil {
			return evaluate.Evaluated{Failed: err}
		}
		left.Content = content
	}
	left.SHA256 = digest(left.Content)
	// What it touched is what a Plan's requirements of its repository are
	// held to: a grid that kept no record of it ran it unobserved, which
	// is the grid's failure and no mistake of the plugin's.
	if ended.touched == nil {
		return evaluate.Evaluated{Failed: fmt.Errorf("the grid kept no record of what it touched: %w", exec.ErrUnobserved), Unrun: true}
	}
	left.Touched = touched(ended.touched)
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
	return left
}

// touched are the files of its own repository the worker saw an
// evaluation read, relative to the repository, sorted: its repository is
// at the top of its root, and what is beneath .frontseat (another
// repository's, its home) and .git is none of its files. Where the
// worker said nothing it read, none.
func touched(seen *exec.Observation) []string {
	out := make([]string, 0, len(seen.Files))
	for file := range seen.Files {
		if top, _, _ := strings.Cut(file, "/"); top == ".frontseat" || top == ".git" {
			continue
		}
		out = append(out, file)
	}
	slices.Sort(out)
	return out
}

// brought is the bytes of a file the grid holds, brought to where the
// daemon is.
func (rs *builds) brought(ctx context.Context, held exec.Held) ([]byte, error) {
	directory, err := os.MkdirTemp("", "frontseat-evaluation-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(directory)
	into := filepath.Join(directory, "left")
	if err := rs.answered.Materialize(ctx, held, into); err != nil {
		return nil, err
	}
	return os.ReadFile(into)
}

// digest is the hex sha256 of bytes, as the grid keeps a file by.
func digest(content []byte) string {
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:])
}
