package service

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	connect "connectrpc.com/connect/v2"
	"github.com/frontseat-dev/frontseat/build/execution"
	"github.com/frontseat-dev/frontseat/build/execution/tools/toolstest"
	"github.com/frontseat-dev/frontseat/common/record"
	"github.com/frontseat-dev/frontseat/internal/testing/commits"
	"github.com/frontseat-dev/frontseat/internal/testing/testpins"
	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
	"github.com/frontseat-dev/frontseat/sdk/go/buildclient"
	"github.com/frontseat-dev/frontseat/sdk/go/entity"
)

// releasing is a daemon that holds one repository, brought from a remote
// on its branch release/1.0: two Go modules, greet and log, each a
// component that is released alone. It returns the daemon's release
// service and the directory of the daemon's clone.
func releasingDaemon(t *testing.T, executor execution.Executor) (*releaseService, *Daemon, string) {
	t.Helper()
	c, clone := releasingClients(t, executor, "release/1.0", nil)
	return &releaseService{Daemon: c.daemon}, c.daemon, clone
}

// releasingClients is what serves releasingDaemon's daemon, brought on
// the branch named, and the directory of its clone; written, where
// given, writes more into the remote before its first commit.
func releasingClients(t *testing.T, executor execution.Executor, branch string, written func(remote string)) (clients, string) {
	t.Helper()
	return releasingFrom(t, executor, branch, releasingRemote(t, written))
}

// releasingFrom is what serves a daemon that holds a remote, brought on
// the branch named, and the directory of its clone.
func releasingFrom(t *testing.T, executor execution.Executor, branch, remote string) (clients, string) {
	t.Helper()
	workspace := t.TempDir()
	c := serveAs(t, configuration{Workspace: workspace, Executor: executor})
	brought(t, c, nil, record.Checkout{Name: "services", Remote: remote, Ref: branch})
	return c, filepath.Join(workspace, "services")
}

// releasingRemote is a repository to release from: two Go modules, each
// a Component, committed on main with a branch release/1.0 beside it.
func releasingRemote(t *testing.T, written func(remote string)) string {
	t.Helper()
	remote := filepath.Join(t.TempDir(), "services")
	if err := os.MkdirAll(remote, 0o755); err != nil {
		t.Fatal(err)
	}
	testpins.Go(t, remote)
	write(t, remote, "frontseat.yaml", "plugins:\n  go: {}\n  backstage: {}\n  release: {}\n")
	for _, name := range []string{"greet", "log"} {
		write(t, remote, name+"/go.mod", "module example.com/"+name+"\n\ngo 1.27\n")
		write(t, remote, name+"/"+name+".go", "package "+name+"\n")
		write(t, remote, name+"/catalog-info.yaml", "apiVersion: backstage.io/v1alpha1\nkind: Component\nmetadata:\n  name: "+name+"\nspec:\n  type: library\n  lifecycle: production\n  owner: team\n")
	}
	if written != nil {
		written(remote)
	}
	commits.Git(t, remote, "init", "--quiet", "--initial-branch", "main")
	commits.Git(t, remote, "add", "--all")
	commits.Git(t, remote, "commit", "--quiet", "-m", "feat: begin")
	commits.Git(t, remote, "branch", "release/1.0")
	return remote
}

func releaseOf(names ...string) *buildv1.CreateReleaseRequest {
	request := &buildv1.CreateReleaseRequest{}
	for _, name := range names {
		request.Entities = append(request.Entities, entity.Proto(entity.New("", "", name)))
	}
	return request
}

// releaseBegun begins a release, and returns it as it was made.
func releaseBegun(t *testing.T, s *releaseService, names ...string) *buildv1.Release {
	t.Helper()
	created, err := s.CreateRelease(t.Context(), releaseOf(names...))
	if err != nil {
		t.Fatal(err)
	}
	return created.GetRelease()
}

func releaseEnded(t *testing.T, s *releaseService, id string) *buildv1.Release {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	got, err := s.WaitRelease(ctx, &buildv1.WaitReleaseRequest{ReleaseId: id})
	if err != nil {
		t.Fatalf("the release %s did not end: %v", id, err)
	}
	return got.GetRelease()
}

