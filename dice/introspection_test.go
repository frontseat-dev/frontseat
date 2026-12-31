// Copyright (c) Meta Platforms, Inc. and affiliates.
// Adapted from Buck2 903bfd7a61 dice/dice/src/introspection.rs
// under the MIT license in compare/LICENSE-MIT.

package dice

import (
	"bytes"
	"encoding/gob"
	"fmt"
	"reflect"
	"testing"
	"time"
)

type graphKeyA int
type graphKeyB struct{}

func (k graphKeyA) String() string         { return fmt.Sprintf("KeyA(%d)", k) }
func (graphKeyB) String() string           { return "KeyB" }
func (graphKeyA) Equal(a, b struct{}) bool { return true }
func (graphKeyB) Equal(a, b struct{}) bool { return true }

func (k graphKeyA) Compute(c *Computations[struct{}]) (struct{}, error) {
	if k > 0 {
		return Compute(c, k-1)
	}
	return Compute(c, graphKeyB{})
}

func (graphKeyB) Compute(*Computations[struct{}]) (struct{}, error) {
	return struct{}{}, nil
}

func inspectionTransaction(t *testing.T) (*Engine[struct{}], *Transaction[struct{}]) {
	t.Helper()
	e := NewEngine[struct{}]()
	tx, err := e.Updater(struct{}{}).Commit(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return e, tx
}

func graphChain(t *testing.T) *Engine[struct{}] {
	t.Helper()
	e, tx := inspectionTransaction(t)
	t.Cleanup(tx.Close)
	if _, err := Compute(tx, graphKeyA(3)); err != nil {
		t.Fatal(err)
	}
	return e
}

func checkGraphChain(t *testing.T, nodes []GraphNode) {
	t.Helper()
	names := []string{"KeyA(3)", "KeyA(2)", "KeyA(1)", "KeyA(0)", "KeyB"}
	if len(nodes) != len(names) {
		t.Fatalf("unexpected nodes: %+v", nodes)
	}
	indices := make(map[string]int)
	for i, node := range nodes {
		indices[node.Name] = i
	}
	for i, name := range names {
		j, ok := indices[name]
		if !ok {
			t.Fatalf("missing %s: %+v", name, nodes)
		}
		node := nodes[j]
		if i == len(names)-1 {
			if node.KeyType != "graphKeyB" || len(node.Dependencies) != 0 {
				t.Fatalf("unexpected leaf: %+v", node)
			}
		} else if node.KeyType != "graphKeyA" || len(node.Dependencies) != 1 || node.Dependencies[0] != indices[names[i+1]] {
			t.Fatalf("expected %s to read only %s: %+v", name, names[i+1], nodes)
		}
	}
}

func TestBuck2IntrospectionSerialization(t *testing.T) {
	e := graphChain(t)
	nodes := e.Introspect()
	checkGraphChain(t, nodes)
	for _, node := range nodes {
		if len(node.Dependencies) > 0 {
			node.Dependencies[0] = -1
		}
	}
	checkGraphChain(t, e.Introspect())
}

func TestBuck2IntrospectionSerializationDense(t *testing.T) {
	nodes := graphChain(t).Introspect()
	var buf bytes.Buffer
	if err := gob.NewEncoder(&buf).Encode(nodes); err != nil {
		t.Fatal(err)
	}
	var out []GraphNode
	if err := gob.NewDecoder(&buf).Decode(&out); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(nodes, out) {
		t.Fatalf("round trip: %+v, want %+v", out, nodes)
	}
	checkGraphChain(t, out)
}

// Buck2 introspection/graph.rs keeps the complete path for generic types.
func TestBuck2IntrospectionShortTypeName(t *testing.T) {
	if got := shortTypeName(reflect.TypeFor[graphKeyA]()); got != "graphKeyA" {
		t.Fatal(got)
	}
	local := func() string {
		type localKey struct{}
		return shortTypeName(reflect.TypeFor[localKey]())
	}
	if got := local(); got != "localKey" {
		t.Fatal(got)
	}
	generic := reflect.TypeFor[InjectedKey[struct{}, int]]()
	if got := shortTypeName(generic); got != generic.String() {
		t.Fatal(got)
	}
}

func TestIntrospectionDuringPublication(t *testing.T) {
	e, tx := inspectionTransaction(t)
	defer tx.Close()
	done := make(chan error, 1)
	go func() {
		for i := range 32 {
			if _, err := Compute(tx, graphKeyA(i)); err != nil {
				done <- err
				return
			}
		}
		done <- nil
	}()
	for range 32 {
		nodes := e.Introspect()
		for _, node := range nodes {
			if node.Name == "KeyB" {
				continue
			}
			if len(node.Dependencies) != 1 {
				t.Fatalf("lost edge: %+v", node)
			}
			child := node.Dependencies[0]
			if child < 0 || child >= len(nodes) {
				t.Fatalf("invalid index: %+v", node)
			}
		}
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if got := len(e.Introspect()); got != 33 {
		t.Fatalf("got %d nodes, want 33", got)
	}
}

func TestIntrospectionOfSuppliedInterfaceKey(t *testing.T) {
	type supplied interface {
		Compute(*Computations[struct{}]) (int, error)
		Equal(int, int) bool
	}
	e := NewEngine[struct{}]()
	u := e.Updater(struct{}{})
	var k supplied
	if err := ChangedTo(u, k, 1); err != nil {
		t.Fatal(err)
	}
	tx, err := u.Commit(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Close()
	if nodes := e.Introspect(); len(nodes) != 1 || nodes[0].KeyType != "supplied" {
		t.Fatal(nodes)
	}
}

// Key names may collide. A user formatter can also query the same engine.
type diagnosticKey struct {
	engine *Engine[struct{}]
	id     int
}

func (k diagnosticKey) String() string {
	return fmt.Sprintf("%d nodes", k.engine.PagingStatus().TotalNodes)
}
func (diagnosticKey) Equal(a, b int) bool { return a == b }
func (k diagnosticKey) Compute(c *Computations[struct{}]) (int, error) {
	if k.id == 0 {
		return 0, nil
	}
	return Compute(c, diagnosticKey{k.engine, 0})
}

func TestIntrospectionFormatsKeysOutsideLocks(t *testing.T) {
	e, tx := inspectionTransaction(t)
	if _, err := Compute(tx, diagnosticKey{e, 1}); err != nil {
		t.Fatal(err)
	}
	tx.Close()
	done := make(chan []GraphNode, 1)
	go func() { done <- e.Introspect() }()
	select {
	case nodes := <-done:
		if len(nodes) != 2 || nodes[0].Name != "2 nodes" || nodes[1].Name != "2 nodes" {
			t.Fatalf("unexpected nodes: %+v", nodes)
		}
		parent := 0
		if len(nodes[0].Dependencies) == 0 {
			parent = 1
		}
		deps := nodes[parent].Dependencies
		if len(deps) != 1 || deps[0] != 1-parent || len(nodes[1-parent].Dependencies) != 0 {
			t.Fatal(nodes)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("key formatter could not query the engine")
	}
}
