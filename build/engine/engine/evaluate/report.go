package evaluate

import (
	"bytes"
	"context"
	"errors"
	"fmt"

	"github.com/frontseat-dev/frontseat/build/engine/engine/plan"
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
// repository or none.
func Report(ctx context.Context, src Source, plugins []*pluginhost.Plugin, answers *Answers, action plan.Action, exitCode int, stdout, stderr []byte) ([]*typev1.Diagnostic, error) {
	plugin := pluginhost.Named(plugins, action.Label.Plugin)
	if plugin == nil || action.Context == nil {
		return nil, nil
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
	_, err := answers.ask(ctx, plugin, repositoryView{source: src, repository: action.Repository}, "Report", request, response)
	if errors.Is(err, pluginhost.ErrUnsupported) {
		return nil, nil
	}
	if err != nil {
		return nil, mistaken(action.Repository, err)
	}
	if err := pluginhost.CheckReport(action.Label.Plugin, request, response); err != nil {
		return nil, fmt.Errorf("plugin %s, asked what %s found: %w", action.Label.Plugin, action.Label, err)
	}
	for _, found := range response.GetDiagnostics() {
		if location := found.GetSourceLocation(); location != nil {
			location.Repository = action.Repository
		}
	}
	return response.GetDiagnostics(), nil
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
func Tested(ctx context.Context, plugins []*pluginhost.Plugin, answers *Answers, action plan.Action, exitCode int, report []byte, sha256 string) (*pluginv1.TestResult, error) {
	request := &pluginv1.ReportRequest{Of: &pluginv1.ReportRequest_Test{Test: &pluginv1.TestRun{
		ExitCode: int32(exitCode),
		Report:   toolReport(report, sha256),
	}}}
	response, err := askReport(ctx, plugins, answers, action, request, "whether tests ran")
	return response.GetTest(), err
}

// Exported asks the plugin that declared an action what its tool's report
// says it exports as export: files beneath the export's directory,
// relative to the action's project. The plugin is told the report alone,
// as Tested is.
func Exported(ctx context.Context, plugins []*pluginhost.Plugin, answers *Answers, action plan.Action, export string, report []byte, sha256 string) ([]string, error) {
	request := &pluginv1.ReportRequest{Of: &pluginv1.ReportRequest_Export{Export: &pluginv1.ExportRun{
		Export: export,
		Report: toolReport(report, sha256),
	}}}
	response, err := askReport(ctx, plugins, answers, action, request, "what it exports as "+export)
	return response.GetExported(), err
}

func toolReport(content []byte, sha256 string) *pluginv1.ToolReport {
	return &pluginv1.ToolReport{Sha256: sha256, Size: uint64(len(content)), Content: content}
}

// askReport asks the plugin that declared an action about what its tool
// reported, told nothing of a repository, and holds its answer to the
// part asked. A plugin that is not loaded, or does not serve the call,
// fails the action: it said its tool reports, and nothing else reads it.
func askReport(ctx context.Context, plugins []*pluginhost.Plugin, answers *Answers, action plan.Action, request *pluginv1.ReportRequest, what string) (*pluginv1.ReportResponse, error) {
	plugin := pluginhost.Named(plugins, action.Label.Plugin)
	if plugin == nil || action.Context == nil {
		return nil, fmt.Errorf("plugin %s, which declared %s, is not loaded to read %s", action.Label.Plugin, action.Label, what)
	}
	request.Context, request.Root, request.Action = action.Context, action.ProjectRoot, action.Name()
	response := &pluginv1.ReportResponse{}
	if _, err := answers.askAlone(ctx, plugin, "Report", request, response); err != nil {
		if errors.Is(err, pluginhost.ErrUnsupported) {
			return nil, fmt.Errorf("plugin %s says %s reports %s, and serves no Report to read it", action.Label.Plugin, action.Label, what)
		}
		return nil, mistaken(action.Repository, err)
	}
	if err := pluginhost.CheckReport(action.Label.Plugin, request, response); err != nil {
		return nil, fmt.Errorf("plugin %s, asked %s of %s: %w", action.Label.Plugin, what, action.Label, err)
	}
	return response, nil
}
