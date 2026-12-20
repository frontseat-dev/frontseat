package evaluate

import (
	"slices"
	"strings"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/engine/config"
	"github.com/frontseat-dev/frontseat/build/engine/engine/plan"
	"github.com/frontseat-dev/frontseat/build/engine/engine/source"
	"github.com/frontseat-dev/frontseat/build/engine/model"
	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"
	"github.com/frontseat-dev/frontseat/testsupport/testforge"
)

// templated is a repository Buf builds, with Components the Backstage
// plugin reads: api's Buf workspace, whose template generates Go into
// gen/go; a template beneath examples, where no Buf workspace is; and
// one beneath a testdata directory, a fixture.
func templated(t *testing.T) *readiness {
	t.Helper()
	r := newReadiness(t, t.TempDir(), "buf", "backstage")
	for file, content := range map[string]string{
		"frontseat.yaml":              "plugins: {buf: {}, backstage: {}}\n",
		"api/catalog-info.yaml":       testforge.ConsentingComponent("api", ""),
		"api/buf.yaml":                "version: v2\n",
		"api/buf.gen.yaml":            "version: v2\nplugins:\n  - local: protoc-gen-go\n    out: gen/go\n",
		"api/hello/v1/hello.proto":    "syntax = \"proto3\";\npackage hello.v1;\n",
		"examples/catalog-info.yaml":  testforge.ConsentingComponent("examples", "    generated:\n      - directory: gen\n        files: [\"**/*.pb.go\"]\n"),
		"examples/buf.gen.yaml":       "version: v2\nplugins:\n  - local: protoc-gen-go\n    out: gen\n",
		"api/testdata/buf.gen.yaml":   "version: v2\nplugins:\n  - local: protoc-gen-go\n    out: gen\n",
		"examples/hello/v1/one.proto": "syntax = \"proto3\";\npackage hello.v1;\n",
	} {
		retainedWrite(t, r.root, file, content)
	}
	return r
}

func (r *readiness) evaluated() (Evaluation, error) {
	return Evaluate(r.t.Context(), retainedTake(r.t, &source.Keeper{}, r.root), r.plugins, &Answers{}, typev1.Profile_PROFILE_DEVELOPMENT, nil)
}

// Every generator configuration a plugin's patterns select takes part,
// with nothing said of it, and is listed with what generates from it:
// the one beside a Buf workspace, and the one where none is, run in its
// own directory. A fixture beneath testdata is no configuration of the
// repository, and is not listed.
func TestEveryGeneratorConfigurationFoundTakesPartAndIsListedWithWhatGeneratesFromIt(t *testing.T) {
	r := templated(t)
	evaluated, err := r.evaluated()
	if err != nil {
		t.Fatal(err)
	}
	want := []plan.Found{
		{Repository: "", File: "api/buf.gen.yaml", Plugin: "buf", Producers: []model.Label{{Path: "api", Plugin: "buf", Name: "generate"}}},
		{Repository: "", File: "examples/buf.gen.yaml", Plugin: "buf", Producers: []model.Label{{Path: "examples", Plugin: "buf", Name: "generate"}}},
	}
	if len(evaluated.Found) != len(want) {
		t.Fatalf("found %+v; want %+v", evaluated.Found, want)
	}
	for i := range want {
		got := evaluated.Found[i]
		if got.Repository != want[i].Repository || got.File != want[i].File || got.Plugin != want[i].Plugin || !slices.Equal(got.Producers, want[i].Producers) {
			t.Errorf("found %+v; want %+v", got, want[i])
		}
	}
}

// A template its plugin cannot serve takes part all the same: its
// action is refused, naming it, and the rest of the repository is
// evaluated. The control: the template beside it is served.
func TestATemplateItsPluginCannotServeIsRefusedAtItsActionAndTheRestIsEvaluated(t *testing.T) {
	r := templated(t)
	retainedWrite(t, r.root, "examples/buf.gen.remote.yaml", "version: v2\nplugins:\n  - remote: buf.build/protocolbuffers/go\n    out: remote\n")
	// What its Component says of the directory it would write is said of
	// it, though it claims nothing.
	retainedWrite(t, r.root, "examples/catalog-info.yaml", testforge.ConsentingComponent("examples", "    generated:\n      - directory: gen\n        files: [\"**/*.pb.go\"]\n      - directory: remote\n        files: [\"**/*.pb.go\"]\n"))
	evaluated, err := r.evaluated()
	if err != nil {
		t.Fatalf("a template the plugin cannot serve failed the evaluation: %v", err)
	}
	refused := model.Label{Path: "examples", Plugin: "buf", Name: "generate/remote"}
	i := slices.IndexFunc(evaluated.Actions, func(a plan.Action) bool { return a.Label == refused })
	if i < 0 || !evaluated.Actions[i].IsRefused() || !strings.Contains(evaluated.Actions[i].Declared.GetRefusal().GetMessage(), "examples/buf.gen.remote.yaml: line 3: a generator of the Buf Schema Registry") {
		t.Fatalf("actions %v; want %s refused, naming its template's line", evaluated.Actions, refused)
	}
	if !slices.ContainsFunc(evaluated.Found, func(found plan.Found) bool {
		return found.File == "examples/buf.gen.remote.yaml" && slices.Equal(found.Producers, []model.Label{refused})
	}) {
		t.Errorf("found %+v; want the refused template named by its action", evaluated.Found)
	}
	if !slices.ContainsFunc(evaluated.Actions, func(a plan.Action) bool {
		return a.Label == model.Label{Path: "examples", Plugin: "buf", Name: "generate/buf.gen.yaml"} && !a.IsRefused()
	}) {
		t.Errorf("the template the plugin serves beside it was not taken")
	}
}

