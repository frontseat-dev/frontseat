package pattern

import (
	"reflect"
	"testing"
)

func TestClonedScopesKeepTheirOwnStorage(t *testing.T) {
	original := func() []Group {
		return []Group{{
			Patterns:  []string{"root"},
			Generated: []Selection{{{"first"}, {"second"}}, nil, {}, {nil, {}}},
			Takings:   []Taking{{Within: Selection{{"third"}}, Excerpted: []string{"excerpt"}, Placeholders: []string{"placeholder"}}},
		}}
	}
	src := original()
	dst := CloneGroups(src)
	if !reflect.DeepEqual(dst, src) {
		t.Fatal("clone changed a scope or its nilness")
	}
	g := &dst[0]
	g.Patterns = append(g.Patterns, "extra")
	g.Generated[0][0] = append(g.Generated[0][0], "extra")
	g.Generated[0] = append(g.Generated[0], []string{"extra"})
	g.Takings[0].Excerpted = append(g.Takings[0].Excerpted, "extra")
	if g.Generated[0][0][0] != "first" || g.Generated[0][1][0] != "second" || g.Takings[0].Within[0][0] != "third" || g.Takings[0].Placeholders[0] != "placeholder" {
		t.Fatal("append overwrote an adjacent scope")
	}
	g.Generated[0][1][0] = "edited"
	g.Takings[0].Within[0][0] = "changed"
	if !reflect.DeepEqual(src, original()) {
		t.Fatal("editing a clone changed the original")
	}
}
