package pluginhost

import (
	"context"
	"fmt"

	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
)

// ResolveExcerpts keeps inline and delegated answers in request order.
// Only the caller caches excerpts, by plugin, path and original file digest.
func (p *Plugin) ResolveExcerpts(ctx context.Context, request *pluginv1.ExcerptRequest, response *pluginv1.ExcerptResponse) ([][]byte, error) {
	if err := CheckExcerpt(p.Description.GetName(), request, response); err != nil {
		return nil, err
	}
	contents := make([][]byte, len(response.Files))
	var names []string
	groups := make(map[string][]int)
	for i, file := range response.Files {
		if _, ok := file.Value.(*pluginv1.FileExcerpt_Content); ok {
			contents[i] = file.GetContent()
			continue
		}
		name := file.GetEmbedded()
		if p.providers[name] == nil {
			return nil, fmt.Errorf("unknown embedded excerpt provider %q for %q", name, file.Path)
		}
		content := request.Files[i].Content
		if len(content) > ReadAtMost {
			contents[i] = content
			continue
		}
		if groups[name] == nil {
			names = append(names, name)
		}
		groups[name] = append(groups[name], i)
	}
	for _, name := range names {
		for indices := groups[name]; len(indices) > 0; {
			var batch providerBatch
			for _, i := range indices {
				data := request.Files[i].Content
				if batch.full(data) {
					break
				}
				batch.add("", data)
			}
			answers, err := p.providerReplies(ctx, name, batch.files, name, "--excerpt")
			if err != nil {
				return nil, err
			}
			for j, answer := range answers {
				contents[indices[j]] = answer
			}
			indices = indices[len(batch.files):]
		}
	}
	return contents, nil
}
