package cmd

import (
	"github.com/spf13/cobra"

	"github.com/frontseat-dev/frontseat/sdk/go"
)

var (
	generateProfile profile
	generateFix     bool
)

// generateCmd checks, or writes, the source the workspace generates.
var generateCmd = &cobra.Command{
	Use:   "generate [TARGET...]",
	Short: "Check that generated source is in step, or write it",
	Long: `Run what generates source in the workspace, or in what you point at,
and hold the checkout's copy of what each generated to it:

` + targets + `

What generates source is an action that leaves source: one a plugin
declares from a generator's own configuration (a Buf template), or an
entity's own action that says what it generates (generates, in its
catalog file), whatever it is named. Each runs on the grid, as a build
runs it, and what it generated is compared with the checkout's copy,
where the checkout keeps one: a file that differs, one that is missing
and one no longer generated are each named, and the command fails. With
--fix each is written, and one no longer generated is deleted, each
named. Nothing else is built or checked but what they need.

A generator configuration found that takes no part (a Buf template no
plugin finds, and no Component declares in spec.frontseat.generators)
is said, with the line that would enable it: nothing of it runs, and
it fails nothing. Where what is pointed at holds nothing that generates
source, the build ends with NO_GENERATORS_FOUND and the command exits
4. Otherwise it follows the build to its end and exits with its exit
code. --watch generates again each time something a build reads
changed, as build --watch builds again, until it is interrupted; it
does not go with --fix.`,
	Example: `  frontseat generate
  frontseat generate --fix
  frontseat generate platform/apis/
  frontseat generate //api:buf.generate`,
	RunE: func(cmd *cobra.Command, args []string) error {
		return builds(cmd, generateFix, func(w *frontseat.Workspace) (*frontseat.Build, error) {
			return w.Generate(cmd.Context(), frontseat.BuildRequest{Targets: args, Profile: generateProfile.Profile, Fix: generateFix})
		})
	},
}

func init() {
	rootCmd.AddCommand(generateCmd)
	worksWhereItIsRun(generateCmd)
	profileFlag(generateCmd, &generateProfile)
	generateCmd.Flags().BoolVar(&generateFix, "fix", false, "write what is out of step as it was generated, and delete what is no longer generated")
	watchFlag(generateCmd)
}
