package evaluate

import (
	"context"
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/frontseat-dev/frontseat/build/engine/pins"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
	"google.golang.org/protobuf/proto"

	"github.com/frontseat-dev/frontseat/build/engine/model"
	"github.com/frontseat-dev/frontseat/build/engine/pattern"
	"github.com/frontseat-dev/frontseat/build/engine/plan"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
)

// The index is immutable once published. Every view is scoped to one
// repository and every lookup to the plugin which declared the query.
type manifestKey struct{ repository, plugin, path string }
type manifestValue struct {
	digest, tools string
	content       []byte
}
type metadataIndex map[manifestKey]manifestValue

func (v repositoryView) Metadata(plugin, file string) ([]byte, bool) {
	value, ok := v.metadata[manifestKey{v.repository, plugin, file}]
	return value.content, ok
}

type metadataPhase struct {
	src               Source
	grid              Grid
	previous, current metadataIndex
}

type manifestQuery struct {
	key    manifestKey
	digest string
}

func (m *metadataPhase) prepare(ctx context.Context, view repositoryView, plugin *pluginhost.Plugin, requests []*pluginv1.AnalyzeRequest) error {
	d := plugin.Description
	if len(requests) == 0 || len(d.Metadata) == 0 {
		return nil
	}
	for _, cmd := range d.Metadata {
		if cmd.Embedded != "" {
			if m != nil && m.src != nil && len(requests) > 1 {
				guard, _ := view.source.(generatedView)
				var files []string
				for _, req := range requests {
					for _, file := range req.Matched {
						if path.Base(file) == cmd.Filename && !guard.covered(view.repository, file) {
							files = append(files, file)
						}
					}
				}
				if len(files) > 1 {
					if err := plugin.WarmMetadata(ctx, repositoryView{source: m.src, repository: view.repository}, cmd.Embedded, files); err != nil {
						return err
					}
				}
			}
			continue
		}
		var tools string
		var missing []manifestQuery
		for _, req := range requests {
			for _, file := range req.Matched {
				if path.Base(file) != cmd.Filename {
					continue
				}
				if m == nil || m.grid == nil {
					return errNoGrid
				}
				// Record this digest even on reuse so the next graph still observes it.
				digest, found, err := view.Digest(ctx, file)
				if err != nil {
					return err
				}
				if !found {
					return fmt.Errorf("missing manifest %q", file)
				}
				if tools == "" {
					identity, err := (proto.MarshalOptions{Deterministic: true}).Marshal(cmd)
					if err != nil {
						return err
					}
					tools = plugin.Digest + ":" + string(identity)
					pins, err := metadataTools(ctx, view, cmd.Tool)
					if err != nil {
						return err
					}
					tools += pins
				}
				key := manifestKey{view.repository, d.Name, file}
				if m.current == nil {
					m.current = make(metadataIndex)
				}
				if held, ok := m.previous[key]; ok && held.digest == digest && held.tools == tools {
					m.current[key] = held
				} else {
					missing = append(missing, manifestQuery{key, digest})
				}
			}
		}
		for batch := range slices.Chunk(missing, 128) {
			if err := m.run(ctx, cmd, tools, batch); err != nil {
				return err
			}
		}
	}
	return nil
}

// Versions alone miss changes to the backend, environment and install artifacts.
func metadataTools(ctx context.Context, view repositoryView, tool string) (string, error) {
	lock, _, err := view.Read(ctx, pins.Files[1])
	if err != nil {
		return "", err
	}
	beside, err := pins.Sidecars(lock, []string{tool})
	if err != nil {
		return "", err
	}
	var identity strings.Builder
	for _, file := range slices.Concat(pins.Files, beside) {
		digest, found, err := view.Digest(ctx, file)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(&identity, "%q:%t:%q;", file, found, digest)
	}
	return identity.String(), nil
}

