package build

import (
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/frontseat-dev/frontseat/build/engine/exec"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost/pluginhosttest"
)

// listing is whether an action is an evaluation of the Go plugin, `go
// list` of a module, wherever what confines it puts the command: what a
// test's grid answers as the go command would (goListed), before the
// actions of a build are planned.
func listing(action exec.Action) bool {
	if action.StdoutAtMost == 0 {
		return false
	}
	for i := 0; i+1 < len(action.Arguments); i++ {
		if action.Arguments[i] == "go" && action.Arguments[i+1] == "list" {
			return true
		}
	}
	return false
}

// goListed answers an evaluation of the Go plugin, `go list` of a
// module, as the go command would (pluginhosttest.GoListed), from the
// files it was given, and says it read each of them: for a grid of a
// test, where no go command runs. It is no such evaluation where it
// says so.
func goListed(action exec.Action) (exec.Result, bool, error) {
	if !listing(action) {
		return exec.Result{}, false, nil
	}
	module := strings.TrimSuffix(action.WorkingDirectory, "/")
	files := make(map[string]string, len(action.Inputs))
	observation := &exec.Observation{Files: make(map[string]exec.Entry, len(action.Inputs))}
	for _, input := range action.Inputs {
		within := input
		if module != "" && module != "." {
			var beneath bool
			if within, beneath = strings.CutPrefix(input, module+"/"); !beneath {
				continue
			}
		}
		observation.Files[input] = exec.Entry{}
		files[within] = ""
		if path.Ext(input) != ".go" && path.Base(input) != "go.mod" {
			continue
		}
		// As the run began, where it says what each file held.
		at := filepath.Join(action.Root, filepath.FromSlash(input))
		var content []byte
		var err error
		if action.Files != nil {
			content, err = action.Files.Content(at)
		} else {
			content, err = os.ReadFile(at)
		}
		if err != nil {
			return exec.Result{}, true, err
		}
		files[within] = string(content)
	}
	said := pluginhosttest.GoListed(files, path.Join(exec.HeldRoot, module))
	return exec.Result{Stdout: said, Observation: observation}, true, nil
}
