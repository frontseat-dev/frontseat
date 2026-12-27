package cmd

import (
	"context"
	"errors"

	"github.com/spf13/cobra"

	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"
	"github.com/frontseat-dev/frontseat/sdk/go/buildclient"
)

var (
	buildOnly []string

	buildFix bool
)

// targets is what build and test say of what they are pointed at.
const targets = `  a name is an entity         gateway
  a path is all beneath it    platform/
  an action, as printed       //platform/gateway:go.test`

// buildCmd builds the workspace, or what it is pointed at.
var buildCmd = &cobra.Command{
	Use:   "build [TARGET...]",
	Short: "Build projects",
	Long: `Build the workspace, or what you point at:

` + targets + `

It runs no test, as bazel build runs none: the actions their plugins
say run tests are left out, and what they need is built, so a test
program a plugin builds apart (Go's) that does not compile still fails
the build. Use the test command to run them. A test an action of the build
reads the result of still runs, and a tool that compiles and runs its
tests in one step (cargo test, Tycho's) compiles none in a build.

The command follows the build to its end and exits with its exit code.

With --watch it then builds again each time something a build reads
changed: a file of the directory, as a build lists it, or the build's
settings and plugins. Each build is a build of its own, and runs what
the change affects: the rest is answered from the cache. A build that
failed waits for the next change as one that passed does. The command
ends when it is interrupted, exiting 130, or where the build daemon
cannot be asked.

Use execution to inspect or stop a build.`,
	Example: examples(`build
build gateway --only lint
build --watch gateway
build --fix //cli:go.format`),
	RunE: func(cmd *cobra.Command, args []string) error {
		return builds(cmd, (*buildclient.Client).Build, buildclient.BuildRequest{Targets: args, Only: buildOnly, Fix: buildFix})
	},
}

// built starts a build of the workspace a command asks, follows it to
// its end, and ends the command as the build ended.
func built(cmd *cobra.Command, start func(*buildclient.Client) (*buildclient.Build, error)) error {
	_, err := made(cmd, start)
	return err
}

// made is built, which returns the build it made, if it made one.
func made(cmd *cobra.Command, start func(*buildclient.Client) (*buildclient.Build, error)) (*buildclient.Build, error) {
	w, err := building()
	if err != nil {
		return nil, err
	}
	build, err := start(w)
	if err != nil {
		return nil, err
	}
	exitCode, err = follow(cmd, build, 0)
	return build, err
}

// building or testing, a command builds once, or with --watch again
// each time something changed (watched).
func builds(cmd *cobra.Command,
	submit func(*buildclient.Client, context.Context, buildclient.BuildRequest) (*buildclient.Build, error),
	request buildclient.BuildRequest,
) error {
	profile, err := buildConfig(cmd)
	if err != nil {
		return err
	}
	request.Config = profile
	start := func(w *buildclient.Client) (*buildclient.Build, error) {
		return submit(w, cmd.Context(), request)
	}
	watching, _ := cmd.Flags().GetBool("watch")
	if !watching {
		return built(cmd, start)
	}
	if request.Fix {
		return errors.New("--watch and --fix do not go together: a build that fixes writes the files a watch builds again for, while they are being written")
	}
	return watched(cmd, start)
}

func init() {
	onlyFlag(buildCmd, &buildOnly)
	buildCmd.Flags().BoolVar(&buildFix, "fix", false, "apply supported fixes to the checkout")
	buildFlags(buildCmd)
}

func buildFlags(cmd *cobra.Command) {
	configFlag(cmd)
	outputFlag(cmd, "progress format (auto, plain or json). JSON writes one event per line")
	cmd.Flags().BoolP("verbose", "v", false, "print every action as it finishes")
	cmd.Flags().BoolP("quiet", "q", false, "print only failures, diagnostics, changes and the result")
	cmd.Flags().BoolP("watch", "w", false, "repeat when inputs change")
}

// onlyFlag gives a command that builds the flag that keeps the actions
// of a name or kind.
func onlyFlag(cmd *cobra.Command, only *[]string) {
	cmd.Flags().StringArrayVar(only, "only", nil, "select an action name or kind (repeatable)")
}

func configFlag(cmd *cobra.Command) {
	cmd.Flags().String("config", "development", "build configuration (development or production)")
	cmd.RegisterFlagCompletionFunc("config", cobra.FixedCompletions([]string{"development", "production"}, cobra.ShellCompDirectiveNoFileComp))
}

// Preserve the daemon's default when the caller omits --config.
func buildConfig(cmd *cobra.Command) (typev1.Profile, error) {
	if !cmd.Flags().Changed("config") {
		return typev1.Profile_PROFILE_UNSPECIFIED, nil
	}
	name, _ := cmd.Flags().GetString("config")
	switch name {
	case "development":
		return typev1.Profile_PROFILE_DEVELOPMENT, nil
	case "production":
		return typev1.Profile_PROFILE_PRODUCTION, nil
	default:
		return typev1.Profile_PROFILE_UNSPECIFIED, errors.New("--config: expected development or production")
	}
}
