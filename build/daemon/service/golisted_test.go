package service

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/frontseat-dev/frontseat/build/engine/pluginhost/pluginhosttest"
	"github.com/frontseat-dev/frontseat/build/execution"
)

// listing is whether an action is an evaluation of the Go plugin, `go
// list` of a module, wherever what confines it puts the command: what a
// test's grid answers as the go command would (goListed), before the
// actions of a build are planned.
func listing(action execution.Action) bool {
	return asks(action, "go", "list")
}

// asks is whether an action is an evaluation whose command runs a tool
// with a subcommand, wherever what confines it puts the command.
func asks(action execution.Action, tool, subcommand string) bool {
	if action.StdoutAtMost == 0 {
		return false
	}
	for i := 0; i+1 < len(action.Arguments); i++ {
		if action.Arguments[i] == tool && action.Arguments[i+1] == subcommand {
			return true
		}
	}
	return false
}

// The two-module fixture used by the workspace invalidation tests.
const twoModuleWork = "go 1.27\nuse (\n ./hello\n ./other\n)\n"

// goListed answers an evaluation of the Go plugin, `go list` of a
// module, as the go command would (pluginhosttest.GoAnswered), from the
// files it was given, and says it read each of them: for a grid of a
// test, where no go command runs. It is no such evaluation where it
// says so.
func goListed(action execution.Action) (execution.Result, bool, error) {
	if asks(action, "go", "work") {
		observation := &execution.Observation{Files: make(map[string]execution.Entry)}
		files, err := given(action, "", observation, func(file string) bool { return file == "go.work" })
		if err != nil {
			return execution.Result{}, true, err
		}
		if files["go.work"] != twoModuleWork {
			return execution.Result{}, true, fmt.Errorf("unexpected workspace fixture: %q", files["go.work"])
		}
		return execution.Result{Stdout: []byte(`{"Go":"1.27","Use":[{"DiskPath":"./hello"},{"DiskPath":"./other"}]}`), Observation: observation}, true, nil
	}
	if !listing(action) {
		return execution.Result{}, false, nil
	}
	module := strings.TrimSuffix(action.WorkingDirectory, "/")
	observation := &execution.Observation{Files: make(map[string]execution.Entry)}
	files, err := given(action, module, observation, func(input string) bool {
		return path.Ext(input) == ".go" || path.Base(input) == "go.mod"
	})
	if err != nil {
		return execution.Result{}, true, err
	}
	said := pluginhosttest.GoAnswered(action.Arguments, action.Label, files, path.Join(execution.HeldRoot, module))
	return execution.Result{Stdout: said, Observation: observation}, true, nil
}

// cargoMetadata answers an evaluation of the Cargo plugin, `cargo
// metadata` of the package its `--manifest-path` names, else of the
// directory it runs in, as cargo would (pluginhosttest.CargoMetadata),
// from the files it was given, the whole repository, and says it read
// what cargo reads and nothing else: for a grid of a test, where no
// cargo runs. It is no such evaluation where it says so.
func cargoMetadata(action execution.Action) (execution.Result, bool, error) {
	if !asks(action, "cargo", "metadata") {
		return execution.Result{}, false, nil
	}
	files, err := given(action, "", nil, func(input string) bool {
		return path.Base(input) == "Cargo.toml"
	})
	if err != nil {
		return execution.Result{}, true, err
	}
	dir := path.Clean(strings.TrimSuffix(action.WorkingDirectory, "/"))
	for i := 0; i+1 < len(action.Arguments); i++ {
		if action.Arguments[i] == "--manifest-path" {
			dir = path.Dir(path.Join(dir, action.Arguments[i+1]))
		}
	}
	said, read, err := pluginhosttest.CargoMetadata(files, dir, execution.HeldRoot)
	if err != nil {
		return execution.Result{ExitCode: 101, Stderr: []byte("error: " + err.Error() + "\n")}, true, nil
	}
	observation := &execution.Observation{Files: make(map[string]execution.Entry, len(read))}
	for _, file := range read {
		observation.Files[file] = execution.Entry{}
	}
	return execution.Result{Stdout: said, Observation: observation}, true, nil
}

// given is what an evaluation was given beneath a directory ("" or "."
// the whole of its root), each file by its path beneath it, with the
// content of those read wants, as the run began.
func given(action execution.Action, dir string, observed *execution.Observation, read func(input string) bool) (map[string]string, error) {
	files := make(map[string]string, len(action.Inputs)+len(action.Written))
	// Each file it is given, by its place in the root, and what it held
	// as the run began; what was written in a file's place, as an excerpt
	// (stage.Of), is what it reads there.
	give := func(input string, content func() ([]byte, error)) error {
		within := input
		if dir != "" && dir != "." {
			var beneath bool
			if within, beneath = strings.CutPrefix(input, dir+"/"); !beneath {
				return nil
			}
		}
		if observed != nil {
			observed.Files[input] = execution.Entry{}
		}
		files[within] = ""
		if !read(input) {
			return nil
		}
		held, err := content()
		files[within] = string(held)
		return err
	}
	for _, input := range action.Inputs {
		err := give(input, func() ([]byte, error) {
			at := filepath.Join(action.Root, filepath.FromSlash(input))
			if action.Files != nil {
				return action.Files.Content(at)
			}
			return os.ReadFile(at)
		})
		if err != nil {
			return nil, err
		}
	}
	for at, written := range action.Written {
		if err := give(at, func() ([]byte, error) { return written.Content, nil }); err != nil {
			return nil, err
		}
	}
	return files, nil
}
