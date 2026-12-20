package evaluate

import (
	"maps"
	"slices"

	"github.com/frontseat-dev/frontseat/build/engine/engine/catalog"
	"github.com/frontseat-dev/frontseat/build/engine/engine/graph"
	"github.com/frontseat-dev/frontseat/build/engine/engine/plan"
)

// Clone gives a caller its own evaluation: nothing that can be changed
// through the copy is shared with the original. A session answers a graph
// request with a clone of the evaluation it keeps (Session.Facts).
func (e Evaluation) Clone() Evaluation { return e.clone(plan.CloneActions) }

// copied is a clone the engine plans with, of its own evaluation: each
// action's Declared and Context shared, which nothing changes in place
// (plan.CopyActions). What it gives a caller is a Clone of it.
func (e Evaluation) copied() Evaluation { return e.clone(plan.CopyActions) }

// clone is e with its own values, its actions given by actions.
func (e Evaluation) clone(actions func([]plan.Action) []plan.Action) Evaluation {
	out := e
	out.Actions = actions(e.Actions)
	out.Evaluations = actions(e.Evaluations)
	out.missingParents = slices.Clone(e.missingParents)
	out.Unplanned = maps.Clone(e.Unplanned)
	out.reaching, out.reaches, out.servicesUnplanned = maps.Clone(e.reaching), maps.Clone(e.reaches), maps.Clone(e.servicesUnplanned)
	out.refusedGenerators = maps.Clone(e.refusedGenerators)
	// What planning keeps is never changed once evaluate has returned,
	// and is shared: what plans works on a copy of what it holds.
	out.Projects = graph.CloneProjects(e.Projects)
	out.Generated = plan.CloneGenerated(e.Generated)
	out.withheld = slices.Clone(e.withheld)
	for i := range out.withheld {
		out.withheld[i].claim.Patterns = slices.Clone(out.withheld[i].claim.Patterns)
	}
	out.said = maps.Clone(e.said)
	out.Found = plan.CloneFound(e.Found)
	out.configurations = slices.Clone(e.configurations)
	out.producerReads = slices.Clone(e.producerReads)
	for i := range out.producerReads {
		out.producerReads[i].matched = slices.Clone(out.producerReads[i].matched)
		out.producerReads[i].reads = slices.Clone(out.producerReads[i].reads)
	}
	out.Entities = slices.Clone(e.Entities)
	out.Catalog = e.Catalog.Clone()
	out.descriptors = catalog.CloneDescriptors(e.descriptors)
	out.Graph = e.Graph.Clone()
	out.Releases = slices.Clone(e.Releases)
	for i := range out.Releases {
		out.Releases[i].Settings = maps.Clone(out.Releases[i].Settings)
		out.Releases[i].History = slices.Clone(out.Releases[i].History)
	}
	out.Listed = maps.Clone(e.Listed)
	for key, values := range out.Listed {
		out.Listed[key] = slices.Clone(values)
	}
	out.DependsOn = maps.Clone(e.DependsOn)
	for key, values := range out.DependsOn {
		out.DependsOn[key] = slices.Clone(values)
	}
	// Each taken action's encoding is the copy's own, and so is the
	// buffer it encodes another into.
	out.shared = maps.Clone(e.shared)
	for label, taken := range out.shared {
		taken.wire = slices.Clone(taken.wire)
		out.shared[label] = taken
	}
	out.sharing = nil
	return out
}
