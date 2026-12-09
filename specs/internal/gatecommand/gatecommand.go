// Package gatecommand reads what a command line asks of the gate program
// (specs/cmd/gate): its verb, the gate's own options and
// what it passes to go. It is the one reading of it, for the gate and for
// the architecture test that holds the tasks which run it.
package gatecommand

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"strings"
)

// Usage is how the gate is asked.
const Usage = "usage: gate fmt | vet | generated | test [-no-stack | -needs-stack] [-modules DIR] [-except DIR... | -only DIR...] [-- go test flags] | chosen [-modules DIR] -only DIR... [-- go test flags] | budget | bench | go-test [-modules DIR] [go test arguments]"

// Command is what a command line asks of the gate.
type Command struct {
	// Verb is what the gate is asked to do.
	Verb string
	// NoStack tells the tests the gate runs with no local stack.
	NoStack bool
	// NeedsStack leaves out of what a test command runs every package
	// whose tests cannot ask for the local stack (stacktests.Of): what
	// the gate with no stack ran whole already.
	NeedsStack bool
	// Modules is a directory of the wasm modules the tests load, laid
	// out already, which the gate takes as they are and builds none of:
	// a test that runs the gate names what it was itself given. Empty,
	// the gate builds them from the checkout.
	Modules string
	// Except are directories whose packages a test command leaves to
	// another; Only those whose packages alone it runs. Each is clean, with
	// slashes.
	Except, Only []string
	// Go is what the gate passes to go test after its verb: for test and
	// chosen, what follows its own options; for go-test, everything.
	Go []string
}

// Parse reads the arguments the gate is given, after the program's name,
// as the gate reads them: its own options by Go's flag package, which
// takes one dash or two, and stops at "--" or at the first argument that
// is not an option.
func Parse(arguments []string) (Command, error) {
	if len(arguments) == 0 {
		return Command{}, errors.New(Usage)
	}
	command := Command{Verb: arguments[0]}
	rest := arguments[1:]
	switch command.Verb {
	case "fmt", "vet", "generated", "budget", "bench":
		if len(rest) > 0 {
			return Command{}, fmt.Errorf("gate %s takes nothing more: %s", command.Verb, Usage)
		}
	case "go-test":
		// The gate's one option of go-test comes first, before what go is
		// passed whole.
		options := flag.NewFlagSet("gate go-test", flag.ContinueOnError)
		options.SetOutput(io.Discard)
		if len(rest) > 0 && (rest[0] == "-modules" || rest[0] == "--modules" || strings.HasPrefix(rest[0], "-modules=") || strings.HasPrefix(rest[0], "--modules=")) {
			modules(options, &command)
			given := 1
			if !strings.Contains(rest[0], "=") {
				given = 2
			}
			if len(rest) < given {
				return Command{}, fmt.Errorf("gate go-test: -modules names no directory: %s", Usage)
			}
			if err := options.Parse(rest[:given]); err != nil {
				return Command{}, fmt.Errorf("gate go-test: %w: %s", err, Usage)
			}
			rest = rest[given:]
		}
		command.Go = rest
	case "test":
		options := flag.NewFlagSet("gate test", flag.ContinueOnError)
		options.SetOutput(io.Discard)
		options.BoolVar(&command.NoStack, "no-stack", false, "tell the tests the gate runs with no local stack")
		options.BoolVar(&command.NeedsStack, "needs-stack", false, "run only the packages whose tests can ask for the local stack")
		modules(options, &command)
		options.Func("except", "a directory beneath a module whose packages are left to another command", func(dir string) error {
			command.Except = append(command.Except, filepath.ToSlash(filepath.Clean(dir)))
			return nil
		})
		only(options, &command)
		if err := options.Parse(rest); err != nil {
			return Command{}, fmt.Errorf("gate test: %w: %s", err, Usage)
		}
		if len(command.Except) > 0 && len(command.Only) > 0 {
			return Command{}, errors.New("gate test: -except and -only are two commands' work: give one")
		}
		if command.NoStack && command.NeedsStack {
			return Command{}, errors.New("gate test: -needs-stack runs what asks for the stack, and -no-stack says there is none: give one")
		}
		command.Go = options.Args()
	case "chosen":
		options := flag.NewFlagSet("gate chosen", flag.ContinueOnError)
		options.SetOutput(io.Discard)
		modules(options, &command)
		only(options, &command)
		if err := options.Parse(rest); err != nil {
			return Command{}, fmt.Errorf("gate chosen: %w: %s", err, Usage)
		}
		if len(command.Only) == 0 {
			return Command{}, fmt.Errorf("gate chosen: -only names no directory: %s", Usage)
		}
		command.Go = options.Args()
	default:
		return Command{}, fmt.Errorf("gate does not %s: %s", command.Verb, Usage)
	}
	return command, nil
}

// only reads each -only into the command: a directory beneath a module
// whose packages alone are run, clean, with slashes.
func only(options *flag.FlagSet, command *Command) {
	options.Func("only", "a directory beneath a module whose packages alone are run", func(dir string) error {
		command.Only = append(command.Only, filepath.ToSlash(filepath.Clean(dir)))
		return nil
	})
}

// modules reads -modules into the command, refusing one that names no
// directory.
func modules(options *flag.FlagSet, command *Command) {
	options.Func("modules", "a directory of the wasm modules the tests load, laid out already", func(dir string) error {
		if dir == "" {
			return errors.New("-modules names no directory")
		}
		// Go runs each test in its own package's directory, where a path
		// relative to the gate's would name nothing.
		whole, err := filepath.Abs(dir)
		if err != nil {
			return err
		}
		command.Modules = whole
		return nil
	})
}
