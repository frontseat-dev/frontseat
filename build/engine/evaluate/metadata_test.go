package evaluate

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/model"
	"github.com/frontseat-dev/frontseat/build/engine/plan"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
	"github.com/frontseat-dev/frontseat/build/engine/source"
	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"
)

func TestMetadataBatchesOnlyChangedManifests(t *testing.T) {
	plugins, root := evaluatingRoot(t)
	const app = "app/metadata.mod"
	const lib = "lib/metadata.mod"
	retainedWrite(t, root, app, "a")
	retainedWrite(t, root, lib, "b")
	files := new(source.Keeper)
	var asked []string
	grid := func(ctx context.Context, src Source, _ []plan.Action, actions []plan.Action) map[model.Label]Evaluated {
		out := map[model.Label]Evaluated{}
		for _, a := range actions {
			if a.Label.Name != "evaluate/metadata" {
				out[a.Label] = evaluatedOf("native lib/metadata.mod\n")
				continue
			}
			env := a.Declared.Command.Environment
			if env["GOTOOLCHAIN"] != "local" || env["GOWORK"] != "off" {
				t.Fatalf("metadata may select the toolchain or workspace of another file: %v", env)
			}
			var answer Evaluated
			for i, name := range a.Sources[0].Patterns {
				asked = append(asked, name)
				content, found, err := src.Read(ctx, a.Repository, name)
				if !found || err != nil {
					t.Fatalf("manifest %s: %v", name, err)
				}
				if len(a.Sources[0].Patterns) == 1 {
					if a.Declared.GetEvaluate().Directory != "" || a.Declared.Command.Arguments[0] != "go" {
						t.Fatal("single manifest did not use native stdout directly")
					}
					answer = evaluatedOf(string(content))
					continue
				}
				answer.Files = append(answer.Files, EvaluatedFile{Path: fmt.Sprintf("%s/%d", a.Declared.GetEvaluate().Directory, i+1), Content: content})
			}
			out[a.Label] = answer
		}
		return out
	}
	engine := &retainedEngine{plugins: plugins, answers: &Answers{}, retention: RetentionLimits{Records: 8192, WireBytes: 8 << 20}, grid: grid}
	expected := "b"
	check := func(want string) {
		t.Helper()
		asked = nil
		result, err := engine.operationSelected(t.Context(), retainedTake(t, files, root), typev1.Profile_PROFILE_DEVELOPMENT, nil, nil, projectFacts, nil)
		if err != nil {
			t.Fatal(err)
		}
		var printed string
		for _, action := range result.facts.Actions {
			if action.Label.Name == "compile" {
				args := action.Declared.Command.Arguments
				printed = args[len(args)-1]
			}
		}
		if printed != expected {
			t.Fatalf("planned with %q, want %q", printed, expected)
		}
		if got := strings.Join(asked, ","); got != want {
			t.Fatalf("ran metadata on %q, want %q", got, want)
		}
	}
	check(app + "," + lib)
	check("")
	retainedWrite(t, root, lib, "changed")
	expected = "changed"
	check(lib)
	retainedWrite(t, root, app, "different")
	check(app)
	retainedWrite(t, root, "mise.toml", "[env]\nMODE='a'\n")
	check(app + "," + lib)
	retainedWrite(t, root, "mise.toml", "[env]\nMODE='b'\n")
	check(app + "," + lib)
}

func TestMetadataObservationsStayWithThePluginAndRepository(t *testing.T) {
	plugins, _ := evaluatingRoot(t)
	plugin := plugins[0]
	const file = "lib/metadata.mod"
	index := metadataIndex{
		{"one", "evaluating", file}: {content: []byte("first")},
		{"two", "evaluating", file}: {content: []byte("second")},
		{"one", "other", file}:      {content: []byte("third")},
	}
	view := repositoryView{source: &counted{}, metadata: index, repository: "one"}
	value, err := plugin.Shared(t.Context(), view, file)
	if err != nil || string(value.Value) != "first" || len(value.Reads) != 1 {
		t.Fatalf("shared: %v %v", value, err)
	}
	for _, repo := range []string{"one", "two", "missing"} {
		view.repository = repo
		same, err := pluginhost.Same(t.Context(), view, value.Reads)
		if err != nil || same != (repo == "one") {
			t.Errorf("%s: replay=%v, %v", repo, same, err)
		}
	}
	for _, name := range []string{"metadata.mod", "other.mod"} {
		out := Evaluation{Generated: []plan.GeneratedSource{{Directory: "lib", Patterns: []string{name}}}, producerReads: []observedGeneration{{plugin: "evaluating", reads: value.Reads}}}
		err := checkGenerationDiscovery(t.Context(), view.source, &out)
		if (err != nil) != (name == "metadata.mod") {
			t.Errorf("generated %s: %v", name, err)
		}
	}
}

