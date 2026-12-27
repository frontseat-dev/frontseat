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
	byLabel := map[string]Action{}
	for _, action := range actions {
		byLabel[action.Label.String()] = action
	}
	for _, action := range actions {
		for _, need := range action.Needs {
			if _, held := byLabel[need.String()]; !held {
				repository, file := written(action)
				return &model.Mistake{Repository: repository, File: file, Message: fmt.Sprintf("%s reads what %s leaves, which is not in the workspace", action.Label, need)}
			}
		}
	}
	// A walk along what each action needs. An action met again while it
	// is still being walked is needed by something it needs.
	const walking, walked = 1, 2
	state := map[string]int{}
	var along []string
	var walk func(label string) error
	walk = func(label string) error {
		switch state[label] {
		case walked:
			return nil
		case walking:
			from := 0
			for i, each := range along {
				if each == label {
					from = i
				}
			}
			circle := append(append([]string{}, along[from:]...), label)
			// The file is the first a reference of the circle was
			// written in, whichever action the walk began at.
			repository, file := "", ""
			for _, each := range circle {
				if repository, file = written(byLabel[each]); file != "" {
					break
				}
			}
			return &model.Mistake{Repository: repository, File: file, Message: circle[0] + " reads what " + strings.Join(circle[1:], " leaves, which reads what ") + " leaves"}
		}
		state[label] = walking
		along = append(along, label)
		for _, need := range byLabel[label].Needs {
			if err := walk(need.String()); err != nil {
				return err
			}
		}
		along = along[:len(along)-1]
		state[label] = walked
		return nil
	}
	for _, action := range actions {
		if err := walk(action.Label.String()); err != nil {
			return err
		}
	}
	return nil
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

// With returns the chosen actions and everything they need, each after
// all it needs. The checked prerequisites must be in actions. Evaluation
// roots may be supplied separately in chosen.
func With(actions, chosen []Action) []Action {
	return indexActions(actions).with(actions, chosen)
}

func (index actionIndex) with(actions, chosen []Action) []Action {
	var out []Action
	if len(chosen) > 0 {
		out = make([]Action, 0, len(chosen))
	}
	add := index.walk(actions, func(a *Action) { out = append(out, *a) })
	for i := range chosen {
		add(&chosen[i])
	}
	return out
}

type actionIndex map[model.Label]int

func indexActions(actions []Action) actionIndex {
	index := make(actionIndex, len(actions))
	for i := range actions {
		index[actions[i].Label] = i
	}
	return index
}

// walk returns a visitor shared by all roots. As in With, a root can
// carry the caller's own copy of its declaration.
func (index actionIndex) walk(actions []Action, visit func(*Action)) func(*Action) {
	seen := make(map[model.Label]bool, len(actions))
	var add func(*Action)
	add = func(a *Action) {
		if seen[a.Label] {
			return
		}
		seen[a.Label] = true
		for _, need := range a.Needs {
			add(&actions[index[need]])
		}
		visit(a)
	}
	return add
}

// Dependencies indexes roots followed by any separately supplied
// prerequisites. An evaluation root takes precedence over a prerequisite
// of the same name. A missing dependency yields no reusable topology.
func Dependencies(roots, prerequisites []Action) (*dice.Topology[model.Label], error) {
	return dice.Compile(len(roots)+len(prerequisites), func(i int) (model.Label, []model.Label) {
		if i < len(roots) {
			return roots[i].Label, roots[i].Needs
		}
		a := &prerequisites[i-len(roots)]
		return a.Label, a.Needs
	})
}