// releasedAlone releases one entity of a daemon's, which succeeds as
// one unit, and returns the release with the service that made it.
func releasedAlone(t *testing.T, c clients, name string) (*releaseService, *buildv1.Release) {
	t.Helper()
	s := &releaseService{Daemon: c.daemon}
	release := releaseEnded(t, s, releaseBegun(t, s, name).GetId())
	if release.GetState() != buildv1.Release_STATE_SUCCEEDED || len(release.GetUnits()) != 1 {
		t.Fatalf("the release ended %v (%s) with %v", release.GetState(), release.GetFailure(), release.GetUnits())
	}
	return s, release
}

func tagsOf(t *testing.T, clone string) string {
	t.Helper()
	return strings.Join(strings.Fields(commits.Git(t, clone, "tag", "--list")), " ")
}

func TestAReleaseBuildsThenTagsWhatMoves(t *testing.T) {
	t.Parallel()
	s, _, clone := releasingDaemon(t, scripted{})
	begun := releaseBegun(t, s, "greet")
	release := releaseEnded(t, s, begun.GetId())
	// The build is named by the release as it is made: whoever made it
	// follows the build without asking the release again.
	if begun.GetBuildId() == "" || begun.GetBuildId() != release.GetBuildId() {
		t.Errorf("the release was made with the run %q and ended with %q; want the build's run from the first", begun.GetBuildId(), release.GetBuildId())
	}
	if release.GetState() != buildv1.Release_STATE_SUCCEEDED || release.GetBuildId() == "" || tagsOf(t, clone) != "greet/v1.0.0" {
		t.Fatalf("the release ended %v (%s), run %q, tags %q", release.GetState(), release.GetFailure(), release.GetBuildId(), tagsOf(t, clone))
	}
	if at := commits.Git(t, clone, "rev-parse", "greet/v1.0.0^{commit}"); at != commits.Git(t, clone, "rev-parse", "HEAD") || release.GetUnits()[0].GetTags()[0].GetCommit() != at {
		t.Errorf("the tag names %s", at)
	}
}

// A release whose unit reaches a project that could not be planned is
// refused when it is planned, by name, saying why: only its Plan could
// say what the unit is built of. The control beside it, a unit that
// reaches no such project, is planned, built and tagged.
func TestAReleaseThatReachesAProjectThatCouldNotBePlannedIsRefusedByName(t *testing.T) {
	t.Parallel()
	s, _, clone := releasingDaemon(t, scripted{unlisted: []string{"greet"}})
	_, err := s.CreateRelease(context.Background(), releaseOf("greet"))
	if reason, _ := buildclient.Reason(err); connect.CodeOf(err) != connect.CodeFailedPrecondition || reason != "SOURCE_MISTAKEN" || err == nil || !strings.Contains(err.Error(), "greet") || !strings.Contains(err.Error(), "errors parsing go.mod") {
		t.Errorf("a release of greet, whose evaluation failed: %v (%s), want it refused naming greet and why", err, reason)
	}
	logReleased(t, s, clone)
}

// A release plans what it builds as a production build does, which asks
// each platform an entity ships for of its tool: a unit whose module
// the go command cannot list for one of them alone is refused when it
// is planned, by name, saying why. The control beside it is log, which
// ships for none, and is released.
func TestAReleaseIsRefusedAProjectThatCouldNotBePlannedForAPlatformItShipsFor(t *testing.T) {
	t.Parallel()
	c, clone := releasingClients(t, scripted{unlisted: []string{"greet:go.evaluate/darwin-arm64"}}, "release/1.0", func(remote string) {
		write(t, remote, "greet/catalog-info.yaml", "apiVersion: backstage.io/v1alpha1\nkind: Component\nmetadata:\n  name: greet\nspec:\n  type: library\n  lifecycle: production\n  owner: team\n  frontseat:\n    platforms: [darwin/arm64]\n")
	})
	s := &releaseService{Daemon: c.daemon}
	_, err := s.CreateRelease(context.Background(), releaseOf("greet"))
	if reason, _ := buildclient.Reason(err); connect.CodeOf(err) != connect.CodeFailedPrecondition || reason != "SOURCE_MISTAKEN" || err == nil || !strings.Contains(err.Error(), "greet") || !strings.Contains(err.Error(), "errors parsing go.mod") {
		t.Errorf("a release of greet, whose module could not be listed for darwin/arm64: %v (%s), want it refused naming greet and why", err, reason)
	}
	logReleased(t, s, clone)
}

