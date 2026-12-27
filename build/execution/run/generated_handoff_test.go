package run

import (
	"context"
	"slices"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/model"
	"github.com/frontseat-dev/frontseat/build/engine/pattern"
	"github.com/frontseat-dev/frontseat/build/engine/plan"
	"github.com/frontseat-dev/frontseat/build/engine/source"
	"github.com/frontseat-dev/frontseat/build/execution"
	"github.com/frontseat-dev/frontseat/build/execution/cache"
	"github.com/frontseat-dev/frontseat/build/execution/schedule"
)

type listing struct {
	execution.Executor
	files map[string]execution.Held
}

func (l *listing) List(context.Context, execution.Held) (map[string]execution.Held, error) {
	return l.files, nil
}

// everyFile is every file an action is handed, by where it is placed.
func everyFile(handed []schedule.Handed) map[string]execution.Held {
	files := map[string]execution.Held{}
	for _, each := range handed {
		for at, held := range each.Left {
			files[at] = held
		}
	}
	return files
}

func TestAGeneratedHandoffSelectsAndRemapsOnlyDeclaredFiles(t *testing.T) {
	producer := model.Label{Path: "api", Plugin: "buf", Name: "generate"}
	for _, tc := range []struct {
		name, repository, root, into string
		standalone                   bool
	}{
		{"own module", "", "api/gen/go", ".", true},
		{"transitive across repository", "apprepo", "app", ".deps/example/module", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			selected := execution.Held{Digest: execution.Digest{Hash: "selected", Size: 1}, Executable: true}
			grid := &listing{files: map[string]execution.Held{"pkg/a.pb.go": selected, "pkg/a_test.pb.go": {Digest: execution.Digest{Hash: "test", Size: 1}}}}
			runner := Runner{Answers: &cache.Remembering{Executor: grid}}
			claim := plan.GeneratedSource{ProjectRoot: "api", Directory: "api/gen/go", Output: "out/", Producer: producer, Patterns: []string{"**/*.pb.go"}}
			action := plan.Action{Repository: tc.repository, ProjectRoot: tc.root, ArtifactOnly: []model.Label{producer}, Artifacts: []plan.ArtifactInput{{Source: claim, Into: tc.into, Patterns: []string{"**/*.go", "!**/*_test.pb.go"}, Generated: []pattern.Selection{{{"**/*.go"}}}}}}
			handed := []schedule.Handed{{From: producer, Left: map[string]execution.Held{"main/api/out": {Directory: true, Digest: execution.Digest{Hash: "tree", Size: 1}}, "main/api/secret": {Digest: execution.Digest{Hash: "other", Size: 1}}}}}
			got, err := runner.generated(t.Context(), source.Tree{Paths: map[string]string{"": "main", "apprepo": "checkout"}}, action, handed)
			if err != nil {
				t.Fatal(err)
			}
			files := everyFile(got)
			if len(files) != 1 {
				t.Fatalf("extra transferred output: %v", files)
			}
			want := "main/api/gen/go/pkg/a.pb.go"
			if tc.repository != "" {
				want = "checkout/app/.deps/example/module/pkg/a.pb.go"
			}
			if files[want] != selected {
				t.Fatalf("output not remapped with its mode: %v", files)
			}
		})
	}
}

