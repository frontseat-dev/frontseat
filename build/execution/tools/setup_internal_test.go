package tools

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"

	"go.opentelemetry.io/otel/trace"

	"github.com/frontseat-dev/frontseat/build/execution"
	"github.com/frontseat-dev/frontseat/build/execution/tools/toolstest"
	"github.com/frontseat-dev/frontseat/dice"
	"github.com/frontseat-dev/frontseat/internal/testing/testpins"
)

func goSetup(t *testing.T, grid execution.Executor) (string, *Provisioner) {
	t.Helper()
	root := t.TempDir()
	testpins.Go(t, root)
	return root, &Provisioner{Executor: grid, Platform: map[string]string{"OSFamily": "linux", "ISA": "x86-64"}}
}

func TestEnvironmentsDependOnOnePinnedInstallation(t *testing.T) {
	grid := new(toolstest.Configured)
	root, p := goSetup(t, grid)
	defer p.Join()
	for _, arch := range []string{"arm64", "amd64", "arm64"} {
		if _, err := p.EnvironmentID(t.Context(), root, nil, ".", []string{"go"}, map[string]string{"GOARCH": arch}); err != nil {
			t.Fatal(err)
		}
	}
	if n := len(grid.Asked()); n != 2 {
		t.Fatalf("asked for %d environments, want two", n)
	}
	if p.setup.engine == nil {
		t.Fatal("no DICE graph for the tool prerequisites")
	}
	nodes := p.setup.engine.Introspect()
	var environments, installs int
	for _, node := range nodes {
		switch node.KeyType {
		case "environmentKey":
			environments++
			if len(node.Dependencies) != 1 || nodes[node.Dependencies[0]].KeyType != "installationKey" {
				t.Fatalf("environment missing its installation: %+v", nodes)
			}
		case "installationKey":
			installs++
		}
	}
	if environments != 2 || installs != 1 {
		t.Fatalf("want two environments sharing one installation: %+v", nodes)
	}
}

func TestJoinedSetupOnlyReturnsCompletedAnswers(t *testing.T) {
	grid := new(toolstest.Configured)
	root, p := goSetup(t, grid)
	env := func(arch string) (*EnvironmentID, error) {
		return p.EnvironmentID(t.Context(), root, nil, ".", []string{"go"}, map[string]string{"GOARCH": arch})
	}
	id, err := env("amd64")
	if err != nil {
		t.Fatal(err)
	}
	p.Join()
	var versions dice.Versions
	if _, _, err := p.Installed(versions.Next().Bind(t.Context()), root, nil, ".", "go"); err != nil {
		t.Fatal(err)
	}
	if got, err := env("amd64"); err != nil || got != id {
		t.Fatalf("completed environment after Join: %v %v", got, err)
	}
	if _, _, err := p.Installed(t.Context(), root, nil, ".", "go"); err != nil {
		t.Fatal(err)
	}
	if _, err := env("arm64"); !errors.Is(err, ErrEnded) {
		t.Fatalf("new environment after Join: %v", err)
	}
	if len(grid.Asked()) != 1 {
		t.Fatal("joined provisioner contacted the grid")
	}
}

type tracingGrid struct {
	toolstest.Configured
	parents []trace.TraceID
	fail    bool
}

func (g *tracingGrid) Execute(ctx context.Context, a execution.Action) (execution.Result, error) {
	g.parents = append(g.parents, trace.SpanContextFromContext(ctx).TraceID())
	if g.fail {
		return execution.Result{}, errors.New("install failed")
	}
	return g.Configured.Execute(ctx, a)
}

func setupTraceContext(t *testing.T, id byte) context.Context {
	parent := trace.NewSpanContext(trace.SpanContextConfig{TraceID: trace.TraceID{id}, SpanID: trace.SpanID{id}})
	return trace.ContextWithSpanContext(t.Context(), parent)
}

func TestDistinctSetupRequestsKeepTheirOwnTrace(t *testing.T) {
	grid := new(tracingGrid)
	root, p := goSetup(t, grid)
	defer p.Join()
	for _, id := range []byte{1, 2} {
		ctx := setupTraceContext(t, id)
		if _, err := p.EnvironmentID(ctx, root, nil, ".", []string{"go"}, map[string]string{"MODE": string('a' + id)}); err != nil {
			t.Fatal(err)
		}
	}
	if len(grid.parents) != 3 || grid.parents[0] != (trace.TraceID{1}) || grid.parents[1] != (trace.TraceID{1}) || grid.parents[2] != (trace.TraceID{2}) {
		t.Fatalf("installation and two environment trace IDs: %v", grid.parents)
	}
}

func TestSetupRetryUsesCurrentTrace(t *testing.T) {
	grid := new(tracingGrid)
	root, p := goSetup(t, grid)
	defer p.Join()
	for _, id := range []byte{1, 2} {
		grid.fail = id == 1
		ctx := setupTraceContext(t, id)
		if _, err := p.EnvironmentID(ctx, root, nil, ".", []string{"go"}, nil); (err != nil) != grid.fail {
			t.Fatalf("attempt %d: %v", id, err)
		}
	}
	if len(grid.parents) != 3 || grid.parents[0] != (trace.TraceID{1}) || grid.parents[1] != (trace.TraceID{2}) || grid.parents[2] != (trace.TraceID{2}) {
		t.Fatalf("first request, retry and environment trace IDs: %v", grid.parents)
	}
}

type simultaneousGrid struct {
	toolstest.Configured
	started chan string
	release chan struct{}
}

func (g *simultaneousGrid) Execute(ctx context.Context, a execution.Action) (execution.Result, error) {
	if toolstest.Installs(a) {
		g.started <- a.Label
		select {
		case <-g.release:
		case <-ctx.Done():
			return execution.Result{}, ctx.Err()
		}
	}
	return g.Configured.Execute(ctx, a)
}

func TestIndependentInstallationsOverlap(t *testing.T) {
	root := t.TempDir()
	testpins.Go(t, root)
	testpins.Node(t, root)
	synctest.Test(t, func(t *testing.T) {
		grid := &simultaneousGrid{started: make(chan string, 4), release: make(chan struct{})}
		p := &Provisioner{Executor: grid, Platform: map[string]string{"OSFamily": "linux", "ISA": "x86-64"}}
		defer p.Join()
		done := make(chan error, 1)
		go func() {
			_, err := p.EnvironmentID(t.Context(), root, nil, ".", []string{"go", "node"}, nil)
			done <- err
		}()
		synctest.Wait()
		if len(grid.started) != 2 || len(grid.Asked()) != 0 {
			t.Errorf("started %d installations and %d environments", len(grid.started), len(grid.Asked()))
		}
		close(grid.release)
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if len(grid.Asked()) != 1 || len(grid.Asked()[0].Held) != 2 {
			t.Fatal("environment missing installations")
		}
	})
}
