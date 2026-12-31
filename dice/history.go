package dice

import (
	"container/list"
	"sync"
	"weak"
)

// Only compatible forks share late results. The engine lock serializes
// changes to live versions.
type history[K comparable, V any] struct {
	mu    sync.RWMutex
	byKey map[K]*list.List
	live  list.List // version order
}

// One publication source per compatible version. A reader can reuse a
// publication only where all its premises and its own force history agree.
type publication[K comparable, V any] struct {
	live                   *list.Element
	index                  *history[K, V]
	position, forkRevision uint64
	graph                  weak.Pointer[Graph[K, V]]
	keys                   []publishedKey[K]
	// An unrequested placement has a removal handle. A nil handle
	// means the entry has moved to keys in dependency order.
	placements map[K]*list.Element
}

func (g *Graph[K, V]) register(h *history[K, V], position uint64) *publication[K, V] {
	p := &publication[K, V]{graph: weak.Make(g), index: h, position: position}
	p.live = h.live.PushBack(p)
	return p
}

// Called under the engine lock, which serializes forks and closes.
func (g *Graph[K, V]) track() *publication[K, V] {
	if g.late != nil {
		return g.late
	}
	return g.register(new(history[K, V]), 0)
}

type heldInput struct {
	changed uint64
	owners  int
}

// Assertions are compared by key equality even when the commit context or
// input identity differs. Keep their live owners separate from publication
// sources so a matching assertion never grants access to late computations.
// The engine lock protects the chain and its observations.
type inputHistory[K comparable, V any] struct {
	live   list.List
	inputs map[K]map[*V]heldInput
}

type inputVersion[K comparable, V any] struct {
	index  *inputHistory[K, V]
	live   *list.Element
	inputs map[K]inputChange[V]
}

type inputChange[V any] struct {
	before        *V
	assertedAfter bool
}

func (h *inputHistory[K, V]) open() *inputVersion[K, V] {
	v := &inputVersion[K, V]{index: h}
	v.live = h.live.PushBack(v)
	return v
}

// Each version records the inputs replaced on the way to its successor.
// A nil observation marks the introduction of an input so closing a later
// reader cannot transfer that input to a version that never held it.
func (p *inputVersion[K, V]) rememberInput(read edge[K, V], assertedAfter bool) {
	if p.inputs == nil {
		p.inputs = make(map[K]inputChange[V])
	}
	p.inputs[read.key] = inputChange[V]{read.asserted, assertedAfter}
	h := p.index
	if h.inputs == nil {
		h.inputs = make(map[K]map[*V]heldInput)
	}
	if read.asserted == nil {
		return
	}
	values := h.inputs[read.key]
	if values == nil {
		values = make(map[*V]heldInput)
		h.inputs[read.key] = values
	}
	held := values[read.asserted]
	held.changed = read.changed
	held.owners++
	values[read.asserted] = held
}

func (h *inputHistory[K, V]) releaseInput(k K, value *V) {
	if value == nil {
		return
	}
	values := h.inputs[k]
	held := values[value]
	held.owners--
	if held.owners > 0 {
		values[value] = held
		return
	}
	delete(values, value)
	if len(values) == 0 {
		delete(h.inputs, k)
	}
}

// Compose adjacent changes. The earlier observation wins for shared keys.
// Merge the smaller map into the larger so closing in reverse order never
// walks the entire accumulated change set at every step.
func (p *inputVersion[K, V]) releaseInputs() {
	// Only the live head can fork again. Once it closes, remaining
	// readers use their own graphs and the late publication index.
	h := p.index
	defer h.live.Remove(p.live)
	if h.inputs == nil {
		return
	}
	if p.live == h.live.Back() {
		h.inputs = nil
		for e := h.live.Front(); e != nil; e = e.Next() {
			e.Value.(*inputVersion[K, V]).inputs = nil
		}
		return
	}
	later := p.inputs
	p.inputs = nil
	prev := p.live.Prev()
	if prev == nil {
		for k, v := range later {
			h.releaseInput(k, v.before)
		}
		return
	}
	before := prev.Value.(*inputVersion[K, V])
	merged, smaller := before.inputs, later
	reversed := len(merged) < len(smaller)
	if reversed {
		merged, smaller = smaller, merged
	}
	for k, second := range smaller {
		first, found := merged[k]
		if !found {
			merged[k] = second
			continue
		}
		if reversed {
			first, second = second, first
		}
		h.releaseInput(k, second.before)
		// A temporary introduction needs no marker when neither
		// remaining endpoint holds an assertion for this key.
		if first.before == nil && !second.assertedAfter {
			delete(merged, k)
		} else {
			merged[k] = inputChange[V]{first.before, second.assertedAfter}
		}
	}
	before.inputs = merged
}