// An action that names one output of a producer, and whose inputs also
// select that producer's generated source, is handed both: the output it
// named, and the generated files, found in all the producer left. What
// it named nothing of is not handed. The control is the same action
// naming nothing: it is handed the generated files alone.
func TestNamingOneOutputOfAProducerHidesNoneOfItsGeneratedSource(t *testing.T) {
	producer := model.Label{Path: "api", Plugin: "buf", Name: "generate"}
	generated := execution.Held{Digest: execution.Digest{Hash: "generated", Size: 1}}
	report := execution.Held{Directory: true, Digest: execution.Digest{Hash: "report", Size: 1}}
	grid := &listing{files: map[string]execution.Held{"pkg/a.pb.go": generated}}
	runner := Runner{Answers: &cache.Remembering{Executor: grid}}
	claim := plan.GeneratedSource{ProjectRoot: "api", Directory: "api/gen/go", Output: "out/", Producer: producer, Patterns: []string{"**/*.pb.go"}}
	binding := plan.ArtifactInput{Source: claim, Into: ".", Patterns: []string{"**/*.go"}, Generated: []pattern.Selection{{{"**/*.go"}}}}
	handed := []schedule.Handed{{From: producer, Left: map[string]execution.Held{
		"api/out":    {Directory: true, Digest: execution.Digest{Hash: "tree", Size: 1}},
		"api/report": report,
		"api/secret": {Digest: execution.Digest{Hash: "other", Size: 1}},
	}}}
	tree := source.Tree{Paths: map[string]string{"": "."}}
	for name, c := range map[string]struct {
		action plan.Action
		want   map[string]execution.Held
	}{
		"one output named beside the binding": {
			plan.Action{ProjectRoot: "api/gen/go", Artifacts: []plan.ArtifactInput{binding}, Needs: []model.Label{producer},
				Reads: []plan.Read{{From: producer, ProjectRoot: "api", Output: "report/"}}},
			map[string]execution.Held{"api/gen/go/pkg/a.pb.go": generated, "api/report": report},
		},
		"nothing named": {
			plan.Action{ProjectRoot: "api/gen/go", Artifacts: []plan.ArtifactInput{binding}, Needs: []model.Label{producer}, ArtifactOnly: []model.Label{producer}},
			map[string]execution.Held{"api/gen/go/pkg/a.pb.go": generated},
		},
	} {
		got, err := runner.generated(t.Context(), tree, c.action, handed)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		files := everyFile(got)
		if len(files) != len(c.want) {
			t.Errorf("%s: handed %v, want %v", name, files, c.want)
		}
		for at, held := range c.want {
			if files[at] != held {
				t.Errorf("%s: %s is %v, want %v", name, at, files[at], held)
			}
		}
	}
}

// What an action names of what another left is all it is handed of it:
// one output where it named one, nothing where that was not left, and
// all of it where it named the action.
func TestAnActionIsHandedWhatItNamedAndNothingElse(t *testing.T) {
	producer := model.Label{Path: "lab/a", Plugin: "custom", Name: "both"}
	other := model.Label{Path: "lab/b", Plugin: "custom", Name: "write"}
	made, spare := execution.Held{Digest: execution.Digest{Hash: "made", Size: 1}}, execution.Held{Digest: execution.Digest{Hash: "spare", Size: 1}}
	handed := []schedule.Handed{
		{From: producer, Left: map[string]execution.Held{"lab/a/made": made, "lab/a/spare": spare}},
		{From: other, Left: map[string]execution.Held{"lab/b/made": made}},
	}
	tree := source.Tree{Paths: map[string]string{"lab": "lab"}}
	read := func(output string) plan.Read {
		return plan.Read{From: producer, Repository: "lab", ProjectRoot: "a", Output: output}
	}
	for name, c := range map[string]struct {
		reads []plan.Read
		want  []string
	}{
		"one output":                 {[]plan.Read{read("made/")}, []string{"lab/a/made", "lab/b/made"}},
		"two outputs":                {[]plan.Read{read("made/"), read("spare/")}, []string{"lab/a/made", "lab/a/spare", "lab/b/made"}},
		"the action":                 {[]plan.Read{read("")}, []string{"lab/a/made", "lab/a/spare", "lab/b/made"}},
		"an output it did not leave": {[]plan.Read{read("absent/")}, []string{"lab/b/made"}},
	} {
		var got []string
		for _, each := range selected(tree, plan.Action{Reads: c.reads}, handed) {
			for at := range each.Left {
				got = append(got, at)
			}
		}
		slices.Sort(got)
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: handed %v, want %v", name, got, c.want)
		}
	}
}

