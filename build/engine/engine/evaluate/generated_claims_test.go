package evaluate

import (
	"github.com/frontseat-dev/frontseat/build/engine/engine/plan"
	"github.com/frontseat-dev/frontseat/build/engine/model"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
	"testing"
)

func TestAGeneratedClaimInvalidatesAMissingFileRead(t *testing.T) {
	src := &counted{files: map[string]string{}}
	original := repositoryView{source: src}
	recorder := &pluginhost.Recorder{Source: original}
	if _, found, err := recorder.Read(t.Context(), "gen/optional.pb.go"); err != nil || found {
		t.Fatalf("missing control: %v %v", found, err)
	}
	if same, err := pluginhost.Same(t.Context(), original, recorder.Reads()); err != nil || !same {
		t.Fatalf("unchanged absence control: %v %v", same, err)
	}
	view := repositoryView{source: generatedView{Source: src, generated: []plan.GeneratedSource{{Directory: "gen", Patterns: []string{"**/*.pb.go"}}}}}
	if _, _, err := view.Read(t.Context(), "gen/optional.pb.go"); err == nil {
		t.Fatal("direct forbidden-read control unexpectedly allowed")
	}
	if same, err := pluginhost.Same(t.Context(), view, recorder.Reads()); err == nil && same {
		t.Fatal("cache replay accepts a missing-file observation whose direct read is now forbidden")
	}
}

func TestGeneratedAuthorityCannotCoverEntityConfiguration(t *testing.T) {
	producer := model.Label{Path: "gen", Plugin: "buf", Name: "generate"}
	src := &counted{files: map[string]string{"frontseat.yaml": "plugins: {}\n", "gen/catalog-info.yaml": componentFile}}
	configured, _, err := new(Answers).said(t.Context(), repositoryView{source: src})
	if err != nil || len(configured.Actions()) != 1 {
		t.Fatalf("configuration control: %v, %v", configured, err)
	}
	for _, c := range []struct {
		dir, pattern string
		refuse       bool
	}{
		{".", "frontseat.yaml", true},
		{"gen", "catalog-info.yaml", true},
		{"gen", "**/*.pb.go", false},
	} {
		t.Run(c.pattern, func(t *testing.T) {
			out := Evaluation{Generated: []plan.GeneratedSource{{Directory: c.dir, Patterns: []string{c.pattern}, Producer: producer}}}
			if err := checkGenerationDiscovery(t.Context(), src, &out); err != nil {
				t.Fatal(err)
			}
			// What claims committed configuration refuses its generator,
			// and is dropped; nothing else of the evaluation fails.
			if refused := out.withholds(producer); refused != c.refuse || refused == (len(out.Generated) == 1) {
				t.Fatalf("refused %t, %d claims kept; want refused %t", refused, len(out.Generated), c.refuse)
			}
		})
	}
}

func TestGeneratedFilesCannotDetermineCatalogMembership(t *testing.T) {
	src := &counted{files: map[string]string{"catalog/groups.json": "{}", "catalog/members.json": "{}"}}
	reads := observedGeneration{plugin: "catalog", matched: []string{"catalog/groups.json"}, reads: []pluginhost.Read{{Import: "read", Argument: "catalog/members.json", Found: true}}}
	for _, file := range []string{"groups.json", "members.json", "unrelated.json"} {
		out := Evaluation{Generated: []plan.GeneratedSource{{Directory: "catalog", Patterns: []string{file}}}, producerReads: []observedGeneration{reads}}
		err := checkGenerationDiscovery(t.Context(), src, &out)
		if (err == nil) != (file == "unrelated.json") {
			t.Errorf("%s: %v", file, err)
		}
	}
}
