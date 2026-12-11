package evaluate

import (
	"github.com/frontseat-dev/frontseat/build/engine/engine/graph"
	"github.com/frontseat-dev/frontseat/build/engine/engine/plan"
	"github.com/frontseat-dev/frontseat/common/record"
	"github.com/frontseat-dev/frontseat/sdk/go/entity"
	"sort"
)

// dependsOn returns what each entity depends on, sorted as references
// are written: the entities that own what its projects require and what
// its actions need. Nobody writes this; it is what the source says.
func dependsOn(g *graph.Graph, projects []graph.Project, entities []record.Located, actions []plan.Action) map[entity.Ref][]entity.Ref {
	on := map[entity.Ref]map[entity.Ref]bool{}
	owners := graph.Owning(entities)
	depend := func(from, to string) {
		a, owned := owners.Of(from)
		b, held := owners.Of(to)
		if !owned || !held || a.Ref == b.Ref {
			return
		}
		if on[a.Ref] == nil {
			on[a.Ref] = map[entity.Ref]bool{}
		}
		on[a.Ref][b.Ref] = true
	}
	for _, project := range projects {
		for _, requirement := range project.Requires {
			if requirement.Outside {
				continue
			}
			if provider, held := g.ProvidedBy(project.Repository, requirement.Coordinate); held {
				depend(project.Path(), provider.Path())
			}
		}
	}
	shared := map[string]bool{}
	for _, action := range actions {
		if action.IsShared() {
			shared[action.Label.String()] = true
		}
	}
	for _, action := range actions {
		if action.IsShared() {
			continue
		}
		// What a catalog file names of another entity's project, an
		// action its Plan has not declared among it, as a query lists
		// one whose evaluation failed.
		for _, ref := range action.References {
			if ref.Plugin == "" {
				depend(action.Label.Path, ref.Path)
			}
		}
		for _, need := range action.Needs {
			// A shared fetch is no entity's: needing it depends on none.
			if shared[need.String()] {
				continue
			}
			depend(action.Label.Path, need.Path)
		}
	}
	out := map[entity.Ref][]entity.Ref{}
	for ref, set := range on {
		for other := range set {
			out[ref] = append(out[ref], other)
		}
		sort.Slice(out[ref], func(i, j int) bool { return out[ref][i].String() < out[ref][j].String() })
	}
	return out
}
