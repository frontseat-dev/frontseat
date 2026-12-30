// Package cache reuses completed actions and materialized outputs across builds.
package cache

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/frontseat-dev/frontseat/build/execution"
)

// Remembering is an executor that keeps what another answered, for a
// daemon's whole life, and answers the same action with it: the grid is
// asked only about an action it was not asked about before. This is
// what Bazel's server and Buck2's daemon do for an action whose inputs
// have not changed. An executor that cannot say what an action is
// (Preparing) is asked every time. An action is looked for by its
// definition before it is made ready (definitionOf), and is made ready,
// which builds its root, only where it is not found so.
//
// What is kept is of one grid: an executor that can say whether its grid
// is the one it asked before (Vouching) is asked as each run begins, and
// everything is let go where it is not (Begin).
//
// What is kept is what a grid keeps: the answer for an action that
// passed. One that failed is asked again, as the grid runs it again.
// An answer is kept with what its action printed, so one that printed
// more than a little is not kept with it: where the grid said the digest
// it holds the standard output by, and what was printed is what it names,
// the answer is kept with that, and
// what was printed is brought again by it when the answer is given
// again; otherwise the grid is asked for the answer each time, and
// answers from what it kept. A file brought of the grid (Bring) that is
// as little is kept by its digest beside the answers.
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
	Executor execution.Executor

	// now is the time; time.Now unless a test says otherwise.
	now func() time.Time

	mu sync.Mutex
	// forgotten is how many times everything was let go (Forget). What
	// the grid answered is kept only where nothing was let go between
	// the asking and the answer: an answer that was on its way when
	// something was found gone was asked for before that was known, and
	// kept, would be given to the run that starts over.
	forgotten uint64
	revision  uint64 // advances whenever an existing answer or mapping can change
	answers   map[answerKey]*remembered
	merged    map[string]mergedAt
	listed    map[execution.Digest]listedAt
	// brought is the bytes of each file brought that was no larger than
	// what is kept of what an action printed, by its digest.
	brought map[execution.Digest]broughtAt
	// kept is what others keep here of what the grid answered them
	// (Keep), let go of with the rest.
	kept map[string]keptAt
	// defined is the key each action's definition was made ready as
	// (definitionOf), by the definition: an action of one is answered
	// with what its key was answered with, without being made ready.
	defined map[definition]definedAt
	// vouched is closed once the grid has been asked, as the latest run
	// began, whether it is the grid what is kept was learnt of
	// (Vouching); nil where it was never asked. Nothing kept is gone by
	// before then. vouching is every asking under way.
	vouched  chan struct{}
	vouching sync.WaitGroup
	// turn is held while the grid is asked to vouch for itself and what
	// it says is acted on (made by Begin).
	turn chan struct{}
}

// definedAt is the key an action's definition was made ready as, and
// when.
type definedAt struct {
	since uint64
	key   answerKey
	at    time.Time
}

// vouchWithin is how long the grid is waited for to vouch for itself.
const vouchWithin = 30 * time.Second

// keptAt is what was kept by Keep, and when the grid answered it.
type keptAt struct {
	value any
	at    time.Time
}

type listedAt struct {
	files map[string]execution.Held
	at    time.Time
}

var (
	_ execution.Executor = (*Remembering)(nil)
	_ execution.Merging  = (*Remembering)(nil)
)

// broughtAt is a file's bytes, and when the grid gave them.
type broughtAt struct {
	content []byte
	at      time.Time
}

// mergedAt is directories put together, and when the grid did it.
type mergedAt struct {
	held execution.Held
	at   time.Time
}