// Keep a removal handle for each publication so closing a version never
// scans the other versions of a popular key.
type publishedKey[K comparable] struct {
	key   K
	entry *list.Element
}

// Each live version publishes a key at most once, under its graph lock.
func (p *publication[K, V]) record(k K, from *publishedKey[K]) {
	h := p.index
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.byKey == nil {
		h.byKey = make(map[K]*list.List)
	}
	sources := h.byKey[k]
	if sources == nil {
		sources = list.New()
		h.byKey[k] = sources
	}
	// Keep newest first, even when an earlier computation finishes later.
	var entry *list.Element
	// Placement runs under the engine lock. Its destination is either
	// an endpoint or immediately adjacent to the departing publisher.
	switch {
	case from != nil && p.live == h.live.Front():
		entry = sources.PushBack(p)
	case from != nil && p.live == h.live.Back():
		entry = sources.PushFront(p)
	case from != nil && p.position > from.entry.Value.(*publication[K, V]).position:
		entry = sources.InsertBefore(p, from.entry)
	case from != nil:
		entry = sources.InsertAfter(p, from.entry)
	case sources.Back() == nil || sources.Back().Value.(*publication[K, V]).position > p.position:
		entry = sources.PushBack(p)
	default:
		entry = sources.InsertBefore(p, p.nearest(sources))
	}
	if from != nil {
		if p.placements == nil {
			p.placements = make(map[K]*list.Element)
		}
		p.placements[k] = entry
		return
	}
	p.keys = append(p.keys, publishedKey[K]{k, entry})
}

func (p *publication[K, V]) nearest(sources *list.List) *list.Element {
	for e := sources.Front(); e != nil; e = e.Next() {
		if e.Value.(*publication[K, V]).position <= p.position {
			return e
		}
	}
	return nil
}

// A result may flow in either direction. The earlier version's fork
// bounds the revisions that both versions inherited.
type candidate[K comparable, V any] struct {
	source        *publication[K, V]
	fork, epsilon uint64
}

// Capture the reader's token here and check it under the source lock
// in read. The later publisher calls record under the index lock after
// the earlier fork sets forkRevision. Lookup reads only that earlier revision.
// Never acquire a graph lock while holding the index lock.
func (g *Graph[K, V]) candidates(k K) [2]candidate[K, V] {
	var out [2]candidate[K, V]
	g.publish.Lock()
	p := g.late
	var epsilon uint64
	if p != nil {
		epsilon = g.core.epsilon(k, g.core.tip())
	}
	g.publish.Unlock()
	if p == nil {
		return out
	}
	h := p.index
	h.mu.RLock()
	defer h.mu.RUnlock()
	sources := h.byKey[k]
	if sources == nil {
		return out
	}
	// Sources are newest first. Keep the closest later publication
	// and stop at the first earlier one.
	for e := sources.Front(); e != nil; e = e.Next() {
		source := e.Value.(*publication[K, V])
		if source.position < p.position {
			out[0] = candidate[K, V]{source, source.forkRevision, epsilon}
			break
		}
		if source.position > p.position {
			out[1] = candidate[K, V]{source, p.forkRevision, epsilon}
		}
	}
	return out
}

// A closed head may reuse its graph for an unrelated transaction.
// Check the publication identity before touching any graph state.
func (c candidate[K, V]) read(k K) (result[K, V], bool) {
	if next := c.source.graph.Value(); next != nil {
		next.publish.Lock()
		defer next.publish.Unlock()
		if next.late == c.source && next.core.epsilon(k, next.core.tip()) == c.epsilon {
			return next.resident(k)
		}
	}
	return result[K, V]{}, false
}

// The last view has drained all workers of this graph.
func (p *publication[K, V]) forget() {
	h := p.index
	h.live.Remove(p.live)
	p.live = nil
	h.mu.Lock()
	defer h.mu.Unlock()
	remove := func(k K, entry *list.Element) {
		sources := h.byKey[k]
		sources.Remove(entry)
		if sources.Len() == 0 {
			delete(h.byKey, k)
		}
	}
	for _, k := range p.keys {
		remove(k.key, k.entry)
	}
	for k, entry := range p.placements {
		if entry != nil {
			remove(k, entry)
		}
	}
	p.keys = nil
	p.placements = nil
}

