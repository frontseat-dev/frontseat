package dice

import (
	"iter"
	"maps"
	"slices"
)

// The graph owns a single current branch. A live transaction keeps its
// branch when the next writer takes a copy. Retained reads already index
// every consumer, including candidates that are no longer attached.
func newResidentCore[K comparable]() *coreState[K] {
	root := newCoreBranch[K](1)
	root.rdeps, root.closed = nil, nil
	return &coreState[K]{resident: true, branches: []*coreBranch[K]{root}}
}

// A reader sees the branch at the tip of its lineage. Its ancestors are
// frozen at their fork points. Neither sibling needs the other's lock.
func (s *coreState[K]) tip() coreVersion { return s.head(len(s.branches) - 1) }

// Bound the number of lookups even when readers overlap indefinitely.
const maxResidentDepth = 8

func (s *coreState[K]) forkResident() *coreState[K] {
	if len(s.branches) > maxResidentDepth {
		return &coreState[K]{resident: true, branches: s.compactResident(), unobserved: s.unobserved}
	}
	next := newResidentCore[K]()
	child := next.branches[0]
	child.parent = s.tip()
	next.branches = append(s.branches[:len(s.branches):len(s.branches)], child)
	next.unobserved = s.unobserved
	return next
}

func (b *coreBranch[K]) entries() int {
	return len(b.claims) + len(b.assertions) + len(b.dirties) + len(b.retired)
}

// Each resident branch exposes only its head. Open claims stay open,
// closed claims stay closed, and single-entry histories stay visible
// at any sequence at least as high as every head. Keep the immutable
// records and apply each child's removals before its replacements.
func (s *coreState[K]) compactResident() []*coreBranch[K] {
	// Merge at least two levels to make room. Normally include an
	// older layer only when the newer edits already cover its cost.
	pair := len(s.branches) - 2
	older, newer := s.branches[pair].entries(), s.branches[pair+1].entries()
	start, size := pair, older+newer
	for start > 0 && s.branches[start-1].entries() <= size {
		start--
		size += s.branches[start].entries()
	}
	// If the mandatory pair would repeatedly copy a larger older
	// layer, reserve room for two small edits to merge independently.
	// Bound that extra copy to twice the size of the mandatory pair.
	if start == pair && start > 0 && older > newer && s.branches[start-1].entries() <= 2*size {
		start--
	}
	base := *s.branches[start]
	base.claims = maps.Clone(base.claims)
	base.assertions = maps.Clone(base.assertions)
	base.dirties = maps.Clone(base.dirties)
	base.retired = maps.Clone(base.retired)
	for _, br := range s.branches[start+1:] {
		base.head = max(base.head, br.head)
		for k := range br.retired {
			s.removeBinding(&base, k)
		}
		maps.Copy(base.claims, br.claims)
		maps.Copy(base.assertions, br.assertions)
		maps.Copy(base.dirties, br.dirties)
	}
	return append(s.branches[:start:start], &base)
}

// A tombstone is needed only to hide inherited state. Keeping one for
// a local transient would retain its key after the last reader closes.
func (s *coreState[K]) inheritedKey(k K, parent coreVersion) bool {
	if parent.seq == 0 {
		return false
	}
	c, _ := s.nearest(k, parent)
	return c != nil || s.historyAt(k, parent, false) != 0 || s.epsilon(k, parent) != 0
}

func (s *coreState[K]) removeResident(k K) {
	s.removeBinding(s.branches[s.tip().branch], k)
}

// A retained ancestor must not supply a previous binding.
func (s *coreState[K]) removeBinding(br *coreBranch[K], k K) {
	if s.inheritedKey(k, br.parent) {
		if br.retired == nil {
			br.retired = make(map[K]bool)
		}
		br.retired[k] = true
	}
	delete(br.claims, k)
	delete(br.dirties, k)
	delete(br.assertions, k)
}

// An expired transient may still separate two live publishers.
func (s *coreState[K]) expireResident(k K, live bool) {
	head := s.tip()
	var token uint64
	if live {
		token = s.epsilon(k, head)
	}
	s.removeResident(k)
	if s.branches[head.branch].retired[k] {
		s.unobserved = true
	}
	if token != 0 {
		s.unobserved = true
		s.branches[head.branch].dirties[k] = []coreEntry{{head.seq, token}}
	}
}

// Rebase a single readable version, including closed candidates. The
// original certificate is immutable and still refers to the same premises.
func (s *coreState[K]) rebaseKey(next *coreState[K], k K) {
	head := s.tip()
	root := next.branches[0]
	if rev := s.historyAt(k, head, false); rev != 0 {
		root.assertions[k] = []coreEntry{{root.head, rev}}
		return
	}
	if claim, owner := s.nearest(k, head); claim != nil {
		window := coreWindow{from: root.head}
		if !claim.window.contains(owner.seq) {
			window.until = root.head
		}
		next.setClaim(k, 0, &coreClaim[K]{claim.cert, window})
	}
	if token := s.epsilon(k, head); token != 0 {
		root.dirties[k] = []coreEntry{{root.head, token}}
	}
}

func (g *Graph[K, V]) retainResident(live iter.Seq2[K, *node[K, V]]) {
	s := newResidentCore[K]()
	for k := range live {
		g.core.rebaseKey(s, k)
	}
	g.core = s
}

func (g *Graph[K, V]) current(k K, n *node[K, V]) bool {
	return n != nil && g.core.validAt(k, g.core.tip()) == n.changed
}

