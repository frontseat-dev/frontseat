package cmd

import (
	"errors"
	"os"

	"github.com/spf13/cobra"
	"golang.org/x/term"
)

func outputFlags(cmd *cobra.Command) {
	flags := cmd.Flags()
	flags.String("output", "auto", "build progress: auto (live on a terminal), plain (periodic lines), or json (one build event per line)")
	flags.Bool("verbose", false, "print every action as it finishes")
	flags.Bool("quiet", false, "print only failures, diagnostics, changes and the result")
	cmd.PreRunE = func(cmd *cobra.Command, _ []string) error {
		format, _ := cmd.Flags().GetString("output")
		switch format {
		case "auto", "plain", "json":
		default:
			return errors.New("--output must be auto, plain or json")
		}
		verbose, _ := cmd.Flags().GetBool("verbose")
		quiet, _ := cmd.Flags().GetBool("quiet")
		if verbose && quiet || format == "json" && (verbose || quiet) {
			return errors.New("--verbose, --quiet and --output=json are mutually exclusive")
		}
		return nil
	}
}

// outputMode leaves replay, releases, generation and runs on the full printer.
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
