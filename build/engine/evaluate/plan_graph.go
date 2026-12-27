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

func (s *pluginSession) plan(ctx context.Context, root pluginRoot, calls map[model.ProjectRef]*askedPlan) (*planGraph, error) {
	var inputs []pluginCall
	var refs []model.ProjectRef
	for ref, call := range calls {
		if len(call.reads) == 0 {
			continue
		}
		refs = append(refs, ref)
		inputs = append(inputs, pluginCall{repository: ref.Repository, reads: call.reads})
	}
	graph := s.record(root, inputs, nil)
	if err := s.drop(ctx, root); err != nil {
		return nil, err
	}
	if graph == nil {
		return nil, nil
	}
	return &planGraph{graph: graph, refs: refs, calls: calls}, nil
}

type askPlan func(model.ProjectRef) (*pluginv1.PlanResponse, []pluginhost.Read, error)

func (p *planGraph) validate(ctx context.Context, src Source, files plan.Changes, full bool, ask askPlan) (bool, error) {
	if p == nil {
		return true, ctx.Err()
	}
	return p.graph.validate(ctx, files, full, func(int) Source { return src }, func(i int) ([]pluginhost.Read, error) {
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