func (r *worker[K, V]) currentPage(k K, n *node[K, V]) bool {
	g := r.graph
	g.publish.Lock()
	defer g.publish.Unlock()
	return g.current(k, n)
}

func (r *worker[K, V]) canValidate(k K) bool {
	g := r.graph
	if r.lookup != nil {
		// Independent requests can publish while the worker is running.
		g.publish.Lock()
		defer g.publish.Unlock()
	}
	return g.core.candidateAt(k, g.core.tip()) != nil
}

func (g *Graph[K, V]) invalidate(keys []K, supplied map[K]*result[K, V]) {
	if len(keys) == 0 {
		return
	}
	g.ownIndex()
	changes := make([]coreChange[K], 0, len(keys))
	seen := make(map[K]bool)
	for _, k := range keys {
		if seen[k] {
			continue
		}
		seen[k] = true
		v := supplied[k]
		if v == nil && g.node(k) == nil {
			if g.late == nil {
				continue
			}
			g.core.unobserved = true
		}
		// A force can close a supplied node before its first reread.
		// Only the core knows which role is still active.
		wasAsserted := g.core.historyAt(k, g.core.tip(), false) != 0
		if (v != nil) != wasAsserted {
			g.core.removeResident(k)
		}
		change := coreChange[K]{key: k}
		if v != nil {
			change.revision = v.changed
		}
		changes = append(changes, change)
	}
	if len(changes) == 0 {
		return
	}
	g.core.commitWith(g.core.tip().branch, changes, g.visitConsumers)
}

// A previously closed candidate still needs to know about later edits
// to its other reads. Only attached consumers propagate invalidation.
func (g *Graph[K, V]) visitConsumers(k K, enqueue func(K)) {
	n := g.node(k)
	if n == nil {
		return
	}
	for user, index := range n.users {
		u := g.writable(user)
		if u.last == 0 {
			u.first, u.last = index, index+1
		} else {
			u.first = min(u.first, index)
			u.last = max(u.last, index+1)
		}
		enqueue(user)
	}
}

// A certificate may outlive its original claim. They can share storage
// because neither points back to the value, worker or snapshot. Keep the
// common single premise inline without adding space to every leaf.
type residentRecord[K comparable] struct {
	claim coreClaim[K]
	cert  coreCert[K]
}

func newResidentClaim[K comparable](n int) *coreClaim[K] {
	var record *residentRecord[K]
	if n == 1 {
		one := new(struct {
			residentRecord[K]
			premise [1]corePremise[K]
		})
		record = &one.residentRecord
		record.cert.deps = one.premise[:]
	} else {
		record = new(residentRecord[K])
		record.cert.deps = make([]corePremise[K], n)
	}
	record.claim.cert = &record.cert
	return &record.claim
}

// Each resident snapshot owns exactly one readable version. A worker
// has already verified the unchanged part of an existing certificate.
// Its new window starts at this head, with no historical search needed.
func (g *Graph[K, V]) certify(k K, v *result[K, V], validated bool) {
	if v.asserted != nil {
		return
	}
	s := g.core
	head := s.tip()
	var claim *coreClaim[K]
	if validated {
		c := s.candidateAt(k, head)
		if c == nil || c.revision != v.changed {
			panic("dice: missing validated certificate")
		}
		claim = &coreClaim[K]{cert: c}
	} else {
		claim = newResidentClaim[K](len(v.deps))
		c := claim.cert
		c.key, c.revision, c.epsilon = k, v.changed, s.epsilon(k, head)
		for i, d := range v.deps {
			if s.validAt(d.key, head) != d.changed {
				panic("dice: published result has unsupported premises")
			}
			c.deps[i] = corePremise[K]{d.key, d.changed}
		}
	}
	claim.window.from = head.seq
	s.installClaim(head.branch, claim)
}

// An explicit force before a key exists separates live snapshots. Once
// the head is idle there is no older publisher it could consult again.
func (g *Graph[K, V]) dropUnobserved() {
	if g.late != nil || !g.core.unobserved {
		return
	}
	g.ownIndex()
	if g.core.tip().branch != 0 {
		// An expired key may still be pinned by a frozen ancestor.
		// Rebase once at idle, keeping only keys with a value.
		g.retainResident(g.allNodes())
		return
	}
	for k := range g.core.branches[0].dirties {
		if g.node(k) == nil {
			g.core.removeResident(k)
		}
	}
	g.core.unobserved = false
}

// Match the untracked input (epsilon) and compare
// ordered premises, including revisions, without calling user equality.
func (r *worker[K, V]) adoptCertificate(k K, n *node[K, V], v *result[K, V]) bool {
	if v.transient || n.transient || n.asserted != nil || !slices.Equal(n.joins, v.joins) {
		return false
	}
	g := r.graph
	if r.lookup != nil {
		g.publish.Lock()
		defer g.publish.Unlock()
	}
	head := g.core.tip()
	claim, _ := g.core.nearest(k, head)
	if claim == nil || claim.cert.epsilon != g.core.epsilon(k, head) {
		return false
	}
	c := claim.cert
	if c.revision != n.changed || len(c.deps) != len(v.deps) {
		return false
	}
	for i, d := range v.deps {
		if c.deps[i] != (corePremise[K]{d.key, d.changed}) {
			return false
		}
	}
	// Resolve before any consumer records the edge, even in atomic batches.
	v.changed = n.changed
	if !n.paged {
		v.value = n.value
	}
	return true
}
