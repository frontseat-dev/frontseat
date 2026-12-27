package cmd

import (
	"context"
	"fmt"
	"iter"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/frontseat-dev/frontseat/cli/internal/ui/plain"
	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"
	"github.com/frontseat-dev/frontseat/sdk/go/buildclient"
	"github.com/frontseat-dev/frontseat/sdk/go/enum"
)

var executionCmd = &cobra.Command{Use: "execution", Short: "Inspect and manage executions"}

func buildID(cmd *cobra.Command, args []string) error {
	if err := cobra.ExactArgs(1)(cmd, args); err != nil {
		return err
	}
	if !strings.HasPrefix(args[0], "build_") {
		return fmt.Errorf("%s requires a build ID", cmd.Name())
	}
	return nil
}

func executionCommand(use, short string, do func(context.Context, *buildclient.Client, []string) error) *cobra.Command {
	return &cobra.Command{Use: use, Short: short, Args: func(cmd *cobra.Command, args []string) error {
		if cmd.Name() == "list" {
			return cobra.NoArgs(cmd, args)
		}
		if err := cobra.MinimumNArgs(1)(cmd, args); err != nil {
			return err
		}
		kind, suffix, _ := strings.Cut(args[0], "_")
		if suffix == "" || (kind != "run" && kind != "build" && kind != "rel") {
			return fmt.Errorf("expected a build_, run_ or rel_ ID")
		}
		if cmd.Name() == "logs" {
			if kind == "rel" {
				return fmt.Errorf("use execution describe %s to find the production build ID", plain.Shown(args[0]))
			}
			if kind == "build" {
				return cobra.MaximumNArgs(2)(cmd, args)
			}
		}
		return cobra.ExactArgs(1)(cmd, args)
	}, RunE: func(cmd *cobra.Command, args []string) error {
		return withDaemon(func(w *buildclient.Client) error { return do(cmd.Context(), w, args) })
	}}
}
func init() {
	executionCmd.AddCommand(
		executionCommand("list", "List builds, runs and releases, newest first", listExecutions),
		executionCommand("describe ID", "Show an execution and its outcome", describeExecution),
		executionCommand("cancel ID", "Stop an execution", cancelExecution),
		executionCommand("logs ID [ACTION]", "Show a program log or one build action's log", executionLogs),
		buildEventsCmd, buildActionsCmd)
	buildEventsCmd.Flags().Int64Var(&buildFrom, "from", 0, "start at this event number")
}

func releaseSummary(r *buildv1.Release) {
	said("%s  %s", plain.Shown(r.GetId()), enum.Word(r.GetState()))
}
func listExecutions(ctx context.Context, w *buildclient.Client, _ []string) error {
	type entry struct {
		at   time.Time
		show func()
	}
	var all []entry
	for b, err := range w.Builds(ctx) {
		if err != nil {
			return err
		}
		all = append(all, entry{b.GetCreateTime().AsTime(), func() { said("%s  %s", plain.Shown(b.GetId()), state(b)) }})
	}
	for r, err := range w.Runs(ctx) {
		if err != nil {
			return err
		}
		all = append(all, entry{r.GetCreateTime().AsTime(), func() { said("%s  %s  %s", plain.Shown(r.GetId()), plain.RunState(r), plain.Shown(r.GetTarget())) }})
	}
	for r, err := range w.Releases(ctx) {
		if err != nil {
			return err
		}
		all = append(all, entry{r.GetCreateTime().AsTime(), func() { releaseSummary(r) }})
	}
	slices.SortStableFunc(all, func(a, b entry) int { return b.at.Compare(a.at) })
	for _, e := range all {
		e.show()
	}
	return nil
}
func describeExecution(ctx context.Context, w *buildclient.Client, args []string) error {
	id := args[0]
	printer := plain.Printer{Out: out}
	var build string
	switch {
	case strings.HasPrefix(id, "run_"):
		r, err := w.RunByID(id).Describe(ctx)
		if err != nil {
			return err
		}
		printer.Run(r)
		build = r.GetBuildId()
	case strings.HasPrefix(id, "rel_"):
		r, err := w.ReleaseByID(id).Describe(ctx)
		if err != nil {
			return err
		}
		printer.Release(r)
		build = r.GetBuildId()
	default:
		b, err := w.BuildByID(id).Describe(ctx)
		if err != nil {
			return err
		}
		said("%s  %s", plain.Shown(b.GetId()), state(b))
		if why := b.GetFailure(); why != "" {
			said("  %s", plain.Shown(why))
		}
	}
	if build != "" {
		said("  build  %s", plain.Shown(build))
	}
	return nil
}
func cancelExecution(ctx context.Context, w *buildclient.Client, args []string) error {
	id := args[0]
	var err error
	switch {
	case strings.HasPrefix(id, "run_"):
		_, err = w.RunByID(id).Cancel(ctx)
	case strings.HasPrefix(id, "rel_"):
		_, err = w.ReleaseByID(id).Cancel(ctx)
	default:
		_, err = w.BuildByID(id).Cancel(ctx)
	}
	return err
}
func executionLogs(ctx context.Context, w *buildclient.Client, args []string) error {
	id := args[0]
	if len(args) == 1 && strings.HasPrefix(id, "build_") {
		example := "ACTION"
		for action, err := range w.BuildByID(id).Actions(ctx) {
			if err != nil {
				return err
			}
			if example == "ACTION" {
				example = plain.Shown(action.GetLabel())
			}
			said("%s", plain.Shown(action.GetLabel()))
		}
		return fmt.Errorf("choose an action with %s execution logs %s %s", rootCmd.Name(), plain.Shown(id), example)
	}
	var logs iter.Seq2[*typev1.LogLine, error]
	if len(args) == 2 {
		logs = w.BuildByID(id).Logs(ctx, args[1])
	} else {
		logs = w.RunByID(id).Logs(ctx)
	}
	for line, err := range logs {
		if err != nil {
			return err
		}
		plain.Printer{Out: out}.Line(line)
	}
	return nil
}
