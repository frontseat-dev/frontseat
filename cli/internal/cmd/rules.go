package cmd

import (
	"fmt"

	"github.com/spf13/cobra"

	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
	"github.com/frontseat-dev/frontseat/sdk/go/buildclient"
	"github.com/frontseat-dev/frontseat/sdk/go/rules"
)

var (
	checkCmd  = ruleCommand("check", "Evaluate all applicable rules", buildv1.BuildOperation_BUILD_OPERATION_CHECK)
	lintCmd   = ruleCommand("lint", "Check code quality", buildv1.BuildOperation_BUILD_OPERATION_LINT)
	formatCmd = ruleCommand("format", "Format source files", buildv1.BuildOperation_BUILD_OPERATION_FORMAT)
)

func ruleCommand(name, short string, op buildv1.BuildOperation) *cobra.Command {
	cmd := &cobra.Command{Use: name + " [TARGET...]", Short: short}
	var fix, report bool
	if name == "format" {
		cmd.Long = "Format source files in the checkout. Use --check to report without writing."
		cmd.Flags().BoolVar(&report, "check", false, "report without changing files")
	} else {
		cmd.Flags().BoolVar(&fix, "fix", false, "apply supported fixes to the checkout")
	}
	if name == "check" {
		ruleFlags(cmd)
	}
	buildFlags(cmd)
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		filter, err := ruleFilter(cmd)
		if err != nil {
			return err
		}
		write := fix || name == "format" && !report
		if watch, _ := cmd.Flags().GetBool("watch"); watch && write && name == "format" {
			return fmt.Errorf("format --watch requires --check")
		}
		return builds(cmd, (*buildclient.Client).Build, buildclient.BuildRequest{Targets: args, Operation: op, Fix: write, Rules: filter})
	}
	return cmd
}

func ruleFlags(cmd *cobra.Command) {
	cmd.Flags().String("type", "", "filter by compliance or conformance")
	cmd.Flags().String("category", "", "filter by category")
	cmd.Flags().String("rule", "", "filter by qualified rule ID")
}
func ruleFilter(cmd *cobra.Command) (*buildv1.RuleFilter, error) {
	flags := cmd.Flags()
	if flags.Lookup("rule") == nil {
		return nil, nil
	}
	kind, _ := flags.GetString("type")
	category, _ := flags.GetString("category")
	id, _ := flags.GetString("rule")
	if flags.Changed("type") && !rules.ValidType(kind) {
		return nil, fmt.Errorf("--type must be compliance or conformance")
	}
	if flags.Changed("category") && category == "" || flags.Changed("rule") && id == "" {
		return nil, fmt.Errorf("a rule filter cannot be empty")
	}
	if cmd.Name() == "check" && kind == "" && category == "" && id == "" {
		return nil, nil
	}
	return &buildv1.RuleFilter{Type: kind, Category: category, Id: id}, nil
}