func metadataDirectory(batch []manifestQuery) string {
	used := make(map[string]bool, len(batch))
	for _, q := range batch {
		top, _, _ := strings.Cut(q.key.path, "/")
		used[top] = true
	}
	dir := "_metadata"
	for used[dir] {
		dir += "_"
	}
	return dir
}

// A single manifest needs neither a shell nor an output directory.
func metadataCommand(cmd *pluginv1.MetadataProvider, batch []manifestQuery) ([]string, *pluginv1.Evaluate) {
	evaluation := &pluginv1.Evaluate{Result: &pluginv1.ResultSource{Source: &pluginv1.ResultSource_Stdout{Stdout: &pluginv1.StandardOutput{}}}}
	if len(batch) == 1 {
		return append([]string{cmd.Tool}, cmd.Arguments...), evaluation
	}
	metadataDir := metadataDirectory(batch)
	// Only positional parameter numbers enter the script. Tool arguments and
	// filenames are separate argv entries, including paths with shell syntax.
	var invocation strings.Builder
	for i := 0; i <= len(cmd.Arguments); i++ {
		fmt.Fprintf(&invocation, "\"${%d}\" ", i+1)
	}
	script := fmt.Sprintf(`mkdir %s
i=-%d
for file do
 i=$((i+1))
 if [ "$i" -gt 0 ]; then
  %s"$file" </dev/null >"%s/$i" || { echo "metadata failed for $file" >&2; exit 1; }
 fi
done`, metadataDir, len(cmd.Arguments)+1, invocation.String(), metadataDir)
	args := append([]string{"sh", "-ec", script, "metadata", cmd.Tool}, cmd.Arguments...)
	evaluation.Directory = metadataDir
	evaluation.Files = []string{"*"}
	return args, evaluation
}

func (m *metadataPhase) run(ctx context.Context, cmd *pluginv1.MetadataProvider, tools string, batch []manifestQuery) error {
	key := batch[0].key

	args, evaluation := metadataCommand(cmd, batch)
	var inputs []string
	for _, q := range batch {
		args = append(args, "./"+q.key.path)
		inputs = append(inputs, pattern.Escaped(q.key.path))
	}
	label := model.Label{Path: key.repository, Plugin: key.plugin, Name: "evaluate/metadata"}
	action := plan.Action{
		Repository: key.repository, Label: label,
		Sources: []pattern.Group{{Patterns: inputs, Committed: true}},
		Declared: &pluginv1.Action{
			Name: label.Name, Tools: []string{cmd.Tool},
			Command: &pluginv1.Command{Arguments: args, Environment: cmd.Environment},
			Kind:    &pluginv1.Action_Evaluate{Evaluate: evaluation},
		},
	}
	actions := []plan.Action{action}
	result, ok := m.grid(ctx, m.src, actions, actions)[label]
	if !ok {
		return fmt.Errorf("%s returned no metadata result", cmd.Tool)
	}
	if result.Failed != nil {
		failure := fmt.Errorf("%s: %w", cmd.Tool, result.Failed)
		if result.Unrun || ctx.Err() != nil {
			return failure
		}
		return &model.Mistake{Repository: key.repository, Message: failure.Error(), Cause: failure}
	}
	if len(batch) == 1 {
		m.current[key] = manifestValue{batch[0].digest, tools, result.Content}
		return nil
	}
	files := make(map[string][]byte, len(result.Files))
	for _, file := range result.Files {
		files[file.Path] = file.Content
	}
	if len(result.Files) != len(batch) || len(files) != len(batch) {
		return fmt.Errorf("%s returned an incomplete or unexpected set of metadata files", cmd.Tool)
	}
	for i, q := range batch {
		content, ok := files[path.Join(evaluation.Directory, strconv.Itoa(i+1))]
		if !ok {
			return fmt.Errorf("%s returned no metadata for %q", cmd.Tool, q.key.path)
		}
		m.current[q.key] = manifestValue{q.digest, tools, content}
	}
	return nil
}
