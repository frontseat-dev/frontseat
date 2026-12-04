package evaluate

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/engine/source"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"
	"github.com/frontseat-dev/frontseat/testsupport/testpins"
	"google.golang.org/protobuf/proto"
)

// embedding is a workspace of two Go modules: lib, whose package embeds
// a file beneath a directory whose name begins with a dot, beside one
// nothing embeds and a README nothing reads, and app, which requires
// lib.
func embedding(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	testpins.Go(t, root)
	for name, content := range map[string]string{
		"frontseat.yaml":         "plugins: {go: {}}\n",
		"lib/go.mod":             "module example.com/lib\n\ngo 1.27\n",
		"lib/lib.go":             "package lib\n\nimport _ \"embed\"\n\n//go:embed .well-known/x.json\nvar X string\n",
		"lib/.well-known/x.json": "{}\n",
		"lib/.cache/c.txt":       "nothing embeds it\n",
		"lib/README.md":          "nothing reads it\n",
		"app/go.mod":             "module example.com/app\n\ngo 1.27\n\nrequire example.com/lib v0.0.0\n",
		"app/main.go":            "package main\n\nimport _ \"example.com/lib\"\n\nfunc main() {}\n",
	} {
		retainedWrite(t, root, name, content)
	}
	return root
}

// handedOf is what an action is handed of the project at root, as the
// files a worker is given of it.
func handedOf(t *testing.T, src Source, out Evaluation, label, root string) []string {
	t.Helper()
	action := readinessAction(t, out.Actions, label)
	var files []string
	for _, handed := range action.Handed {
		if handed.Root != root {
			continue
		}
		selected, err := src.Within(t.Context(), handed.Repository, handed.Root, handed.Patterns)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, selected...)
	}
	return files
}

// What a module's package embeds from beneath a directory whose name
// begins with a dot is handed to a module that requires it, by name, and
// the rest of what it holds that its packages neither compile nor embed
// is not: a README, and a file beneath a dot directory nothing embeds,
// each the control, so that a change to either is nothing to what
// requires it.
func TestWhatADependencyEmbedsBeneathADotDirectoryIsHandedAndNothingElseOfIt(t *testing.T) {
	r := newReadiness(t, embedding(t), "go")
	src := retainedTake(t, &source.Keeper{}, r.root)
	out, err := goPlanned(t.Context(), src, r.plugins, &Answers{}, typev1.Profile_PROFILE_DEVELOPMENT, nil)
	if err != nil {
		t.Fatal(err)
	}
	handed := handedOf(t, src, out, "//app:go.compile", "lib")
	for _, want := range []string{"lib/.well-known/x.json", "lib/go.mod", "lib/lib.go"} {
		if !slices.Contains(handed, want) {
			t.Errorf("app's compile is handed %q of lib, want %s among it", handed, want)
		}
	}
	for _, unwanted := range []string{"lib/README.md", "lib/.cache/c.txt"} {
		if slices.Contains(handed, unwanted) {
			t.Errorf("app's compile is handed %q of lib, want no %s", handed, unwanted)
		}
	}
}

// handing answers as the plugins do, but for the Plan of the Go module
// at root, which it has hand over the files named besides.
type handing struct {
	asking
	root  string
	files []string
}

func (h handing) askObserved(ctx context.Context, plugin *pluginhost.Plugin, view repositoryView, method string, request, response proto.Message) (bool, []pluginhost.Read, error) {
	again, reads, err := h.asking.askObserved(ctx, plugin, view, method, request, response)
	answer, planned := response.(*pluginv1.PlanResponse)
	if !planned || err != nil || request.(*pluginv1.PlanRequest).GetRoot() != h.root {
		return again, reads, err
	}
	kept := answer.GetPlannedInterface().GetKeep()
	if kept == nil {
		return again, reads, fmt.Errorf("the Plan of %s did not keep what Analyze said", h.root)
	}
	if len(kept.GetFiles()) == 0 {
		kept.Files = []*pluginv1.HandedFiles{{Coordinate: &pluginv1.Coordinate{Ecosystem: "go", Name: "example.com/" + h.root}}}
	}
	kept.Files[0].Files = append(kept.Files[0].Files, h.files...)
	return again, reads, err
}

// A file a Plan hands over by name is one of its project: one that is
// not there, and one of a module nested in it, which is that module's,
// are refused by name, naming the file. The control is a file of the
// project that is there, which is handed.
func TestAFileAPlanHandsThatIsNoneOfItsProjectsIsRefused(t *testing.T) {
	root := embedding(t)
	retainedWrite(t, root, "lib/inner/go.mod", "module example.com/lib/inner\n\ngo 1.27\n")
	retainedWrite(t, root, "lib/inner/x.txt", "the nested module's\n")
	r := newReadiness(t, root, "go")
	planned := func(files ...string) (Source, Evaluation, error) {
		src := retainedTake(t, &source.Keeper{}, r.root)
		out, err := goPlanned(t.Context(), src, r.plugins, handing{asking: &Answers{}, root: "lib", files: files}, typev1.Profile_PROFILE_DEVELOPMENT, nil)
		return src, out, err
	}
	for file, says := range map[string]string{
		"missing.txt": "hands over missing.txt with example.com/lib, which is no file of it",
		"inner/x.txt": "hands over inner/x.txt with example.com/lib, which is of the project at lib/inner nested in it",
	} {
		if _, _, err := planned(file); err == nil || !strings.Contains(err.Error(), says) {
			t.Errorf("%s: %v, want it refused saying %q", file, err, says)
		}
	}
	src, out, err := planned("README.md")
	if err != nil {
		t.Fatalf("the control: %v", err)
	}
	if handed := handedOf(t, src, out, "//app:go.compile", "lib"); !slices.Contains(handed, "lib/README.md") {
		t.Errorf("the control: app's compile is handed %q of lib, want the README its Plan named", handed)
	}
}
