package build

import (
	"maps"
	"slices"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/engine/catalog/catalogtest"
	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
)

func TestRetainedBuildFiltersAndGlobalRefusalThroughAPI(t *testing.T) {
	t.Parallel()
	root := oneModule(t)
	c, g := serveWithGraph(t, configuration{Workspace: root, Mounted: true, Executor: scripted{}})
	if _, err := g.ListProjects(t.Context(), &buildv1.ListProjectsRequest{}); err != nil {
		t.Fatal(err)
	}
	// The actions of a name, and what they wait for: a compile and a
	// lint are each given what the module is built with, compiled as
	// each has it, from what was listed.
	onlyOf := map[string][]string{
		"compile": {"//:go.compile/std-unoptimized", "//hello:go.compile", "//hello:go.compile-dependencies-unoptimized", "//hello:go.list-dependencies"},
		"format":  {"//hello:go.format"},
		"lint":    {"//:go.compile/std", "//hello:go.compile-dependencies", "//hello:go.lint", "//hello:go.list-dependencies"},
	}
	for _, only := range [][]string{{"compile"}, {"format"}, {"compile", "compile"}, nil, {"unknown"}, {"lint"}} {
		made, err := c.builds.CreateBuild(t.Context(), &buildv1.CreateBuildRequest{Targets: []string{"hello/"}, Only: only})
		if err != nil {
			t.Fatal(err)
		}
		got := wait(t, c.builds, made.Build.Id)
		listed := actions(t, c, got)
		if len(only) > 0 && only[0] == "unknown" {
			if got.GetExitCode() != buildv1.ExitCode_EXIT_CODE_BUILD_FAILURE || len(listed) != 0 {
				t.Fatalf("unknown filter accepted or executed actions: %v %v", got.GetFailure(), listed)
			}
			continue
		}
		if got.GetExitCode() != buildv1.ExitCode_EXIT_CODE_SUCCESS {
			t.Fatalf("filter %v: %v", only, got.GetFailure())
		}
		want := slices.Sorted(slices.Values(moduleActions("//hello")))
		if len(only) > 0 {
			want = onlyOf[only[0]]
		}
		if ran := slices.Sorted(maps.Keys(listed)); !slices.Equal(ran, want) {
			t.Fatalf("filter %v ran %v, want %v", only, ran, want)
		}
		if _, err := g.ListEntities(t.Context(), &buildv1.ListEntitiesRequest{}); err != nil {
			t.Fatal(err)
		}
	}
	write(t, root, "outside/catalog-info.yaml", catalogtest.Component("outside", catalogtest.Cycle))
	if _, err := g.ListProjects(t.Context(), &buildv1.ListProjectsRequest{}); err != nil {
		t.Fatalf("graph query incorrectly planned cycle: %v", err)
	}
	made, err := c.builds.CreateBuild(t.Context(), &buildv1.CreateBuildRequest{Targets: []string{"hello/"}, Only: []string{"compile"}})
	if err != nil {
		t.Fatal(err)
	}
	got := wait(t, c.builds, made.Build.Id)
	if got.GetExitCode() != buildv1.ExitCode_EXIT_CODE_BUILD_FAILURE || len(actions(t, c, got)) != 0 {
		t.Fatal("retained filtered run hid invalid actions outside target")
	}
	write(t, root, "outside/catalog-info.yaml", `apiVersion: backstage.io/v1alpha1
kind: Component
metadata:
  name: outside
spec:
  type: service
  lifecycle: experimental
  owner: team
`)
	repaired := retainedRun(t, c, &buildv1.CreateBuildRequest{Targets: []string{"hello/"}, Only: []string{"compile"}})
	if ran := slices.Sorted(maps.Keys(actions(t, c, repaired))); !slices.Equal(ran, onlyOf["compile"]) {
		t.Fatalf("repaired run did not select compile: %v", ran)
	}
}
