package service

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/frontseat-dev/frontseat/build/execution"
	"github.com/frontseat-dev/frontseat/internal/testing/commits"
	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
)

// givenACheckout is a daemon given a checkout of a repository to
// release from, as a job's is: cloned by something else, at a branch.
// It returns the daemon's clients, the checkout and its remote.
func givenACheckout(t *testing.T, branch string, how ...string) (clients, string, string) {
	t.Helper()
	return givenACheckoutWith(t, scripted{}, branch, nil, 3, how...)
}

// givenACheckoutWith is givenACheckout run by an executor, of a remote
// written further where written is given, with so many of the plugins
// loaded, the first of them.
func givenACheckoutWith(t *testing.T, executor execution.Executor, branch string, written func(remote string), plugins int, how ...string) (clients, string, string) {
	t.Helper()
	remote := releasingRemote(t, written)
	checkout := filepath.Join(t.TempDir(), "checkout")
	commits.Git(t, filepath.Dir(checkout), append(append([]string{"clone", "--quiet", "--branch", branch}, how...), "file://"+remote, checkout)...)
	return serveFirst(t, configuration{Workspace: checkout, Mounted: true, Executor: executor}, plugins), checkout, remote
}

// A daemon given a checkout releases from it as from one it brought: it
// plans from the checkout's history, tags the commit there, and pushes
// the tag to where the checkout was brought from, which it reads of the
// checkout. A second release finds the unit released.
func TestADaemonGivenACheckoutReleasesFromIt(t *testing.T) {
	t.Parallel()
	c, checkout, remote := givenACheckout(t, "release/1.0")
	head := commits.Git(t, checkout, "rev-parse", "HEAD")
	// CI selected head. Even a fetched newer remote tip cannot change it.
	commits.Git(t, remote, "checkout", "--quiet", "release/1.0")
	commits.Git(t, remote, "commit", "--quiet", "--allow-empty", "-m", "fix: later")
	commits.Git(t, checkout, "fetch", "--quiet", "origin")
	if tip := commits.Git(t, checkout, "rev-parse", "origin/release/1.0"); tip == head {
		t.Fatal("the remote branch did not advance")
	}
	s := &releaseService{Daemon: c.daemon}
	release := releaseEnded(t, s, releaseBegun(t, s, "greet").GetId())
	if release.GetState() != buildv1.Release_STATE_SUCCEEDED || len(release.GetUnits()) != 1 {
		t.Fatalf("the release ended %v (%s) with %v", release.GetState(), release.GetFailure(), release.GetUnits())
	}
	if unit := release.GetUnits()[0]; unit.GetVersion() != "1.0.0" || len(unit.GetTags()) != 1 || unit.GetTags()[0].GetName() != "greet/v1.0.0" || unit.GetTags()[0].GetCommit() != head {
		t.Errorf("the unit was released as %v, want greet/v1.0.0 at %s", unit, head)
	}
	if at := commits.Git(t, remote, "rev-parse", "greet/v1.0.0^{commit}"); at != head || tagsOf(t, checkout) != "greet/v1.0.0" {
		t.Errorf("the remote has greet/v1.0.0 at %s, and the checkout the tags %q; want it at %s", at, tagsOf(t, checkout), head)
	}
	again := releaseEnded(t, s, releaseBegun(t, s, "greet").GetId())
	if again.GetState() != buildv1.Release_STATE_SUCCEEDED || len(again.GetUnits()) != 1 || !again.GetUnits()[0].GetAlreadyReleased() {
		t.Errorf("released again, it ended %v (%s) with %v", again.GetState(), again.GetFailure(), again.GetUnits())
	}
}