// logReleased is the control of a release spec: log, whose build passes
// and which reaches nothing that failed, is released and tagged.
func logReleased(t *testing.T, s *releaseService, clone string) {
	t.Helper()
	if passed := releaseEnded(t, s, releaseBegun(t, s, "log").GetId()); passed.GetState() != buildv1.Release_STATE_SUCCEEDED || tagsOf(t, clone) != "log/v1.0.0" {
		t.Errorf("the control ended %v (%s) with the tags %q", passed.GetState(), passed.GetFailure(), tagsOf(t, clone))
	}
}

// A unit whose build fails is not tagged, and the control beside it,
// whose build passes, is.
func TestABuildThatFailsTagsNothing(t *testing.T) {
	t.Parallel()
	s, _, clone := releasingDaemon(t, scripted{fails: []string{"greet"}})
	failed := releaseEnded(t, s, releaseBegun(t, s, "greet").GetId())
	if failed.GetState() != buildv1.Release_STATE_FAILED || !strings.Contains(failed.GetFailure(), "the production build "+failed.GetBuildId()) || tagsOf(t, clone) != "" {
		t.Errorf("a release whose build failed ended %v (%s) with the tags %q", failed.GetState(), failed.GetFailure(), tagsOf(t, clone))
	}
	logReleased(t, s, clone)
}

// A daemon makes one release at a time: the same plan asked again is the
// release being made, and another plan is refused until it has ended.
func TestADaemonMakesOneReleaseAtATime(t *testing.T) {
	t.Parallel()
	gate := make(chan struct{})
	s, _, clone := releasingDaemon(t, scripted{gate: gate})
	first := releaseBegun(t, s, "greet")
	if first.GetState() != buildv1.Release_STATE_BUILDING {
		t.Fatalf("a release begins %v", first.GetState())
	}
	// Asked several times at once, it is one release.
	ids := make(chan string, 8)
	for range 8 {
		go func() { ids <- releaseBegun(t, s, "greet").GetId() }()
	}
	for range 8 {
		if id := <-ids; id != first.GetId() {
			t.Errorf("the same plan asked again made another release, %s beside %s", id, first.GetId())
		}
	}
	_, err := s.CreateRelease(context.Background(), &buildv1.CreateReleaseRequest{Entities: releaseOf("log").GetEntities()})
	if connect.CodeOf(err) != connect.CodeFailedPrecondition || !strings.Contains(err.Error(), first.GetId()+" is being made") {
		t.Errorf("another plan, while one is released: %v", err)
	}
	if tagsOf(t, clone) != "" {
		t.Errorf("a release that has not built wrote the tags %q", tagsOf(t, clone))
	}
	close(gate)
	if release := releaseEnded(t, s, first.GetId()); release.GetState() != buildv1.Release_STATE_SUCCEEDED {
		t.Fatalf("the release ended %v: %s", release.GetState(), release.GetFailure())
	}
	if after := releaseEnded(t, s, releaseBegun(t, s, "log").GetId()); after.GetState() != buildv1.Release_STATE_SUCCEEDED || tagsOf(t, clone) != "greet/v1.0.0 log/v1.0.0" {
		t.Errorf("the next release ended %v (%s) with the tags %q", after.GetState(), after.GetFailure(), tagsOf(t, clone))
	}
}