// What a Component says of its generated directory's files is added to
// what the producer says, and what it says of its copy is the claim's;
// a claim whose files neither says is refused, naming it. The control:
// a claim whose producer says its files needs no one's word.
func TestWhatTheOwnerSaysOfAGeneratedDirectoryIsTheClaims(t *testing.T) {
	keeps := false
	out := Evaluation{said: map[string][]config.Generated{"lab": {{Repository: "lab", File: "api/catalog-info.yaml", Directory: "api/gen", Files: []string{"**/*.pb.validate.go"}, CheckedIn: &keeps}}}}
	producer := model.Label{Path: "lab/api", Plugin: "buf", Name: "generate"}
	known := plan.GeneratedSource{Repository: "lab", Directory: "api/gen", Producer: producer, Patterns: []string{"**/*.pb.go"}}
	if err := out.ownedBy(&known); err != nil || !slices.Equal(known.Patterns, []string{"**/*.pb.go", "**/*.pb.validate.go"}) || known.Kept != plan.KeptNever {
		t.Errorf("a claim of a directory its owner speaks of: %+v, %v", known, err)
	}
	unknown := plan.GeneratedSource{Repository: "lab", Directory: "api/other", Producer: producer}
	if err := out.ownedBy(&unknown); err == nil || !strings.Contains(err.Error(), "which of its files are generated is said by neither its plugin nor the Component that owns it") {
		t.Errorf("a claim whose files no one says: %v; want it refused", err)
	}
	said := plan.GeneratedSource{Repository: "lab", Directory: "api/other", Producer: producer, Patterns: []string{"*.go"}}
	if err := out.ownedBy(&said); err != nil || said.Kept != plan.KeptAsTracked {
		t.Errorf("a claim its producer says the files of: %+v, %v", said, err)
	}
}

// An entity's own action that says what it generates is a producer of
// generated source, by the same check a plugin's claim passes: its
// output is one it declares, and which files there are the generator's
// is said. The controls: one that does not say its files, and one whose
// output it does not declare, are refused at the line of the entry.
func TestAnEntitysOwnActionThatSaysWhatItGeneratesIsAProducer(t *testing.T) {
	r := templated(t)
	const action = "    actions:\n      queries:\n        command: [sqlc, generate]\n        tools: [sqlc]\n        inputs: [sqlc.yaml, \"schema/**\"]\n        outputs: [.gen/]\n"
	retainedWrite(t, r.root, "db/catalog-info.yaml", testforge.ConsentingComponent("db", action+"        generates:\n          - output: .gen/\n            into: internal/db\n            files: [\"*.sql.go\", models.go, db.go]\n"))
	evaluated, err := r.evaluated()
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(evaluated.Generated, func(claim plan.GeneratedSource) bool {
		return claim.Producer.String() == "//db:custom.queries" && claim.Directory == "db/internal/db" && claim.Output == ".gen/" && slices.Equal(claim.Patterns, []string{"*.sql.go", "models.go", "db.go"})
	}) {
		t.Errorf("generated %+v; want db's own action's claim", evaluated.Generated)
	}
	for _, c := range []struct{ name, generates, says string }{
		{"no files", "          - output: .gen/\n            into: internal/db\n", "says which files of where it goes are the generator's"},
		{"no such output", "          - output: other/\n            into: internal/db\n            files: [models.go]\n", "which is not a required declared output"},
	} {
		t.Run(c.name, func(t *testing.T) {
			retainedWrite(t, r.root, "db/catalog-info.yaml", testforge.ConsentingComponent("db", action+"        generates:\n"+c.generates))
			if _, err := r.evaluated(); err == nil || !strings.Contains(err.Error(), c.says) || !strings.Contains(err.Error(), "db/catalog-info.yaml:") {
				t.Fatalf("got %v; want it refused at its line saying %q", err, c.says)
			}
		})
	}
}

// What a Component says of a generated directory's files or copy is
// said of one something generates: any other is refused at its line.
// The control is what api says of gen/go, which its template generates.
func TestWhatIsSaidOfGenerationIsSaidByItsOwnerOfWhatIsGenerated(t *testing.T) {
	r := templated(t)
	retainedWrite(t, r.root, "api/catalog-info.yaml", testforge.ConsentingComponent("api", "    generated:\n      - directory: gen\n        checked-in: true\n"))
	if _, err := r.evaluated(); err == nil || !strings.Contains(err.Error(), "component:default/api says what is generated of api/gen, and nothing generates it") {
		t.Errorf("what is said of a directory nothing generates: %v", err)
	}
	retainedWrite(t, r.root, "api/catalog-info.yaml", testforge.ConsentingComponent("api", "    generated:\n      - directory: gen/go\n        checked-in: true\n"))
	if _, err := r.evaluated(); err != nil {
		t.Errorf("what is said of what is generated: %v", err)
	}
}
