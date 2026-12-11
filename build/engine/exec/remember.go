package exec

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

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

// Remembering is an executor that keeps what another answered, for a
// daemon's whole life, and answers the same action with it: the grid is
// asked only about an action it was not asked about before. This is
// what Bazel's server and Buck2's daemon do for an action whose inputs
// have not changed. An executor that cannot say what an action is
// (Preparing) is asked every time.
//
// What is kept is what a grid keeps: the answer for an action that
// passed. One that failed is asked again, as the grid runs it again.
// An answer is kept with what its action printed, so one that printed
// more than a little is not kept: the grid is asked for it each time,
// and answers from what it kept.
//
// An answer names content by its digest, and the grid may let content
// go. Nothing here says that it has; the action that is handed such
// content finds out, and says so (ErrNotKept). Everything kept is let
// go then, since any of it may name what is gone, and whoever runs the
// actions starts over and asks for each again; a run that starts over
// for another reason lets go of it itself (Forget).
//
// For the same reason an answer is gone by only for a while after the
// grid gave it, and is then let go: three hours, which is how long
// Bazel takes a remote cache to keep what it has just answered with
// (--experimental_remote_cache_ttl). That is three hours by the clock
// on the wall, whatever the machine slept through.
type Remembering struct {
	// Executor is asked what is not known.
	Executor Executor

	// now is the time; time.Now unless a test says otherwise.
	now func() time.Time

	mu sync.Mutex
	// forgotten is how many times everything was let go (Forget). What
	// the grid answered is kept only where nothing was let go between
	// the asking and the answer: an answer that was on its way when
	// something was found gone was asked for before that was known, and
	// kept, would be given to the run that starts over.
	forgotten uint64
	answers   map[string]remembered
	merged    map[string]mergedAt
	listed    map[Digest]listedAt
	// kept is what others keep here of what the grid answered them
	// (Keep), let go of with the rest.
	kept map[string]keptAt
}

// keptAt is what was kept by Keep, and when the grid answered it.
type keptAt struct {
	value any
	at    time.Time
}

type listedAt struct {
	files map[string]Held
	at    time.Time
}

var (
	_ Executor = (*Remembering)(nil)
	_ Merging  = (*Remembering)(nil)
)

// mergedAt is directories put together, and when the grid did it.
type mergedAt struct {
	held Held
	at   time.Time
}

// remembered is an answer, and when the grid gave it.
type remembered struct {
	result Result
	at     time.Time
}

// Lasts is how long an answer is gone by after the grid gave it, and
// how long a grid's executor goes by what it saw the grid hold.
const Lasts = 3 * time.Hour

// printed is the most an action may have printed for its answer to be
// kept.
const printed = 64 << 10

// clock returns the time by the clock on the wall.
func (r *Remembering) clock() time.Time {
	if r.now != nil {
		return r.now().Round(0)
	}
	return time.Now().Round(0)
}

// Begin says a run begins. The answers that are too old to be gone by
// are let go.
func (r *Remembering) Begin() {
	now := r.clock()
	r.mu.Lock()
	defer r.mu.Unlock()
	for key, each := range r.answers {
		if now.Sub(each.at) >= Lasts {
			delete(r.answers, key)
		}
	}
	for key, each := range r.merged {
		if now.Sub(each.at) >= Lasts {
			delete(r.merged, key)
		}
	}
	for key, each := range r.listed {
		if now.Sub(each.at) >= Lasts {
			delete(r.listed, key)
		}
	}
	for key, each := range r.kept {
		if now.Sub(each.at) >= Lasts {
			delete(r.kept, key)
		}
	}
}

// Since is what Keep is told of an answer about to be asked for: how
// many times everything was let go before it was asked.
func (r *Remembering) Since() uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.forgotten
}

// Keep keeps what the grid answered under a key, as an answer of an
// action is kept: for as long as it is gone by (Lasts), and let go of
// whenever everything is (Forget). It is kept only where nothing was
// let go since it was asked for (since, from Since): an answer that was
// on its way when something was found gone is its asker's alone. What
// the daemon remembers of the grid beside its actions, such as where it
// holds each tool, is so let go of exactly when the rest is.
func (r *Remembering) Keep(key string, value any, since uint64) {
	at := r.clock()
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.forgotten != since {
		return
	}
	if r.kept == nil {
		r.kept = map[string]keptAt{}
	}
	r.kept[key] = keptAt{value: value, at: at}
}

// Recall is what was kept under a key (Keep), where it still is and is
// still gone by.
func (r *Remembering) Recall(key string) (any, bool) {
	now := r.clock()
	r.mu.Lock()
	defer r.mu.Unlock()
	known, kept := r.kept[key]
	if !kept || now.Sub(known.at) >= Lasts {
		return nil, false
	}
	return known.value, true
}

// Forget lets go of everything kept: what a run does when it starts
// over, having found that the grid let something go.
func (r *Remembering) Forget() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.forgotten++
	r.answers, r.merged = nil, nil
	r.listed, r.kept = nil, nil
}

