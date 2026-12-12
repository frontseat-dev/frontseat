package exec

import (
	"path/filepath"
	"testing"
)

// knowing is files as a run found them, which say what the run already
// holds of some (Knowing) and count each file asked about.
type knowing struct {
	told
	known map[string]bool
	asked *int
}

func (f knowing) FileIn(directory, name string) (string, int64, bool, error) {
	*f.asked++
	return f.told.FileIn(directory, name)
}

func (f knowing) Known(_, name string) (string, int64, bool, bool) {
	if !f.known[name] {
		return "", 0, false, false
	}
	return f.hash, 42, false, true
}

// An action's definition is made of what the run already holds of its
// files where the run says it (Knowing), and asks the run about no file
// it holds: a hundred actions given the whole repository look at each of
// its files once. It is the definition the same files asked about make.
// The control: a file the run holds nothing of is asked about.
func TestADefinitionIsMadeOfWhatTheRunAlreadyHoldsOfItsFiles(t *testing.T) {
	asked := 0
	action := Action{Root: filepath.FromSlash("/workspace/repository"), Inputs: []string{"a.go", "b.go"}}
	action.Files = told{hash: "h"}
	definer, plain, _, ok := definitionOf(action)
	definer.done()
	if !ok {
		t.Fatal("an action of files the run asked about has no definition")
	}
	action.Files = knowing{told: told{hash: "h"}, known: map[string]bool{"a.go": true, "b.go": true}, asked: &asked}
	definer, known, _, ok := definitionOf(action)
	definer.done()
	if !ok || known != plain || asked != 0 {
		t.Errorf("defined %v, the same as of files asked about %v, asking about %d files; want the same definition, asking about none", ok, known == plain, asked)
	}
	action.Files = knowing{told: told{hash: "h"}, known: map[string]bool{"a.go": true}, asked: &asked}
	definer, partly, _, ok := definitionOf(action)
	definer.done()
	if !ok || partly != plain || asked != 1 {
		t.Errorf("the control: defined %v, the same %v, asking about %d files; want the file the run holds nothing of asked about", ok, partly == plain, asked)
	}
}
