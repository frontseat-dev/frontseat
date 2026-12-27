package service

import (
	"context"
	"strings"
	"testing"

	connect "connectrpc.com/connect/v2"

	"github.com/frontseat-dev/frontseat/common/record"
	"github.com/frontseat-dev/frontseat/common/record/manifest"
	"github.com/frontseat-dev/frontseat/internal/testing/testpins"
	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
)

// A build is of what its directory holds, whoever filled it: a
// repository another process brings into the directory, and records in
// the directory's manifest, is built by a daemon that was started
// before it was there and is told nothing. Its control is the directory
// before: with no repository recorded, a build is refused.
func TestABuildIsOfWhatItsDirectoryHoldsWhoeverFilledIt(t *testing.T) {
	t.Parallel()
	workspace := t.TempDir()
	c := serve(t, scripted{}, workspace, false)
	if _, err := c.builds.CreateBuild(context.Background(), &buildv1.CreateBuildRequest{}); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("a build of a directory that holds nothing: %v; want it refused", err)
	}

	// What fills a directory, in a process of its own: the repository's
	// files, and then the manifest that records it whole.
	write(t, workspace, "code/hello/go.mod", "module example.com/hello\n\ngo 1.27\n")
	write(t, workspace, "code/hello/main.go", "package main\n\nfunc main() {}\n")
	testpins.Go(t, workspace+"/code")
	if err := manifest.Write(workspace, manifest.Manifest{Repositories: []record.Repository{
		{Name: "code", Remote: "https://forge.example/acme/code.git", Commit: strings.Repeat("a", 40)},
	}}); err != nil {
		t.Fatal(err)
	}

	if labels := planned(t, c); !strings.Contains(labels, "//code/hello:go.compile") {
		t.Errorf("a build plans %q; want the module of the repository the directory now holds", labels)
	}
	// A directory that is being filled again, or whose fill failed, says
	// so in its manifest, and a build takes nothing of it: a repository
	// widened in place is recorded before and after. The control is the
	// build above, of the same manifest saying neither.
	held, _, err := manifest.Read(workspace, func(string) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	for _, state := range []string{manifest.Filling, manifest.Failed} {
		held.State = state
		if err := manifest.Write(workspace, held); err != nil {
			t.Fatal(err)
		}
		if _, err := c.builds.CreateBuild(context.Background(), &buildv1.CreateBuildRequest{}); connect.CodeOf(err) != connect.CodeFailedPrecondition {
			t.Errorf("a build of a directory whose manifest says %q: %v; want it refused", state, err)
		}
	}
}

// A build or a run asked for again with the request id of a call whose
// answer was lost is the one the first call made, though the directory
// is no longer ready to build: the request is looked up first. The
// control is another request id, refused as the directory is.
func TestARequestAskedAgainIsAnsweredThoughTheDirectoryIsNoLongerReady(t *testing.T) {
	t.Parallel()
	workspace := t.TempDir()
	c := serve(t, scripted{}, workspace, false)
	write(t, workspace, "code/hello/go.mod", "module example.com/hello\n\ngo 1.27\n")
	write(t, workspace, "code/hello/main.go", "package main\n\nfunc main() {}\n")
	testpins.Go(t, workspace+"/code")
	held := manifest.Manifest{Repositories: []record.Repository{{Name: "code", Remote: "https://forge.example/acme/code.git", Commit: strings.Repeat("a", 40)}}}
	if err := manifest.Write(workspace, held); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	built, err := c.builds.CreateBuild(ctx, &buildv1.CreateBuildRequest{RequestId: "build-1"})
	if err != nil {
		t.Fatal(err)
	}
	ran, err := c.runs.CreateRun(ctx, &buildv1.CreateRunRequest{RequestId: "run-1", Target: "//code/hello:go.run/hello"})
	if err != nil {
		t.Fatal(err)
	}
	held.State = manifest.Filling
	if err := manifest.Write(workspace, held); err != nil {
		t.Fatal(err)
	}
	if again, err := c.builds.CreateBuild(ctx, &buildv1.CreateBuildRequest{RequestId: "build-1"}); err != nil || again.GetBuild().GetId() != built.GetBuild().GetId() {
		t.Errorf("the build asked again: %v, %v; want %s", again.GetBuild().GetId(), err, built.GetBuild().GetId())
	}
	if again, err := c.runs.CreateRun(ctx, &buildv1.CreateRunRequest{RequestId: "run-1", Target: "//code/hello:go.run/hello"}); err != nil || again.GetRun().GetId() != ran.GetRun().GetId() {
		t.Errorf("the run asked again: %v, %v; want %s", again.GetRun().GetId(), err, ran.GetRun().GetId())
	}
	if _, err := c.builds.CreateBuild(ctx, &buildv1.CreateBuildRequest{RequestId: "build-2"}); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Errorf("the control: another build: %v; want it refused", err)
	}
	if _, err := c.runs.CreateRun(ctx, &buildv1.CreateRunRequest{RequestId: "run-2", Target: "//code/hello:go.run/hello"}); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Errorf("the control: another run: %v; want it refused", err)
	}
}
