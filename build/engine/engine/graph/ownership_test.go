package graph

import (
	"github.com/frontseat-dev/frontseat/common/record"
	"github.com/frontseat-dev/frontseat/sdk/go/entity"
	"testing"
)

func TestRepositoryRootOwnershipIncludesChildrenAndYieldsToNestedOwners(t *testing.T) {
	root := record.Located{Ref: entity.New("component", "", "root")}
	nested := record.Located{Ref: entity.New("component", "", "nested"), Root: "a"}
	for _, entities := range [][]record.Located{{root, nested}, {nested, root}} {
		for at, want := range map[string]record.Located{"": root, ".": root, "b": root, "a": nested, "a/deep": nested} {
			got, found := Owner(entities, at)
			if !found || got != want {
				t.Errorf("Owner(%q) = %v,%v; want %v", at, got, found, want)
			}
		}
		for _, at := range []string{"../outside", "/outside"} {
			if _, found := Owner(entities, at); found {
				t.Errorf("root owns non-workspace path %q", at)
			}
		}
	}
}

// Of two entities in one directory the first owns it, in either order,
// and an index of the entities says what each path's owner is as asked
// one path at a time: the deepest directory a path is in, of any
// repository, and none outside every one.
func TestOfTwoEntitiesInOneDirectoryTheFirstOwnsIt(t *testing.T) {
	first := record.Located{Ref: entity.New("component", "", "first"), Repository: "r", Root: "a"}
	second := record.Located{Ref: entity.New("component", "", "second"), Repository: "r", Root: "a/"}
	deeper := record.Located{Ref: entity.New("component", "", "deeper"), Repository: "r", Root: "a/b"}
	other := record.Located{Ref: entity.New("component", "", "other"), Repository: "s"}
	for _, entities := range [][]record.Located{{first, second, deeper, other}, {second, deeper, first, other}} {
		owners := Owning(entities)
		for at, want := range map[string]record.Located{"r/a": entities[0], "r/a/c": entities[0], "r/a/b": deeper, "r/a/b/c/d": deeper, "r/a/bc": entities[0], "s": other, "s/x/y": other} {
			if got, found := owners.Of(at); !found || got != want {
				t.Errorf("Of(%q) = %v,%v; want %v", at, got, found, want)
			}
			if got, found := Owner(entities, at); !found || got != want {
				t.Errorf("Owner(%q) = %v,%v; want %v", at, got, found, want)
			}
		}
		for _, at := range []string{"r", "r/b", "t", ".", "../r/a", "/r/a"} {
			if owner, found := owners.Of(at); found {
				t.Errorf("Of(%q) = %v, which owns nothing there", at, owner)
			}
		}
	}
}
