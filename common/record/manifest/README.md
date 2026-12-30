# Restoring a workspace

The checkout library prepares a private directory containing detached Git
checkouts and a workspace manifest. The caller supplies a trusted parent
directory, an authorized mapping from workspace repository names to remotes
and a Git implementation from `chosen.System()`. Keep credentials outside
URLs. Never populate that mapping from an untrusted checkout.

## Choosing a version

- `Selection.Checkout` reads a reference in a caller-supplied local repository.
  A valid Frontseat release tag supplies the commits for the entire workspace
  it recorded. The workspace evaluates those historical catalog files when
  loaded. Older release records provide no entity locations, so the manifest
  leaves `Known` empty. The caller must identify the owning repository.
- A branch, ordinary tag or full commit selects the latest matching successful
  build of the requested entity, repository, commit and profile. Local branches
  reflect the caller's last update. For a branch and tag with the same name,
  qualify the reference with `refs/heads/` or `refs/tags/`.
- `Selection.CheckoutBuild` selects an explicit build identity. Supply an empty
  commit if the identity alone should determine the revision.
- `CheckoutStandalone` is for a repository the caller knows has no companion
  dependencies. Missing access to other repositories cannot establish this.

## History supplied by the caller

Supply verified full builds in publication order, oldest first, scoped to
the authorized catalog. Each resolution carries its historical dependency
edges and repository commits. A repeated publication of the same build
does not move it forward. Conflicting evidence fails selection.

The library follows dependencies across repository boundaries and checks
out each required repository once. Missing dependencies, inconsistent
revisions, missing access and unavailable commits fail checkout. On failure
the library attempts to remove only the directory it created and reports
cleanup errors.

This library has no platform connection. Build evidence collection,
durable history storage, repository identity mapping across renames and
authorization are the caller's responsibilities. The standalone CLI has
no managed checkout command.

## Recording build inputs

A collector starts a Build API request with `record_checkout` set, or uses
`buildclient.BuildRequest{RecordCheckout: true}`. The request covers the
whole workspace. The daemon refuses fixes, partial targets, action filters
and other operations. Each input repository must be clean, with full Git
history and a local Git directory or registered worktree. The daemon reads each HEAD once,
creates isolated detached checkouts, evaluates the catalog and executes the
build from those copies. Git sparse selections are preserved during the build. Git
ignored files remain outside the copies. These builds cannot be watched.

Only a successful result supplies `Build.checkout`. It includes entity
references, locations, repository commits and inferred dependency edges
from that build. Collectors should persist the result before the daemon
prunes its history. The enterprise workspace checkout command handles
publication and restoration for named repositories. A standalone checkout
has no workspace repository name and requires explicit identity mapping.

## Workspace releases

A named workspace release automatically records the graph of the targeted
production build in `Build.checkout`. Its isolated copies must match the
release plan commits. The collector reads the successful release by ID
and follows `Release.build_id`. A release without a production build has
no new graph to collect. Use `Selection.CheckoutRelease` with the verified
plan commits and current authorized remotes to restore the entire workspace.
A release build is targeted and must stay out of full-build history.