// A daemon that ends leaves no release going, and one it ended while it
// built is tagged nothing.
func TestADaemonThatEndsLeavesNoReleaseGoing(t *testing.T) {
	t.Parallel()
	s, daemon, clone := releasingDaemon(t, scripted{hang: true})
	going := releaseBegun(t, s, "greet")
	closed := make(chan struct{})
	go func() { daemon.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(30 * time.Second):
		t.Fatal("the daemon did not end while a release was building")
	}
	release := releaseEnded(t, s, going.GetId())
	if release.GetState() != buildv1.Release_STATE_FAILED || tagsOf(t, clone) != "" {
		t.Errorf("a release the daemon ended is %v (%s) with the tags %q", release.GetState(), release.GetFailure(), tagsOf(t, clone))
	}
	if _, err := s.CreateRelease(context.Background(), &buildv1.CreateReleaseRequest{Entities: releaseOf("greet").GetEntities()}); connect.CodeOf(err) != connect.CodeUnavailable {
		t.Errorf("a daemon that has ended made a release: %v", err)
	}
}

// entering is an executor that says when the first action of a build
// reaches it, past the reading of its inputs, and holds every action at
// the gate, as scripted does, until the test lets it go on.
type entering struct {
	scripted
	once    *sync.Once
	entered chan struct{}
}

func (e entering) Execute(ctx context.Context, action execution.Action) (execution.Result, error) {
	if !toolstest.Asks(action) && !installs(action) {
		e.once.Do(func() { close(e.entered) })
	}
	return e.scripted.Execute(ctx, action)
}

// What was built is what is tagged: a repository that moved while its
// units were built is tagged nothing. The order is the test's: the
// repository moves once the production build holds an action at the
// executor, and the build goes on after. A commit that changes no file
// the build reads moves the repository alone, and the release refuses
// it at tagging, saying so; one that changes a file the build reads is
// refused too, by the build or at tagging, whichever sees it first. The
// control is a release nothing moved under, which tags
// (TestAReleaseBuildsThenTagsWhatMoves).
func TestASourceThatMovedWhileItWasBuiltIsNotTagged(t *testing.T) {
	t.Parallel()
	for name, moved := range map[string]func(t *testing.T, clone string){
		"by a commit of no file": func(t *testing.T, clone string) {
			commits.Git(t, clone, "commit", "--quiet", "--allow-empty", "-m", "chore: later")
		},
		"by a commit of a file it builds": func(t *testing.T, clone string) {
			write(t, clone, "greet/greet.go", "package greet\n\n// Later.\n")
			commits.Git(t, clone, "commit", "--quiet", "--all", "-m", "fix: later")
		},
	} {
		t.Run(name, func(t *testing.T) {
			gate, entered := make(chan struct{}), make(chan struct{})
			s, d, clone := releasingDaemon(t, entering{scripted: scripted{gate: gate}, once: &sync.Once{}, entered: entered})
			going := releaseBegun(t, s, "greet")
			select {
			case <-entered:
			case <-time.After(time.Minute):
				t.Fatal("the production build never reached the executor")
			}
			moved(t, clone)
			close(gate)
			release := releaseEnded(t, s, going.GetId())
			if release.GetState() != buildv1.Release_STATE_FAILED || tagsOf(t, clone) != "" {
				t.Fatalf("a release whose source moved ended %v (%s) with the tags %q", release.GetState(), release.GetFailure(), tagsOf(t, clone))
			}
			if name == "by a commit of no file" && !strings.Contains(release.GetFailure(), "is no longer the commit") {
				built, err := (&buildService{builds: d.builds}).DescribeBuild(context.Background(), &buildv1.DescribeBuildRequest{BuildId: release.GetBuildId()})
				t.Errorf("a release whose repository alone moved failed %q (its build: %v, %v), want it refused at tagging", release.GetFailure(), built.GetBuild().GetFailure(), err)
			}
		})
	}
}

func TestAPlanOfSeveralUnitsIsCompletedByReleasingItAgain(t *testing.T) {
	t.Parallel()
	s, _, clone := releasingDaemon(t, scripted{})
	first := releaseEnded(t, s, releaseBegun(t, s, "greet", "log").GetId())
	if first.GetState() != buildv1.Release_STATE_SUCCEEDED || tagsOf(t, clone) != "greet/v1.0.0 log/v1.0.0" {
		t.Fatalf("the release ended %v (%s) with the tags %q", first.GetState(), first.GetFailure(), tagsOf(t, clone))
	}
	again := releaseEnded(t, s, releaseBegun(t, s, "greet", "log").GetId())
	if again.GetBuildId() != "" || len(again.GetUnits()) != 2 || !again.GetUnits()[0].GetAlreadyReleased() || !again.GetUnits()[1].GetAlreadyReleased() {
		t.Errorf("released again it is %v", again)
	}
}

