package service

import (
	"context"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/frontseat-dev/frontseat/build/execution"
	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
	"google.golang.org/protobuf/proto"
)

// Expose the test grid's prepared key on the build API. Give outputs
// distinct identities so a stale producer can affect its consumers.
type differentialGrid struct{ asking }

func (g differentialGrid) Prepare(ctx context.Context, action execution.Action) (execution.Prepared, error) {
	p, err := g.asking.Prepare(ctx, action)
	if err != nil {
		return execution.Prepared{}, err
	}
	run, key := p.Execute, p.Key
	p.Execute = func(ctx context.Context) (execution.Result, error) {
		result, err := run(ctx)
		result.Action.Hash = key
		for path, file := range result.Outputs {
			file.Digest.Hash = digest([]byte(key + path))
			result.Outputs[path] = file
		}
		return result, err
	}
	return p, nil
}

type buildEvidence struct {
	projects *buildv1.ListProjectsResponse
	plan     []*buildv1.BuildEvent_Planned
	results  map[string]*buildv1.ActionResult
}

func evidenceOf(t *testing.T, c clients) buildEvidence {
	t.Helper()
	run := retainedRun(t, c, &buildv1.CreateBuildRequest{})
	got := buildEvidence{results: make(map[string]*buildv1.ActionResult)}
	for _, event := range events(t, c.builds, run.Id, 0) {
		if part := event.GetPlanned(); part != nil {
			got.plan = append(got.plan, part)
		}
		if a := event.GetActionFinished().GetResult(); a != nil {
			if a.GetActionDigest().GetHash() == "" || got.results[a.Label] != nil {
				t.Fatalf("missing digest or duplicate result for %s", a.Label)
			}
			// Worker timings and cache provenance belong to this attempt.
			a.StartTime, a.Duration, a.WorkerTime, a.QueueTime = nil, nil, nil, nil
			a.Provenance = buildv1.Provenance_PROVENANCE_UNSPECIFIED
			got.results[a.Label] = a
		}
	}
	if len(got.plan) == 0 || len(got.results) == 0 || len(got.results) != int(run.GetCounts().GetPassed()) {
		t.Fatal("build stream did not contain a complete successful plan")
	}
	projects, err := c.graph.ListProjects(t.Context(), &buildv1.ListProjectsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	got.projects = projects
	return got
}

func TestIncrementalBuildMatchesCleanDaemonAfterEdits(t *testing.T) {
	root := twoModules(t)
	start := func(t *testing.T) clients { return serve(t, differentialGrid{}, root, true) }
	rng := rand.New(rand.NewPCG(91, 17))
	linked, extra := false, false
	body, provider := 0, 0
	writeMain := func() {
		imports := ""
		if linked {
			imports = "import _ \"example.com/other\"\n"
		}
		write(t, root, "hello/main.go", fmt.Sprintf("package main\n%sfunc main() { println(%d) }\n", imports, body))
	}
	writeProvider := func() {
		write(t, root, "other/main.go", fmt.Sprintf("package other\nconst Value = %d\n", provider))
	}
	writeMain()
	writeProvider()
	warm := start(t)
	previous := evidenceOf(t, warm)
	if run := retainedRun(t, warm, &buildv1.CreateBuildRequest{}); run.GetCost().GetActionsExecuted() != 0 {
		t.Fatal("unchanged control did not reuse the first build")
	}
	// Shuffle each group of edits independently. The second edit of each
	// kind restores its initial input in a different dependency context.
	edits := []string{"provider", "dependency", "body", "file"}
	for round := range 2 {
		for _, i := range rng.Perm(len(edits)) {
			switch edits[i] {
			case "body":
				body = 1 - body
				writeMain()
			case "provider":
				provider = 1 - provider
				writeProvider()
			case "file":
				extra = !extra
				if extra {
					write(t, root, "hello/extra.go", "package main\nconst Extra = 1\n")
				} else if err := os.Remove(filepath.Join(root, "hello/extra.go")); err != nil {
					t.Fatal(err)
				}
			case "dependency":
				linked = !linked
				manifest := "module example.com/hello\n\ngo 1.27\n"
				if linked {
					manifest += "\nrequire example.com/other v0.0.0\n"
				}
				write(t, root, "hello/go.mod", manifest)
				writeMain()
			}
			// Always replay the prefix, even with -run selecting a single step.
			got := evidenceOf(t, warm)
			t.Run(fmt.Sprintf("%d/%s", round, edits[i]), func(t *testing.T) {
				clean := evidenceOf(t, start(t))
				hasEdge := false
				for _, project := range clean.projects.Projects {
					for _, req := range project.Requires {
						if req.GetProviderProject().GetRoot() == "other" {
							hasEdge = true
						}
					}
				}
				if hasEdge != linked {
					t.Fatalf("clean graph contains dependency on other = %t, want %t", hasEdge, linked)
				}
				if !proto.Equal(got.projects, clean.projects) || !slices.EqualFunc(got.plan, clean.plan, func(a, b *buildv1.BuildEvent_Planned) bool { return proto.Equal(a, b) }) {
					t.Fatal("incremental project graph or streamed plan differs from a clean daemon")
				}
				if len(got.results) != len(clean.results) {
					t.Fatal("incremental and clean builds reported different action counts")
				}
				changed := false
				for label, want := range clean.results {
					if !proto.Equal(got.results[label], want) {
						t.Fatalf("%s differs from clean build\ngot %v\nwant %v", label, got.results[label], want)
					}
					changed = changed || !proto.Equal(previous.results[label].GetActionDigest(), want.ActionDigest)
				}
				if !changed {
					t.Fatal("edit changed no action digest")
				}
			})
			previous = got
		}
	}
}
