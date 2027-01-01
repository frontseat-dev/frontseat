package plan

import (
	"maps"
	"slices"

	"github.com/frontseat-dev/frontseat/build/engine/pattern"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"google.golang.org/protobuf/proto"
)

// CloneAction isolates one dispatched action from a shared plan.
func CloneAction(a Action) Action {
	cloneAction(&a, map[*pluginv1.Context]*pluginv1.Context{})
	return a
}

// CloneActions gives a caller its own action values. Shared contexts remain
// shared only within the new values; nothing mutable reaches the originals.
func CloneActions(actions []Action) []Action {
	out := slices.Clone(actions)
	clonePayloads(out)
	return out
}

func clonePayloads(out []Action) {
	contexts := map[*pluginv1.Context]*pluginv1.Context{}
	for i := range out {
		cloneAction(&out[i], contexts)
	}
}

// CopyActions gives the engine its own action values to plan with,
// sharing with the originals each one's Declared and Context, which
// nothing changes in place: whatever changes one replaces it with a
// clone (proto.CloneOf), as merging and filling a version do. What it
// gives a caller is cloned whole (CloneActions). Cloning every
// declaration again each round of planning was most of what a
// workspace's evaluations cost.
func CopyActions(actions []Action) []Action {
	out := slices.Clone(actions)
	for i := range out {
		cloneAction(&out[i], nil)
	}
	return out
}

// cloneAction gives a its own values; where contexts is nil, it keeps
// its Declared and Context (CopyActions).
func cloneAction(a *Action, contexts map[*pluginv1.Context]*pluginv1.Context) {
	if contexts != nil {
		a.Declared = proto.CloneOf(a.Declared)
	}
	if a.Context != nil && contexts != nil {
		cloned, exists := contexts[a.Context]
		if !exists {
			cloned = proto.CloneOf(a.Context)
			contexts[a.Context] = cloned
		}
		a.Context = cloned
	}
	a.Sources = pattern.CloneGroups(a.Sources)
	a.Also = slices.Clone(a.Also)
	a.VersionProviders = maps.Clone(a.VersionProviders)
	a.Unchangeable = slices.Clone(a.Unchangeable)
	a.ReadBy = slices.Clone(a.ReadBy)
	a.SharedReaders = slices.Clone(a.SharedReaders)
	a.References = slices.Clone(a.References)
	a.Reads = slices.Clone(a.Reads)
	a.IdleWithout = slices.Clone(a.IdleWithout)
	a.Needs = slices.Clone(a.Needs)
	a.ArtifactOnly = slices.Clone(a.ArtifactOnly)
	a.WholeOnly = slices.Clone(a.WholeOnly)
	a.Artifacts = slices.Clone(a.Artifacts)
	for j := range a.Artifacts {
		v := &a.Artifacts[j]
		v.Source.Patterns = slices.Clone(v.Source.Patterns)
		v.Patterns = slices.Clone(v.Patterns)
		v.Generated = pattern.CloneSelections(v.Generated)
	}
	a.GeneratedSources = CloneGenerated(a.GeneratedSources)
	a.Unexcluded = pattern.CloneGroups(a.Unexcluded)
	a.Shadowed = slices.Clone(a.Shadowed)
	a.WorkspaceFiles = slices.Clone(a.WorkspaceFiles)
	a.Handed = slices.Clone(a.Handed)
	for j := range a.Handed {
		a.Handed[j].Artifacts = slices.Clone(a.Handed[j].Artifacts)
		a.Handed[j].Excerpted = slices.Clone(a.Handed[j].Excerpted)
		a.Handed[j].Patterns = slices.Clone(a.Handed[j].Patterns)
		a.Handed[j].Generated = pattern.CloneSelections(a.Handed[j].Generated)
	}
	a.Environment = maps.Clone(a.Environment)
	a.Arranged = slices.Clone(a.Arranged)
	for j := range a.Arranged {
		a.Arranged[j].Content = slices.Clone(a.Arranged[j].Content)
	}
	if a.InStep != nil {
		v := *a.InStep
		v.Fixed = slices.Clone(v.Fixed)
		v.Entities = slices.Clone(v.Entities)
		for j := range v.Entities {
			v.Entities[j].Says = slices.Clone(v.Entities[j].Says)
			v.Entities[j].Should = slices.Clone(v.Entities[j].Should)
		}
		a.InStep = &v
	}
	if a.Beside != nil {
		v := *a.Beside
		v.Sandbox = slices.Clone(v.Sandbox)
		v.Environment = maps.Clone(v.Environment)
		v.TestNeeds = slices.Clone(v.TestNeeds)
		v.Programs = maps.Clone(v.Programs)
		for name, program := range v.Programs {
			cloneAction(&program, contexts)
			v.Programs[name] = program
		}
		a.Beside = &v
	}
}

// CloneGenerated copies generated authority, including its pattern lists.
func CloneGenerated(generated []GeneratedSource) []GeneratedSource {
	out := slices.Clone(generated)
	for i := range out {
		out[i].Patterns = slices.Clone(out[i].Patterns)
	}
	return out
}
