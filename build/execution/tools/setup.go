package tools

import (
	"context"
	"errors"
	"maps"
	"slices"
	"sync"

	"go.opentelemetry.io/otel/trace"

	"github.com/frontseat-dev/frontseat/build/execution"
	"github.com/frontseat-dev/frontseat/core/telemetry"
	"github.com/frontseat-dev/frontseat/dice"
)

// Each provisioner serves one platform and one snapshot. Renew creates a
// fresh graph when the grid loses an input. Only the content-keyed answers
// in cache.Remembering can outlive this graph.
type setupGraph struct {
	engine        *dice.Engine[*Provisioner]
	tx            *dice.Transaction[*Provisioner]
	environments  inputs[environmentKey, environmentRequest]
	installations inputs[installationKey, installationRequest]
}

// Intern immutable inputs so graph keys never contain files or environment
// values. DICE owns the results and the lifetime of in-flight computations.
type inputs[K ~int, T any] struct {
	mu     sync.Mutex
	keys   map[string]K
	values []setupInput[T]
}

type setupInput[T any] struct {
	request T
	trace   setupTrace
}

func (i *inputs[K, T]) intern(ctx context.Context, name string, makeInput func() T) K {
	i.mu.Lock()
	defer i.mu.Unlock()
	if k, ok := i.keys[name]; ok {
		// Only a new computation reads this trace. A retry must not inherit
		// the span of a failed or cancelled attempt.
		i.values[k].trace = traceOf(ctx)
		return k
	}
	if i.keys == nil {
		i.keys = make(map[string]K)
	}
	k := K(len(i.values))
	i.values = append(i.values, setupInput[T]{request: makeInput(), trace: traceOf(ctx)})
	i.keys[name] = k
	return k
}

func (i *inputs[K, T]) get(key K) setupInput[T] {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.values[key]
}

func (p *Provisioner) transaction() (*dice.Transaction[*Provisioner], error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.joined && p.setup.tx == nil {
		return nil, ErrEnded
	}
	if p.setup.tx == nil {
		engine := dice.NewEngine[*Provisioner]()
		tx, err := engine.Updater(p).Commit(context.Background())
		if err != nil {
			return nil, err
		}
		p.setup.engine, p.setup.tx = engine, tx
	}
	return p.setup.tx, nil
}

// A shared computation follows the trace that requested that key. Its
// cancellation still belongs to DICE, even after that caller leaves.
type setupTrace struct {
	signals *telemetry.Signals
	parent  trace.Span
}

func traceOf(ctx context.Context) setupTrace {
	return setupTrace{telemetry.FromContext(ctx), trace.SpanFromContext(ctx)}
}

func (t setupTrace) context(ctx context.Context) context.Context {
	return trace.ContextWithSpan(t.signals.Context(ctx), t.parent)
}

// A completed answer remains readable after Join. Reopen the same graph
// without a provisioner: on a miss neither key is allowed to contact the grid.
func setupValue[T any, K dice.Key[*Provisioner, T]](ctx context.Context, p *Provisioner, k K) (T, error) {
	tx, err := p.transaction()
	if err != nil {
		var zero T
		return zero, err
	}
	result, err := dice.ComputeContext(ctx, tx, k)
	if !errors.Is(err, dice.ErrClosed) {
		return result, err
	}
	view, err := p.setup.engine.Updater(nil).Commit(context.Background())
	if err != nil {
		var zero T
		return zero, err
	}
	defer view.Close()
	return dice.ComputeContext(ctx, view, k)
}

type environmentKey int
type environmentRequest struct {
	key, root, repository string
	files                 execution.Files
	tools                 []string
	variables             map[string]string
}

func (p *Provisioner) environ(ctx context.Context, root string, files execution.Files, repository string, tools []string, variables map[string]string) (*prepared, error) {
	tools, err := p.Needed(root, files, repository, tools)
	if err != nil {
		return nil, err
	}
	key := keyOf(root, repository, tools, variables)
	id := p.setup.environments.intern(ctx, key, func() environmentRequest {
		return environmentRequest{key: key, root: root, files: files, repository: repository, tools: slices.Clone(tools), variables: maps.Clone(variables)}
	})
	return setupValue(ctx, p, id)
}

func (environmentKey) Equal(a, b *prepared) bool { return a == b }

type installationKey int
type installationRequest struct {
	root, repository, tool string
	pin                    toolPin
}

func (installationKey) Equal(a, b execution.Digest) bool { return a == b }

func (k installationKey) Compute(c *dice.Computations[*Provisioner]) (execution.Digest, error) {
	p := c.Input
	if p == nil {
		return execution.Digest{}, ErrEnded
	}
	input := p.setup.installations.get(k)
	request := input.request
	pin := request.pin
	return remembered(input.trace.context(c.Context), p.Answers, p.kept("mise install\x00"+pin.key), func(ctx context.Context) (execution.Digest, error) {
		return p.install(ctx, request.root, request.repository, request.tool, pin.named, pin.installed, pin.given)
	})
}

// EnvironmentRequestKey groups identical declarations within one schedule.
// The provisioner resolves platform aliases and repository-implied tools
// only after the scheduler releases the request.
func EnvironmentRequestKey(repository, platform string, tools []string, variables map[string]string) string {
	return keyOf(repository, platform, tools, variables)
}
