package cmd

import (
	"github.com/spf13/cobra"

	"github.com/frontseat-dev/frontseat/cli/internal/ui/plain"
	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
	"github.com/frontseat-dev/frontseat/sdk/go/buildclient"
	"github.com/frontseat-dev/frontseat/sdk/go/entity"
)

var releaseCmd = &cobra.Command{
	Use:   "release ENTITY...",
	Short: "Release projects and publish artifacts",
	Long: `Release one or more entities using the production configuration.

Frontseat builds changed units, tags them and pushes the tags.
A release with no changes succeeds without publishing.

Git or CI selects the commit. Frontseat releases the checked-out commit.`,
	Example: examples(`release gateway
release system:kiosk
release domain:retail`),
	Args: cobra.MinimumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		entities, err := typed(args)
		if err != nil {
			return err
		}
		w, err := building()
		if err != nil {
			return err
		}
		ctx := cmd.Context()
		printer := plain.Printer{Out: out}
		request := buildclient.ReleaseRequest{Entities: entities}
		release, err := w.Release(ctx, request)
		if err != nil {
			return err
		}
		// It is named at once: whoever is interrupted from here on, or
		// loses the daemon, finds it again by this, and it goes on.
		printer.Began(release.ID())
		// Its build is followed as a build is; a plan that builds nothing
		// has none.
		built, err := release.BuildID(ctx)
		if err != nil {
			return err
		}
		if built != "" {
			build := w.BuildByID(built)
			// A build that cannot be followed is still a release that
			// goes on: it is waited for all the same, and says how it
			// ended.
			if _, err := follow(cmd, build, 0); err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				complained("%s: the build %s could not be followed: %v", rootCmd.Name(), build.ID(), err)
			}
		}
		ended, err := release.Wait(ctx)
		if err != nil {
			return err
		}
		printer.Release(ended)
		// A release that did not succeed did not do what was asked: one
		// that failed, one whose tags did not all leave the workspace,
		// and one cancelled. Whatever runs the command is told so.
		if ended.GetState() != buildv1.Release_STATE_SUCCEEDED {
			exitCode = 1
		}
		return nil
	},
}

// typed reads names of entities as a person types them (greet,
// system:kiosk, component:default/greet), and refuses, before any
// server is asked, one that is none.
func typed(names []string) ([]entity.Pattern, error) {
	var out []entity.Pattern
	for _, name := range names {
		p, err := entity.ParsePattern(name)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, nil
}
