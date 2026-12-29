package evaluate

import (
	"bytes"
	"context"
	"slices"
	"sync"

	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
	"github.com/frontseat-dev/frontseat/dice"
)

// Revalidation has one source for each repository and generated-source
// scope. Only allocate a computation graph when a plugin is called again.
type replayView struct {
	repository string
	index      int
}
type replayScopes map[replayView]*sharedScope

func (s replayScopes) view(ctx context.Context, src Source, repository string, index int) repositoryView {
	key := replayView{repository, index}
	if s[key] == nil {
		s[key] = &sharedScope{ctx: ctx}
	}
	return repositoryView{source: src, repository: repository, scope: s[key]}
}

// One scope belongs to one batch and one repository view. Binding the source
// on demand lets retained analysis remove its structural recorder first.
type sharedScope struct {
	ctx     context.Context
	mu      sync.Mutex
	current *sharedInputs
}

func (s sharedSource) Metadata(plugin, file string) ([]byte, bool) {
	view, ok := s.Source.(pluginhost.MetadataSource)
	if !ok {
		return nil, false
	}
	return view.Metadata(plugin, file)
}

type sharedSource struct {
	pluginhost.Source
	scope *sharedScope
}

// A transaction only serves this snapshot. Drop it once retained payloads
// reach the Wasm memory budget. Active readers can finish using their values.
type sharedInputs struct {
	tx      *dice.Transaction[*sharedInputs]
	source  pluginhost.Source
	scope   *sharedScope
	bytes   int64
	readers int // protected by scope.mu
}

type sharedKey struct {
	plugin *pluginhost.Plugin
	key    string
}

func (k sharedKey) Compute(ctx *dice.Computations[*sharedInputs]) (pluginhost.SharedValue, error) {
	in := ctx.Input
	result, err := k.plugin.Shared(ctx.Context, in.source, k.key)
	if err != nil {
		return pluginhost.SharedValue{}, err
	}
	// Include fixed overhead for empty keys, values and observations.
	in.bytes += int64(len(k.key) + len(result.Value) + 256)
	for _, read := range result.Reads {
		in.bytes += int64(96 + len(read.Directory) + len(read.Argument) + len(read.Digest))
	}
	if in.bytes >= 256<<20 {
		in.scope.mu.Lock()
		if in.scope.current == in {
			in.scope.current = nil
		}
		in.scope.mu.Unlock()
	}
	return result, nil
}

func (sharedKey) Equal(a, b pluginhost.SharedValue) bool {
	return bytes.Equal(a.Value, b.Value) && slices.Equal(a.Reads, b.Reads)
}

func (s sharedSource) Compute(ctx context.Context, p *pluginhost.Plugin, key string) (pluginhost.SharedValue, error) {
	if err := ctx.Err(); err != nil {
		return pluginhost.SharedValue{}, err
	}
	scope := s.scope
	scope.mu.Lock()
	if scope.current == nil {
		in := &sharedInputs{source: s.Source, scope: scope}
		tx, err := dice.NewEngine[*sharedInputs]().Updater(in).Commit(scope.ctx)
		if err != nil {
			scope.mu.Unlock()
			return pluginhost.SharedValue{}, err
		}
		in.tx = tx
		scope.current = in
	}
	in := scope.current
	in.readers++
	scope.mu.Unlock()
	v, err := dice.ComputeContext(ctx, in.tx, sharedKey{p, key})
	scope.mu.Lock()
	in.readers--
	retired := scope.current != in && in.readers == 0
	scope.mu.Unlock()
	if retired {
		in.tx.Close()
	}
	return v, err
}

// Retire this scope without cancelling readers already using it.
func (s *sharedScope) close() {
	s.mu.Lock()
	in := s.current
	s.current = nil
	idle := in != nil && in.readers == 0
	s.mu.Unlock()
	if idle {
		in.tx.Close()
	}
}

func closeScopes[K comparable](scopes map[K]*sharedScope) {
	for _, s := range scopes {
		s.close()
	}
}
