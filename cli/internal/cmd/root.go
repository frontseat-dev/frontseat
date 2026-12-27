// Package cmd implements the Frontseat build CLI.
package cmd

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/frontseat-dev/frontseat/cli/internal/machine"
	"github.com/frontseat-dev/frontseat/core/telemetry"

	"github.com/frontseat-dev/frontseat/sdk/go/buildclient"
)

// instrumented is how every command reaches a server: through the
// command's own telemetry, so that each call is part of its trace and
// measured with it. The SDK takes it as an option and imports none of
// it.
var instrumented = buildclient.WithHTTPClient(&http.Client{Transport: telemetry.Transport{}})

// directory says which directory a command run here builds, and builder
// finds or starts the build daemon of one; a test stands in for each.
var (
	directory = machine.Directory
	builder   = machine.BuildDaemon
)

type daemonAsked struct{ directory, log string }

var reached *daemonAsked
var waited context.Context

func building() (*buildclient.Client, error) {
	built, err := directory()
	if err != nil {
		return nil, err
	}
	// The command's own context: a command that is interrupted while it
	// waits for a daemon ends then.
	found, err := builder(waited, built)
	if err != nil {
		return nil, err
	}
	daemon, err := buildclient.New("http://"+found.Address, instrumented, buildclient.WithToken(found.Token))
	if err != nil {
		return nil, err
	}
	reached = &daemonAsked{directory: built, log: found.Log}
	return daemon, nil
}

// out is where a command prints what it says.
var out io.Writer = os.Stdout

// errOut is where a command says what went wrong of what it was asked
// to do, and warns: never where what was asked for is printed, which
// another program may read.
var errOut io.Writer = os.Stderr

// exitCode is what the command ends with where it ran and ended: a
// build's exit code, a release that failed, a command over SSH.
var exitCode int

// rootCmd is frontseat itself: every command is beneath it.
var rootCmd = &cobra.Command{
	Use:   executableName(),
	Short: "Build orchestrator for the AI age",
	Long: `Build, test, run and release from a checkout. Frontseat starts a build
daemon for the nearest build root. Without build.yaml, actions run locally
with your permissions. Only build trusted checkouts. Configure a remote grid
in ~/.config/frontseat/build.yaml or $XDG_CONFIG_HOME/frontseat/build.yaml.

` + exitCodes,
	// A mistake in how a command is written is said once, by main, and
	// the usage is asked for with --help.
	SilenceUsage:  true,
	SilenceErrors: true,
}

// LocalHelp recognizes help and completion before telemetry starts. Only
// consume a trailing help flag directly after a command path. A program
// invoked by run may have its own --help.
func LocalHelp(args []string) bool {
	if len(args) == 0 {
		return true
	}
	switch args[0] {
	case "help", "completion", cobra.ShellCompRequestCmd, cobra.ShellCompNoDescRequestCmd:
		return true
	}
	last := len(args) - 1
	if args[last] != "--help" && args[last] != "-h" {
		return false
	}
	_, rest, err := rootCmd.Find(args[:last])
	return err == nil && len(rest) == 0
}

// Execute runs the command the arguments name, and returns the exit code
// it ends with, and why it failed where it did (Failed says it).
func Execute(ctx context.Context, args []string) (int, error) {
	exitCode, waited, reached = 0, ctx, nil
	fresh(rootCmd, ctx)
	rootCmd.SetArgs(args)
	if err := rootCmd.ExecuteContext(ctx); err != nil {
		code, _ := Failed(ctx, err)
		return code, err
	}
	return exitCode, nil
}

func unanswered() string {
	if reached == nil {
		return "the build daemon did not answer"
	}
	return fmt.Sprintf("the build daemon of %s did not answer. See %s", reached.directory, reached.log)
}
func unserving() string {
	if reached == nil {
		return "the build daemon"
	}
	return "the build daemon of " + reached.directory
}
func unauthorized() string {
	if reached == nil {
		return "the build daemon refused its token"
	}
	return fmt.Sprintf("the build daemon of %s refused its token. Retry the command or see %s", reached.directory, reached.log)
}

// Name is the command the arguments name, as it is said of in a trace:
// "build", "release". It never holds an argument, a
// source location or shell text. What names no command is "unknown", and
// nothing at all is "help".
func Name(args []string) string {
	found, _, err := rootCmd.Find(args)
	switch {
	case err != nil:
		return "unknown"
	case found != rootCmd:
		return strings.TrimPrefix(found.CommandPath(), rootCmd.Name()+" ")
	}
	for _, arg := range args {
		if !strings.HasPrefix(arg, "-") {
			return "unknown"
		}
	}
	return "help"
}

