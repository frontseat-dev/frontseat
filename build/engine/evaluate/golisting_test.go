package evaluate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"path"
	"strings"
	"sync"

	"github.com/frontseat-dev/frontseat/build/engine/model"
	"github.com/frontseat-dev/frontseat/build/engine/plan"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost/pluginhosttest"
	"github.com/frontseat-dev/frontseat/common/record"
	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"
)

// heldRoot is the one root every action of the grid runs at, as a
// build daemon tells Plan it (exec.HeldRoot).
const heldRoot = "/slot/build/action/root"

// goListing is a grid that answers each evaluation of the Go plugin with
// what the go command lists of its module (pluginhosttest.GoAnswered), read
// of the source it is asked of: for the tests of a workspace of Go
// modules, where no go command runs. It counts the evaluations it ran.
type goListing struct {
	mu  sync.Mutex
	ran int
	// failing is the root of a project whose evaluations fail, as the go
	// command fails where it cannot read a module's go.mod.
	failing string
}

func (g *goListing) run(ctx context.Context, src Source, _, evaluations []plan.Action) map[model.Label]Evaluated {
	out := make(map[model.Label]Evaluated, len(evaluations))
	for _, evaluation := range evaluations {
		g.mu.Lock()
		g.ran++
		g.mu.Unlock()
		if g.failing != "" && evaluation.ProjectRoot == g.failing {
			out[evaluation.Label] = Evaluated{Failed: errors.New("go: errors parsing go.mod")}
			continue
		}
		files := map[string]string{}
		// What the evaluation is given of its repository, as a worker is
		// given it: what its inputs select.
		var names []string
		var err error
		for _, group := range evaluation.Sources {
			var selected []string
			if selected, err = src.Within(ctx, evaluation.Repository, group.Directory, group.Patterns); err != nil {
				break
			}
			names = append(names, selected...)
		}
		if err != nil {
			out[evaluation.Label] = Evaluated{Failed: err}
			continue
		}
		// Within names each file by its path in the repository. What
		// the evaluation is given is read; of every other file, only
		// that it is there.
		for _, name := range names {
			if !evaluation.AcceptsSnapshot(evaluation.Repository, name) {
				continue
			}
			within := strings.TrimPrefix(name, evaluation.ProjectRoot+"/")
			if path.Clean(evaluation.ProjectRoot) == "." {
				within = name
			}
			files[within] = ""
			if path.Ext(name) != ".go" && path.Base(name) != "go.mod" {
				continue
			}
			content, _, err := src.Read(ctx, evaluation.Repository, name)
			if err != nil {
				out[evaluation.Label] = Evaluated{Failed: err}
				break
			}
			files[within] = string(content)
		}
		if _, failed := out[evaluation.Label]; failed {
			continue
		}
		said := pluginhosttest.GoAnswered(evaluation.Declared.GetCommand().GetArguments(), evaluation.Label.Name, files, path.Join(heldRoot, evaluation.ProjectRoot))
		sum := sha256.Sum256(said)
		out[evaluation.Label] = Evaluated{Content: said, SHA256: hex.EncodeToString(sum[:])}
	}
	return out
}

// goPlanned is what a build plans of a source afresh, its Go plugin's
// evaluations run by a goListing: what a kept evaluation is held to.
func goPlanned(ctx context.Context, src Source, plugins []*pluginhost.Plugin, answers asking, profile typev1.Profile, entities []record.Located) (Evaluation, error) {
	return plannedWhole(ctx, src, plugins, answers, profile, entities, heldRoot, "", (&goListing{}).run)
}