// List remembers immutable directory metadata by its content digest. Consumers
// must not mutate the returned map. Eviction/retry forgets this with all other
// answers; the grid may have dropped any referenced blob.
func (r *Remembering) List(ctx context.Context, directory Held) (map[string]Held, error) {
	listing, ok := r.Executor.(Listing)
	if !ok {
		return nil, fmt.Errorf("the grid cannot list generated outputs")
	}
	if !directory.Directory {
		return nil, fmt.Errorf("generated output is not a directory")
	}
	r.mu.Lock()
	known, kept := r.listed[directory.Digest]
	asked := r.forgotten
	r.mu.Unlock()
	if kept && r.clock().Sub(known.at) < Lasts {
		return known.files, nil
	}
	files, err := listing.List(ctx, directory)
	if errors.Is(err, ErrNotKept) {
		r.Forget()
	}
	if err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.forgotten != asked {
		return files, nil
	}
	if r.listed == nil {
		r.listed = map[Digest]listedAt{}
	}
	r.listed[directory.Digest] = listedAt{files: files, at: r.clock()}
	return files, nil
}

// Find implements Finding, asking the grid each time: what it reads is a
// few directories, by their digests.
func (r *Remembering) Find(ctx context.Context, directory Held, paths []string) (map[string]Held, error) {
	finding, ok := r.Executor.(Finding)
	if !ok {
		return nil, fmt.Errorf("the grid cannot find files in a directory it holds")
	}
	if !directory.Directory {
		return nil, fmt.Errorf("what was found in is not a directory")
	}
	found, err := finding.Find(ctx, directory, paths)
	if errors.Is(err, ErrNotKept) {
		r.Forget()
	}
	return found, err
}

// Materialize implements Materializing, asking the grid each time: what
// is written is kept by whoever asked, keyed by what it is.
func (r *Remembering) Materialize(ctx context.Context, directory Held, into string) error {
	materializing, ok := r.Executor.(Materializing)
	if !ok {
		return fmt.Errorf("the grid cannot hand back a directory it holds")
	}
	err := materializing.Materialize(ctx, directory, into)
	if errors.Is(err, ErrNotKept) {
		r.Forget()
	}
	return err
}

// Bring is the bytes of a file the grid holds, brought to where the
// daemon is: what a plugin reads of what an action left.
func (r *Remembering) Bring(ctx context.Context, file Held) ([]byte, error) {
	directory, err := os.MkdirTemp("", "frontseat-brought-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(directory)
	into := filepath.Join(directory, "brought")
	if err := r.Materialize(ctx, file, into); err != nil {
		return nil, err
	}
	return os.ReadFile(into)
}

// Merge implements Merging. What was put together is kept as an answer
// is, for as long and let go with it: a run in which nothing changed
// asks the grid to put nothing together.
func (r *Remembering) Merge(ctx context.Context, all []Held) (Held, error) {
	merging, can := r.Executor.(Merging)
	if !can {
		return Held{}, ErrCannotMerge
	}
	names := make([]string, len(all))
	for i, each := range all {
		names[i] = fmt.Sprintf("%s-%d-%t", each.Digest.Hash, each.Digest.Size, each.Directory)
	}
	sort.Strings(names)
	key := strings.Join(names, " ")
	r.mu.Lock()
	known, kept := r.merged[key]
	asked := r.forgotten
	r.mu.Unlock()
	if kept && r.clock().Sub(known.at) < Lasts {
		return known.held, nil
	}
	held, err := merging.Merge(ctx, all)
	if errors.Is(err, ErrNotKept) {
		r.Forget()
	}
	if err != nil {
		return Held{}, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.forgotten != asked {
		return held, nil
	}
	if r.merged == nil {
		r.merged = map[string]mergedAt{}
	}
	r.merged[key] = mergedAt{held: held, at: r.clock()}
	return held, nil
}

// Execute implements Executor.
func (r *Remembering) Execute(ctx context.Context, action Action) (Result, error) {
	preparing, can := r.Executor.(Preparing)
	if !can {
		return r.Executor.Execute(ctx, action)
	}
	// An action a file of which the run wrote once it was made ready is
	// made ready again, and looked for, asked for and kept as that
	// (ErrRewritten): once for each such write at most, since one made
	// ready again as the action it was before is not asked for again.
	var key string
	var result Result
	var asked uint64
	for {
		prepared, err := preparing.Prepare(ctx, action)
		if err != nil {
			return Result{}, err
		}
		before := key
		key = prepared.Key
		// A fresh action is answered by the executor, whatever was kept;
		// its answer is kept as any other's is.
		r.mu.Lock()
		known, kept := r.answers[key]
		asked = r.forgotten
		r.mu.Unlock()
		if kept && !action.Fresh && r.clock().Sub(known.at) < Lasts {
			// Kept from an earlier execution, and of no worker's for this one.
			again := known.result
			again.Cached, again.Started, again.Worked, again.Duration = true, time.Time{}, 0, 0
			return again, nil
		}
		// What was made ready to say the key is what is asked for: the
		// action is described once.
		result, err = prepared.Execute(ctx)
		if errors.Is(err, ErrRewritten) && key != before {
			continue
		}
		if errors.Is(err, ErrNotKept) {
			r.Forget()
		}
		if err != nil {
			return result, err
		}
		break
	}
	if result.ExitCode != 0 || len(result.Stdout)+len(result.Stderr) > printed {
		return result, nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	// Something was found gone while this was asked: the answer is its
	// asker's, and is not kept (forgotten).
	if r.forgotten != asked {
		return result, nil
	}
	if r.answers == nil {
		r.answers = map[string]remembered{}
	}
	r.answers[key] = remembered{result: result, at: r.clock()}
	return result, nil
}