func executableName() string {
	if filepath.Base(os.Args[0]) == "fs" {
		return "fs"
	}
	return "frontseat"
}

func examples(lines string) string {
	prefix := "  " + rootCmd.Name() + " "
	return prefix + strings.ReplaceAll(lines, "\n", "\n"+prefix)
}

func init() {
	rootCmd.SetOut(os.Stdout)
	rootCmd.SetErr(os.Stderr)
	// Use the same ordered groups for registration and root help.
	group := func(title string, commands ...*cobra.Command) commandGroup {
		rootCmd.AddCommand(commands...)
		return commandGroup{title, commands}
	}
	build := group("Build", buildCmd, testCmd, runCmd, checkCmd, lintCmd, formatCmd, generateCmd, releaseCmd)
	explore := group("Explore", queryCmd, executionCmd)
	system := group("System", statusCmd, versionCmd)
	rootCmd.InitDefaultCompletionCmd()
	rootCmd.InitDefaultHelpCmd()
	for _, sub := range rootCmd.Commands() {
		switch sub.Name() {
		case "completion":
			sub.Short = "Generate shell completions"
			system.commands = []*cobra.Command{statusCmd, sub, versionCmd}
		case "help":
			sub.Short = "Show command help"
			system.commands = append(system.commands, sub)
		}
	}
	rootCmd.SetHelpFunc(groupedHelp(rootCmd.HelpFunc(), build, explore, system))
	rootCmd.RunE = func(cmd *cobra.Command, args []string) error {
		// frontseat alone says what there is, and is no mistake.
		if len(args) == 0 {
			return cmd.Help()
		}
		return named("a command")(cmd, args)
	}
	rootCmd.Args = cobra.ArbitraryArgs
	rootCmd.SuggestionsMinimumDistance = 2
}

type commandGroup struct {
	title    string
	commands []*cobra.Command
}

func groupedHelp(standard func(*cobra.Command, []string), groups ...commandGroup) func(*cobra.Command, []string) {
	return func(cmd *cobra.Command, args []string) {
		if cmd.HasParent() {
			standard(cmd, args)
			return
		}
		w := cmd.OutOrStdout()
		fmt.Fprintf(w, "Frontseat\n%s\n\nUsage:\n  %s <command> [targets...] [options]\n", cmd.Short, cmd.Name())
		for _, group := range groups {
			fmt.Fprintf(w, "\n%s\n", group.title)
			for _, sub := range group.commands {
				if !sub.Hidden {
					fmt.Fprintf(w, "  %-12s %s\n", sub.Name(), sub.Short)
				}
			}
		}
		fmt.Fprintf(w, "\nRun '%s <command> --help' for more information.\n\n%s\n", cmd.Name(), cmd.Long)
	}
}

// named refuses a command that is a group of others and was asked for
// by itself, or with a name none of them has: it says what there is, and
// the command line fails, so that a name written wrongly in a pipeline
// does not pass for a command that ran.
func named(what string) func(*cobra.Command, []string) error {
	return func(cmd *cobra.Command, args []string) error {
		var names []string
		for _, sub := range cmd.Commands() {
			if sub.IsAvailableCommand() {
				names = append(names, sub.Name())
			}
		}
		if len(args) > 0 {
			meant := ""
			if near := cmd.SuggestionsFor(args[0]); len(near) > 0 {
				meant = "; did you mean " + strings.Join(near, " or ") + "?"
			}
			return fmt.Errorf("%q is not %s; there are %s%s", args[0], what, strings.Join(names, ", "), meant)
		}
		return fmt.Errorf("name %s: %s", what, strings.Join(names, ", "))
	}
}

// fresh makes every command as it was made: its flags as they are by
// default, and its context the one given. A process runs one command
// line, and a test many; each begins alike.
func fresh(cmd *cobra.Command, ctx context.Context) {
	cmd.SetContext(ctx)
	reset := func(f *pflag.Flag) {
		if list, ok := f.Value.(pflag.SliceValue); ok {
			_ = list.Replace(nil)
		} else {
			_ = f.Value.Set(f.DefValue)
		}
		f.Changed = false
	}
	cmd.Flags().VisitAll(reset)
	cmd.PersistentFlags().VisitAll(reset)
	// Where -- was is forgotten too: Init keeps the flags, and forgets it.
	cmd.Flags().Init(cmd.Flags().Name(), pflag.ContinueOnError)
	for _, sub := range cmd.Commands() {
		fresh(sub, ctx)
	}
}

// said prints a line a command says.
func said(format string, a ...any) { fmt.Fprintf(out, format+"\n", a...) }

// complained prints a line of what went wrong, or a warning, apart from
// what the command says.
func complained(format string, a ...any) { fmt.Fprintf(errOut, format+"\n", a...) }
