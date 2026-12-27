package cmd

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"time"

	"github.com/spf13/cobra"

	"github.com/frontseat-dev/frontseat/cli/internal/ui/plain"
	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"

	"github.com/frontseat-dev/frontseat/sdk/go/buildclient"
)

// buildFrom is the event a build is followed from.
var buildFrom int64

// buildEventsCmd follows a build from one of its events on.
var buildEventsCmd = &cobra.Command{
	Use:   "events BUILD",
	Short: "Follow a build's events to its end",
	Long: `Follow a build's events, from the first or from the one --from
numbers, to its end, and exit with the build's exit code.`,
	Example: examples(`execution events build_3f2a9c1d07e4
execution events build_3f2a9c1d07e4 --from 12`),
	Args: buildID,
	RunE: func(cmd *cobra.Command, args []string) error {
		if buildFrom < 0 {
			return fmt.Errorf("--from is an event's number, 0 or more, and %d is not", buildFrom)
		}
		w, err := building()
		if err != nil {
			return err
		}
		exitCode, err = follow(cmd, w.BuildByID(args[0]), buildFrom)
		return err
	},
}

// buildActionsCmd says what each of a build's actions did.
var buildActionsCmd = &cobra.Command{
	Use:   "actions BUILD",
	Short: "Say what each of a build's actions did",
	Args:  buildID,
	RunE: func(cmd *cobra.Command, args []string) error {
		return printedEach(func(w *buildclient.Client) iter.Seq2[*buildv1.ActionResult, error] {
			return w.BuildByID(args[0]).Actions(cmd.Context())
		}, plain.Printer{Out: out}.Action)
	},
}

// printedEach prints, one at a time as they come, what the workspace a
// command asks yields: a list, a log.
func printedEach[T any](items func(*buildclient.Client) iter.Seq2[T, error], print func(T)) error {
	return withDaemon(func(w *buildclient.Client) error {
		for item, err := range items(w) {
			if err != nil {
				return err
			}
			print(item)
		}
		return nil
	})
}

// withDaemon runs a command against the build daemon.
func withDaemon(do func(*buildclient.Client) error) error {
	w, err := building()
	if err != nil {
		return err
	}
	return do(w)
}

// reads is how long what a failed action printed is read for, before
// the command says it could not be and goes on.
const reads = time.Minute

// follow prints a build's events from one on, to the build's end, and
// returns the exit code the build ended with.
func follow(cmd *cobra.Command, build *buildclient.Build, from int64) (int, error) {
	mode := outputMode(cmd)
	printer := plain.Printer{Out: out}
	if mode == "json" {
		printer.Out = errOut
	}
	display := plain.Follow(out, printer, cmd.Name(), build.ID(), mode, terminalSize)
	defer display.Close()
	next := from
	for e, err := range build.Events(cmd.Context(), from) {
		if err != nil {
			return 0, err
		}
		if err := display.Event(e); err != nil {
			return 0, err
		}
		// An action that failed is followed by what it printed, all of
		// it: its exit code says nothing of why. One that passed stays
		// its one line. What cannot be read is said, and the build is
		// followed on to its end.
		if failed := e.GetActionFinished().GetResult(); failed.GetOutcome() == buildv1.Outcome_OUTCOME_FAILED {
			// Not waited on for longer than reading takes: a daemon
			// that does not answer for what was printed is not what a
			// build's end is kept from being said by.
			reading, cancel := context.WithTimeout(cmd.Context(), reads)
			lines, err := buildclient.Collect(build.Logs(reading, failed.GetLabel()))
			cancel()
			display.Logs(lines, err)
		}
		next = e.GetSequence() + 1
		if ended := e.GetFinished().GetBuild(); ended != nil {
			return exitOf(ended.GetExitCode()), nil
		}
	}
	// A build is followed to the event that says how it ended: a stream
	// that ends before it is no build that passed.
	return 0, fmt.Errorf("%w: the events of %s ended before it did: %s execution events %s --from %d goes on from where they were", errUnfinished, build.ID(), rootCmd.Name(), build.ID(), next)
}

// errUnfinished is a stream the server ended before what it follows
// did: the server no longer answers of it.
var errUnfinished = errors.New("the server stopped answering")

func state(b *buildv1.Build) string {
	if b.GetState() == buildv1.Build_STATE_RUNNING {
		return "running"
	}
	return plain.Ended(b.GetExitCode())
}

// exits are the numbers the command line exits with for how a build
// ended: Bazel's, so that a script reads `frontseat build` as it reads
// `bazel build`.
var exits = map[buildv1.ExitCode]int{
	buildv1.ExitCode_EXIT_CODE_SUCCESS:        0,
	buildv1.ExitCode_EXIT_CODE_BUILD_FAILURE:  1,
	buildv1.ExitCode_EXIT_CODE_TESTS_FAILED:   3,
	buildv1.ExitCode_EXIT_CODE_NO_TESTS_FOUND: 4,
	// Bazel has none of what generates; it is said as no tests is.
	buildv1.ExitCode_EXIT_CODE_NO_GENERATORS_FOUND: 4,
	buildv1.ExitCode_EXIT_CODE_INTERRUPTED:         8,
	buildv1.ExitCode_EXIT_CODE_INTERNAL_ERROR:      37,
}

// exitOf is the number the command line exits with for how a build
// ended; INTERNAL_ERROR's for one it does not know.
func exitOf(code buildv1.ExitCode) int {
	if n, ok := exits[code]; ok {
		return n
	}
	return exits[buildv1.ExitCode_EXIT_CODE_INTERNAL_ERROR]
}
