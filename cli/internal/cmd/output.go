package cmd

import (
	"errors"
	"os"

	"github.com/spf13/cobra"
	"golang.org/x/term"
)

func outputFlag(cmd *cobra.Command, help string) {
	cmd.Flags().StringP("output", "o", "auto", help)
	cmd.RegisterFlagCompletionFunc("output", cobra.FixedCompletions([]string{"auto", "plain", "json"}, cobra.ShellCompDirectiveNoFileComp))
	cmd.PreRunE = func(cmd *cobra.Command, _ []string) error {
		flags := cmd.Flags()
		format, _ := flags.GetString("output")
		switch format {
		case "auto", "plain", "json":
		default:
			return errors.New("--output must be auto, plain or json")
		}
		if flags.Lookup("verbose") != nil {
			verbose, _ := flags.GetBool("verbose")
			quiet, _ := flags.GetBool("quiet")
			if verbose && quiet || format == "json" && (verbose || quiet) {
				return errors.New("--verbose, --quiet and --output=json are mutually exclusive")
			}
		}
		return nil
	}
}

// outputMode leaves replay, releases and runs on the full printer.
func outputMode(cmd *cobra.Command) string {
	flags := cmd.Flags()
	if flags.Lookup("output") == nil {
		return "verbose"
	}
	if verbose, _ := flags.GetBool("verbose"); verbose {
		return "verbose"
	}
	if quiet, _ := flags.GetBool("quiet"); quiet {
		return "quiet"
	}
	format, _ := flags.GetString("output")
	return format
}

// Only redraw an actual terminal. A pipe stays readable even with a terminal on stdin.
func terminalSize() (int, int) {
	if f, ok := out.(*os.File); ok {
		width, height, err := term.GetSize(int(f.Fd()))
		if err == nil {
			return width, height
		}
	}
	return 0, 0
}

func watchNotice(cmd *cobra.Command, format string, args ...any) {
	switch outputMode(cmd) {
	case "json":
		complained(format, args...)
	case "quiet":
	default:
		said(format, args...)
	}
}
