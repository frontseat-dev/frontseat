package evaluate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"sync"

	"github.com/frontseat-dev/frontseat/build/engine/plan"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
)

// excerptsKept is how many excerpts of one file of one plugin are kept,
// the most recent first: what a file held before an edit, and what it
// holds after it, and a few more, so that going back and forth reads
// nothing again, and what is kept grows with the files and not with the
// edits.
const excerptsKept = 4

// excerptBatch is the most of the files' content one call is asked of
// (no file larger is excerpted: plan.ExcerptedAtMost): the plugin holds
// the request, what it reads of it and its answer in its memory at once.
const excerptBatch = plan.ExcerptedAtMost

// Excerpts asks an action's plugin what of each file the action is given
// as its excerpt its tool reads (the plugin contract's Excerpt), and
// keeps each answer by the plugin's module, the file's path and the
// content's digest, for as long as it is kept: a file whose content it
// has excerpted is not read again. One waiting action drains a batch per
// plugin at a time. It reads and verifies files concurrently, then dispatches independent
// groups to fresh plugin instances. The plugin has no repository access.
type Excerpts struct {
	Plugins []*pluginhost.Plugin

	mu sync.Mutex
	// kept is what each plugin said of each file, by what it held.
	kept map[excerptOf][]excerpt
	// waiting is each excerpt not yet said, which every action given
	// that file as it holds that waits on.
	waiting map[excerptAsked]*excerptWaited
	// asking is, of each plugin by its module, what is to be asked of it
	// and whether a call is under way.
	asking map[string]*excerptCalls
}

// excerptCalls is what a plugin is to be asked (queued), whether a call
// is under way (busy), and what is closed when one ends (ended).
type excerptCalls struct {
	queued []*excerptWaited
	busy   bool
	ended  chan struct{}
}

// excerptOf is a file of a plugin's excerpts: the plugin's module, by its
// digest, and the file's path.
type excerptOf struct{ module, path string }

// excerpt is what a plugin said of a file that held content of a digest.
type excerpt struct {
	hash    string
	content []byte
}

// excerptAsked is a file of a plugin's excerpts as it holds content of a
// digest.
type excerptAsked struct{ module, path, hash string }

// excerptWaited is an excerpt asked for: its file's size, how the file is
// read, by the action that first waited on it (owner), and, once done is
// closed, what the plugin said of it or why it could not. A file the
// plugin was not asked of (asked) could not be read as its owner reads
// it; a call that was abandoned (abandoned) ended with the context of
// the action that made it: neither is an answer to another action.
type excerptWaited struct {
	of   excerptAsked
	size int64
	// waiters is how many actions wait on it, and taken whether a call
	// has taken it from the queue: one no action waits on any longer is
	// taken from the queue, with what it would read through.
	waiters   int
	taken     bool
	read      func(string) ([]byte, error)
	owner     *excerptOwner
	done      chan struct{}
	content   []byte
	err       error
	asked     bool
	abandoned bool
}

// excerptOwner is one call of Excerpt, by its address alone.
type excerptOwner struct{ _ byte }

var _ plan.Excerpter = (*Excerpts)(nil)

