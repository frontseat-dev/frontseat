package evaluate

import (
	"context"
	"errors"
	"sync"
	"testing"

	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost/pluginhosttest"
	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"
)

func goWorkspaceInputs(t *testing.T) (*pluginhost.Plugin, *pluginv1.Context, pluginhosttest.Files) {
	p := pluginhost.Named(retainedPlugins(t), "go")
	opts := map[string]*typev1.OptionValue{}
	for _, opt := range p.Description.Options {
		opts[opt.Name] = opt.Default
	}
	config := &pluginv1.Context{Profile: typev1.Profile_PROFILE_DEVELOPMENT, Options: opts}
	return p, config, pluginhosttest.Files{
		"go.work":  "go 1.26\nuse (\n ./a\n ./b\n)\n",
		"a/go.mod": "module example.com/a\n\ngo 1.26\n",
		"b/go.mod": "module example.com/b\n\ngo 1.26\n",
	}
}

type pausedWorkspace struct {
	pluginhosttest.Files
	started, resume chan struct{}
}

func (w pausedWorkspace) Read(ctx context.Context, name string) ([]byte, bool, error) {
	if name == "go.work.sum" {
		select {
		case w.started <- struct{}{}:
			<-w.resume
		case <-w.resume:
		}
	}
	return w.Files.Read(ctx, name)
}

func TestSharedPluginScopeDrainsOnlyAdmittedWork(t *testing.T) {
	p, _, files := goWorkspaceInputs(t)
	input := pausedWorkspace{files, make(chan struct{}), make(chan struct{})}
	view := sharedSource{Source: input, scope: &sharedScope{ctx: t.Context()}}
	done := make(chan error, 1)
	run := func() error {
		_, err := view.Compute(t.Context(), p, "go.work.sum")
		return err
	}
	go func() { done <- run() }()
	select {
	case err := <-done:
		t.Fatalf("finished before workspace read: %v", err)
	case <-input.started:
	}
	view.scope.close()
	close(input.resume)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if err := run(); err == nil {
		t.Fatal("closed plugin scope reopened")
	}
}

type recordedWorkspace struct {
	*pluginhost.Recorder
	pluginhost.MetadataSource
}

func TestWorkspaceComputationSharesReadsAcrossModules(t *testing.T) {
	p, config, source := goWorkspaceInputs(t)
	config.Tools = map[string]string{"go": "1.26"}
	source["go.work"] += "use ./c\n"
	source["c/go.mod"] = "module example.com/c\ngo 1.26\n"
	source["go.work.sum"] = "example.com/x v1.0.0 h1:A=\n"
	recorder := &pluginhost.Recorder{Source: source}
	fixture := recordedWorkspace{recorder, repositoryView{metadata: metadataIndex{
		{"", "go", "go.work"}: {content: []byte(`{"Go":"1.26","Use":[{"DiskPath":"./a"},{"DiskPath":"./b"},{"DiskPath":"./c"}]}`)},
	}}}
	view := sharedSource{Source: fixture, scope: &sharedScope{ctx: t.Context()}}
	var wg sync.WaitGroup
	for _, root := range []string{"a", "b"} {
		wg.Go(func() {
			reads, err := p.Call(t.Context(), view, "Analyze", &pluginv1.AnalyzeRequest{Roots: []string{root}, Context: config}, &pluginv1.AnalyzeResponse{})
			if err != nil {
				t.Error(err)
				return
			}
			if countFileReads(reads, "go.work.sum") != 1 || countFileReads(reads, "c/go.mod") != 1 {
				t.Errorf("%s missing shared evidence: %v", root, reads)
			}
		})
	}
	wg.Wait()
	for _, file := range []string{"go.work.sum", "c/go.mod"} {
		if got := countFileReads(recorder.Reads(), file); got != 1 {
			t.Errorf("read %s %d times", file, got)
		}
	}
	source["go.work.sum"] = "bad line\n"
	_, err := p.Call(t.Context(), sharedSource{Source: fixture, scope: &sharedScope{ctx: t.Context()}}, "Analyze", &pluginv1.AnalyzeRequest{Roots: []string{"a"}, Context: config}, &pluginv1.AnalyzeResponse{})
	var failure *pluginhost.Error
	if !errors.As(err, &failure) || failure.Reason != "INVALID_MANIFEST" {
		t.Fatalf("changed workspace lock: %v", err)
	}
}

func countFileReads(reads []pluginhost.Read, file string) int {
	n := 0
	for _, r := range reads {
		if r.Import == "read" && r.Argument == file {
			n++
		}
	}
	return n
}

// A new matching lock invalidates both answers, even when neither project
// read the new path by name in the previous revision.
func TestWorkspaceComputationTracksNewAndRemovedLocks(t *testing.T) {
	ctx := t.Context()
	plugin, config, files := goWorkspaceInputs(t)
	src := &counted{files: files}
	answers := &Answers{}
	check := func(wantHit, invalid bool) {
		t.Helper()
		scopes := replayScopes{}
		for _, root := range []string{"a", "b"} {
			req := &pluginv1.AnalyzeRequest{Roots: []string{root}, Context: config}
			view := scopes.view(ctx, src, "", 0)
			view.metadata = metadataIndex{{"", "go", "go.work"}: {content: []byte(`{"Go":"1.26","Use":[{"DiskPath":"./a"},{"DiskPath":"./b"}]}`)}}
			hit, err := answers.ask(ctx, plugin, view, "Analyze", req, &pluginv1.AnalyzeResponse{})
			var failure *pluginhost.Error
			if hit != wantHit || invalid && (!errors.As(err, &failure) || failure.Reason != "INVALID_MANIFEST") || !invalid && err != nil {
				t.Fatalf("%s: hit %v, error %v", root, hit, err)
			}
		}
	}
	check(false, false)
	check(true, false)
	src.files["c/go.sum"] = "bad line\n"
	check(false, true)
	src.files["c/go.sum"] = "example.com/z v1.0.0 h1:A=\n"
	check(false, false)
	check(true, false)
	delete(src.files, "c/go.sum")
	check(false, false)
}
