package dice

import (
	"fmt"
	"math/bits"
	"slices"
)

// Topology is an immutable set of declared dependencies. Unlike reads
// discovered during Evaluate, these edges are known before work starts.
// Positions belong to this topology. All returned edge slices are read-only.
type Topology[K comparable] struct {
	positions    map[K]int
	needs, users [][]int
	order        []int
}

// MissingProducer identifies the declaration that needs an unknown key.
type MissingProducer[K comparable] struct {
	Position           int
	Consumer, Producer K
}

func (e *MissingProducer[K]) Error() string {
	return fmt.Sprintf("%v needs missing producer %v", e.Consumer, e.Producer)
}

// DependencyCycle lists the positions in a cycle, repeating its start at the end.
type DependencyCycle []int

func (cycle DependencyCycle) Error() string {
	return fmt.Sprintf("%v at positions %v", ErrCycle, []int(cycle))
}
func (cycle DependencyCycle) Unwrap() error { return ErrCycle }

// Index declarations in reverse so roots take precedence over later
// copies of their prerequisites.
func indexDeclarations[K comparable](n int, declaration func(int) (K, []K)) (map[K]int, int) {
	positions := make(map[K]int, n)
	total := 0
	for i := n - 1; i >= 0; i-- {
		key, deps := declaration(i)
		positions[key] = i
		total += len(deps)
	}
	return positions, total
}

// SelectDeclarations resolves only the requested closure. Evaluation roots
// may be supplied ahead of a larger, only partially resolved universe.
func SelectDeclarations[K comparable](n int, declaration func(int) (K, []K), roots []K) ([]int, error) {
	if len(roots) == 0 {
		return nil, nil
	}
	positions, _ := indexDeclarations(n, declaration)
	indices := make([]int, len(roots))
	for i, key := range roots {
		pos, ok := positions[key]
		if !ok {
			return nil, fmt.Errorf("unknown root %v", key)
		}
		indices[i] = pos
	}
	return visit(n, indices, func(i int, add func(int) error) error {
		key, deps := declaration(i)
		for _, dep := range deps {
			pos, ok := positions[dep]
			if !ok {
				return &MissingProducer[K]{i, key, dep}
			}
			if err := add(pos); err != nil {
				return err
			}
		}
		return nil
	})
}

// Compile resolves the declarations twice, first to index labels and
// then to connect edges. A missing producer makes the graph incomplete.
// Earlier declarations take precedence over repeated prerequisites.
func Compile[K comparable](n int, declaration func(int) (K, []K)) (*Topology[K], error) {
	positions, total := indexDeclarations(n, declaration)
	g := &Topology[K]{positions: positions, needs: make([][]int, n), users: make([][]int, n)}
	// Keep both directions in contiguous storage, including for large
	// fan-outs. Preserve declaration order for joins and diagnostics.
	edges := make([]int, 2*total)
	counts := make([]int, n)
	for i := range n {
		consumer, deps := declaration(i)
		g.needs[i], edges = edges[:len(deps):len(deps)], edges[len(deps):]
		for j, key := range deps {
			from, ok := g.positions[key]
			if !ok {
				return nil, &MissingProducer[K]{i, consumer, key}
			}
			g.needs[i][j] = from
			counts[from]++
		}
	}
	for i, count := range counts {
		g.users[i], edges = edges[:0:count], edges[count:]
	}
	for i, deps := range g.needs {
		for _, from := range deps {
			g.users[from] = append(g.users[from], i)
		}
	}
	// Validate while computing the order. No caller, including the
	// scheduler, can receive a graph with a cyclic prerequisite.
	roots := counts // Reuse the fan-out counts after building the reverse edges.
	for i := range roots {
		roots[i] = i
	}
	order, err := visit(n, roots, g.dependencies)
	if err != nil {
		return nil, err
	}
	g.order = order
	return g, nil
}

func (g *Topology[K]) Position(key K) (int, bool) { i, ok := g.positions[key]; return i, ok }
func (g *Topology[K]) Needs(i int) []int          { return g.needs[i] }
func (g *Topology[K]) Users(i int) []int          { return g.users[i] }

// Order returns the read-only dependency order of a checked acyclic graph.
func (g *Topology[K]) Order() []int { return g.order }

// Select returns the requested roots and their prerequisites in dependency
// order. The first root reaching a shared prerequisite fixes its position.
func (g *Topology[K]) Select(roots []int) []int {
	order, _ := visit(len(g.needs), roots, g.dependencies) // Compile already proved the graph acyclic.
	return order
}

func (g *Topology[K]) dependencies(i int, add func(int) error) error {
	for _, dep := range g.needs[i] {
		if err := add(dep); err != nil {
			return err
		}
	}
	return nil
}

