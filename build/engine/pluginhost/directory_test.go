package pluginhost_test

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/engine/source"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
)

type snapshotSource struct{ snapshot *source.Snapshot }

func (s snapshotSource) Read(ctx context.Context, path string) ([]byte, bool, error) {
	return s.snapshot.Read(ctx, "", path)
}
func (s snapshotSource) Glob(ctx context.Context, directory string, patterns []string) ([]string, error) {
	return s.snapshot.Within(ctx, "", directory, patterns)
}

// A module's evaluation is given its own directory, by its name, and
// nothing of a neighbour whose name its root would match as a pattern;
// analysis reads no Go file of either, since what is built and embedded
// is the go command's to say. The control is a root that is no pattern.
func TestAnEvaluationIsGivenItsProjectsDirectoryByItsName(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, root string
		neighbor   bool
	}{
		{"ordinary-control", "ordinary", false},
		{"literal-brackets", "pkg[1]", false},
		{"literal-brackets-with-neighbor", "pkg[1]", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			checkout := t.TempDir()
			files := map[string]string{
				c.root + "/go.mod":    "module example.com/hello\n\ngo 1.27\n",
				c.root + "/main.go":   "package main\nimport _ \"embed\"\n//go:embed asset.txt\nvar asset string\nfunc main() {}\n",
				c.root + "/asset.txt": "correct-project-asset",
			}
			if c.neighbor {
				files["pkg1/main.go"] = "package main\nimport _ \"embed\"\n//go:embed wrong.txt\nvar wrong string\n"
				files["pkg1/wrong.txt"] = "wrong-project-asset"
			}
			for name, content := range files {
				path := filepath.Join(checkout, name)
				if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(content), 0644); err != nil {
					t.Fatal(err)
				}
			}
			snapshot, err := new(source.Keeper).Take(t.Context(), source.Tree{Root: checkout, Paths: map[string]string{"": "."}})
			if err != nil {
				t.Fatal(err)
			}
			plugin := load(t)
			reply := new(pluginv1.AnalyzeResponse)
			reads, err := plugin.Call(t.Context(), snapshotSource{snapshot}, "Analyze", &pluginv1.AnalyzeRequest{Context: goContext(), Roots: []string{c.root}}, reply)
			if err != nil {
				t.Fatal(err)
			}
			if err := pluginhost.CheckAnalysis("go", []string{c.root}, reply); err != nil {
				t.Fatal(err)
			}
			project := reply.GetAnalyses()[0].GetProjects()[0]
			evaluations := 0
			for _, action := range project.GetActions() {
				// What a module is built of, whole, and the graph of
				// modules it is built with, are listed over the whole
				// repository, under its workspace; whether it has
				// directives is asked of its Go files alone.
				if action.GetEvaluate() == nil || strings.HasPrefix(action.GetName(), "evaluate/graph/") || action.GetName() == "evaluate/modules" || action.GetName() == "evaluate/generate" {
					continue
				}
				evaluations++
				sets := map[string][]*pluginv1.Input{}
				for _, set := range project.GetInputSets() {
					sets[set.GetName()] = set.GetInputs()
				}
				resolved, err := pluginhost.ResolveInputs(action.GetInputs(), sets)
				if err != nil {
					t.Fatal(err)
				}
				patterns, _ := pluginhost.SplitInputs(resolved)
				given, err := snapshot.Within(t.Context(), "", c.root, patterns)
				if err != nil {
					t.Fatal(err)
				}
				if !slices.Contains(given, c.root+"/asset.txt") || !slices.Contains(given, c.root+"/main.go") {
					t.Errorf("%s is given %v, want its module's files, what they embed among them", action.GetName(), given)
				}
				for _, file := range given {
					if strings.HasPrefix(file, "pkg1/") {
						t.Errorf("%s is given its neighbour's %s", action.GetName(), file)
					}
				}
			}
			if evaluations != 2 {
				t.Errorf("%d evaluations, want one for each worker's platform", evaluations)
			}
			for _, read := range reads {
				if read.Import == "read" && strings.HasSuffix(read.Argument, ".go") {
					t.Errorf("analysis read %s: which files are built is the go command's to say", read.Argument)
				}
			}
		})
	}
}
