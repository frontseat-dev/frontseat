package pluginhost

import (
	"context"
	"errors"

	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
)

// SharedValue carries the immutable reply and the evidence every caller needs.
type SharedValue struct {
	Value []byte
	Reads []Read
}

// Shared asks a fresh instance of the same plugin. It receives no caller
// context, options, or evaluations and can only import read and glob.
func (p *Plugin) Shared(ctx context.Context, src Source, key string) (SharedValue, error) {
	response := &pluginv1.SharedResponse{}
	reads, err := p.Call(ctx, src, "Shared", &pluginv1.SharedRequest{Key: key}, response)
	if err != nil {
		return SharedValue{}, err
	}
	return SharedValue{response.Value, reads}, nil
}

type computingSource interface {
	Compute(context.Context, *Plugin, string) (SharedValue, error)
}

func (s *callState) compute(ctx context.Context, key string) (*pluginv1.ComputeResponse, error) {
	if s.plugin == nil || s.inImport != 1 {
		return nil, errors.New("compute is only available directly from Analyze and Plan")
	}
	var result SharedValue
	var err error
	if src, ok := s.source.(computingSource); ok {
		result, err = src.Compute(ctx, s.plugin, key)
	} else {
		result, err = s.plugin.Shared(ctx, s.source, key)
	}
	if err != nil {
		return nil, err
	}
	// Keep evidence once even when different computations read the same
	// files. Request keys need not survive their DICE transaction.
	if len(result.Reads) > 0 && s.inherited == nil {
		s.inherited = make(map[Read]bool, len(result.Reads))
	}
	for _, read := range result.Reads {
		if !s.inherited[read] {
			s.note(read)
			s.inherited[read] = true
		}
	}
	return &pluginv1.ComputeResponse{Value: result.Value}, nil
}
