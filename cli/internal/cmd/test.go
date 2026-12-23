package cmd

import (
	"github.com/spf13/cobra"

	"github.com/frontseat-dev/frontseat/sdk/go"
)

var (
	testProfile profile
	testOnly    []string
)

// testCmd tests the workspace, or what it is pointed at.
var testCmd = &cobra.Command{
	Use:   "test [TARGET...]",
	Short: "Test the workspace, or what you point at",
	Long: `Test the workspace, or what you point at: what the tests need is
built, and every test action runs. Nothing else is built or checked.

` + targets + `

Tests are the actions their plugins say run tests, whatever they are
named, each piece of them where they are cut in pieces. Where what is
pointed at holds none, or where each test it ran ran none, as its
tool said, the build ends with NO_TESTS_FOUND and the command exits 4,
as bazel test does. Otherwise the command follows the
build to its end and exits with its exit code: 3 where a test failed.
--only keeps the tests of a name or kind, as it keeps the actions of
build. --watch tests again each time something a build reads changed,
as build --watch builds again, until it is interrupted: a test whose
inputs did not change is answered from the cache, and one that failed
is run again when a change reaches it.`,
	Example: `  frontseat test
  frontseat test gateway
  frontseat test //platform/gateway:go.test
  frontseat test --watch gateway`,
	RunE: func(cmd *cobra.Command, args []string) error {
		return builds(cmd, false, func(w *frontseat.Workspace) (*frontseat.Build, error) {
			return w.Test(cmd.Context(), frontseat.BuildRequest{Targets: args, Only: testOnly, Profile: testProfile.Profile})
		})
	},
}

func init() {
	rootCmd.AddCommand(testCmd)
	worksWhereItIsRun(testCmd)
	onlyFlag(testCmd, &testOnly)
	profileFlag(testCmd, &testProfile)
	watchFlag(testCmd)
	outputFlags(testCmd)
}
