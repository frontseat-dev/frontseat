package evaluate

import (
	"context"
	"slices"

	"github.com/frontseat-dev/frontseat/build/engine/model"
	"github.com/frontseat-dev/frontseat/build/engine/plan"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
	"google.golang.org/protobuf/proto"
)

type planGraph struct {
	graph *pluginGraph
	refs  []model.ProjectRef
	calls map[model.ProjectRef]*askedPlan
}

func (s *pluginSession) plan(ctx context.Context, root pluginRoot, calls map[model.ProjectRef]*askedPlan, outputs evaluationOutputs) (*planGraph, error) {
	var inputs []pluginCall
	var refs []model.ProjectRef
	var earlier *trackedReads
	for ref, call := range calls {
		// Only the final request can be replayed independently. Earlier
		// reads control the shape of the plan, so link them to the root.
		if len(call.earlier) != 0 {
			if earlier == nil {
				earlier = &trackedReads{byRepository: make(map[string][]pluginhost.Read)}
			}
			repo := ref.Repository
			if _, ok := earlier.byRepository[repo]; !ok {
				earlier.repositories = append(earlier.repositories, repo)
			}
			earlier.byRepository[repo] = append(earlier.byRepository[repo], call.earlier...)
		}
		if len(call.reads) == 0 {
			continue
		}
		refs = append(refs, ref)
		inputs = append(inputs, pluginCall{repository: ref.Repository, reads: call.reads})
	}
	graph := s.record(root, inputs, earlier)
	if err := s.drop(ctx, root); err != nil {
		return nil, err
	}
	if graph == nil {
		if len(outputs) == 0 {
			return nil, nil
		}
		graph = &pluginGraph{root: root, session: s, observed: make(map[observationKey]*pluginhost.Read)}
	}
	graph.outputs = outputs
	return &planGraph{graph: graph, refs: refs, calls: calls}, nil
}

type askPlan func(model.ProjectRef) (*pluginv1.PlanResponse, []pluginhost.Read, error)

func (p *planGraph) validate(ctx context.Context, src Source, files plan.Changes, full bool, outputs evaluationOutputs, ask askPlan) (bool, error) {
	if p == nil {
		return true, ctx.Err()
	}
	return p.graph.validate(ctx, files, full, outputs, func(int) Source { return src }, func(i int) ([]pluginhost.Read, error) {
		ref := p.refs[i]
		call := p.calls[ref]
		reply, inputs, err := ask(ref)
		if err != nil {
			return nil, err
		}
		if !proto.Equal(reply, call.answer) {
			return nil, errReplyChanged
		}
		for _, manifest := range call.manifests {
			if !slices.ContainsFunc(inputs, func(in pluginhost.Read) bool { return in.Import == "read" && in.Found && in.Argument == manifest }) {
				return nil, errReplyChanged
			}
		}
		return inputs, nil
	})
}

// Evaluation outputs are injected by the grid batch. Build and query roots
// may hold different snapshots of the same label.
type evaluationOutputs map[model.Label][]string
type evaluationKey struct {
	root  pluginRoot
	label model.Label
}

// Only a grid result can supply this key. A missing assertion cannot
// certify a retained plan.
func (evaluationKey) Compute(*pluginContext) ([]string, error) { return nil, errReplyChanged }

func (evaluationKey) Equal(a, b []string) bool { return slices.Equal(a, b) }