func TestMetadataRejectsIncompleteBatches(t *testing.T) {
	first := EvaluatedFile{Path: "_metadata/1", Content: []byte("one")}
	second := EvaluatedFile{Path: "_metadata/2", Content: []byte("two")}
	other := EvaluatedFile{Path: "_metadata/3"}
	for _, files := range [][]EvaluatedFile{{second, first}, {first}, {first, first}, {first, other}, {first, second, other}} {
		src := &counted{files: map[string]string{"a/go.mod": "a", "b/go.mod": "b"}}
		phase := metadataPhase{src: src, grid: func(_ context.Context, _ Source, _ []plan.Action, actions []plan.Action) map[model.Label]Evaluated {
			return map[model.Label]Evaluated{actions[0].Label: {Files: files}}
		}}
		d := &pluginv1.DescribeResponse{Name: "go", Metadata: []*pluginv1.MetadataProvider{{Filename: "go.mod", Tool: "go"}}}
		err := phase.prepare(t.Context(), repositoryView{source: src}, &pluginhost.Plugin{Description: d}, []*pluginv1.AnalyzeRequest{{Matched: []string{"a/go.mod", "b/go.mod"}}})
		if (err == nil) != (files[0].Path == second.Path) {
			t.Fatalf("%v: %v", files, err)
		}
	}
}

func TestEmbeddedMetadataUsesOneManifestAndNoGrid(t *testing.T) {
	plugin, config, files := goWorkspaceInputs(t)
	delete(files, "go.work")
	phase := metadataPhase{}
	req := &pluginv1.AnalyzeRequest{Roots: []string{"a"}, Matched: []string{"a/go.mod"}, Context: config}
	if err := phase.prepare(t.Context(), repositoryView{}, plugin, []*pluginv1.AnalyzeRequest{req}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"first", "second", "first"} {
		files["a/go.mod"] = "module example.org/" + name + "\n"
		response := new(pluginv1.AnalyzeResponse)
		reads, err := plugin.Call(t.Context(), files, "Analyze", req, response)
		if err != nil {
			t.Fatal(err)
		}
		if countFileReads(reads, "a/go.mod") != 1 || countFileReads(reads, "b/go.mod") != 0 || response.Analyses[0].Projects[0].Name != "example.org/"+name {
			t.Fatalf("%v: %v", reads, response)
		}
	}
}

func TestEmbeddedWarmupSkipsGeneratedManifests(t *testing.T) {
	plugin, _, _ := goWorkspaceInputs(t)
	src := &counted{files: map[string]string{}}
	phase := metadataPhase{src: src}
	view := repositoryView{source: generatedView{Source: src, generated: []plan.GeneratedSource{{Directory: "gen", Patterns: []string{"go.mod"}}}}}
	var requests []*pluginv1.AnalyzeRequest
	for _, root := range []string{"a", "b", "gen"} {
		file := root + "/go.mod"
		src.files[file] = "module example.org/" + root + "\n"
		requests = append(requests, &pluginv1.AnalyzeRequest{Matched: []string{file}})
	}
	if err := phase.prepare(t.Context(), view, plugin, requests); err != nil {
		t.Fatal(err)
	}
	if src.read != 2 {
		t.Fatalf("warmed %d files, want only a and b", src.read)
	}
}

func TestEmbeddedWarmupSplitsLargeReplies(t *testing.T) {
	plugin, _, _ := goWorkspaceInputs(t)
	src := &counted{files: map[string]string{}}
	// Each ampersand in the local directory becomes six bytes of JSON.
	replacements := "a => ./" + strings.Repeat("&", 360000) + "\n"
	for _, root := range []string{"a", "b"} {
		src.files[root+"/go.mod"] = "module example.org/" + root + "\nreplace (\n" + replacements + ")\n"
	}
	if err := plugin.WarmMetadata(t.Context(), repositoryView{source: src}, "modfile", []string{"a/go.mod", "b/go.mod"}); err != nil {
		t.Fatal(err)
	}
}
