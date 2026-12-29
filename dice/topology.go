package dice

import (
	"fmt"
	"maps"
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
	taken := make([]bool, len(g.needs))
	var order []int
	for _, i := range g.Order() {
		if g.DependenciesMatch(i, func(j int) bool { return taken[j] }) && accept(i) {
			taken[i] = true
			order = append(order, i)
		}
	}
	return order
}

// Affected follows reverse edges once per node. Keep direct readers
// separate so consumers can still reuse equal output values.
func (g *Topology[K]) Affected(direct map[int]bool) map[int]bool {
	affected := maps.Clone(direct)
	pending := slices.Collect(maps.Keys(direct))
	for len(pending) > 0 {
		i := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		for _, j := range g.users[i] {
			if !affected[j] {
				affected[j] = true
				pending = append(pending, j)
			}
		}
	}
	return affected
}
