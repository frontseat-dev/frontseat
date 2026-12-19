package build

import (
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/frontseat-dev/frontseat/build/engine/exec"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost/pluginhosttest"
)

// listing is whether an action is an evaluation of the Go plugin, `go
// list` of a module, wherever what confines it puts the command: what a
// test's grid answers as the go command would (goListed), before the
// actions of a build are planned.
func listing(action exec.Action) bool {
	return asks(action, "go", "list") || generating(action)
}

// generating is whether an action is the Go plugin's evaluation of
// whether a module has directives, `go generate -n`.
func generating(action exec.Action) bool {
	for i := 0; i+2 < len(action.Arguments); i++ {
		if action.Arguments[i] == "go" && action.Arguments[i+1] == "generate" && action.Arguments[i+2] == "-n" {
			return true
		}
	}
	return false
}

// asks is whether an action is an evaluation whose command runs a tool
// with a subcommand, wherever what confines it puts the command.
func asks(action exec.Action, tool, subcommand string) bool {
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

// goListed answers an evaluation of the Go plugin, `go list` of a
// module, as the go command would (pluginhosttest.GoAnswered), from the
// files it was given, and says it read each of them: for a grid of a
// test, where no go command runs. It is no such evaluation where it
// says so.
func goListed(action exec.Action) (exec.Result, bool, error) {
	if generated, said, err := goGenerated(action); said {
		return generated, said, err
	}
	if !listing(action) {
		return exec.Result{}, false, nil
	}
	module, files, observation, err := moduleGiven(action)
	if err != nil {
		return exec.Result{}, true, err
	}
	said := pluginhosttest.GoAnswered(action.Arguments, files, path.Join(exec.HeldRoot, module))
	return exec.Result{Stdout: said, Observation: observation}, true, nil
}

// moduleGiven is the module an evaluation of the Go plugin runs in, the
// Go files and go.mod it was given there, and that it read each of them.
func moduleGiven(action exec.Action) (string, map[string]string, *exec.Observation, error) {
	module := strings.TrimSuffix(action.WorkingDirectory, "/")
	observation := &exec.Observation{Files: make(map[string]exec.Entry)}
	files, err := given(action, module, observation, func(input string) bool {
		return path.Ext(input) == ".go" || path.Base(input) == "go.mod"
	})
	return module, files, observation, err
}

// goGenerated answers an evaluation of the Go plugin, `go generate -n`
// of a module, as the go command would: each directive of the Go files
// it was given, on standard error, and says it read each of them. It is
// no such evaluation where it says so.
func goGenerated(action exec.Action) (exec.Result, bool, error) {
	if !generating(action) {
		return exec.Result{}, false, nil
	}
	_, files, observation, err := moduleGiven(action)
	if err != nil {
		return exec.Result{}, true, err
	}
	var said strings.Builder
	for _, name := range slices.Sorted(maps.Keys(files)) {
		for _, line := range strings.Split(files[name], "\n") {
			if directive, is := strings.CutPrefix(line, "//go:generate "); is {
				said.WriteString(directive + "\n")
			}
		}
	}
	return exec.Result{Stderr: []byte(said.String()), Observation: observation}, true, nil
}

// cargoMetadata answers an evaluation of the Cargo plugin, `cargo
// metadata` of the package its `--manifest-path` names, else of the
// directory it runs in, as cargo would (pluginhosttest.CargoMetadata),
// from the files it was given, the whole repository, and says it read
// what cargo reads and nothing else: for a grid of a test, where no
// cargo runs. It is no such evaluation where it says so.
func cargoMetadata(action exec.Action) (exec.Result, bool, error) {
	if !asks(action, "cargo", "metadata") {
		return exec.Result{}, false, nil
	}
	files, err := given(action, "", nil, func(input string) bool {
		return path.Base(input) == "Cargo.toml"
	})
	if err != nil {
		return exec.Result{}, true, err
	}
	dir := path.Clean(strings.TrimSuffix(action.WorkingDirectory, "/"))
	for i := 0; i+1 < len(action.Arguments); i++ {
		if action.Arguments[i] == "--manifest-path" {
			dir = path.Dir(path.Join(dir, action.Arguments[i+1]))
		}
	}
	said, read, err := pluginhosttest.CargoMetadata(files, dir, exec.HeldRoot)
	if err != nil {
		return exec.Result{ExitCode: 101, Stderr: []byte("error: " + err.Error() + "\n")}, true, nil
	}
	observation := &exec.Observation{Files: make(map[string]exec.Entry, len(read))}
	for _, file := range read {
		observation.Files[file] = exec.Entry{}
	}
	return exec.Result{Stdout: said, Observation: observation}, true, nil
}

// given is what an evaluation was given beneath a directory ("" or "."
// the whole of its root), each file by its path beneath it, with the
// content of those read wants, as the run began.
func given(action exec.Action, dir string, observed *exec.Observation, read func(input string) bool) (map[string]string, error) {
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
			observed.Files[input] = exec.Entry{}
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