// remembered is an answer, and when the grid gave it. Where its action
// printed more than is kept (printed), its standard output is not kept
// with it (unprinted), and is brought again by its digest
// (Result.StdoutHeld).
type remembered struct {
	since     uint64
	result    execution.Result
	at        time.Time
	unprinted bool
}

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
// are let go, and an executor that can say whether its grid is the one
// it asked before (Vouching) is asked: where it is not, or cannot say,
// everything kept is let go, since it names what that grid held. Until
// it has answered, nothing kept is gone by.
func (r *Remembering) Begin(ctx context.Context) {
	if vouching, can := r.Executor.(execution.Vouching); can {
		vouched := make(chan struct{})
		r.mu.Lock()
		r.vouched = vouched
		if r.turn == nil {
			r.turn = make(chan struct{}, 1)
		}
		turn := r.turn
		r.mu.Unlock()
		r.vouching.Add(1)
		go func() {
			defer r.vouching.Done()
			defer close(vouched)
			// One asks at a time, and lets go of what is kept before the
			// next asks: a grid made anew vouches for itself to the next
			// once it is marked, and what was learnt of the grid before
			// must be gone by then.
			// A run that is cancelled leaves what is kept as it was: the
			// asking is the daemon's, not the run's. Its time runs from
			// when it began, its turn included: a grid that does not
			// answer holds no run up longer than that, however many wait.
			asking, cancel := context.WithTimeout(context.WithoutCancel(ctx), vouchWithin)
			defer cancel()
			select {
			case turn <- struct{}{}:
				defer func() { <-turn }()
			case <-asking.Done():
				// Not asked in time: nothing kept is gone by.
				r.Forget()
				return
			}
			if same, err := vouching.Vouch(asking); err != nil || !same {
				r.Forget()
			}
		}()
	}
	r.expire()
}

// Settle returns once no grid is being asked whether it is the one it
// was (Begin): what a daemon does before it lets the grid go.
func (r *Remembering) Settle() { r.vouching.Wait() }

// vouchedFor waits until the grid has said, as the latest run began,
// whether it is the one it was, and says whether what is kept may be
// gone by: not where ctx ended first.
func (r *Remembering) vouchedFor(ctx context.Context) bool {
	r.mu.Lock()
	vouched := r.vouched
	r.mu.Unlock()
	if vouched == nil {
		return true
	}
	select {
	case <-vouched:
		return true
	case <-ctx.Done():
		return false
	}
}

