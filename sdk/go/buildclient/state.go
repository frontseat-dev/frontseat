package buildclient

import buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"

// BuildState is where a build is.
type BuildState = buildv1.Build_State

// Where a build is.
const (
	BuildRunning   = buildv1.Build_STATE_RUNNING
	BuildSucceeded = buildv1.Build_STATE_SUCCEEDED
	BuildFailed    = buildv1.Build_STATE_FAILED
	BuildCancelled = buildv1.Build_STATE_CANCELLED
)

// RunState is where a run of a program is.
type RunState = buildv1.Run_State

// Where a run of a program is.
const (
	RunBuilding  = buildv1.Run_STATE_BUILDING
	RunRunning   = buildv1.Run_STATE_RUNNING
	RunSucceeded = buildv1.Run_STATE_SUCCEEDED
	RunCancelled = buildv1.Run_STATE_CANCELLED
	RunFailed    = buildv1.Run_STATE_FAILED
)

// ReleaseState is where a release is.
type ReleaseState = buildv1.Release_State

// Where a release is.
const (
	ReleaseBuilding   = buildv1.Release_STATE_BUILDING
	ReleaseTagging    = buildv1.Release_STATE_TAGGING
	ReleasePushing    = buildv1.Release_STATE_PUSHING
	ReleasePublishing = buildv1.Release_STATE_PUBLISHING
	ReleaseSucceeded  = buildv1.Release_STATE_SUCCEEDED
	ReleaseUnpushed   = buildv1.Release_STATE_UNPUSHED
	ReleaseFailed     = buildv1.Release_STATE_FAILED
	ReleaseCancelled  = buildv1.Release_STATE_CANCELLED
)
