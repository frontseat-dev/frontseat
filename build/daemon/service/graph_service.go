package service

import (
	"context"
	"errors"
	"path"
	"strings"

	connect "connectrpc.com/connect/v2"
	"google.golang.org/grpc/codes"

	"github.com/frontseat-dev/frontseat/build/engine/evaluate"
	"github.com/frontseat-dev/frontseat/build/engine/model"
	"github.com/frontseat-dev/frontseat/build/engine/plan"
	"github.com/frontseat-dev/frontseat/build/engine/release"
	"github.com/frontseat-dev/frontseat/common/record"
	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
	"github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1/buildv1alpha1connect"
	"github.com/frontseat-dev/frontseat/sdk/go/entity"
	"github.com/frontseat-dev/frontseat/sdk/go/rules"
)

// graphService serves what a workspace is made of, without running any
// of it.
type graphService struct {
	buildv1alpha1connect.UnimplementedGraphServiceHandler
	builds  *builds
	session *evaluate.Session
}

var _ buildv1alpha1connect.GraphServiceHandler = (*graphService)(nil)

// evaluated returns what there is to build in the workspace as it
// stands: what a release plans from. Each project whose plugin asks its
// own tool what it is made of is planned from what that left, run on the
// grid, as a production build of the whole workspace plans it, which is
// what a release builds, and kept as a build's
// plan is, so that what a Plan declares (an action, what publishes) is
// what the release sees. A mistake in what a repository or an entity
// says is whoever asked's to hear of, as a precondition that failed; a
// project whose evaluation failed is kept unplanned, and refused to what
// reaches it (reachesUnplanned).
func (s *graphService) evaluated(ctx context.Context) (evaluate.Evaluation, error) {
	evaluated, err := s.session.Planned(ctx)
	return evaluated, graphFailure(err)
}

type graphSourceError struct {
	error
	code codes.Code
}

func (s *graphService) source(ctx context.Context) (evaluate.Source, []record.Located, error) {
	tree, entities, err := sourceOf(s.builds.workspace, nil)
	if err != nil {
		return nil, nil, &graphSourceError{err, codes.FailedPrecondition}
	}
	held, err := s.builds.files.TakeUnwatched(ctx, tree)
	if err != nil {
		return nil, nil, &graphSourceError{err, codes.Internal}
	}
	return held, entities, nil
}
func graphFailure(err error) error {
	fallback, reason := codes.Internal, ""
	var source *graphSourceError
	var mistake *model.Mistake
	if errors.As(err, &source) {
		err, fallback = source.error, source.code
		if fallback == codes.FailedPrecondition {
			reason = "WORKSPACE_NOT_READY"
		}
	} else if errors.As(err, &mistake) {
		fallback, reason = codes.FailedPrecondition, "SOURCE_MISTAKEN"
	} else if errors.Is(err, evaluate.ErrSessionClosed) {
		fallback, reason = codes.Unavailable, "DAEMON_ENDING"
	}
	return failedRPC(err, fallback, reason)
}

// ListProjects returns the projects the plugins found, each with the
// options it is built with and where each is set, what it requires and
// what provides that.
func (s *graphService) ListProjects(ctx context.Context, req *buildv1.ListProjectsRequest) (*buildv1.ListProjectsResponse, error) {
	out, err := s.session.Projects(ctx)
	if err != nil {
		return nil, graphFailure(err)
	}
	// What the session answers is its own: the page is a response of
	// its own.
	projects, next, err := paged(out.GetProjects(), req.GetPageSize(), req.GetPageToken())
	if err != nil {
		return nil, err
	}
	return &buildv1.ListProjectsResponse{Projects: projects, NextPageToken: next}, nil
}

