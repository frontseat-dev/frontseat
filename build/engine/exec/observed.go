package exec

import "errors"

// ObserveProperty is the platform property only workers that see what an
// action touches serve, with the version of what records it
// (ObserveVersion): an observed action carries it, so it is part of what
// the action is and it is sent only to such workers.
const (
	ObserveProperty = "observe"
	ObserveVersion  = "v1"
)

// RootProperty is the platform property that says the one root every
// action on the grid runs at: part of every action's key, so a grid
// whose root changes serves nothing made at another.
const RootProperty = "root"

// Entry is a file as an observed action sees it: its content, and
// whether it may be run.
type Entry struct {
	Digest     Digest
	Executable bool
}

// Kind is what a thing in a directory is.
type Kind int

// The kinds of things in a directory.
const (
	File Kind = iota
	Directory
	Link
)

// Member is a thing a listed directory held: its name and its kind.
type Member struct {
	Name string
	Kind Kind
}

// Observation is what the worker saw an observed action touch of what
// was staged for it, as the action began to: each file it read, by what
// it held then; each name it looked for that was not there; each
// directory it listed, by the names in it, sorted, an empty one among
// them; and each link, by where it led. Program and WorkingDirectory are
// the command's program and the directory it ran in, as the worker saw
// them looked up; Recorder is the version of what recorded it. Paths are
// relative to the action's root. Only a worker writes one.
type Observation struct {
	Files            map[string]Entry
	Absent           []string
	Listings         map[string][]Member
	Links            map[string]string
	Program          string
	WorkingDirectory string
	Recorder         string
}

// Cone is what would be staged for an observed action now: each file by
// what it holds, each link by where it leads, and each empty directory,
// by path relative to the action's root.
type Cone struct {
	Files       map[string]Entry
	Links       map[string]string
	Directories []string
}

// ObservedAtMost is how many observations kept of one weak key are held
// to the cone before a build runs the action: BuildXL's bound on the
// candidates of one weak fingerprint.
const ObservedAtMost = 12

// Usable says whether an observation may be believed at all: one that
// does not hold the command's program and the directory it ran in saw
// less than the action did.
//
// WIP (feat/plugin-evaluation, phase 1): drafted, not served.
func (o Observation) Usable() error {
	return nil
}

// Holds is whether what an observed action was seen to touch is the same
// in cone: every file it read holds the same content and may be run as
// it could, every name it found absent is still absent, every directory
// it listed lists the same names, and every link leads where it led.
//
// WIP (feat/plugin-evaluation, phase 1): drafted, not served.
func (o Observation) Holds(cone Cone) bool {
	return false
}

// Choose is the first of the observations kept under an observed
// action's weak key, in the order they were kept, that is usable and
// holds in cone, among the first ObservedAtMost; false where none does.
//
// WIP (feat/plugin-evaluation, phase 1): drafted, not served.
func Choose(kept []Observation, cone Cone) (int, bool) {
	return -1, false
}

// Weak is the key an observed action's observations are kept under: its
// command as the grid holds it (its arguments, environment, working
// directory and outputs), its platform, the grid's instance and the
// version of what recorded them, and nothing of what is staged for it.
//
// WIP (feat/plugin-evaluation, phase 1): drafted, not served.
func Weak(action Action, instance, recorder string) string {
	return ""
}

// Lookups are where a build looks for an action before it runs it: by
// its exact key, and, for an observed action, among what was seen of
// actions of its weak key. An action a release builds fresh is looked for
// in neither way.
//
// WIP (feat/plugin-evaluation, phase 1): drafted, not served.
func Lookups(action Action) (exact, observed bool) {
	return true, true
}

// ErrNoWorkers is how a grid refuses an action of a platform none of its
// workers serves, as Buildbarn's scheduler refuses the first Execute of
// one, read by its code and not its words.
var ErrNoWorkers = errors.New("the grid has no worker for the action's platform")

// Observable is the refusal a build gives where the grid refused an
// observed action as of a platform no worker serves (ErrNoWorkers): by
// name, never running it unobserved. Any other refusal, and any refusal
// of an action that is not observed, is as it was.
//
// WIP (feat/plugin-evaluation, phase 1): drafted, not served; held to a
// real Buildbarn in phase 2.
func Observable(action Action, refused error) error {
	return refused
}
