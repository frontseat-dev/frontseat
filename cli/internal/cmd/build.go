package cmd

import (
	"errors"

	"github.com/spf13/cobra"

	"github.com/frontseat-dev/frontseat/sdk/go"
	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"
)

var (
	buildOnly    []string
	buildProfile profile
	buildFix     bool
)

// targets is what build and test say of what they are pointed at.
const targets = `  a name is an entity         gateway
  a path is all beneath it    platform/
  an action, as printed       //platform/gateway:go.test`

// buildCmd builds the workspace, or what it is pointed at.
var buildCmd = &cobra.Command{
	Use:   "build [TARGET...]",
	Short: "Build the workspace, or what you point at",
	Long: `Build the workspace, or what you point at:

` + targets + `

It runs no test, as bazel build runs none: the actions their plugins
say run tests are left out, and what they need is built, so a test
program a plugin builds apart (Go's) that does not compile still fails
the build. frontseat test runs them. A test an action of the build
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

The builds of the workspace are read and stopped with the commands
beneath: build list, describe, events, actions, logs and cancel. An
entity named list, describe, events, actions, logs or cancel is written
with its kind, component:list.`,
	Example: `  frontseat build
  frontseat build gateway --only lint
  frontseat build --watch gateway
  frontseat build --fix //cli:go.format`,
	RunE: func(cmd *cobra.Command, args []string) error {
		return builds(cmd, buildFix, func(w *frontseat.Workspace) (*frontseat.Build, error) {
			return w.Build(cmd.Context(), frontseat.BuildRequest{Targets: args, Only: buildOnly, Profile: buildProfile.Profile, Fix: buildFix})
		})
	},
}

// built starts a build of the workspace a command asks, follows it to
// its end, and ends the command as the build ended.
func built(cmd *cobra.Command, start func(*frontseat.Workspace) (*frontseat.Build, error)) error {
	_, err := made(cmd, start)
	return err
}

// made is built, which returns the build it made, if it made one.
func made(cmd *cobra.Command, start func(*frontseat.Workspace) (*frontseat.Build, error)) (*frontseat.Build, error) {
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
func builds(cmd *cobra.Command, fix bool, start func(*frontseat.Workspace) (*frontseat.Build, error)) error {
	if !watching {
		return built(cmd, start)
	}
	if fix {
		return errors.New("--watch and --fix do not go together: a build that fixes writes the files a watch builds again for, while they are being written")
	}
	return watched(cmd, start)
}

func init() {
	rootCmd.AddCommand(buildCmd)
	worksWhereItIsRun(buildCmd)
	onlyFlag(buildCmd, &buildOnly)
	profileFlag(buildCmd, &buildProfile)
	buildCmd.Flags().BoolVar(&buildFix, "fix", false, "write what is out of step as it should be, where a build would fail and say so")
	watchFlag(buildCmd)
	outputFlags(buildCmd)
}

// watchFlag gives a command that builds the flag that has it build
// again each time something changed.
func watchFlag(cmd *cobra.Command) {
	cmd.Flags().BoolVar(&watching, "watch", false, "build again each time a file changes, until interrupted")
}

// onlyFlag gives a command that builds the flag that keeps the actions
// of a name or kind.
func onlyFlag(cmd *cobra.Command, only *[]string) {
	cmd.Flags().StringArrayVar(only, "only", nil, "keep only the actions of this name or kind, such as lint or generate; give it once for each")
}

// profileFlag gives a command that builds the flag that names the
// profile it builds with.
func profileFlag(cmd *cobra.Command, profile *profile) {
	cmd.Flags().Var(profile, "profile", "the profile to build with: development, or production, as a release builds")
}

// profile is a profile as the flag names it, and as the API says it;
// unset, the API's default, development.
type profile struct{ typev1.Profile }

// profiles are the profiles there are, by the name the flag takes.
var profiles = map[string]typev1.Profile{
	"development": typev1.Profile_PROFILE_DEVELOPMENT,
	"production":  typev1.Profile_PROFILE_PRODUCTION,
}

// Set takes a profile by name; the empty name is none, as unset.
func (p *profile) Set(name string) error {
	if name == "" {
		p.Profile = typev1.Profile_PROFILE_UNSPECIFIED
		return nil
	}
	said, there := profiles[name]
	if !there {
		return errors.New("the profiles are development and production")
	}
	p.Profile = said
	return nil
}

func (p *profile) String() string {
	for name, said := range profiles {
		if said == p.Profile {
			return name
		}
	}
	return ""
}

func (*profile) Type() string { return "profile" }