// ListEntities returns the entities the workspace holds, each with what
// it depends on: what the source says, which nobody wrote.
func (s *graphService) ListEntities(ctx context.Context, req *buildv1.ListEntitiesRequest) (*buildv1.ListEntitiesResponse, error) {
	evaluated, err := s.session.Facts(ctx)
	if err != nil {
		return nil, graphFailure(err)
	}
	out := &buildv1.ListEntitiesResponse{}
	resolved, err := release.Resolve(releasing(evaluated))
	if err != nil {
		return nil, releaseFailure(err)
	}
	// Where each repository stands, as the directory's manifest records
	// it of what was brought: a checkout the daemon was given has none.
	held, err := s.builds.workspace.Holds()
	if err != nil {
		return nil, graphFailure(&graphSourceError{err, codes.FailedPrecondition})
	}
	commits := map[string]string{}
	for _, r := range held.Repositories {
		commits[r.Name] = r.Commit
	}
	for _, known := range evaluated.Catalog.Nodes(evaluated.DependsOn) {
		listed := &buildv1.Entity{
			Ref:        entity.Proto(known.Ref),
			Repository: known.Repository,
			Commit:     commits[known.Repository],
			Roots:      known.Roots,
			Manifest:   known.Manifest,
			DependsOn:  entity.Protos(evaluated.DependsOn[known.Ref]),
			Release:    released(resolved, known.Ref),
		}
		for _, relation := range known.Relations {
			listed.Relations = append(listed.Relations, &buildv1.EntityRelation{Type: relation.Type, Target: entity.Proto(relation.Target), TargetPresent: relation.TargetPresent})
		}
		out.Entities = append(out.Entities, listed)
	}
	if out.Entities, out.NextPageToken, err = paged(out.GetEntities(), req.GetPageSize(), req.GetPageToken()); err != nil {
		return nil, err
	}
	return out, nil
}

// ListGeneratorConfigurations returns the files the plugins' patterns of
// generator configurations select, each with the actions that generate
// from it.
func (s *graphService) ListGeneratorConfigurations(ctx context.Context, req *buildv1.ListGeneratorConfigurationsRequest) (*buildv1.ListGeneratorConfigurationsResponse, error) {
	evaluated, err := s.session.Facts(ctx)
	if err != nil {
		return nil, graphFailure(err)
	}
	listed := make([]*buildv1.GeneratorConfiguration, 0, len(evaluated.Found))
	for _, found := range evaluated.Found {
		each := &buildv1.GeneratorConfiguration{Repository: found.Repository, Path: found.File, Plugin: found.Plugin}
		for _, producer := range found.Producers {
			each.Producers = append(each.Producers, producer.String())
		}
		listed = append(listed, each)
	}
	out := &buildv1.ListGeneratorConfigurationsResponse{}
	if out.GeneratorConfigurations, out.NextPageToken, err = paged(listed, req.GetPageSize(), req.GetPageToken()); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *graphService) ListPlannedActions(ctx context.Context, req *buildv1.ListPlannedActionsRequest) (*buildv1.ListPlannedActionsResponse, error) {
	profile, err := profileOf(req.GetConfig())
	if err != nil {
		return nil, refuse(connect.CodeInvalidArgument, "PROFILE_UNKNOWN", err.Error())
	}
	e, err := s.session.PlannedFor(ctx, profile)
	if err != nil {
		return nil, graphFailure(err)
	}
	targets := req.GetTargets()
	if err := e.ReachesUnplanned(targets); err != nil {
		return nil, graphFailure(err)
	}
	chosen, err := plan.Pointed(e.Actions, e.Entities, targets, nil)
	if err != nil {
		return nil, graphFailure(err)
	}
	if f := req.GetRules(); f != nil {
		if f.Type != "" && !rules.ValidType(f.Type) {
			return nil, refuse(connect.CodeInvalidArgument, "SELECTION_INVALID", "invalid rule type")
		}
		chosen = selectedRules(chosen, buildv1.BuildOperation_BUILD_OPERATION_CHECK, f)
	}
	page, next, err := paged(chosen, req.GetPageSize(), req.GetPageToken())
	if err != nil {
		return nil, err
	}
	out := &buildv1.ListPlannedActionsResponse{NextPageToken: next}
	for _, a := range page {
		item := &buildv1.PlannedAction{Label: a.Label.String(), Outputs: a.Outputs(), Rule: a.Rule()}
		if a.InStep != nil {
			item.Inputs = append(item.Inputs, a.InStep.File)
		}
		item.Inputs = append(item.Inputs, a.WorkspaceFiles...)
		for _, g := range a.Sources {
			for _, pattern := range g.Patterns {
				name, negative := strings.CutPrefix(pattern, "!")
				if g.Directory != "" {
					name = path.Join(g.Directory, name)
				}
				if negative {
					name = "!" + name
				}
				item.Inputs = append(item.Inputs, name)
			}
		}
		for _, need := range a.Needs {
			item.Dependencies = append(item.Dependencies, need.String())
		}
		out.Actions = append(out.Actions, item)
	}
	return out, nil
}
