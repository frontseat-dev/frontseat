package plan

import (
	"fmt"
	"strings"

	"github.com/frontseat-dev/frontseat/build/engine/model"
	"github.com/frontseat-dev/frontseat/dice"
)

// Check holds a workspace's actions to what a graph is: everything an
// action reads something of is an action of the workspace, and no action
// reads what it leaves itself, through others or not. What actions read
// of each other is known whole before anything runs, so either is a
// model.Mistake that stops a build before it starts, and names the
// catalog file where one wrote the reference.
func Check(actions []Action) error {
	_, err := checkedGraph(actions)
	return err
}

func checkedGraph(actions []Action) (*dice.Topology[model.Label], error) {
	graph, err := Dependencies(actions, nil)
	switch cause := err.(type) {
	case *dice.MissingProducer[model.Label]:
		repo, file := written(actions[cause.Position])
		return nil, &model.Mistake{Repository: repo, File: file, Message: fmt.Sprintf("%s reads what %s leaves, which is not in the workspace", cause.Consumer, cause.Producer)}
	case dice.DependencyCycle:
		labels := make([]string, len(cause))
		var repo, file string
		for i, pos := range cause {
			labels[i] = actions[pos].Label.String()
			if file == "" {
				repo, file = written(actions[pos])
			}
		}
		return nil, &model.Mistake{Repository: repo, File: file, Message: labels[0] + " reads what " + strings.Join(labels[1:], " leaves, which reads what ") + " leaves"}
	}
	return graph, err
}

// written is the catalog file an action's references were written in,
// and its repository; empty for a plugin's action.
func written(action Action) (repository, file string) {
	for _, ref := range action.References {
		if ref.File != "" {
			return ref.Repository, ref.File
		}
	}
	return "", ""
}

// selected uses the same checked dependencies for every request. Only
// positions are retained. Each caller gets its own slice of action values.
func selected(graph *dice.Topology[model.Label], actions, asked []Action) []Action {
	if len(asked) == 0 {
		return nil
	}
	roots := make([]int, len(asked))
	for i := range asked {
		roots[i], _ = graph.Position(asked[i].Label)
	}
	order := graph.Select(roots)
	out := make([]Action, len(order))
	for i, pos := range order {
		out[i] = actions[pos]
	}
	return out
}

// With returns the chosen actions and everything they need, each after
// all it needs. The checked prerequisites must be in actions. Evaluation
// roots may be supplied separately in chosen.
func With(actions, chosen []Action) ([]Action, error) {
	if len(chosen) == 0 {
		return nil, nil
	}
	roots := make([]model.Label, len(chosen))
	for i := range chosen {
		roots[i] = chosen[i].Label
	}
	all := declarations{chosen, actions}
	order, err := dice.SelectDeclarations(len(chosen)+len(actions), all.edges, roots)
	if err != nil {
		return nil, err
	}
	out := make([]Action, len(order))
	for i, pos := range order {
		out[i] = *all.at(pos)
	}
	return out, nil
}

type declarations struct{ roots, prerequisites []Action }

func (d declarations) at(i int) *Action {
	if i < len(d.roots) {
		return &d.roots[i]
	}
	return &d.prerequisites[i-len(d.roots)]
}

func (d declarations) edges(i int) (model.Label, []model.Label) {
	a := d.at(i)
	return a.Label, a.Needs
}

// Dependencies indexes roots followed by any separately supplied
// prerequisites. A root may replace a prerequisite, never another root.
func Dependencies(roots, prerequisites []Action) (*dice.Topology[model.Label], error) {
	all := declarations{roots, prerequisites}
	graph, err := dice.Compile(len(roots)+len(prerequisites), all.edges)
	if err != nil {
		return nil, err
	}
	for i := range roots {
		if pos, _ := graph.Position(roots[i].Label); pos != i {
			repo, file := written(roots[i])
			return nil, &model.Mistake{Repository: repo, File: file, Message: fmt.Sprintf("duplicate scheduled action %v", roots[i].Label)}
		}
	}
	return graph, nil
}
