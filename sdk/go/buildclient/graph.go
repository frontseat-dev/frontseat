package buildclient

import (
	"context"
	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"
	"iter"

	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
	"github.com/frontseat-dev/frontseat/sdk/go/internal/transport"
)

// Entities are the daemon's entities, each with the repository and
// the directories it governs and what it depends on, in the order of
// their references, asked for a page at a time as they are read.
// Reading them evaluates the build root, which may run a project's
// evaluation actions on the grid; nothing else is run.
func (client *Client) Entities(ctx context.Context) iter.Seq2[*buildv1.Entity, error] {
	return transport.Paged(func(token string) ([]*buildv1.Entity, string, error) {
		page, err := client.graph.ListEntities(ctx, &buildv1.ListEntitiesRequest{PageToken: token})
		return page.GetEntities(), page.GetNextPageToken(), err
	})
}

// Projects are what the plugins found in the build root to build, each
// with the entity that owns it, what it provides and what it requires,
// and where each requirement is said, asked for a page at a time as they
// are read. Reading them evaluates the build root, which may run a
// project's evaluation actions on the grid; nothing else is run.
func (client *Client) Projects(ctx context.Context) iter.Seq2[*buildv1.Project, error] {
	return transport.Paged(func(token string) ([]*buildv1.Project, string, error) {
		page, err := client.graph.ListProjects(ctx, &buildv1.ListProjectsRequest{PageToken: token})
		return page.GetProjects(), page.GetNextPageToken(), err
	})
}

// GeneratorConfigurations are the files the plugins' patterns of
// generator configurations select (a Buf template), each with the
// actions that generate from it, or the line that would enable one that
// takes no part, in the order of their repositories and paths, asked
// for a page at a time as they are read. Nothing is run of one that
// takes no part.
func (client *Client) GeneratorConfigurations(ctx context.Context) iter.Seq2[*buildv1.GeneratorConfiguration, error] {
	return transport.Paged(func(token string) ([]*buildv1.GeneratorConfiguration, string, error) {
		page, err := client.graph.ListGeneratorConfigurations(ctx, &buildv1.ListGeneratorConfigurationsRequest{PageToken: token})
		return page.GetGeneratorConfigurations(), page.GetNextPageToken(), err
	})
}

// PlannedActions reads the action declarations matching the targets.
func (client *Client) PlannedActions(ctx context.Context, config typev1.Profile, rules *buildv1.RuleFilter, targets ...string) iter.Seq2[*buildv1.PlannedAction, error] {
	return transport.Paged(func(token string) ([]*buildv1.PlannedAction, string, error) {
		page, err := client.graph.ListPlannedActions(ctx, &buildv1.ListPlannedActionsRequest{Targets: targets, Config: config, Rules: rules, PageToken: token})
		return page.GetActions(), page.GetNextPageToken(), err
	})
}