// expire lets go of what is too old to be gone by.
func (r *Remembering) expire() {
	now := r.clock()
	r.mu.Lock()
	defer r.mu.Unlock()
	for key, each := range r.defined {
		if now.Sub(each.at) >= execution.CacheLifetime {
			r.revision++
			delete(r.defined, key)
		}
	}
	for key, each := range r.answers {
		if now.Sub(each.at) >= execution.CacheLifetime {
			r.revision++
			delete(r.answers, key)
		}
	}
	for key, each := range r.merged {
		if now.Sub(each.at) >= execution.CacheLifetime {
			delete(r.merged, key)
		}
	}
	for key, each := range r.listed {
		if now.Sub(each.at) >= execution.CacheLifetime {
			delete(r.listed, key)
		}
	}
	for key, each := range r.brought {
		if now.Sub(each.at) >= execution.CacheLifetime {
			delete(r.brought, key)
		}
	}
	for key, each := range r.kept {
		if now.Sub(each.at) >= execution.CacheLifetime {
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
// action is kept: for as long as it is gone by (execution.CacheLifetime), and let go of
// whenever everything is (Forget). It is kept only where nothing was
// let go since it was asked for (since, from Since): an answer that was
// on its way when something was found gone is its asker's alone. What
// the daemon remembers of the grid beside its actions, such as where it
// holds each tool, is so let go of exactly when the rest is.
// Cancellation and publication are ordered under the same lock as
// replacement answers so abandoned work cannot overwrite a newer one.
func (r *Remembering) Keep(ctx context.Context, key string, value any, since uint64) {
	at := r.clock()
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.forgotten != since || ctx.Err() != nil {
		return
	}
	if r.kept == nil {
		r.kept = map[string]keptAt{}
	}
	r.kept[key] = keptAt{value: value, at: at}
}

// Recall is what was kept under a key (Keep), where it still is and is
// still gone by.
func (r *Remembering) Recall(ctx context.Context, key string) (any, bool) {
	if !r.vouchedFor(ctx) {
		return nil, false
	}
	now := r.clock()
	r.mu.Lock()
	defer r.mu.Unlock()
	known, kept := r.kept[key]
	if !kept || now.Sub(known.at) >= execution.CacheLifetime {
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
	r.revision++
	r.answers, r.merged = nil, nil
	r.listed, r.kept = nil, nil
	r.defined, r.brought = nil, nil
}

// List remembers immutable directory metadata by its content digest. Consumers
// must not mutate the returned map. Eviction/retry forgets this with all other
// answers; the grid may have dropped any referenced blob.
func (r *Remembering) List(ctx context.Context, directory execution.Held) (map[string]execution.Held, error) {
	listing, ok := r.Executor.(execution.Listing)
	if !ok {
		return nil, fmt.Errorf("the grid cannot list generated outputs")
	}
	if !directory.Directory {
		return nil, fmt.Errorf("generated output is not a directory")
	}
	vouched := r.vouchedFor(ctx)
	r.mu.Lock()
	known, kept := r.listed[directory.Digest]
	asked := r.forgotten
	r.mu.Unlock()
	if vouched && kept && r.clock().Sub(known.at) < execution.CacheLifetime {
		return known.files, nil
	}
	files, err := listing.List(ctx, directory)
	if errors.Is(err, execution.ErrNotKept) {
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
		r.listed = map[execution.Digest]listedAt{}
	}
	r.listed[directory.Digest] = listedAt{files: files, at: r.clock()}
	return files, nil
}

// Find implements Finding, asking the grid each time: what it reads is a
// few directories, by their digests.
func (r *Remembering) Find(ctx context.Context, directory execution.Held, paths []string) (map[string]execution.Held, error) {
	finding, ok := r.Executor.(execution.Finding)
	if !ok {
		return nil, fmt.Errorf("the grid cannot find files in a directory it holds")
	}
	if !directory.Directory {
		return nil, fmt.Errorf("what was found in is not a directory")
	}
	found, err := finding.Find(ctx, directory, paths)
	if errors.Is(err, execution.ErrNotKept) {
		r.Forget()
	}
	return found, err
}

// Materialize implements Materializing, asking the grid each time: what
// is written is kept by whoever asked, keyed by what it is.
func (r *Remembering) Materialize(ctx context.Context, directory execution.Held, into string) error {
	materializing, ok := r.Executor.(execution.Materializing)
	if !ok {
		return fmt.Errorf("the grid cannot hand back a directory it holds")
	}
	err := materializing.Materialize(ctx, directory, into)
	if errors.Is(err, execution.ErrNotKept) {
		r.Forget()
	}
	return err
}

// Bring is the bytes of a file the grid holds, brought to where the
// daemon is: what a plugin reads of what an action left. A file no
// larger than what is kept of what an action printed is kept by its
// digest, as an answer is, and not brought again while it is gone by.
// The bytes returned are shared, and never changed.
func (r *Remembering) Bring(ctx context.Context, file execution.Held) ([]byte, error) {
	if file.Digest.Size > printed {
		return r.bring(ctx, file)
	}
	vouched := r.vouchedFor(ctx)
	r.mu.Lock()
	known, kept := r.brought[file.Digest]
	asked := r.forgotten
	r.mu.Unlock()
	if vouched && kept && r.clock().Sub(known.at) < execution.CacheLifetime {
		return known.content, nil
	}
	content, err := r.bring(ctx, file)
	if err != nil || int64(len(content)) != file.Digest.Size {
		return content, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.forgotten != asked {
		return content, nil
	}
	if r.brought == nil {
		r.brought = map[execution.Digest]broughtAt{}
	}
	r.brought[file.Digest] = broughtAt{content: content, at: r.clock()}
	return content, nil
}

// bring is the bytes of a file the grid holds, asked of the grid.
func (r *Remembering) bring(ctx context.Context, file execution.Held) ([]byte, error) {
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
func (r *Remembering) Merge(ctx context.Context, all []execution.Held) (execution.Held, error) {
	merging, can := r.Executor.(execution.Merging)
	if !can {
		return execution.Held{}, execution.ErrCannotMerge
	}
	names := make([]string, len(all))
	for i, each := range all {
		names[i] = fmt.Sprintf("%s-%d-%t", each.Digest.Hash, each.Digest.Size, each.Directory)
	}
	sort.Strings(names)
	key := strings.Join(names, " ")
	vouched := r.vouchedFor(ctx)
	r.mu.Lock()
	known, kept := r.merged[key]
	asked := r.forgotten
	r.mu.Unlock()
	if vouched && kept && r.clock().Sub(known.at) < execution.CacheLifetime {
		return known.held, nil
	}
	held, err := merging.Merge(ctx, all)
	if errors.Is(err, execution.ErrNotKept) {
		r.Forget()
	}
	if err != nil {
		return execution.Held{}, err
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

// Execute implements Executor. An action is looked for by its
// definition first (definitionOf), which is made of what the run already
// knows, and only an action not found so is made ready, which builds its
// root, and looked for by its key.
func (r *Remembering) Execute(ctx context.Context, action execution.Action) (execution.Result, error) {
	return r.ExecuteRecording(ctx, action, nil)
}

// Definition records a staged key and, for a resident success, the answer used.
type Definition struct {
	key    definition
	known  bool
	group  stamp
	answer answerKey
}

// Reuse looks up a previously staged definition under the usual cache rules.
// The caller must first establish that staging would produce the same action.
func (r *Remembering) Reuse(ctx context.Context, d Definition) (execution.Result, bool) {
	return r.ReuseRecording(ctx, &d)
}

// ReuseRecording refreshes the evidence on a request-owned copy.
func (r *Remembering) ReuseRecording(ctx context.Context, d *Definition) (execution.Result, bool) {
	d.group = stamp{}
	if !d.known || !r.Reusable() || !r.vouchedFor(ctx) || ctx.Err() != nil {
		return execution.Result{}, false
	}
	return r.recalled(ctx, d.key, d)
}

// Reusable excludes executors that must validate additional host inputs.
func (r *Remembering) Reusable() bool {
	_, can := r.Executor.(execution.Preparing)
	extra, checks := r.Executor.(interface{ RequiresPreparation() bool })
	return can && !(checks && extra.RequiresPreparation())
}

// ExecuteRecording is Execute with an optional destination for the exact
// definition used by the cache, including any preparation retry.
func (r *Remembering) ExecuteRecording(ctx context.Context, action execution.Action, record *Definition) (execution.Result, error) {
	if record != nil {
		*record = Definition{}
	}
	preparing, can := r.Executor.(execution.Preparing)
	if !can {
		return r.Executor.Execute(ctx, action)
	}
	// A fresh action is answered by the executor, whatever was kept; its
	// answer is kept as any other's is.
	look := r.vouchedFor(ctx) && !action.Fresh
	// Its files are read once, for its definition, and it is made ready
	// as they were read, file for file, so that its key is the key of
	// that definition.
	definer, defined, ready, known := definitionOf(action)
	// What the definer kept is used until the action is answered.
	defer func() {
		if record != nil && known && !action.Fresh {
			record.key, record.known = defined, true
		}
		definer.done()
	}()
	// Some executors key additional inputs during preparation, such
	// as the executable on a trusted host. The definition alone cannot
	// prove those inputs are unchanged.
	if look && known && r.Reusable() {
		if again, kept := r.recalled(ctx, defined, record); kept {
			return again, nil
		}
	}
	// An action a file of which the run wrote once it was made ready is
	// made ready again, and looked for, asked for and kept as that
	// (ErrRewritten): once for each such write at most, since one made
	// ready again as the action it was before is not asked for again.
	var key string
	var answered answerKey
	var result execution.Result
	var asked uint64
	for again := false; ; again = true {
		if again {
			definer.done()
			definer, defined, ready, known = definitionOf(action)
		}
		if known {
			sortAll(ready)
		}
		prepared, err := preparing.Prepare(ctx, ready)
		if known {
			known = sealAll(ready)
		}
		if err != nil {
			return execution.Result{}, err
		}
		before := key
		key = prepared.Key
		answered = answerKey{request: key, options: answerOptions(action)}
		r.mu.Lock()
		remembered, kept := r.answers[answered]
		asked = r.forgotten
		r.mu.Unlock()
		if look && kept && r.clock().Sub(remembered.at) < execution.CacheLifetime {
			if again, there := r.again(ctx, remembered); there {
				if known {
					r.define(defined, answered, asked)
				}
				return again, nil
			}
		}
		// What was made ready to say the key is what is asked for: the
		// action is described once.
		result, err = prepared.Execute(ctx)
		if errors.Is(err, execution.ErrRewritten) && key != before {
			continue
		}
		if errors.Is(err, execution.ErrNotKept) {
			r.Forget()
		}
		if err != nil {
			return result, err
		}
		break
	}
	if result.ExitCode != 0 {
		return result, nil
	}
	keeping := remembered{result: result}
	if len(result.Stdout)+len(result.Stderr) > printed {
		// What it printed is kept by its digest alone, where the grid
		// said one for all of it.
		if len(result.Stderr) > printed || !holds(result.StdoutHeld, result.Stdout) {
			return result, nil
		}
		keeping.result.Stdout, keeping.unprinted = nil, true
	}
	at := r.clock()
	keeping.at = at
	r.mu.Lock()
	defer r.mu.Unlock()
	// Something was found gone while this was asked: the answer is its
	// asker's, and is not kept (forgotten).
	if r.forgotten != asked {
		return result, nil
	}
	if r.answers == nil {
		r.answers = map[answerKey]*remembered{}
	}
	if r.answers[answered] != nil {
		r.revision++
	}
	keeping.since = r.revision
	r.answers[answered] = &keeping
	if known {
		if r.defined == nil {
			r.defined = map[definition]definedAt{}
		}
		r.bind(defined, answered, at)
		if record != nil && !action.Fresh && !keeping.unprinted {
			record.answer = answered
			record.group = stamp{r, r.revision, at}
		}
	}
	return result, nil
}

// The prepared key identifies the request sent to the executor. The
// caller can still require different evidence from that request.
type answerKey struct {
	request string
	options [2]uint64
}

// recalled is the answer kept for the key an action's definition was
// made ready as, where both are still gone by.
func (r *Remembering) recalled(ctx context.Context, defined definition, record *Definition) (execution.Result, bool) {
	now := r.clock()
	r.mu.Lock()
	known, there := r.defined[defined]
	answer, kept := r.answers[known.key]
	revision := r.revision
	r.mu.Unlock()
	if !there || now.Sub(known.at) >= execution.CacheLifetime || !kept || now.Sub(answer.at) >= execution.CacheLifetime {
		return execution.Result{}, false
	}
	if record != nil && !answer.unprinted {
		oldest := known.at
		if answer.at.Before(oldest) {
			oldest = answer.at
		}
		record.group = stamp{r, revision, oldest}
		record.answer = known.key
	}
	return r.again(ctx, answer)
}

// again is an answer kept, given again: with what its action printed
// brought again by its digest where that was not kept with it. One whose
// standard output cannot be brought is not given: its action is asked
// for, as one not kept is.
func (r *Remembering) again(ctx context.Context, answer *remembered) (execution.Result, bool) {
	result := cachedAgain(answer.result)
	if !answer.unprinted {
		return result, true
	}
	stdout, err := r.bring(ctx, execution.Held{Digest: result.StdoutHeld})
	if err != nil || !holds(result.StdoutHeld, stdout) {
		return execution.Result{}, false
	}
	result.Stdout = stdout
	return result, true
}

// holds says whether content is what a digest the grid holds it by
// names: its SHA-256 and its size.
func holds(digest execution.Digest, content []byte) bool {
	if !digest.Valid() || digest.Size != int64(len(content)) {
		return false
	}
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:]) == digest.Hash
}

// define keeps the key an action's definition was made ready as, where
// nothing was let go since the key was looked for (asked).
func (r *Remembering) define(defined definition, key answerKey, asked uint64) {
	at := r.clock()
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.forgotten != asked {
		return
	}
	if r.defined == nil {
		r.defined = map[definition]definedAt{}
	}
	r.bind(defined, key, at)
}

// bind is called under mu. Refreshing the same binding leaves any
// earlier expiry conservative.
func (r *Remembering) bind(defined definition, key answerKey, at time.Time) {
	if old, ok := r.defined[defined]; ok {
		if old.key == key {
			old.at = at
			r.defined[defined] = old
			return
		}
		r.revision++
	}
	r.defined[defined] = definedAt{key: key, at: at, since: r.revision}
}

// cachedAgain is an answer kept from an earlier execution, and of no
// worker's for this one.
func cachedAgain(result execution.Result) execution.Result {
	result.Queued = nil
	result.Cached, result.Started, result.Worked, result.Duration = true, time.Time{}, 0, 0
	return result
}
