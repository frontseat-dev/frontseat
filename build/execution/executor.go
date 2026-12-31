// Package execution is what the engine asks of whatever runs its actions. An
// action is described so that it can run anywhere: its inputs are named,
// its command is relative to them, and nothing in it is a path on the
// machine the daemon runs on but the one directory the inputs are read
// from.
package execution

import (
	"context"
	"errors"
	"time"
)

// CacheLifetime bounds reuse of action answers and observations of stored trees.
const CacheLifetime = 3 * time.Hour

// Executor runs one action and says what happened. The grid is one.
type Executor interface {
	// Execute runs the action to its end, or until ctx ends. An action
	// that ran and failed is a Result with its exit code, not an error;
	// an error is an action that could not be run.
	Execute(ctx context.Context, action Action) (Result, error)
}

// Merging is an executor that can put directories it holds together:
// what several actions an action needs left in one place.
type Merging interface {
	// Merge returns the directory that holds what all do. Where one path
	// would hold two different things, it returns a *Clash.
	Merge(ctx context.Context, all []Held) (Held, error)
}

// Listing reads the files of a worker-produced directory by content identity.
// Paths are relative and validated; links are refused. File bytes remain in CAS.
type Listing interface {
	List(ctx context.Context, directory Held) (map[string]Held, error)
}

// Finding is an executor that can say what a directory it holds has at
// some paths, reading only the directories on the way to each.
type Finding interface {
	// Find returns, of each path, the file there: one reached through
	// directories alone, no link on the way or at its end. A path that
	// holds nothing, a directory or a link is not among what it returns.
	Find(ctx context.Context, directory Held, paths []string) (map[string]Held, error)
}

// Materializing is an executor that can write a directory it holds to
// where the daemon runs: a tool, so that a fix, which runs where the
// checkout is, runs with the same tool the check on the grid runs with.
type Materializing interface {
	// Materialize writes what is held to the path, which must not be
	// there yet: a directory with each file as the grid holds it, or a
	// file, as a release's artifact is brought to be published.
	Materialize(ctx context.Context, directory Held, into string) error
}

// ErrCannotMerge is an executor that is not one that can.
var ErrCannotMerge = errors.New("the grid cannot put directories together")

// Clash is one path that would hold two different things.
type Clash struct {
	// Path is where, relative to what was being put together; empty
	// where that itself is what differs.
	Path string
	// First and Second are which of those given hold the two.
	First, Second int
}

func (c *Clash) Error() string { return "two different things at " + c.Path }

// ErrNotKept is content a store does not hold.
var ErrNotKept = errors.New("the grid keeps nothing under that digest")

// ErrRewritten is an action that could not be sent as it was made ready
// (Preparing), because the run itself has written one of its files
// since: the files it is sent by (Action.Files) hold the file to other
// content now. It is made ready again, as what the file holds now, and
// asked for as that. A file anything else wrote is no such thing: its
// action fails, by the file's name.
var ErrRewritten = errors.New("the run has written a file of the action since the action was made ready")

// ErrUnobserved is an observed action the grid ran and kept no record of
// what it touched that can be read: the grid's failure, never the
// action's author's.
var ErrUnobserved = errors.New("the grid kept no record of what an observed action touched")

// NetworkProperty is the platform property an action that reaches the
// network is sent by, and Egress its value: the runner sandboxes whose
// policy lets them reach it advertise it, as tenant zero's do; every other
// action is sent to those that reach nothing.
const (
	// RunnerProperty is the platform property a test with services is
	// sent by, and RunnerSandboxes its value: the workers whose runner
	// makes a runner sandbox for each action advertise it.
	RunnerProperty  = "frontseat-runner"
	RunnerSandboxes = "sandbox-v2"
	// RunnerNative selects a trusted worker that supervises a native program.
	RunnerNative = "native-v1"
	// RunnerSetup requires a worker that executes service setup before consumers.
	RunnerSetup     = "native-v2"
	NetworkProperty = "network"
	Egress          = "egress"
)

// Reaching is a platform with the network property added: what an action
// that reaches the network is sent with. The platform given is left as it
// is, being every action's.
func Reaching(platform map[string]string) map[string]string {
	out := make(map[string]string, len(platform)+1)
	for name, value := range platform {
		out[name] = value
	}
	out[NetworkProperty] = Egress
	return out
}

