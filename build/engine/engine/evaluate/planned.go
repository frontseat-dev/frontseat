package evaluate

import (
	"context"
	"errors"

	"github.com/frontseat-dev/frontseat/build/engine/engine/plan"
	"github.com/frontseat-dev/frontseat/build/engine/model"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
)

// EvaluatedAtMost is the most an evaluation may leave, which a plugin
// reads whole through the host: more fails the build by name, and
// nothing is cut.
const EvaluatedAtMost = 64 << 20

// Evaluated is what an evaluation left: the bytes of its one file, whole,
// and their sha256, as the grid holds the file by; or why it failed.
type Evaluated struct {
	Content []byte
	SHA256  string
	Failed  error
	// Shards are what it left for each project it covers, by the
	// project's directory.
	Shards map[string]Evaluated
	// Touched are the files of the repository the worker saw it read.
	Touched []string
}

// Evaluator runs evaluations on the grid, with what they read of other
// actions, and says what each left, by label.
type Evaluator func(ctx context.Context, evaluations []plan.Action) map[model.Label]Evaluated

// planned evaluates the projects of what a build was pointed at
// (targets), plans each from what its evaluations left (Plan), follows
// what each then needs, as Analyze and its Plan say, to the projects
// reached, and evaluates and plans those, until nothing new is reached.
// What a Plan answers is added to out: its actions, resolved among the
// others, and its requirements, which replace what Analyze said of the
// same coordinates. A file the tool says it read that its evaluation was
// not given, a path of the worker's in the answer, and an evaluation that
// failed or left more than EvaluatedAtMost, each fail the plan by name,
// where they were reached.
//
// WIP (feat/plugin-evaluation, phase 1): the contract is drafted and
// its specs fail first; a project with an evaluation is not planned yet.
func planned(ctx context.Context, src Source, plugins []*pluginhost.Plugin, answers asking, out *Evaluation, targets []string, evaluate Evaluator) error {
	if len(out.Evaluations) == 0 {
		return nil
	}
	return errors.New("evaluate: a project's evaluations are not planned yet")
}

// listedAll evaluates every project with an evaluation, for a query of
// the whole graph, and plans each it can: a project whose evaluation
// failed is kept in out.Unplanned, by its path, with why, and the rest
// are answered.
//
// WIP (feat/plugin-evaluation, phase 1): drafted, not served.
func listedAll(ctx context.Context, src Source, plugins []*pluginhost.Plugin, answers asking, out *Evaluation, evaluate Evaluator) error {
	if len(out.Evaluations) == 0 {
		return nil
	}
	return errors.New("evaluate: a project's evaluations are not planned yet")
}

// tracked is a source that says whether its repository's version control
// tracks a file: a directory an evaluation's repository input excludes
// holds no tracked file.
//
// WIP (feat/plugin-evaluation, phase 1): drafted, not served.
type tracked interface {
	Tracked(ctx context.Context, repository, path string) (bool, error)
}

// gitFor is the .git an action given the whole repository is staged with,
// made of the repository's (dotgit, as the checkout holds it: a
// directory, or a file naming one, as a worktree's does), each file of it
// read by read and each directory listed by list (the files beneath it),
// at its absolute path: HEAD, the refs, packed-refs, the
// shallow list and the object store, the common directory of a worktree
// resolved, and a config of [core] alone; never its own config, hooks or
// logs. Paths of what it answers are beneath ".git/".
//
// WIP (feat/plugin-evaluation, phase 1): drafted, not served.
func gitFor(dotgit string, read func(path string) ([]byte, bool), list func(directory string) []string) (map[string][]byte, error) {
	return nil, nil
}
