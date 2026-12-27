package execution

import (
	"errors"
	"fmt"
	"maps"
)

// ChangesProperty is the platform property only workers that give an
// action the files of its root to write, and keep what it changed of
// them, serve, with the version of what keeps them (ChangesVersion): an
// action that generates source in place carries it, so it is part of
// what the action is and it is sent only to such workers.
const (
	ChangesProperty = "changes"
	ChangesVersion  = "v1"
)

// Changing returns the platform of the workers that run an action that
// generates source in place: platform with ChangesProperty.
func Changing(platform map[string]string) map[string]string {
	out := maps.Clone(platform)
	if out == nil {
		out = map[string]string{}
	}
	out[ChangesProperty] = ChangesVersion
	return out
}

// Effect is what an action that generates source in place did to a
// path of its root.
type Effect int

// The effects an action has on a path.
const (
	// FileWritten: a file is at the path that the action wrote, made, or
	// put there, with the bytes it held already among them.
	FileWritten Effect = iota + 1
	// LinkMade: a link is at the path that the action made.
	LinkMade
	// PathRemoved: what was staged at the path is gone, or was replaced;
	// where it was a directory, everything beneath it is gone but what
	// other changes beneath it write.
	PathRemoved
)

// Change is one path of an action's root that it changed, as the worker
// that ran it kept it: relative to the root, with what is there now.
type Change struct {
	// Path is the path, relative to the action's root.
	Path string
	// Effect is what the action did there.
	Effect Effect
	// File is what a written file holds, by digest, and whether it may
	// be run.
	File Entry
	// Target is where a link leads, as the worker keeps it.
	Target string
}

// ErrUnchanged is how a grid answers an action that generates source in
// place without saying what it changed, as a worker that keeps it says:
// the answer is not believed.
var ErrUnchanged = errors.New("the grid kept no record of what the action changed that can be read")

// Changeable is the refusal a build gives where the grid refused an
// action that generates source in place as of a platform no worker
// serves (ErrNoWorkers): by name, never running it otherwise.
func Changeable(action Action, refused error) error {
	if !action.Changes || !errors.Is(refused, ErrNoWorkers) {
		return refused
	}
	return fmt.Errorf("%s generates source in place, and the grid has no worker that gives an action its root to write and keeps what it changed (%s=%s) for its platform: it is not run otherwise: %w", action.Label, ChangesProperty, ChangesVersion, refused)
}