// A computed value can be shared up to the fork or through a verified
// import from this exact publication. Supplied inputs must be identical.
// Historical placement has no worker and may only read resident premises.
// Keep speculative edges private until every premise holds.
func (c candidate[K, V]) validate(g *Graph[K, V], edges, deps []edge[K, V], reads *reads[K, V]) ([]edge[K, V], bool, error) {
	for _, dep := range deps {
		var v *result[K, V]
		if reads != nil {
			reads.activity.edge(dep.key)
		}
		if dep.asserted != nil || reads == nil {
			local, ok := g.published(dep.key)
			if !ok || local.asserted != dep.asserted {
				return nil, false, nil
			}
			v = &local
		} else {
			var err error
			v, err = reads.worker.get(dep.key)
			if err != nil {
				return nil, false, err
			}
		}
		if dep.asserted == nil && v.from.Value() != c.source {
			source := c.source.graph.Value()
			if source == nil || v.changed != dep.changed || !source.inherited(dep.key, c.fork, c.source) || !g.inherited(dep.key, c.fork, nil) {
				return nil, false, nil
			}
		}
		edges = append(edges, v.edge(dep.key))
	}
	return edges, true, nil
}

// Reading a placed value belongs to this snapshot even if the fork that
// received it has already closed. The ordinary hit path takes no lock.
func (g *Graph[K, V]) requestPlaced(k K, n *node[K, V]) {
	if n.placement == (weak.Pointer[history[K, V]]{}) {
		return
	}
	g.publish.Lock()
	defer g.publish.Unlock()
	if p := g.late; p != nil && n.placement.Value() == p.index {
		p.requestPlacement(g, k, &n.result)
	}
}

// Called with the publication lock held. Only the first request visits the
// premises. Record inherited placements in dependency order so close can
// validate the chain using the same checks as any other publication.
func (p *publication[K, V]) requestPlacement(g *Graph[K, V], k K, v *result[K, V]) {
	entry, local := p.placements[k]
	if local && entry == nil {
		return
	}
	if p.placements == nil {
		p.placements = make(map[K]*list.Element)
	}
	p.placements[k] = nil
	for _, dep := range v.deps {
		if dep.asserted != nil {
			continue
		}
		if child := g.node(dep.key); child != nil && child.placement == v.placement && g.current(dep.key, child) {
			p.requestPlacement(g, dep.key, &child.result)
		}
	}
	if local {
		p.keys = append(p.keys, publishedKey[K]{k, entry})
	} else {
		p.record(k, nil)
	}
}

// Prefer the far end so intermediate readers can import results on demand.
// If that version cannot accept the full dependency chain, try the adjacent
// reader too. Never walk intervening versions or relay unused placements.
func (p *publication[K, V]) placeToward(end, adjacent *list.Element) {
	if adjacent == nil || len(p.keys) == 0 {
		return
	}
	if !p.place(end) && adjacent != end {
		p.place(adjacent)
	}
}

// Report whether every requested result was placed. Close holds the engine
// lock. Never wait for work in another transaction or invoke a key (including
// equality) under that lock.
func (p *publication[K, V]) place(end *list.Element) bool {
	dst := end.Value.(*publication[K, V])
	g := dst.graph.Value()
	if g == nil {
		return false
	}
	select {
	case g.gate <- struct{}{}:
		defer g.leave()
	default:
		return false
	}
	c := candidate[K, V]{source: p, fork: p.forkRevision}
	if dst.position < p.position {
		c.fork = dst.forkRevision
	}
	complete := true
	// Publication order is dependency first. Never overwrite a branch's
	// own value, closed candidate or paged slot.
	for i := range p.keys {
		published := &p.keys[i]
		k := published.key
		if g.node(k) != nil {
			complete = false
			continue
		}
		c.epsilon = g.core.epsilon(k, g.core.tip())
		v, ok := c.read(k)
		if !ok {
			complete = false
			continue
		}
		edges, supported, _ := c.validate(g, nil, v.deps, nil)
		if !supported {
			complete = false
			continue
		}
		g.publish.Lock()
		g.ownIndex()
		g.revision++
		g.ensureNode(k)
		g.install(k, &result[K, V]{value: v.value, deps: edges, joins: v.joins, changed: g.revision, from: weak.Make(p), placement: weak.Make(p.index)}, published)
		g.publish.Unlock()
	}
	return complete
}
