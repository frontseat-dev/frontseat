package evaluate

import (
	"slices"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/engine/plan"
)

// A Plan lists what its Analyze was listed: a file generated where the
// checkout holds one too is no file of the checkout's to it, and what it
// reads by name it reads as it is. The control is the same listing of
// the checkout, which holds the file.
func TestAPlanListsNoFileThatIsGenerated(t *testing.T) {
	src := &counted{files: map[string]string{"gen/api.pb.go": "package gen\n", "gen/doc.go": "package gen\n"}}
	all, err := src.Within(t.Context(), "", "gen", []string{"**/*.go"})
	if err != nil || !slices.Contains(all, "gen/api.pb.go") {
		t.Fatalf("the checkout lists %v (%v), want gen/api.pb.go among it", all, err)
	}
	view := listedView{Source: src, generated: []plan.GeneratedSource{{Directory: "gen", Patterns: []string{"**/*.pb.go"}}}}
	listed, err := view.Within(t.Context(), "", "gen", []string{"**/*.go"})
	if err != nil || !slices.Equal(listed, []string{"gen/doc.go"}) {
		t.Fatalf("a Plan is listed %v (%v), want gen/doc.go alone", listed, err)
	}
	if _, found, err := view.Read(t.Context(), "", "gen/api.pb.go"); err != nil || !found {
		t.Fatalf("a Plan reads the generated file by name: found %v, %v", found, err)
	}
}
