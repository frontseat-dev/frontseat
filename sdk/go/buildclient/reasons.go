package buildclient

// DomainBuild identifies the daemon services in an RPC error.
const DomainBuild = "build.frontseat.dev"

// Reasons reported by build, graph, run and release services.
const (
	// ReasonActionNotFound: a build has planned no action of the label.
	ReasonActionNotFound = "ACTION_NOT_FOUND"
	// ReasonBuildNotFound: no build has the id.
	ReasonBuildNotFound = "BUILD_NOT_FOUND"
	// ReasonBuildSourceNotKept: the build daemon no longer keeps what a
	// build read, or never did: a build made now reads the files as
	// they are.
	ReasonBuildSourceNotKept = "BUILD_SOURCE_NOT_KEPT"
	// ReasonConflictingOwnership: two entities own one directory.
	ReasonConflictingOwnership = "CONFLICTING_OWNERSHIP"
	// ReasonDaemonEnding: the build daemon is ending.
	ReasonDaemonEnding = "DAEMON_ENDING"
	// ReasonDuplicateEntity: an entity is described twice.
	ReasonDuplicateEntity = "DUPLICATE_ENTITY"
	// ReasonEntityNotFound: no entity has the name.
	ReasonEntityNotFound = "ENTITY_NOT_FOUND"
	// ReasonLogNotKept: the build daemon no longer keeps what an action
	// printed.
	ReasonLogNotKept = "LOG_NOT_KEPT"
	// ReasonPageTokenInvalid: a List was given a page token it did not
	// give.
	ReasonPageTokenInvalid = "PAGE_TOKEN_INVALID"
	// ReasonPlatformNotServed: a build would run an action on a
	// platform whose workers the build daemon's settings do not name.
	ReasonPlatformNotServed = "PLATFORM_NOT_SERVED"
	// ReasonProfileUnknown: the workspace defines no profile of the name.
	ReasonProfileUnknown = "PROFILE_UNKNOWN"
	// ReasonPublishNotServed: a release from a workspace would publish
	// something, which a workspace's sandbox cannot.
	ReasonPublishNotServed = "PUBLISH_NOT_SERVED"
	// ReasonReleaseBusy: another release is being made.
	ReasonReleaseBusy = "RELEASE_BUSY"
	// ReasonReleaseInvalid: what a release is asked for cannot be
	// released.
	ReasonReleaseInvalid = "RELEASE_INVALID"
	// ReasonReleaseNotCancellable: a release is tagging, pushing or
	// publishing, and is carried through.
	ReasonReleaseNotCancellable = "RELEASE_NOT_CANCELLABLE"
	// ReasonReleaseNotFound: no release has the id.
	ReasonReleaseNotFound = "RELEASE_NOT_FOUND"
	// ReasonReleaseNotServed: the build daemon releases nothing.
	ReasonReleaseNotServed = "RELEASE_NOT_SERVED"
	// ReasonRequestIDInvalid: a request id is longer than one may be.
	ReasonRequestIDInvalid = "REQUEST_ID_INVALID"
	// ReasonRunsExhausted: the build daemon has as many runs that have
	// not ended as it keeps.
	ReasonRunsExhausted = "RUNS_EXHAUSTED"
	// ReasonRunNotFound: no run has the id.
	ReasonRunNotFound = "RUN_NOT_FOUND"
	// ReasonSelectionInvalid: a build asks for the actions that run tests
	// and for those that generate source at once.
	ReasonSelectionInvalid = "SELECTION_INVALID"
	// ReasonSequenceOutOfRange: the build has ended, and the sequence is
	// beyond its last event.
	ReasonSequenceOutOfRange = "SEQUENCE_OUT_OF_RANGE"
	// ReasonSourceMistaken: the workspace's source cannot be read as a
	// workspace.
	ReasonSourceMistaken = "SOURCE_MISTAKEN"
	// ReasonTargetMissing: a run names no program.
	ReasonTargetMissing = "TARGET_MISSING"
	// ReasonWorkspaceNotReady: the workspace cannot be worked in yet:
	// starting, bringing its source, paused or failed.
	ReasonWorkspaceNotReady = "WORKSPACE_NOT_READY"
)

// Match common daemon errors with errors.Is.
var (
	// ErrBuildNotFound: no build has the id.
	ErrBuildNotFound = &Error{Reason: ReasonBuildNotFound, Domain: DomainBuild}
	// ErrRunNotFound: no run has the id.
	ErrRunNotFound = &Error{Reason: ReasonRunNotFound, Domain: DomainBuild}
	// ErrReleaseNotFound: no release has the id.
	ErrReleaseNotFound = &Error{Reason: ReasonReleaseNotFound, Domain: DomainBuild}
)
