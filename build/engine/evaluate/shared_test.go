package evaluate

import (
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

func TestWorkspaceComputationSharesReadsAcrossModules(t *testing.T) {
	p, config, source := goWorkspaceInputs(t)
	source["go.work.sum"] = "example.com/x v1.0.0 h1:A=\n"
	recorder := &pluginhost.Recorder{Source: source}
	view := sharedSource{Source: recorder, scope: &sharedScope{ctx: t.Context()}}
	var wg sync.WaitGroup
	for _, root := range []string{"a", "b"} {
		wg.Go(func() {
			reads, err := p.Call(t.Context(), view, "Analyze", &pluginv1.AnalyzeRequest{Roots: []string{root}, Context: config}, &pluginv1.AnalyzeResponse{})
			if err != nil {
				t.Error(err)
				return
			}
			if countSum(reads) != 1 {
				t.Errorf("%s missing shared evidence: %v", root, reads)
			}
		})
	}
	wg.Wait()
	if got := countSum(recorder.Reads()); got != 1 {
		t.Errorf("read workspace lock %d times", got)
	}
	source["go.work.sum"] = "bad line\n"
	_, err := p.Call(t.Context(), sharedSource{Source: source, scope: &sharedScope{ctx: t.Context()}}, "Analyze", &pluginv1.AnalyzeRequest{Roots: []string{"a"}, Context: config}, &pluginv1.AnalyzeResponse{})
	var failure *pluginhost.Error
	if !errors.As(err, &failure) || failure.Reason != "INVALID_MANIFEST" {
		t.Fatalf("changed workspace lock: %v", err)
	}
}

func countSum(reads []pluginhost.Read) int {
	n := 0
	for _, r := range reads {
		if r.Import == "read" && r.Argument == "go.work.sum" {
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
			hit, err := answers.ask(ctx, plugin, scopes.view(ctx, src, "", 0), "Analyze", req, &pluginv1.AnalyzeResponse{})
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