// What a build reads that is not of the commit is refused: a file that
// is not committed, and a file git is told to ignore, unless frontseat
// is told to ignore it too.
func TestWhatABuildReadsThatIsNotCommittedIsRefused(t *testing.T) {
	t.Parallel()
	s, _, clone := releasingDaemon(t, scripted{})
	create := func() error {
		_, err := s.CreateRelease(context.Background(), &buildv1.CreateReleaseRequest{Entities: releaseOf("greet").GetEntities()})
		return err
	}
	write(t, clone, "greet/new.go", "package greet\n")
	if err := create(); connect.CodeOf(err) != connect.CodeFailedPrecondition || !strings.Contains(err.Error(), "greet/new.go") {
		t.Errorf("a file that is not committed: %v", err)
	}
	if err := os.Remove(filepath.Join(clone, "greet/new.go")); err != nil {
		t.Fatal(err)
	}
	// A file git ignores is read by a build all the same.
	write(t, clone, ".git/info/exclude", "gen.go\n")
	write(t, clone, "greet/gen.go", "package greet\n")
	if err := create(); connect.CodeOf(err) != connect.CodeFailedPrecondition || !strings.Contains(err.Error(), "greet/gen.go") || !strings.Contains(err.Error(), ".frontseatignore") {
		t.Errorf("a file git ignores that a build reads: %v", err)
	}
	// Named in the repository's own ignore file, it is no part of a run.
	write(t, clone, ".frontseatignore", "gen.go\n")
	commits.Git(t, clone, "add", ".frontseatignore")
	commits.Git(t, clone, "commit", "--quiet", "-m", "chore: ignore what is generated")
	if err := create(); err != nil {
		t.Errorf("a file frontseat is told to ignore refused the release: %v", err)
	}
}

// What a build opens beneath a directory whose name begins with a dot
// is read as what it lists is: a file there git ignores, which the
// build would stage all the same, refuses the release, and so does a
// directory git ignores whole that holds one. What is opened is what
// the release's own build plans, of what moves. The controls: a
// committed file beside it; a file git ignores in such a directory that
// nothing opens; a directory git ignores whole that holds a place the
// build opens with nothing there; and what an entity the release does
// not build opens: each lets it be made.
func TestWhatABuildOpensBeneathADotDirectoryThatIsNotCommittedIsRefused(t *testing.T) {
	t.Parallel()
	c, clone := releasingClients(t, scripted{}, "release/1.0", configuring)
	s := &releaseService{Daemon: c.daemon}
	create := func() error {
		_, err := s.CreateRelease(context.Background(), &buildv1.CreateReleaseRequest{Entities: releaseOf("greet").GetEntities()})
		return err
	}
	write(t, clone, ".git/info/exclude", "local.toml\n.idea/\n.cargo/\n.cache/\n")
	write(t, clone, "greet/.tool/local.toml", "mine = true\n")
	write(t, clone, "greet/.idea/workspace.xml", "<project/>\n")
	write(t, clone, "greet/.cargo/registry/index", "fetched\n")
	write(t, clone, "log/.cache/kept", "kept\n")
	if err := create(); connect.CodeOf(err) != connect.CodeFailedPrecondition || !strings.Contains(err.Error(), "greet/.tool/local.toml") || strings.Contains(err.Error(), ".idea") || strings.Contains(err.Error(), ".cargo") || strings.Contains(err.Error(), ".cache") {
		t.Errorf("a file git ignores where the build opens: %v", err)
	}
	if err := os.Remove(filepath.Join(clone, "greet/.tool/local.toml")); err != nil {
		t.Fatal(err)
	}
	write(t, clone, "greet/.cargo/config.toml", "[build]\n")
	if err := create(); connect.CodeOf(err) != connect.CodeFailedPrecondition || !strings.Contains(err.Error(), "greet/.cargo/") {
		t.Errorf("a directory git ignores whole that holds what the build opens: %v", err)
	}
	if err := os.Remove(filepath.Join(clone, "greet/.cargo/config.toml")); err != nil {
		t.Fatal(err)
	}
	if err := create(); err != nil {
		t.Errorf("what the build opens committed, beside what git ignores where nothing it builds opens, refused the release: %v", err)
	}
}

