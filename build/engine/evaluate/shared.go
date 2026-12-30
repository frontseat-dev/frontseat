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
	closed  bool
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

// An engine only serves this snapshot. Drop it once retained payloads
// reach the Wasm memory budget. Active readers can finish using their values.
type sharedInputs struct {
	engine *dice.Engine[*sharedInputs]
	source pluginhost.Source
	scope  *sharedScope
	bytes  int64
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
	size := int64(len(k.key) + len(result.Value) + 256)
	for _, read := range result.Reads {
		size += int64(96 + len(read.Directory) + len(read.Argument) + len(read.Digest))
	}
	in.scope.mu.Lock()
	in.bytes += size
	if in.bytes >= 256<<20 && in.scope.current == in {
		in.scope.current = nil
	}
	in.scope.mu.Unlock()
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
	if scope.closed {
		scope.mu.Unlock()
		return pluginhost.SharedValue{}, dice.ErrClosed
	}
	if scope.current == nil {
		scope.current = &sharedInputs{engine: dice.NewEngine[*sharedInputs](), source: s.Source, scope: scope}
	}
	in := scope.current
	scope.mu.Unlock()

	// Each caller owns a view. DICE shares workers and keeps them alive
	// until the last waiter leaves, even if the scope retires meanwhile.
	tx, err := in.engine.Updater(in).Commit(scope.ctx)
	if err != nil {
		return pluginhost.SharedValue{}, err
	}
	defer tx.Close()
	return dice.ComputeContext(ctx, tx, sharedKey{p, key})
}

// Retire this scope without cancelling readers already using it.
func (s *sharedScope) close() {
	s.mu.Lock()
	s.closed = true
	s.current = nil
	s.mu.Unlock()
}

func closeScopes[K comparable](scopes map[K]*sharedScope) {
	for _, s := range scopes {
		s.close()
	}
}
