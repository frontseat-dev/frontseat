package buildclient

import (
	"context"
	"github.com/frontseat-dev/frontseat/sdk/go/internal/transport"
	"iter"

	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
	"github.com/frontseat-dev/frontseat/sdk/go/entity"
)

// Release is one release of a build root, by its id: what moves is
// built for production, then tagged.
type Release struct {
	id string
	// buildID is its production build's id, where it is known without
	// asking; built says whether it is.
	buildID string
	built   bool
	client  *Client
}

// ID is the release's id, as the build daemon gave it: "rel_" and more.
func (r *Release) ID() string { return r.id }

// BuildID is the id of its production build, empty for a release that
// builds nothing: as Release was answered, or, for a release by its id
// alone, as the build daemon describes it.
func (r *Release) BuildID(ctx context.Context) (string, error) {
	if r.built {
		return r.buildID, nil
	}
	said, err := r.Describe(ctx)
	if err != nil {
		return "", err
	}
	return said.GetBuildId(), nil
}

// ReleaseRequest is a release of the checked-out commits.
type ReleaseRequest struct {
	// Entities are what to release, each as a person types one
	// (entity.ParsePattern reads greet, system:kiosk). Each is released
	// with its unit.
	Entities []entity.Pattern
	// RequestID optionally identifies retries of the same release request.
	RequestID string
}

// Release starts a release from the current checkout.
// The release continues independently of the caller.
func (client *Client) Release(ctx context.Context, request ReleaseRequest) (*Release, error) {
	named, err := entity.PatternProtos(request.Entities)
	if err != nil {
		return nil, err
	}
	created, err := client.releases.CreateRelease(ctx, &buildv1.CreateReleaseRequest{Entities: named, RequestId: request.RequestID})
	if err != nil {
		return nil, err
	}
	release := client.ReleaseByID(created.GetRelease().GetId())
	release.buildID, release.built = created.GetRelease().GetBuildId(), true
	return release, nil
}

// ReleaseByID is the daemon's release of an id. Nothing is asked of
// the build daemon until a call is made.
func (client *Client) ReleaseByID(id string) *Release { return &Release{id: id, client: client} }

// Describe returns the release as it is now.
func (r *Release) Describe(ctx context.Context) (*buildv1.Release, error) {
	said, err := r.client.releases.DescribeRelease(ctx, &buildv1.DescribeReleaseRequest{ReleaseId: r.id})
	return said.GetRelease(), err
}

// Wait returns the release once it has ended: its tags pushed, tagged
// and not all pushed, or failed.
func (r *Release) Wait(ctx context.Context) (*buildv1.Release, error) {
	said, err := r.client.releases.WaitRelease(ctx, &buildv1.WaitReleaseRequest{ReleaseId: r.id})
	return said.GetRelease(), err
}

// Releases returns releases from this daemon, newest first.
func (client *Client) Releases(ctx context.Context) iter.Seq2[*buildv1.Release, error] {
	return transport.Paged(func(token string) ([]*buildv1.Release, string, error) {
		page, err := client.releases.ListReleases(ctx, &buildv1.ListReleasesRequest{PageToken: token})
		return page.GetReleases(), page.GetNextPageToken(), err
	})
}

// Cancel requests cancellation before tagging begins.
func (r *Release) Cancel(ctx context.Context) (*buildv1.Release, error) {
	page, err := r.client.releases.CancelRelease(ctx, &buildv1.CancelReleaseRequest{ReleaseId: r.id})
	return page.GetRelease(), err
}
