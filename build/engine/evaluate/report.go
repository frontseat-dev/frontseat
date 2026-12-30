package evaluate

import (
	"bytes"
	"context"
	"errors"
	"fmt"

	"github.com/frontseat-dev/frontseat/build/engine/plan"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"
)

// printedAtMost is the most of what a check printed that its plugin is
// handed, of each stream: findings are at the top.
const printedAtMost = 1 << 20

// Report asks the plugin that declared a check what the check found,
// from how it ended and what it printed, and returns the findings bound
// to the check's repository. A check no plugin declared, or one whose
// plugin does not serve the call, has no findings. What the plugin says
// is held to the contract: a rule it qualifies, a message, a file of the
// repository or none. The second result records whether the validated
// answer depends solely on the request, including on an Answers hit.
func Report(ctx context.Context, src Source, plugins []*pluginhost.Plugin, answers *Answers, action plan.Action, exitCode int, stdout, stderr []byte) ([]*typev1.Diagnostic, bool, error) {
	plugin := pluginhost.Named(plugins, action.Label.Plugin)
	if plugin == nil || action.Context == nil {
		return nil, false, nil
	}
	if len(stdout) > printedAtMost || len(stderr) > printedAtMost {
		return nil, false, fmt.Errorf("check %s produced an incomplete report (more than %d bytes per stream)", action.Label, printedAtMost)
	}
	request := &pluginv1.ReportRequest{
		Context: action.Context,
		Root:    action.ProjectRoot,
		Action:  action.Name(),
		Of: &pluginv1.ReportRequest_Check{Check: &pluginv1.CheckRun{
			ExitCode: int32(exitCode),
			Stdout:   cut(stdout),
			Stderr:   cut(stderr),
		}},
	}
	response := &pluginv1.ReportResponse{}
	_, reads, err := answers.askObserved(ctx, plugin, repositoryView{source: src, repository: action.Repository}, "Report", request, response)
	if errors.Is(err, pluginhost.ErrUnsupported) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, mistaken(action.Repository, err)
	}
	if err := pluginhost.CheckReport(action.Label.Plugin, request, response); err != nil {
		return nil, false, fmt.Errorf("plugin %s, asked what %s found: %w", action.Label.Plugin, action.Label, err)
	}
	for _, found := range response.GetDiagnostics() {
		if location := found.GetSourceLocation(); location != nil {
			location.Repository = action.Repository
		}
	}
	return response.GetDiagnostics(), len(reads) == 0, nil
}

// cut is the start of what was printed, as much as a plugin is handed,
// ending at a line's end: a finding is a line, and a plugin is handed no
// part of one.
func cut(printed []byte) []byte {
	if len(printed) <= printedAtMost {
		return printed
	}
	end := bytes.LastIndexByte(printed[:printedAtMost], '\n')
	if end < 0 {
		return nil
	}
	return printed[:end+1]
}

// Tested asks the plugin that declared a test what its runner's report
// says of a run that ended by exitCode: how many tests ran, and whether
// the run finished. The plugin is told the report alone, and reads
// nothing through the host (askAlone), so its answer is one of the
// report, kept by its digest.
func Tested(ctx context.Context, plugins []*pluginhost.Plugin, answers *Answers, action plan.Action, exitCode int, report ToolReport) (*pluginv1.TestResult, string, error) {
	told := &pluginv1.ToolReport{Sha256: report.SHA256, Size: uint64(report.Size)}
	request := &pluginv1.ReportRequest{Of: &pluginv1.ReportRequest_Test{Test: &pluginv1.TestRun{ExitCode: int32(exitCode), Report: told}}}
	response, why, err := askReport(ctx, plugins, answers, action, request, told, report.Read, "whether tests ran")
	return response.GetTest(), why, err
}

// Exported asks the plugin that declared an action what its tool's report
// says it exports as export: files beneath the export's directory,
// relative to the action's project. The plugin is told the report alone,
// as Tested is.
func Exported(ctx context.Context, plugins []*pluginhost.Plugin, answers *Answers, action plan.Action, export string, report ToolReport) ([]string, string, error) {
	told := &pluginv1.ToolReport{Sha256: report.SHA256, Size: uint64(report.Size)}
	request := &pluginv1.ReportRequest{Of: &pluginv1.ReportRequest_Export{Export: &pluginv1.ExportRun{Export: export, Report: told}}}
	response, why, err := askReport(ctx, plugins, answers, action, request, told, report.Read, "what it exports as "+export)
	return response.GetExported(), why, err
}

// ToolReport is a report a tool wrote, as a plugin is asked of it: kept by
// its hex sha256 and its size, and read whole only where no answer of it
// is kept.
type ToolReport struct {
	SHA256 string
	Size   int64
	Read   func(context.Context) ([]byte, error)
}

// askReport asks the plugin that declared an action about what its tool
// reported, told nothing of a repository, and holds its answer to the
// part asked. A plugin that is not loaded, does not serve the call or
// cannot read the report is why the action fails, naming the plugin: it
// said its tool reports, and nothing else reads it. A report the grid
// could not bring is an error, and no plugin's.
func askReport(ctx context.Context, plugins []*pluginhost.Plugin, answers *Answers, action plan.Action, request *pluginv1.ReportRequest, told *pluginv1.ToolReport, read func(context.Context) ([]byte, error), what string) (*pluginv1.ReportResponse, string, error) {
	plugin := pluginhost.Named(plugins, action.Label.Plugin)
	if plugin == nil || action.Context == nil {
		return nil, fmt.Sprintf("plugin %s, which declared %s, is not loaded to read %s", action.Label.Plugin, action.Label, what), nil
	}
	request.Context, request.Root, request.Action = action.Context, action.ProjectRoot, action.Name()
	response := &pluginv1.ReportResponse{}
	// The report is read only where no answer of its digest is kept.
	fill := func(ctx context.Context) error {
		content, err := read(ctx)
		told.Content = content
		return err
	}
	if _, _, err := answers.answerAlone(ctx, plugin, "Report", request, response, fill); err != nil {
		var unread *unreadReport
		switch {
		case errors.As(err, &unread):
			return nil, "", unread.err
		case ctx.Err() != nil:
			return nil, "", ctx.Err()
		case errors.Is(err, pluginhost.ErrUnsupported):
			return nil, fmt.Sprintf("plugin %s says %s reports %s, and serves no Report to read it", action.Label.Plugin, action.Label, what), nil
		}
		return nil, fmt.Sprintf("plugin %s could not read %s of %s from its tool's report: %v", action.Label.Plugin, what, action.Label, err), nil
	}
	if err := pluginhost.CheckReport(action.Label.Plugin, request, response); err != nil {
		return nil, fmt.Sprintf("plugin %s, asked %s of %s: %v", action.Label.Plugin, what, action.Label, err), nil
	}
	return response, "", nil
}
