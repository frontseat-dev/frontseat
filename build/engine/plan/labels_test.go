package plan

import (
	"fmt"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/model"
)

// An action several plugins declared answers to each one's label: what
// reads the other's by its name or by its place, its plugin's or a
// catalog file's, reads it, and the other's label points at it. The
// control: a label it is not is pointed at by nothing.
func TestAnActionAnswersToTheLabelsItIsToo(t *testing.T) {
	compile := leaving("lab/web", "typescript", "compile", []string{"dist/"})
	compile.Also = []model.Label{{Path: "lab/web", Plugin: "vite", Name: "compile"}}
	reads := []Action{
		leaving("lab/web", "vite", "test", nil, pluginRef("lab/web", "vite", ":compile")),
		leaving("lab/web", "vite", "preview", nil, pluginRef("lab/web", "vite", ":dist")),
		leaving("lab/web", "custom", "read", nil, catalogRef("lab/web", ":vite.compile")),
	}
	actions := append([]Action{compile}, reads...)
	if err := Resolve(actions); err != nil {
		t.Fatalf("refused: %v", err)
	}
	for _, reader := range actions[1:] {
		if len(reader.Needs) != 1 || reader.Needs[0] != compile.Label {
			t.Errorf("%s needs %v, want the one compile", reader.Label, reader.Needs)
		}
	}
	for target, want := range map[string]string{
		"//lab/web:vite.compile":       "[//lab/web:typescript.compile]",
		"//lab/web:typescript.compile": "[//lab/web:typescript.compile]",
		"//lab/web:esbuild.compile":    "",
	} {
		selected, err := Pointed(actions, nil, []string{target}, nil)
		var labels []string
		for _, action := range selected {
			labels = append(labels, action.Label.String())
		}
		if got := fmt.Sprint(labels); want == "" && err == nil || want != "" && got != want {
			t.Errorf("%s points at %s (%v), want %s", target, got, err, want)
		}
	}
}
