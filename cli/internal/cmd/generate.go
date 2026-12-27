package cmd

import (
	"github.com/spf13/cobra"

	"github.com/frontseat-dev/frontseat/sdk/go/buildclient"
)

var (
	generateFix bool
)

// generateCmd checks, or writes, the source the workspace generates.
var generateCmd = &cobra.Command{
	Use:   "generate [TARGET...]",
	Short: "Verify or update generated source",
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
named. Nothing else is built or checked but what they need. build holds
the checkout to the same, and writes nothing without --fix.

Every generator configuration a plugin finds takes part (a Buf template,
run in the directory that holds it); .frontseatignore leaves one out.
Where what is pointed at holds nothing that generates source, the build
ends with NO_GENERATORS_FOUND and the command exits 4. Otherwise it follows the build to its end and exits with its exit
code. --watch generates again each time something a build reads
changed, as build --watch builds again, until it is interrupted; it
does not go with --fix.`,
	Example: examples(`generate
generate --fix
generate platform/apis/
generate //api:buf.generate`),
	RunE: func(cmd *cobra.Command, args []string) error {
		return builds(cmd, (*buildclient.Client).Generate, buildclient.BuildRequest{Targets: args, Fix: generateFix})
	},
}

func init() {
	generateCmd.Flags().BoolVar(&generateFix, "fix", false, "update generated files and remove obsolete outputs")
	buildFlags(generateCmd)
}