// What a checkout says of itself is input from outside, to a daemon
// given one as to one that brought it: a checkout that names another
// address to push to or a program to run is not
// followed: the tag reaches where the checkout was brought from and
// nowhere else, and the release repeats nothing planted. Git asked
// plainly follows each, which is the control.
func TestWhatAGivenCheckoutSaysOfItselfIsNotFollowed(t *testing.T) {
	t.Parallel()
	for name, plant := range map[string][]string{
		"another address to push to": {"remote.origin.pushurl", "ELSEWHERE"},
		"a hook":                     {"core.hooksPath", "HOOKS"},
	} {
		t.Run(name, func(t *testing.T) {
			c, checkout, remote := givenACheckout(t, "release/1.0")
			elsewhere := filepath.Join(t.TempDir(), "elsewhere.git")
			commits.Git(t, t.TempDir(), "init", "--quiet", "--bare", elsewhere)
			hooks, ran := t.TempDir(), filepath.Join(t.TempDir(), "ran")
			if err := os.WriteFile(filepath.Join(hooks, "pre-push"), []byte("#!/bin/sh\ntouch "+ran+"\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			value := strings.NewReplacer("ELSEWHERE", elsewhere, "HOOKS", hooks).Replace(plant[1])
			commits.Git(t, checkout, "config", plant[0], value)
			s := &releaseService{Daemon: c.daemon}
			release := releaseEnded(t, s, releaseBegun(t, s, "greet").GetId())
			if strings.Contains(release.String(), "c2VjcmV0") {
				t.Errorf("the release repeats what the checkout planted: %s", release)
			}
			if tagsOf(t, elsewhere) != "" {
				t.Errorf("the tag reached the address the checkout named: %q", tagsOf(t, elsewhere))
			}
			if exists(ran) {
				t.Error("the checkout's hook ran")
			}
			// The tag reaches where the checkout was brought from.
			if release.GetState() != buildv1.Release_STATE_SUCCEEDED || tagsOf(t, remote) != "greet/v1.0.0" {
				t.Errorf("it ended %v (%s), and the remote has the tags %q", release.GetState(), release.GetFailure(), tagsOf(t, remote))
			}
			// Control: git asked plainly follows what the checkout says.
			commits.Git(t, checkout, "push", "--quiet", "origin", "refs/tags/greet/v1.0.0")
			switch name {
			case "another address to push to":
				if tagsOf(t, elsewhere) != "greet/v1.0.0" {
					t.Errorf("control: git asked plainly did not push where the checkout says, and the fixture plants nothing: %q", tagsOf(t, elsewhere))
				}
			case "a hook":
				if !exists(ran) {
					t.Error("control: git asked plainly did not run the checkout's hook, and the fixture plants nothing")
				}
			}
		})
	}
}

// A checkout that holds part of its history, as a job's does unless it
// asks for all of it, is not released from: its tags and commits cannot
// be read whole, and the release would be planned as a first one. The
// plan is refused, saying how the whole is brought. The control is the
// checkout of all of it, which TestADaemonGivenACheckoutReleasesFromIt
// releases from.
func TestACheckoutOfPartOfItsHistoryIsNotReleasedFrom(t *testing.T) {
	t.Parallel()
	c, checkout, remote := givenACheckout(t, "release/1.0", "--depth", "1")
	s := &releaseService{Daemon: c.daemon}
	_, err := s.CreateRelease(context.Background(), releaseOf("greet"))
	if err == nil || !strings.Contains(err.Error(), "holds part of its history") || !strings.Contains(err.Error(), "a checkout of depth 0") {
		t.Errorf("a plan from a checkout of depth 1: %v", err)
	}
	if tagsOf(t, checkout) != "" || tagsOf(t, remote) != "" {
		t.Errorf("it left the tags %q here and %q there", tagsOf(t, checkout), tagsOf(t, remote))
	}
}

// A checkout that could not be pushed from is not planned from, so
// that nothing is built and tagged that cannot be sent: one that keeps
// a credential of its own for an address, as a job's checkout does
// unless it is told not to, one whose origin holds a password, and one of
// no origin. Each says why, and how
// it is mended where a job can, and repeats nothing the checkout holds.
// The control is the checkout as it was cloned, which
// TestADaemonGivenACheckoutReleasesFromIt releases from.
func TestACheckoutThatCouldNotBePushedFromIsNotPlannedFrom(t *testing.T) {
	t.Parallel()
	const secret = "c2VjcmV0LW9mLXRoZS10ZXN0"
	for name, c := range map[string]struct {
		plant func(t *testing.T, checkout string) string
		says  string
	}{
		"a credential of its own for an address": {func(t *testing.T, checkout string) string {
			commits.Git(t, checkout, "config", "http.https://github.com/.extraheader", "AUTHORIZATION: basic "+secret)
			return checkout
		}, "persist-credentials: false"},
		"a credential of its own in a file it includes": {func(t *testing.T, checkout string) string {
			kept := filepath.Join(t.TempDir(), "credentials")
			write(t, filepath.Dir(kept), "credentials", "[http \"https://github.com/\"]\n\textraheader = AUTHORIZATION: basic "+secret+"\n")
			commits.Git(t, checkout, "config", "include.path", kept)
			return checkout
		}, "persist-credentials: false"},
		"an origin with a password": {func(t *testing.T, checkout string) string {
			commits.Git(t, checkout, "config", "remote.origin.url", "https://x-access-token:"+secret+"@forge.example/acme/code")
			return checkout
		}, "written with a password"},
		"no origin": {func(t *testing.T, checkout string) string {
			commits.Git(t, checkout, "remote", "remove", "origin")
			return checkout
		}, "says no origin it was brought from"},
	} {
		t.Run(name, func(t *testing.T) {
			remote := releasingRemote(t, nil)
			checkout := filepath.Join(t.TempDir(), "checkout")
			commits.Git(t, filepath.Dir(checkout), "clone", "--quiet", "--branch", "release/1.0", "file://"+remote, checkout)
			given := c.plant(t, checkout)
			served := serveAs(t, configuration{Workspace: given, Mounted: true, Executor: scripted{}})
			s := &releaseService{Daemon: served.daemon}
			_, err := s.CreateRelease(context.Background(), releaseOf("greet"))
			if err == nil || !strings.Contains(err.Error(), c.says) {
				t.Errorf("a plan from it: %v, want it refused saying %q", err, c.says)
			}
			if err != nil && strings.Contains(err.Error(), secret) {
				t.Errorf("the refusal repeats what the checkout holds: %v", err)
			}
			if tagsOf(t, checkout) != "" || tagsOf(t, remote) != "" {
				t.Errorf("it left the tags %q here and %q there", tagsOf(t, checkout), tagsOf(t, remote))
			}
		})
	}
}

// A release made from a checkout the daemon was given records a
// workspace of one repository of no name. Judged later in a workspace
// that holds that repository by a name, and nothing else that answers
// what it needs, it is the same repository: what it was released as
// holds. The control is a change to what it is built from, which moves
// it.
func TestAReleaseFromACheckoutIsJudgedInAWorkspaceOfItsRepositoryAsItWas(t *testing.T) {
	t.Parallel()
	written := func(remote string) {
		write(t, remote, "greet/catalog-info.yaml", "apiVersion: backstage.io/v1alpha1\nkind: Component\nmetadata:\n  name: greet\nspec:\n  type: library\n  lifecycle: production\n  owner: team\n  frontseat:\n    actions:\n      pack:\n        command: [tool, pack]\n        inputs: [greet.go]\n        outputs: [out/greet.tgz]\n        kind: package\n")
		write(t, remote, "log/catalog-info.yaml", "apiVersion: backstage.io/v1alpha1\nkind: Component\nmetadata:\n  name: log\nspec:\n  type: library\n  lifecycle: production\n  owner: team\n  frontseat:\n    actions:\n      bundle:\n        command: [tool, bundle]\n        inputs: [log.go, \"//greet:custom.pack\"]\n        outputs: [out/log.tgz]\n        kind: package\n")
	}
	remote := releasingRemote(t, written)
	checkout := filepath.Join(t.TempDir(), "checkout")
	commits.Git(t, filepath.Dir(checkout), "clone", "--quiet", "--branch", "release/1.0", "file://"+remote, checkout)
	alone := serveFirst(t, configuration{Workspace: checkout, Mounted: true, Executor: bringing{}}, 3)
	s := &releaseService{Daemon: alone.daemon}
	if release := releaseEnded(t, s, releaseBegun(t, s, "greet").GetId()); release.GetState() != buildv1.Release_STATE_SUCCEEDED {
		t.Fatalf("greet's release from the checkout ended %v (%s)", release.GetState(), release.GetFailure())
	}
	if message := commits.Git(t, remote, "tag", "--list", "--format=%(contents)", "greet/v1.0.0"); !strings.HasPrefix(message, "frontseat release record 1\n\nthis ") || strings.Contains(message, "repository ") {
		t.Fatalf("the checkout's release recorded %q", message)
	}
	c, clone := releasingFrom(t, bringing{}, "release/1.0", remote)
	commit := func(file, message string) {
		t.Helper()
		write(t, clone, file, "package x // "+message+"\n")
		commits.Git(t, clone, "add", "--all")
		commits.Git(t, clone, "-c", "user.name=someone", "-c", "user.email=someone@example.com", "commit", "--quiet", "-m", message)
	}
	commit("log/log.go", "fix: log more")
	ws := &releaseService{Daemon: c.daemon}
	planned, _, err := ws.ReleaseInputs(context.Background(), releaseOf("log"))
	if err != nil {
		t.Fatal(err)
	}
	greet := unitNamed(t, planned.Plan, "greet")
	if greet.GetNextVersion() != "" || greet.GetReasons()[0].GetKind() != buildv1.ReleaseReason_KIND_UNCHANGED {
		t.Errorf("greet, released from a checkout of the repository, moves in a workspace of it: %v", greet)
	}
	// The control: what greet is built from changes, and it moves.
	commit("greet/greet.go", "chore: tidy")
	planned, _, err = ws.ReleaseInputs(context.Background(), releaseOf("log"))
	if err != nil {
		t.Fatal(err)
	}
	if greet := unitNamed(t, planned.Plan, "greet"); greet.GetNextVersion() == "" {
		t.Errorf("greet, changed, holds: %v", greet)
	}
}

// unitNamed is a plan's unit of a name.
func unitNamed(t *testing.T, plan *buildv1.ReleasePlan, name string) *buildv1.ReleaseUnit {
	t.Helper()
	units := plan.GetUnits()
	at := slices.IndexFunc(units, func(unit *buildv1.ReleaseUnit) bool { return unit.GetEntity().GetName() == name })
	if at < 0 {
		t.Fatalf("no unit of the plan is %s: %v", name, plan)
	}
	return units[at]
}