// configuring writes into a remote an action of greet's that opens two
// places beneath directories whose names begin with a dot, one with a
// file committed there, and one of log's, which a release of greet does
// not build.
func configuring(remote string) {
	for name, inputs := range map[string]string{"greet": `".tool/**", ".cargo/config.toml"`, "log": `".cache/**"`} {
		catalog := "apiVersion: backstage.io/v1alpha1\nkind: Component\nmetadata:\n  name: " + name + "\nspec:\n  type: library\n  lifecycle: production\n  owner: team\n  frontseat:\n    actions:\n      configure:\n        command: [tool, configure]\n        inputs: [" + inputs + "]\n"
		if err := os.WriteFile(filepath.Join(remote, name, "catalog-info.yaml"), []byte(catalog), 0o644); err != nil {
			panic(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(remote, "greet", ".tool"), 0o755); err != nil {
		panic(err)
	}
	if err := os.WriteFile(filepath.Join(remote, "greet", ".tool", "settings.toml"), []byte("committed = true\n"), 0o644); err != nil {
		panic(err)
	}
}

// What the build opens is held to the commit when the release tags, as
// when it began: a file git ignores written there while the build runs
// refuses the tagging. The control is the same release with nothing
// written, which tags.
func TestWhatABuildOpensThatIsWrittenWhileItIsBuiltIsNotTagged(t *testing.T) {
	t.Parallel()
	for name, written := range map[string]bool{"written": true, "nothing written": false} {
		t.Run(name, func(t *testing.T) {
			gate, entered := make(chan struct{}), make(chan struct{})
			c, clone := releasingClients(t, entering{scripted: scripted{gate: gate}, once: &sync.Once{}, entered: entered}, "release/1.0", configuring)
			s := &releaseService{Daemon: c.daemon}
			write(t, clone, ".git/info/exclude", "local.toml\n")
			going := releaseBegun(t, s, "greet")
			select {
			case <-entered:
			case <-time.After(time.Minute):
				t.Fatal("the production build never reached the executor")
			}
			if written {
				write(t, clone, "greet/.tool/local.toml", "mine = true\n")
			}
			close(gate)
			release := releaseEnded(t, s, going.GetId())
			switch {
			case written && (release.GetState() != buildv1.Release_STATE_FAILED || !strings.Contains(release.GetFailure(), "is no longer the commit") || !strings.Contains(release.GetFailure(), "greet/.tool/local.toml") || tagsOf(t, clone) != ""):
				t.Errorf("a release whose build's opened place was written while it ran ended %v (%s) with the tags %q", release.GetState(), release.GetFailure(), tagsOf(t, clone))
			case !written && release.GetState() != buildv1.Release_STATE_SUCCEEDED:
				t.Errorf("a release nothing was written under ended %v (%s)", release.GetState(), release.GetFailure())
			}
		})
	}
}

// remoteOf is where a daemon's clone was brought from.
func remoteOf(t *testing.T, clone string) string {
	t.Helper()
	return commits.Git(t, clone, "config", "--get", "remote.origin.url")
}

// A release sends each tag it writes to where its repository was
// brought from, the tag alone, and has then nothing left to do. A tag
// that cannot be sent, as one the remote has at another commit, leaves
// the release unpushed, saying which and why, with its tag in the
// workspace; and the release made again, once it can be, sends it.
func TestAReleasePushesItsTagsAndSaysWhichItCouldNot(t *testing.T) {
	t.Parallel()
	s, _, clone := releasingDaemon(t, scripted{})
	remote := remoteOf(t, clone)
	head := commits.Git(t, clone, "rev-parse", "HEAD")
	release := releaseEnded(t, s, releaseBegun(t, s, "greet").GetId())
	if release.GetState() != buildv1.Release_STATE_SUCCEEDED || release.GetFailure() != "" {
		t.Fatalf("the release ended %v (%s)", release.GetState(), release.GetFailure())
	}
	if at := commits.Git(t, remote, "rev-parse", "greet/v1.0.0^{commit}"); at != head || tagsOf(t, remote) != "greet/v1.0.0" {
		t.Errorf("the remote has greet/v1.0.0 at %s, and the tags %q; want it at %s, alone", at, tagsOf(t, remote), head)
	}
	// The remote names another commit log/v1.0.0: it is not pushed over.
	write(t, remote, "log/later.go", "package log\n")
	commits.Git(t, remote, "add", "--all")
	commits.Git(t, remote, "commit", "--quiet", "-m", "feat: later")
	commits.Git(t, remote, "tag", "log/v1.0.0")
	elsewhere := commits.Git(t, remote, "rev-parse", "log/v1.0.0^{commit}")
	refused := releaseEnded(t, s, releaseBegun(t, s, "log").GetId())
	if refused.GetState() != buildv1.Release_STATE_UNPUSHED || !strings.Contains(refused.GetFailure(), "log/v1.0.0 was not pushed from services") || !strings.Contains(refused.GetFailure(), "the release made again sends them") {
		t.Errorf("a release whose tag the remote has at another commit ended %v (%s)", refused.GetState(), refused.GetFailure())
	}
	if at := commits.Git(t, remote, "rev-parse", "log/v1.0.0^{commit}"); at != elsewhere || !strings.Contains(tagsOf(t, clone), "log/v1.0.0") {
		t.Errorf("the remote's tag moved to %s, or the workspace has not the tag: %q", at, tagsOf(t, clone))
	}
	// Once the remote does not, the release made again sends it.
	commits.Git(t, remote, "tag", "--delete", "log/v1.0.0")
	again := releaseEnded(t, s, releaseBegun(t, s, "log").GetId())
	if again.GetState() != buildv1.Release_STATE_SUCCEEDED || len(again.GetUnits()) != 1 || !again.GetUnits()[0].GetAlreadyReleased() {
		t.Errorf("the release made again ended %v (%s) with %v", again.GetState(), again.GetFailure(), again.GetUnits())
	}
	if at := commits.Git(t, remote, "rev-parse", "log/v1.0.0^{commit}"); at != head {
		t.Errorf("the release made again left the remote's log/v1.0.0 at %s, want %s", at, head)
	}
}

// A release that has not begun tagging is cancelled: CancelRelease
// returns at once, its build is cancelled, it ends cancelled, and
// nothing is tagged; cancelled again, it changes nothing. One that is
// tagging, pushing or publishing is carried through, and one no daemon
// made is not found. The releases a daemon remembers are listed newest
// first. The control is a release nothing cancels, which tags
// (TestAReleaseBuildsThenTagsWhatMoves).
func TestAReleaseIsCancelledBeforeItTagsAndTheReleasesAreListed(t *testing.T) {
	t.Parallel()
	s, _, clone := releasingDaemon(t, scripted{hang: true})
	ctx := context.Background()
	going := releaseBegun(t, s, "greet")
	if listed, err := s.ListReleases(ctx, &buildv1.ListReleasesRequest{}); err != nil || len(listed.GetReleases()) != 1 || listed.GetReleases()[0].GetId() != going.GetId() {
		t.Fatalf("the releases listed while one is made: %v, %v", listed.GetReleases(), err)
	}
	if _, err := s.CancelRelease(ctx, &buildv1.CancelReleaseRequest{ReleaseId: going.GetId()}); err != nil {
		t.Fatal(err)
	}
	cancelled := releaseEnded(t, s, going.GetId())
	if cancelled.GetState() != buildclient.ReleaseCancelled || tagsOf(t, clone) != "" {
		t.Errorf("a cancelled release ended %v (%s) with the tags %q", cancelled.GetState(), cancelled.GetFailure(), tagsOf(t, clone))
	}
	if again, err := s.CancelRelease(ctx, &buildv1.CancelReleaseRequest{ReleaseId: going.GetId()}); err != nil || again.GetRelease().GetState() != buildclient.ReleaseCancelled {
		t.Errorf("a release that has ended, cancelled again: %v, %v", again.GetRelease().GetState(), err)
	}
	if _, err := s.CancelRelease(ctx, &buildv1.CancelReleaseRequest{ReleaseId: "rel_none"}); connect.CodeOf(err) != connect.CodeNotFound {
		t.Errorf("a release no daemon made, cancelled: %v", err)
	}

	// One that has begun pushing is carried through.
	pushing := &made{lasting: lasting[*buildv1.Release]{state: &buildv1.Release{Id: "rel_pushing", State: buildv1.Release_STATE_PUSHING}, ended: make(chan struct{})}}
	s.releases.mu.Lock()
	s.releases.made = append(s.releases.made, pushing)
	s.releases.mu.Unlock()
	_, err := s.CancelRelease(ctx, &buildv1.CancelReleaseRequest{ReleaseId: "rel_pushing"})
	if reason, _ := buildclient.Reason(err); connect.CodeOf(err) != connect.CodeFailedPrecondition || reason != buildclient.ReasonReleaseNotCancellable {
		t.Errorf("a release that is pushing, cancelled: %v", err)
	}
	if pushing.snapshot().GetState() != buildv1.Release_STATE_PUSHING {
		t.Errorf("a release that is pushing is %v after it was refused cancelling", pushing.snapshot().GetState())
	}
	s.releases.mu.Lock()
	s.releases.made = s.releases.made[:len(s.releases.made)-1]
	s.releases.mu.Unlock()

	listed, err := s.ListReleases(ctx, &buildv1.ListReleasesRequest{})
	if err != nil || len(listed.GetReleases()) != 1 || listed.GetReleases()[0].GetState() != buildclient.ReleaseCancelled {
		t.Errorf("the releases listed: %v, %v", listed.GetReleases(), err)
	}
	if _, err := s.ListReleases(ctx, &buildv1.ListReleasesRequest{PageToken: "no token"}); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("a page token no list gave: %v", err)
	}
}

func TestReleaseStartsWithoutAPreviewAndRetriesReturnTheSameRelease(t *testing.T) {
	s, _, _ := releasingDaemon(t, scripted{})
	request := &buildv1.CreateReleaseRequest{Entities: releaseOf("greet").GetEntities(), RequestId: "lost-response"}
	first, err := s.CreateRelease(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	id := first.GetRelease().GetId()
	if ended := releaseEnded(t, s, id); ended.GetState() != buildv1.Release_STATE_SUCCEEDED {
		t.Fatal(ended)
	}
	again, err := s.CreateRelease(t.Context(), request)
	if err != nil || again.GetRelease().GetId() != id {
		t.Fatalf("retry returned %v, %v", again, err)
	}
	request.RequestId = ""
	next, err := s.CreateRelease(t.Context(), request)
	if err != nil || next.GetRelease().GetId() == id {
		t.Fatalf("independent request returned %v, %v", next, err)
	}
	releaseEnded(t, s, next.GetRelease().GetId())
	request.RequestId = strings.Repeat("x", 129)
	if _, err := s.CreateRelease(t.Context(), request); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("overlong request ID: %v", err)
	}
}

func TestRetryOfAnExpiredReleaseCannotPublishANewCommit(t *testing.T) {
	s, _, clone := releasingDaemon(t, scripted{})
	request := &buildv1.CreateReleaseRequest{Entities: releaseOf("greet").GetEntities(), RequestId: "lost"}
	first, err := s.CreateRelease(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	id := first.GetRelease().GetId()
	releaseEnded(t, s, id)
	for range endedKept + 1 {
		next, err := s.CreateRelease(t.Context(), &buildv1.CreateReleaseRequest{Entities: request.Entities})
		if err != nil {
			t.Fatal(err)
		}
		releaseEnded(t, s, next.GetRelease().GetId())
	}
	if _, err := s.find(id); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("expected eviction, got %v", err)
	}
	commits.Git(t, clone, "commit", "--quiet", "--allow-empty", "-m", "fix: later")
	if again, err := s.CreateRelease(t.Context(), request); connect.CodeOf(err) != connect.CodeNotFound {
		if again != nil {
			releaseEnded(t, s, again.GetRelease().GetId())
		}
		t.Fatalf("expired retry returned %q, %v", again.GetRelease().GetId(), err)
	}
}