func visit(n int, roots []int, dependencies func(int, func(int) error) error) ([]int, error) {
	const (
		active = 1
		done   = 2
	)
	state := make([]byte, n)
	order := make([]int, 0, len(roots))
	var stack []int
	var visit func(int) error
	visit = func(i int) error {
		switch state[i] {
		case done:
			return nil
		case active:
			start := slices.Index(stack, i)
			return append(DependencyCycle(stack[start:]), i)
		}
		state[i] = active
		stack = append(stack, i)
		if err := dependencies(i, visit); err != nil {
			return err
		}
		stack = stack[:len(stack)-1]
		state[i] = done
		order = append(order, i)
		return nil
	}
	for _, i := range roots {
		if err := visit(i); err != nil {
			return nil, err
		}
	}
	return order, nil
}

// DependenciesMatch stops at the first dependency without a verified value.
func (g *Topology[K]) DependenciesMatch(i int, verified func(int) bool) bool {
	for _, j := range g.needs[i] {
		if !verified(j) {
			return false
		}
	}
	return true
}

// Closed visits a node only after all its prerequisites have been accepted.
// Each validation owns its decisions, even when the topology is shared.
func (g *Topology[K]) Closed(accept func(int) bool) []int {
	return g.Retain(accept).Order()
}

// Closure keeps a dependency-closed selection and its original answer
// positions. Its order is read-only and shared by concurrent validations.
type Closure[K comparable] struct {
	graph     *Topology[K]
	order     []int
	positions []int // one-based so zero identifies a nonmember
}

// Retain admits a node only after admitting every prerequisite.
func (g *Topology[K]) Retain(accept func(int) bool) Closure[K] {
	c := Closure[K]{graph: g, positions: make([]int, len(g.needs))}
	for _, i := range g.Order() {
		if g.DependenciesMatch(i, func(j int) bool { return c.positions[j] != 0 }) && accept(i) {
			c.order = append(c.order, i)
			c.positions[i] = len(c.order)
		}
	}
	return c
}

// Order returns retained graph positions in dependency order.
func (c Closure[K]) Order() []int { return c.order }

// Index returns a graph position's index in Order, or -1 for a nonmember.
func (c Closure[K]) Index(i int) int {
	if i < 0 || i >= len(c.positions) {
		return -1
	}
	return c.positions[i] - 1
}

type exclusions []uint64

func (e exclusions) contains(pos int) bool {
	return e != nil && e[pos/64]&(1<<(pos%64)) != 0
}

func (c Closure[K]) exclude(direct map[int]bool) (exclusions, int) {
	var removed exclusions
	count := 0
	c.graph.VisitAffected(direct, func(i int) bool {
		pos := c.Index(i)
		if pos < 0 {
			return false
		}
		if removed == nil {
			removed = make([]uint64, (len(c.order)+63)/64)
		}
		mask := uint64(1) << (pos % 64)
		if removed[pos/64]&mask != 0 {
			return false
		}
		removed[pos/64] |= mask
		count++
		return true
	})
	return removed, count
}

// Unaffected returns the remaining dependency order after excluding direct
// changes and their consumers. The boolean says whether every required
// graph position remains. An edit outside the closure cannot reach a member.
func (c Closure[K]) Unaffected(direct map[int]bool, required []int) ([]int, bool) {
	if len(c.order) == 0 {
		return nil, len(required) == 0
	}
	removed, count := c.exclude(direct)
	present := func() bool {
		for _, i := range required {
			pos := c.Index(i)
			if pos < 0 || removed.contains(pos) {
				return false
			}
		}
		return true
	}

	if count == 0 {
		return c.order, present()
	}
	if count == len(c.order) {
		return nil, len(required) == 0
	}
	order := make([]int, 0, len(c.order)-count)
	// Copy contiguous stretches between set bits in dependency order.
	start := 0
	for i, word := range removed {
		for word != 0 {
			pos := i*64 + bits.TrailingZeros64(word)
			order = append(order, c.order[start:pos]...)
			start = pos + 1
			word &= word - 1
		}
	}
	order = append(order, c.order[start:]...)
	return order, present()
}

// AffectedRoots returns affected positions among the first roots declarations,
// in declaration order. Follow edges through both prerequisites and roots,
// keeping direct readers intact for subsequent output comparisons.
func (g *Topology[K]) AffectedRoots(direct map[int]bool, roots int) []int {
	if roots == 0 || len(direct) == 0 {
		return nil
	}
	seen := make(map[int]bool, len(direct))
	var affected []int
	g.VisitAffected(direct, func(i int) bool {
		if seen[i] {
			return false
		}
		seen[i] = true
		if i < roots {
			affected = append(affected, i)
		}
		return true
	})
	slices.Sort(affected)
	return affected
}

// VisitAffected propagates true entries through reverse edges. The caller marks
// each node in its own index and returns true only for a newly marked
// node. Rejecting a node stops propagation along that path.
func (g *Topology[K]) VisitAffected(direct map[int]bool, mark func(int) bool) {
	var pending []int
	visit := func(i int) {
		if mark(i) && len(g.users[i]) != 0 {
			pending = append(pending, i)
		}
	}
	for i, changed := range direct {
		if changed {
			visit(i)
		}
	}
	for len(pending) > 0 {
		i := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		for _, j := range g.users[i] {
			visit(j)
		}
	}
}
