package service

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/frontseat-dev/frontseat/internal/testing/commits"
	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
)

func TestACommittedBuildCarriesTheCatalogAtItsRevisions(t *testing.T) {
	c, dir := releasingClients(t, scripted{}, "main", nil)
	head := commits.Git(t, dir, "rev-parse", "HEAD")
	req := &buildv1.CreateBuildRequest{RecordCheckout: true}
	built := retainedRun(t, c, req)
	if len(built.GetCheckout()) != 2 {
		t.Fatalf("expected both entities: %v", built.GetCheckout())
	}
	for _, e := range built.GetCheckout() {
		if e.GetCommit() != head || e.GetRepository() != "services" {
			t.Fatal(e)
		}
	}
	if len(retainedRun(t, c, &buildv1.CreateBuildRequest{}).GetCheckout()) != 0 {
		t.Fatal("ordinary build claimed committed inputs")
	}
	if _, err := c.builds.CreateBuild(t.Context(), &buildv1.CreateBuildRequest{RecordCheckout: true, Only: []string{"compile"}}); err == nil {
		t.Fatal("partial build accepted")
	}
	write(t, dir, "greet/greet.go", "package greet\n// local change\n")
	created, err := c.builds.CreateBuild(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	failed := wait(t, c.builds, created.Build.Id)
	if failed.GetState() != buildv1.Build_STATE_FAILED || len(failed.GetCheckout()) != 0 {
		t.Fatalf("dirty build claimed evidence %v", failed)
	}
}

func TestACommittedBuildRefusesAnIndirectRepository(t *testing.T) {
	c, dir := releasingClients(t, scripted{}, "main", nil)
	req := &buildv1.CreateBuildRequest{RecordCheckout: true}
	retainedRun(t, c, req)
	away := filepath.Join(t.TempDir(), "moved")
	if err := os.Rename(dir, away); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(away, dir); err != nil {
		t.Fatal(err)
	}
	created, err := c.builds.CreateBuild(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	result := wait(t, c.builds, created.Build.Id)
	if result.State != buildv1.Build_STATE_FAILED || len(result.GetCheckout()) > 0 {
		t.Fatal("built an indirect repository")
	}
}

func TestACommittedBuildReportsTheInferredCrossRepositoryEdge(t *testing.T) {
	forge, c := forged(t)
	root := broughtGateway(t, c, forge)
	built := retainedRun(t, c, &buildv1.CreateBuildRequest{RecordCheckout: true})
	for _, e := range built.Checkout {
		if e.GetCommit() != commits.Git(t, filepath.Join(root, e.Repository), "rev-parse", "HEAD") {
			t.Fatal("incorrect revision", e.Repository)
		}
		if e.GetRef().GetName() == "gateway" {
			for _, dep := range e.GetDependsOn() {
				if dep.GetName() == "greet" {
					return
				}
			}
		}
	}
	t.Fatalf("no inferred edge from gateway to greet: %v", built.Checkout)
}

func TestAReleaseRecordsTheExactProductionBuild(t *testing.T) {
	c, dir := releasingClients(t, scripted{}, "release/1.0", nil)
	s := &releaseService{Daemon: c.daemon}
	r := releaseEnded(t, s, releaseBegun(t, s, "greet").GetId())
	if r.GetState() != buildv1.Release_STATE_SUCCEEDED || r.BuildId == "" {
		t.Fatal(r)
	}
	head := commits.Git(t, dir, "rev-parse", "greet/v1.0.0^{commit}")
	b := wait(t, c.builds, r.BuildId)
	if len(b.Checkout) != 2 || len(b.Targets) == 0 {
		t.Fatalf("missing production checkout for %s", r.BuildId)
	}
	for _, e := range b.Checkout {
		if e.Commit != head || e.Repository != "services" {
			t.Fatal(e)
		}
	}
	later := retainedRun(t, c, &buildv1.CreateBuildRequest{RecordCheckout: true, Config: b.Config})
	if later.Id == b.Id || releaseEnded(t, s, r.Id).BuildId != b.Id {
		t.Fatal("release build changed")
	}
}