// Excerpt says what of each file an action's tool reads, as its plugin
// says it.
func (e *Excerpts) Excerpt(ctx context.Context, name string, files []plan.Whole, read func(string) ([]byte, error)) ([][]byte, error) {
	plugin := pluginhost.Named(e.Plugins, name)
	if plugin == nil {
		return nil, fmt.Errorf("it is given files as their excerpt, and its plugin %s is not loaded", name)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	out := make([][]byte, len(files))
	var waited []*excerptWaited
	var mine *excerptOwner
	e.mu.Lock()
	for i, file := range files {
		if content, known := e.known(plugin.Digest, file); known {
			out[i] = content
			continue
		}
		if waited == nil {
			waited, mine = make([]*excerptWaited, len(files)), new(excerptOwner)
		}
		waited[i] = e.wait(excerptAsked{plugin.Digest, file.Path, file.Hash}, file.Size, read, mine)
	}
	e.mu.Unlock()
	// However it returns, it waits no longer on what it has not had.
	left := 0
	defer func() {
		if left < len(waited) {
			e.leave(plugin.Digest, waited[left:])
		}
	}()
	var again []int
	for i, each := range waited {
		left = i
		if each == nil {
			continue
		}
		if err := e.until(ctx, plugin, each); err != nil {
			return nil, err
		}
		if each.err != nil && (each.abandoned || each.owner != mine && !each.asked) {
			again = append(again, i)
			continue
		}
		if errors.Is(each.err, pluginhost.ErrUnsupported) {
			return nil, fmt.Errorf("its plugin %s gives it files as their excerpt, and excerpts none: %w", name, each.err)
		}
		if each.err != nil {
			return nil, each.err
		}
		out[i] = each.content
	}
	left = len(waited)
	if len(again) > 0 {
		rest := make([]plan.Whole, len(again))
		for n, i := range again {
			rest[n] = files[i]
		}
		said, err := e.Excerpt(ctx, name, rest, read)
		if err != nil {
			return nil, err
		}
		for n, i := range again {
			out[i] = said[n]
		}
	}
	return out, nil
}

// wait is the wait on an excerpt, queued for its plugin where nothing
// waits on it yet, under the lock.
func (e *Excerpts) wait(asked excerptAsked, size int64, read func(string) ([]byte, error), owner *excerptOwner) *excerptWaited {
	if e.waiting == nil {
		e.waiting, e.asking = map[excerptAsked]*excerptWaited{}, map[string]*excerptCalls{}
	}
	if each := e.waiting[asked]; each != nil {
		each.waiters++
		return each
	}
	each := &excerptWaited{of: asked, size: size, read: read, owner: owner, done: make(chan struct{}), waiters: 1}
	e.waiting[asked] = each
	calls := e.asking[asked.module]
	if calls == nil {
		calls = &excerptCalls{ended: make(chan struct{})}
		e.asking[asked.module] = calls
	}
	calls.queued = append(calls.queued, each)
	return each
}

// leave is an action that waits no longer on what it waited on: what no
// other action waits on and no call has taken leaves the queue. What a
// call has taken is no longer waited on by name (said).
func (e *Excerpts) leave(module string, waited []*excerptWaited) {
	e.mu.Lock()
	defer e.mu.Unlock()
	calls := e.asking[module]
	for _, each := range waited {
		if each == nil {
			continue
		}
		if each.waiters--; each.waiters > 0 || each.taken {
			continue
		}
		delete(e.waiting, each.of)
		calls.queued = slices.DeleteFunc(calls.queued, func(queued *excerptWaited) bool { return queued == each })
	}
}

// until waits until an excerpt is said, making the plugin's next call
// itself wherever none is under way, or until the context ends.
func (e *Excerpts) until(ctx context.Context, plugin *pluginhost.Plugin, each *excerptWaited) error {
	for {
		select {
		case <-each.done:
			return nil
		default:
		}
		e.mu.Lock()
		calls := e.asking[plugin.Digest]
		select {
		case <-each.done:
			e.mu.Unlock()
			return nil
		default:
		}
		if err := ctx.Err(); err != nil {
			e.mu.Unlock()
			return err
		}
		if !calls.busy && len(calls.queued) > 0 {
			calls.busy = true
			batch := calls.take()
			e.mu.Unlock()
			e.said(plugin, batch, e.call(ctx, plugin, batch), ctx.Err() != nil)
			continue
		}
		ended := calls.ended
		e.mu.Unlock()
		select {
		case <-each.done:
			return nil
		case <-ended:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// take takes from what is queued the next call's files, in the order
// they were queued: each path once, and so much content (excerptBatch),
// but always one; under the lock.
func (c *excerptCalls) take() []*excerptWaited {
	var batch, rest []*excerptWaited
	var size int64
	paths := map[string]bool{}
	for _, each := range c.queued {
		if paths[each.of.path] || len(batch) > 0 && size+each.size > excerptBatch {
			rest = append(rest, each)
			continue
		}
		paths[each.of.path] = true
		each.taken = true
		size += each.size
		batch = append(batch, each)
	}
	c.queued = rest
	return batch
}

// call asks the plugin what of each file of a batch its tool reads, each
// read as the action that asked for it reads it; a file that could not
// be read, or that holds otherwise than its action knew it, is said so
// and is not asked of the plugin.
func (e *Excerpts) call(ctx context.Context, plugin *pluginhost.Plugin, batch []*excerptWaited) error {
	files := make([]*pluginv1.File, len(batch))
	read := func(i int) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		file := batch[i]
		content, err := file.read(file.of.path)
		if err == nil {
			sum := sha256.Sum256(content)
			if hex.EncodeToString(sum[:]) != file.of.hash {
				err = fmt.Errorf("%s changed as it was read", file.of.path)
			}
		}
		if err != nil {
			file.err = err
			return nil
		}
		files[i] = &pluginv1.File{Path: file.of.path, Content: content}
		return nil
	}
	var err error
	if len(batch) == 1 {
		err = read(0)
	} else {
		err = each(len(batch), read)
	}
	if err != nil {
		return err
	}
	// Only successful reads go to the plugin, in request order.
	asked := make([]*excerptWaited, 0, len(batch))
	for i, file := range files {
		if file != nil {
			files[len(asked)] = file
			batch[i].asked = true
			asked = append(asked, batch[i])
		}
	}
	files = files[:len(asked)]
	if len(asked) == 0 {
		return nil
	}
	return excerptBatches(ctx, files, func(start, end int) error {
		return excerptFiles(ctx, plugin, files[start:end], asked[start:end])
	})
}

// Amortize instance setup for small files. Large files stay whole.
// Each worker writes a disjoint range. Join before publishing any result,
// preserving the first error in input order regardless of completion order.
func excerptBatches(ctx context.Context, files []*pluginv1.File, call func(start, end int) error) error {
	const target = 1 << 20
	var ends []int
	size := 0
	for i, file := range files {
		n := len(file.Content)
		if size > 0 && size+n > target {
			ends = append(ends, i)
			size = 0
		}
		size += n
	}
	if len(ends) == 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		return call(0, len(files))
	}
	ends = append(ends, len(files))
	return each(len(ends), func(i int) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		start := 0
		if i > 0 {
			start = ends[i-1]
		}
		return call(start, ends[i])
	})
}

func excerptFiles(ctx context.Context, plugin *pluginhost.Plugin, files []*pluginv1.File, asked []*excerptWaited) error {
	request := &pluginv1.ExcerptRequest{Files: files}
	response := &pluginv1.ExcerptResponse{}
	if _, _, err := plugin.CallWritten(ctx, nil, "Excerpt", request, response); err != nil {
		return err
	}
	if err := pluginhost.CheckExcerpt(plugin.Description.GetName(), request, response); err != nil {
		return err
	}
	for n, each := range asked {
		each.content = response.GetFiles()[n].GetContent()
	}
	return nil
}

// said keeps what the plugin said of a batch, or that it failed, ends
// the wait on each file of it and the call: a file that failed is asked
// again by the next action given it.
func (e *Excerpts) said(plugin *pluginhost.Plugin, batch []*excerptWaited, failed error, abandoned bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, each := range batch {
		delete(e.waiting, each.of)
		if each.err == nil && failed != nil {
			each.err, each.abandoned = failed, abandoned
		}
		if each.err == nil {
			e.keep(plugin.Digest, each.of.path, each.of.hash, each.content)
		}
		close(each.done)
	}
	calls := e.asking[plugin.Digest]
	calls.busy = false
	close(calls.ended)
	calls.ended = make(chan struct{})
}

// known is what was kept of a file as it holds what it holds, under the
// lock; it is then the most recent.
func (e *Excerpts) known(module string, file plan.Whole) ([]byte, bool) {
	of := excerptOf{module, file.Path}
	kept := e.kept[of]
	for i, each := range kept {
		if each.hash == file.Hash {
			copy(kept[1:i+1], kept[:i])
			kept[0] = each
			return each.content, true
		}
	}
	return nil, false
}

// keep keeps what a plugin said of a file, the most recent first, under
// the lock.
func (e *Excerpts) keep(module, path, hash string, content []byte) {
	if e.kept == nil {
		e.kept = map[excerptOf][]excerpt{}
	}
	of := excerptOf{module, path}
	kept := e.kept[of]
	for _, each := range kept {
		if each.hash == hash {
			return
		}
	}
	kept = append([]excerpt{{hash: hash, content: content}}, kept...)
	if len(kept) > excerptsKept {
		kept[excerptsKept] = excerpt{}
		kept = kept[:excerptsKept]
	}
	e.kept[of] = kept
}
