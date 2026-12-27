package cmd

import (
	"encoding/json"
	"github.com/frontseat-dev/frontseat/cli/internal/machine"
	"github.com/frontseat-dev/frontseat/cli/internal/ui/plain"
	"github.com/spf13/cobra"
)

var statusCmd = &cobra.Command{Use: "status", Short: "Show the current build environment", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, args []string) error {
	root, err := directory()
	if err != nil {
		return err
	}
	mode, platform, err := machine.Environment()
	if err != nil {
		return err
	}
	if format, _ := cmd.Flags().GetString("output"); format == "json" {
		return json.NewEncoder(out).Encode(map[string]any{"root": root, "execution": mode, "os": platform["OSFamily"], "isa": platform["ISA"]})
	}
	said("Root       %s", plain.Shown(root))
	said("Execution  %s", mode)
	for _, key := range []string{"OSFamily", "ISA"} {
		value := platform[key]
		if value == "" {
			value = "unspecified"
		}
		said("%-11s%s", key, plain.Shown(value))
	}
	return nil
}}

func init() { outputFlag(statusCmd, "output format (auto, plain or json)") }
