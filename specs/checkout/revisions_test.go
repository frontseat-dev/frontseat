package checkout_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/frontseat-dev/frontseat/common/record/manifest"
	"github.com/frontseat-dev/frontseat/common/vcs/chosen"
	"github.com/frontseat-dev/frontseat/internal/testing/commits"
	"github.com/frontseat-dev/frontseat/sdk/go/entity"
)

func TestCheckoutRestoresTheReleaseAfterAnotherBuildOfTheSameCommit(t *testing.T) {
	ctx := t.Context()
	app, lib := t.TempDir(), t.TempDir()
	save := func(dir, content string) {
		if err := os.WriteFile(filepath.Join(dir, "source"), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	save(app, "application")
	save(lib, "old")
	commits.First(t, app)
	commits.First(t, lib)
	a, b := commits.Git(t, app, "rev-parse", "HEAD"), commits.Git(t, lib, "rev-parse", "HEAD")
	commits.Git(t, app, "tag", "-a", "shipped", "-m", "frontseat release record 1\n\nthis "+a+" app\nrepository "+b+" lib")
	save(lib, "new")
	commits.Git(t, lib, "commit", "-am", "new")
	c := commits.Git(t, lib, "rev-parse", "HEAD")
	save(lib, "local")
	root, child := entity.New("", "", "app"), entity.New("", "", "lib")
	q := manifest.Selection{Entity: root, Repository: "app", Profile: "development", Commit: a}
	graph := []manifest.Dependency{
		{Entity: manifest.Entity{Ref: root, Repository: "app"}, Commit: a, Requires: []entity.Ref{child}},
		{Entity: manifest.Entity{Ref: child, Repository: "lib"}, Commit: c},
	}
	history := []manifest.Resolution{{Selection: q, Build: "later", Graph: graph}}
	q.Commit = ""
	sources := map[string]string{"app": app, "lib": lib}
	system := chosen.System()
	parent := t.TempDir()
	restore := func(ref string) (string, error) {
		return q.Checkout(ctx, system, parent, app, ref, history, sources)
	}
	for ref, want := range map[string]string{"shipped": b, "main": c, a: c} {
		dir, err := restore(ref)
		if err != nil {
			t.Fatal(err)
		}
		m, found, err := manifest.Read(dir, system.Revision)
		if err != nil || !found || len(m.Repositories) != 2 {
			t.Fatalf("%+v %v", m, err)
		}
		if got := commits.Git(t, filepath.Join(dir, "lib"), "rev-parse", "HEAD"); got != want {
			t.Fatalf("%s: got %s want %s", ref, got, want)
		}
	}
	if _, err := q.CheckoutBuild(ctx, system, t.TempDir(), "later", history, sources); err != nil {
		t.Fatal(err)
	}
	if _, err := q.Checkout(ctx, system, t.TempDir(), app, "main", nil, sources); err == nil {
		t.Fatal("invented missing history")
	}
	if _, err := manifest.CheckoutStandalone(ctx, system, t.TempDir(), app, "main", "app", sources); err != nil {
		t.Fatal(err)
	}
	if _, err := manifest.CheckoutStandalone(ctx, system, t.TempDir(), app, "shipped", "app", sources); err == nil {
		t.Fatal("dropped a release dependency")
	}
	if got, err := os.ReadFile(filepath.Join(lib, "source")); err != nil || string(got) != "local" {
		t.Fatal("changed existing checkout")
	}
	commits.Git(t, app, "branch", "shipped")
	commits.Git(t, app, "tag", "-a", "broken", "-m", "frontseat release record 1")
	commits.Git(t, app, "tag", "-a", "gone", "-m", "frontseat release record 1\n\nthis "+a+" app\nrepository "+strings.Repeat("e", 40)+" lib")
	for _, ref := range []string{"shipped", "broken", "gone", "HEAD~1"} {
		if _, err := restore(ref); err == nil {
			t.Fatal("accepted", ref)
		}
	}
	if entries, err := os.ReadDir(parent); err != nil || len(entries) != 3 {
		t.Fatalf("left a partial checkout %v %v", entries, err)
	}
}
