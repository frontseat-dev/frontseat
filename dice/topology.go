package dice

import (
	"fmt"
	"maps"
	"slices"
	"sync"
)

// Topology is an immutable set of declared dependencies. Unlike reads
// discovered during Evaluate, these edges are known before work starts.
// Positions belong to this topology. All returned edge slices are read-only.
type Topology[K comparable] struct {
	positions    map[K]int
	needs, users [][]int
	once         sync.Once
	order        []int
}

// Compile resolves the declarations twice, first to index labels and
// then to connect edges. A missing producer makes the graph incomplete.
// Earlier declarations take precedence over repeated prerequisites.
func Compile[K comparable](n int, declaration func(int) (K, []K)) (*Topology[K], error) {
	g := &Topology[K]{positions: make(map[K]int, n), needs: make([][]int, n), users: make([][]int, n)}
	total := 0
	for i := n - 1; i >= 0; i-- {
		key, deps := declaration(i)
		g.positions[key] = i
		total += len(deps)
	}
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
				return nil, fmt.Errorf("%v needs missing producer %v", consumer, key)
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
	return g, nil
}

func (g *Topology[K]) Position(key K) (int, bool) { i, ok := g.positions[key]; return i, ok }
func (g *Topology[K]) Needs(i int) []int          { return g.needs[i] }
func (g *Topology[K]) Users(i int) []int          { return g.users[i] }

// Order returns the read-only dependency order of a checked acyclic graph.
func (g *Topology[K]) Order() []int {
	g.once.Do(func() { g.order = g.dependencyOrder() })
	return g.order
}

func (g *Topology[K]) dependencyOrder() []int {
	seen := make([]bool, len(g.needs))
	order := make([]int, 0, len(g.needs))
	var visit func(int)
	visit = func(i int) {
		if seen[i] {
			return
		}
		seen[i] = true
		for _, j := range g.needs[i] {
			visit(j)
		}
		order = append(order, i)
	}
	for i := range g.needs {
		visit(i)
	}
	return order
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