// Action is what an executor is asked to run.
type Action struct {
	// CPU and MemoryBytes are scheduling estimates only.
	CPU, MemoryBytes int64
	// Label is the action's label, for what the executor reports.
	Label string
	// Root is the directory the inputs are read from, where the daemon
	// runs.
	Root string
	// Inputs are the files the action reads, as paths relative to Root.
	// Each sits at the same path in the action's root.
	Inputs []string
	// Files says what each file read for the action held when the run
	// began: its inputs and its copies are sent as that, and a file that
	// is no longer that is not sent as something else. Without it, a
	// file is sent as it is when the action is.
	Files Files
	// Held is content the grid holds already, by the path each sits at
	// in the action's root: a tool, what an action it needs left. It may
	// sit beside inputs in a directory, and never on one.
	Held map[string]Held
	// Copies are files of the workspace that sit elsewhere in the action's
	// root than where they are under Root: each set by the directory of
	// the root it sits in. Nothing else sits in that directory.
	Copies map[string]Copy
	// Written are files that are nowhere but in the action's root: each
	// by the path it sits at there, with its content.
	Written map[string]Written
	// Directories are input directories needed even when they hold no files,
	// including the working directories of prepared service programs.
	Directories []string
	// Prepared are independently staged input roots placed beneath this root.
	// Each retains its own source snapshot and composition checks. Commands and
	// platforms are described separately by the runtime manifest.
	Prepared map[string]Action
	// WorkingDirectory is where the command runs, relative to the
	// action's root.
	WorkingDirectory string
	// Arguments are the program and its arguments: a plain command, which
	// the grid's runner starts its confiner around.
	Arguments []string
	// ActionIDArguments indexes the arguments filled from the logical
	// action digest once the executor has constructed the input root.
	ActionIDArguments []int
	// Told is the daemon's encoded environment and report setup. REAPI
	// stages it as a script for ordinary commands. Nil leaves the
	// executable and its environment unchanged.
	Told []byte
	// Environment is the command's whole environment.
	Environment map[string]string
	// Outputs are the files and directories the action leaves, relative
	// to its working directory.
	Outputs []string
	// StoreOutputDirectories asks the worker to store each directory as a
	// CAS input as well as returning the complete output tree.
	StoreOutputDirectories bool
	// Platform is what the action needs of the worker that runs it.
	Platform map[string]string
	// Fresh says the action is run, and answered from nothing that was
	// kept: the daemon looks neither in what it remembers (Remembering)
	// nor in the grid's cache, under any instance. That the daemon does
	// not look is what makes it fresh; the grid is told so too, and a
	// grid that answers from its cache all the same is refused, but it
	// may join the action to a run of the same digest under the same
	// instance that is under way, which is a run of it all the same. It
	// is no part of what the action is: its key is the same, fresh or
	// not, and what it leaves is kept as any action's is. A release's
	// build has the actions of a unit it moves that carry its version or
	// package it run so.
	Fresh bool
	// Observed says the action is kept by what the worker saw it touch
	// (Observation), and is sent only to a worker that sees it.
	Observed bool
	// Changes says the action generates source in place: it is given the
	// files of its root to write, sent only to a worker that does so and
	// keeps what it changed (ChangesProperty), and answered with that
	// (Result.Changes).
	Changes bool
	// StdoutAtMost is the most of what it prints to standard output that
	// is brought to where the daemon is, where what it printed is read
	// whole by its plugin (a result source): more is not brought at all,
	// and how much it was is said (Result.StdoutNotBrought). Zero, what
	// it prints is brought whatever its size. It is no part of what the
	// action is.
	StdoutAtMost int64
}

// Files says what the files where the daemon runs held at one moment.
type Files interface {
	// File returns what the file at a path held: the hash and the size
	// of its content, and whether it may be run. A file that is no
	// longer what it was is an error.
	File(path string) (hash string, size int64, executable bool, err error)
	// Content returns what the file at a path held, read for whoever
	// must know it and not only send it: the pins a tool is found by.
	Content(path string) ([]byte, error)
}

// Copy is files of one directory, to sit in another.
type Copy struct {
	// From is the directory they are read from, where the daemon runs.
	From string
	// Files are the files, as paths relative to From. Each sits at the
	// same path in the directory it is copied to.
	Files []string
	// Written holds source excerpts relative to the same directory.
	Written map[string]Written
}

