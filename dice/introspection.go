package dice

import (
	"fmt"
	"reflect"
	"strings"
)

// GraphNode describes a key and the keys it read, in read order. Dependencies
// are indices in the same snapshot. Neither names nor type names are unique.
type GraphNode struct {
	KeyType      string
	Name         string
	Dependencies []int
}

// Introspect returns a caller-owned snapshot of the latest graph's published
// reads, including the last known reads for keys awaiting validation. It
// neither runs keys nor loads pages. Indices are local to this snapshot.
func (e *Engine[I]) Introspect() []GraphNode {
	keys, nodes := e.graphSnapshot()
	// A key's String method is user code and may itself query the engine.
	for i, k := range keys {
		nodes[i].KeyType = k.(interface{ graphKeyType() string }).graphKeyType()
		nodes[i].Name = fmt.Sprint(keyOf(k))
	}
	return nodes
}

// Use the declared type. A supplied interface key can have no dynamic type.
func (query[I, T, K]) graphKeyType() string {
	return shortTypeName(reflect.TypeFor[K]())
}

func shortTypeName(typ reflect.Type) string {
	if name := typ.Name(); name != "" && !strings.Contains(name, "[") {
		return name
	}
	return typ.String()
}

func (e *Engine[I]) graphSnapshot() ([]dependency[I], []GraphNode) {
	e.mu.Lock()
	defer e.mu.Unlock()
	g := e.graph
	g.publish.Lock()
	defer g.publish.Unlock()
	keys := make([]dependency[I], 0, g.nodeCount())
	nodes := make([]GraphNode, 0, g.nodeCount())
	indices := make(map[dependency[I]]int, g.nodeCount())
	index := func(k dependency[I]) int {
		if i, ok := indices[k]; ok {
			return i
		}
		i := len(keys)
		indices[k] = i
		keys = append(keys, k)
		nodes = append(nodes, GraphNode{})
		return i
	}
	for k, n := range g.allNodes() {
		i := index(k)
		if len(n.deps) == 0 {
			continue
		}
		deps := make([]int, len(n.deps))
		for j, d := range n.deps {
			deps[j] = index(d.key)
		}
		nodes[i].Dependencies = deps
	}
	return keys, nodes
}
