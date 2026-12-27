package plan

import (
	"slices"
	"strings"
	"testing"

	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
)

// sharedBuild is a shared build of the repository lab, which leaves a
// cache in its home.
func sharedBuild(name string) Action {
	action := leaving("lab", "go", name, []string{"~/.cache/go-build/"})
	action.Declared.Kind = &pluginv1.Action_SharedBuild{SharedBuild: &pluginv1.SharedBuild{}}
	return action
}

// A shared build runs only where an action the run asked for reads it:
// asked for by a kind or a directory, by nothing at all, by its own
// name or by its own label, it is not run, and two projects that read it are given the one
// action. The control is a shared fetch, which a run of everything and
// a run of its kind still run, and the same shared build read by what
// is asked for.
func TestASharedBuildRunsOnlyWhereWhatTheRunAskedForReadsIt(t *testing.T) {
	std := sharedBuild("compile/std")
	unused := sharedBuild("compile/std-unoptimized")
	fetch := sharedLeaving("lab", "go", "fetch/x.com/m@v1", "~/go/pkg/mod/x.com/m@v1/")
	a := leaving("lab/a", "go", "lint", nil, pluginRef("lab/a", "go", ":compile/std"))
	b := leaving("lab/b", "go", "lint", nil, pluginRef("lab/b", "go", ":compile/std"))
	actions := []Action{std, unused, fetch, a, b}
	if err := Resolve(actions); err != nil {
		t.Fatal(err)
	}
	ran := func(targets, only []string) []string {
		t.Helper()
		runs, _, err := Of(actions, nil, targets, only)
		if err != nil {
			t.Fatalf("%v %v: %v", targets, only, err)
		}
		var labels []string
		for _, action := range runs {
			labels = append(labels, action.Label.String())
		}
		return labels
	}
	for _, run := range []struct {
		name          string
		targets, only []string
	}{
		{"everything", nil, nil},
		{"lint", nil, []string{"lint"}},
		{"a directory", []string{"./lab/a"}, nil},
	} {
		labels := ran(run.targets, run.only)
		if slices.Contains(labels, unused.Label.String()) {
			t.Errorf("a run of %s runs %s, which nothing it asked for reads: %v", run.name, unused.Label, labels)
		}
		// What is asked for reads the one shared build, and is given it
		// once, whichever projects read it.
		if got := count(labels, std.Label.String()); got != 1 {
			t.Errorf("a run of %s runs %s %d times: %v", run.name, std.Label, got, labels)
		}
	}
	// The control: a shared fetch is still run by a run of everything
	// and by a run of its kind, as it was.
	for _, only := range [][]string{nil, {"fetch"}} {
		if labels := ran(nil, only); !slices.Contains(labels, fetch.Label.String()) {
			t.Errorf("a run of %v does not run the shared fetch: %v", only, labels)
		}
	}
	// No name asks for one: a run of its name alone is refused as a
	// run of a name no action has, and the label of its kind, of a
	// project at the repository's root, points at the project's own
	// actions of that kind and not at it. The control is the project's
	// own compile, which that label points at.
	if _, _, err := Of(actions, nil, nil, []string{"compile/std"}); err == nil {
		t.Error("a run of a shared build's name alone was not refused")
	}
	root := leaving("lab", "go", "compile", nil, pluginRef("lab", "go", ":compile/std"))
	withRoot := []Action{sharedBuild("compile/std"), sharedBuild("compile/std-unoptimized"), root}
	if err := Resolve(withRoot); err != nil {
		t.Fatal(err)
	}
	runs, _, err := Of(withRoot, nil, []string{"//lab:go.compile"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var labels []string
	for _, action := range runs {
		labels = append(labels, action.Label.String())
	}
	if !slices.Contains(labels, "//lab:go.compile") || slices.Contains(labels, "//lab:go.compile/std-unoptimized") {
		t.Errorf("the label of the kind compile, at the repository's root, runs %v", labels)
	}
	// Nor does its own label: pointed at, it is refused by name, as
	// asked for by nothing. The control is the label of what reads it,
	// which brings it.
	if _, _, err := Of(actions, nil, []string{unused.Label.String()}, nil); err == nil || !strings.Contains(err.Error(), "is a shared build") {
		t.Errorf("pointed at by its label, %s: %v, want it refused as a shared build", unused.Label, err)
	}
	if labels := ran([]string{a.Label.String()}, nil); !slices.Contains(labels, std.Label.String()) {
		t.Errorf("pointed at what reads it, %s is not run: %v", std.Label, labels)
	}
}

// count is how many times a label is among labels.
func count(labels []string, label string) int {
	n := 0
	for _, each := range labels {
		if each == label {
			n++
		}
	}
	return n
}

// What a shared build leaves is read by its name alone: a project at
// the repository's root that leaves the same place keeps it its own,
// so that a catalog file that reads that place, as it read it before
// any shared build was declared, still names the project's action. The
// control is the shared build read by its name, which names it.
func TestWhatASharedBuildLeavesIsReadByItsNameAlone(t *testing.T) {
	std := sharedBuild("compile/std")
	layer := leaving("lab", "go", "compile-dependencies", []string{"~/.cache/go-build/"}, pluginRef("lab", "go", ":compile/std"))
	report := leaving("lab", "custom", "report", nil, catalogRef("", ":~/.cache/go-build/"))
	actions := []Action{std, layer, report}
	if err := Resolve(actions); err != nil {
		t.Fatal(err)
	}
	if reads := actions[2].Reads; len(reads) != 1 || reads[0].From != layer.Label {
		t.Errorf("the catalog's read of the place reads %v, want the project's own %s", reads, layer.Label)
	}
	if reads := actions[1].Reads; len(reads) != 1 || reads[0].From != std.Label {
		t.Errorf("the layer's read of the shared build by its name reads %v, want %s", reads, std.Label)
	}
}
