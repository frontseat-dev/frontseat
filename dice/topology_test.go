package dice

import (
	"maps"
	"slices"
	"testing"
)

func TestDeclaredEdgesPreserveOrderAndVisitEachConsumerOnce(t *testing.T) {
	names := []string{"join", "left", "right", "input", "other"}
	deps := [][]string{{"right", "left"}, {"input"}, {"input"}, nil, nil}
	graph, err := Compile(len(names), func(i int) (string, []string) { return names[i], deps[i] })
	if err != nil {
		t.Fatal(err)
	}
	deps[0][0] = "other"
	if !slices.Equal(graph.Needs(0), []int{2, 1}) || !slices.Equal(graph.Users(3), []int{1, 2}) {
		t.Fatal(graph.Needs(0), graph.Users(3))
	}
	if got := graph.Order(); !slices.Equal(got, []int{3, 2, 1, 0, 4}) {
		t.Fatal(got)
	}
	direct := map[int]bool{3: true}
	var visited []int
	got := graph.Closed(func(i int) bool {
		visited = append(visited, i)
		return i != 2
	})
	if !slices.Equal(visited, []int{3, 2, 1, 4}) || !slices.Equal(got, []int{3, 1, 4}) {
		t.Fatal("visited a join with a rejected dependency", visited, got)
	}
	if got := graph.Affected(direct); !maps.Equal(got, map[int]bool{3: true, 2: true, 1: true, 0: true}) || len(direct) != 1 {
		t.Fatal(got, direct)
	}
}