// A claim bound beneath a module's root hands its files where the claim is
// in the module, and selects them by the module's patterns from there: an
// exclusion of the module's that names the claim's place holds, beside the
// file it does not exclude.
func TestAClaimBeneathAModuleIsPlacedWhereItIsInTheModule(t *testing.T) {
	producer := model.Label{Path: "api", Plugin: "buf", Name: "generate/lib"}
	kept := execution.Held{Digest: execution.Digest{Hash: "kept", Size: 1}}
	grid := &listing{files: map[string]execution.Held{"hello/v1/hello.pb.go": kept, "skip/v1/skip.pb.go": {Digest: execution.Digest{Hash: "skipped", Size: 1}}}}
	runner := Runner{Answers: &cache.Remembering{Executor: grid}}
	claim := plan.GeneratedSource{ProjectRoot: "api", Directory: "lib/gen", Output: ".gen-lib/lib/gen/", Producer: producer, Patterns: []string{"**/*.pb.go"}}
	action := plan.Action{ProjectRoot: "lib", ArtifactOnly: []model.Label{producer}, Artifacts: []plan.ArtifactInput{{Source: claim, Into: ".", Within: "gen", Patterns: []string{"**/*.go", "!gen/skip/**"}, Generated: []pattern.Selection{{{"**/*.go"}}}}}}
	handed := []schedule.Handed{{From: producer, Left: map[string]execution.Held{"api/.gen-lib/lib/gen": {Directory: true, Digest: execution.Digest{Hash: "tree", Size: 1}}}}}
	got, err := runner.generated(t.Context(), source.Tree{Paths: map[string]string{"": "."}}, action, handed)
	if err != nil {
		t.Fatal(err)
	}
	files := everyFile(got)
	if len(files) != 1 || files["lib/gen/hello/v1/hello.pb.go"] != kept {
		t.Fatalf("handed %v", files)
	}
}

// A generated source bound where its producer left it, beside the same
// output read whole, is the same bytes at the same place: what is read
// whole holds it, and the action is handed that alone. The control is
// the binding placed elsewhere, handed beside it.
func TestABindingPlacedWhereItsProducerLeftItIsHeldByTheOutputReadWhole(t *testing.T) {
	producer := model.Label{Path: "api", Plugin: "buf", Name: "generate"}
	generated := execution.Held{Digest: execution.Digest{Hash: "generated", Size: 1}}
	out := execution.Held{Directory: true, Digest: execution.Digest{Hash: "tree", Size: 1}}
	runner := Runner{Answers: &cache.Remembering{Executor: &listing{files: map[string]execution.Held{"pkg/a.pb.go": generated}}}}
	claim := plan.GeneratedSource{ProjectRoot: "api", Directory: "api/out", Output: "out/", Producer: producer, Patterns: []string{"**/*.pb.go"}}
	handed := []schedule.Handed{{From: producer, Left: map[string]execution.Held{"api/out": out}}}
	tree := source.Tree{Paths: map[string]string{"": "."}}
	for into, want := range map[string]map[string]execution.Held{
		"out":   {"api/out": out},
		"other": {"api/out": out, "api/other/pkg/a.pb.go": generated},
	} {
		action := plan.Action{ProjectRoot: "api", Needs: []model.Label{producer},
			Reads:     []plan.Read{{From: producer, ProjectRoot: "api", Output: "out/"}},
			Artifacts: []plan.ArtifactInput{{Source: claim, Into: into, Patterns: []string{"**/*.go"}, Generated: []pattern.Selection{{{"**/*.go"}}}}}}
		got, err := runner.generated(t.Context(), tree, action, handed)
		if err != nil {
			t.Fatal(err)
		}
		together, clash, err := runner.together(t.Context(), got)
		if err != nil || clash != "" {
			t.Fatalf("into %s: %s %v", into, clash, err)
		}
		if len(together) != len(want) {
			t.Errorf("into %s: handed %v, want %v", into, together, want)
		}
		for at, held := range want {
			if together[at] != held {
				t.Errorf("into %s: %s is %v, want %v", into, at, together[at], held)
			}
		}
	}
}