// Written is a file written for an action.
type Written struct {
	// Content is its bytes.
	Content []byte
	// Executable is whether it may be run.
	Executable bool
}

// Held is content the grid holds: a file, or a directory and everything
// under it.
type Held struct {
	// Digest names it: a file's bytes, or a directory's root.
	Digest Digest
	// Directory is whether it is a directory, and not a file.
	Directory bool
	// Executable is whether a file may be run.
	Executable bool
}

// Digest names content the grid holds.
type Digest struct {
	// Hash is the content's hash, in hex.
	Hash string
	// Size is its size in bytes.
	Size int64
}

// Valid says whether a digest's hash is a SHA-256 as the grid prints
// one: sixty-four lowercase hexadecimal digits, and so a plain file name.
func (d Digest) Valid() bool {
	if len(d.Hash) != 64 {
		return false
	}
	for _, c := range d.Hash {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// Kept is where the grid's cache keeps a result: the instance and the
// digest of the action it is kept under.
type Kept struct {
	Instance string
	Action   Digest
}

// Result is what an action did.
type Result struct {
	// ExitCode is the command's exit code.
	ExitCode int
	// Stdout is what it printed.
	Stdout []byte
	// StdoutHeld is the digest the grid holds what it printed by, where
	// the grid said one; zero otherwise.
	StdoutHeld Digest
	// StdoutNotBrought is how much it printed where that was more than
	// the action's StdoutAtMost, and none of it was brought (Stdout is
	// empty); zero otherwise.
	StdoutNotBrought int64
	// Stderr is what it printed to standard error.
	Stderr []byte
	// Duration is how long the action took to answer: to be sent, to
	// wait its turn, to run and to be read back.
	Duration time.Duration
	// Started is when a worker started running it, and Worked how long
	// that worker ran it, as the worker says; zero where none ran it for
	// this answer, or said nothing.
	Started time.Time
	Worked  time.Duration
	// Queued is the grid's wait for a worker. Nil means unreported.
	Queued *time.Duration
	// Cached is whether the answer is one the grid kept from an earlier
	// execution.
	Cached bool
	// Outputs are the outputs it left, by the path each was asked for
	// at. What was asked for and is not here was not left.
	Outputs map[string]Held
	// Action is what the grid knows the action by: the digest of
	// everything that decides its answer. Two actions with one digest are
	// the same action.
	Action Digest
	// Kept is where the grid's cache kept the result the action was
	// answered with; nil where it kept none, as for a command that ran
	// and exited other than 0. A result read of another instance is kept
	// there, and an observed action found by what an earlier action of
	// its command read is kept under that action's digest, not Action.
	Kept *Kept
	// Observation is what the worker saw an observed action touch of
	// what was staged for it, as the record it kept with the answer says;
	// nil for an action that is not observed, and where the answer holds
	// no record that can be read and believed.
	Observation *Observation
	// Changes are what an action that generates source in place changed
	// of its root, sorted by path, as the worker that ran it kept them
	// with the answer; none for any other action.
	Changes []Change
}

// Preparing is an executor that makes an action ready before it is
// asked for: it says what the action is without running it, and has it
// answered as it was made ready. Two actions it gives one key are, to
// it, the same action, and have the same answer.
type Preparing interface {
	Executor
	// Prepare makes an action ready, asking nothing of whoever runs it.
	Prepare(ctx context.Context, action Action) (Prepared, error)
}

// Prepared is an action made ready for its executor, once: what the
// executor knows it by, and the way to have it answered as what was
// made ready, with nothing of it made again. This is Bazel's
// RemoteAction and Buck2's PreparedAction, which are built once and
// handed to the cache's lookup, the sending of inputs and the run.
type Prepared struct {
	// Key is what the executor knows the action by.
	Key string
	// Execute has the action answered, as Executor.Execute does.
	Execute func(ctx context.Context) (Result, error)
}

// Vouching is an executor that can say whether the grid it asks is the
// one it asked before: the grid that what the daemon keeps of its
// answers was learnt of, holding what it held, as far as it can tell. A
// grid made anew, or emptied, is not.
type Vouching interface {
	// Vouch says whether the grid is the one it was when Vouch was last
	// asked. The first time it is asked it is not, nothing being known
	// of it yet; an error is a grid that cannot be vouched for.
	Vouch(ctx context.Context) (bool, error)
}
