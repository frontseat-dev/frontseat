package manifest_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/frontseat-dev/frontseat/common/record/manifest"
	"github.com/frontseat-dev/frontseat/sdk/go/entity"
)

func TestCheckoutKeepsOneSuccessfulGraphsCommitsTogether(t *testing.T) {
	app := entity.New("", "", "app")
	lib := entity.New("", "", "lib")
	util := entity.New("", "", "util")
	a, b, c := strings.Repeat("a", 40), strings.Repeat("b", 40), strings.Repeat("c", 40)
	q := manifest.Selection{Entity: app, Repository: "app", Commit: a, Profile: "development"}
	graph := []manifest.Dependency{
		{Entity: manifest.Entity{Ref: app, Repository: "app"}, Commit: a, Requires: []entity.Ref{lib, util}},
		{Entity: manifest.Entity{Ref: lib, Repository: "shared", Root: "lib"}, Commit: b, Requires: []entity.Ref{util}},
		{Entity: manifest.Entity{Ref: util, Repository: "shared", Root: "util"}, Commit: b, Requires: []entity.Ref{app}},
	}
	old := manifest.Resolution{Selection: q, Build: "one", Graph: graph}
	next := old
	next.Build = "two"
	next.Graph = slices.Clone(graph)
	next.Graph[1].Commit = c
	next.Graph[2].Commit = c
	other := next
	other.Build = "three"
	other.Profile = "production"
	history := []manifest.Resolution{old, next, other, old}
	remotes := map[string]string{"app": "app.git", "shared": "shared.git"}
	for id, want := range map[string]string{"": c, "one": b} {
		plan, err := q.Resolve(history, id, remotes, revision)
		if err != nil {
			t.Fatal(err)
		}
		if len(plan.Known) != 3 || len(plan.Repositories) != 2 || plan.Repositories[1].Commit != want {
			t.Fatalf("%s: %+v", id, plan)
		}
	}
	for _, id := range []string{"missing", "three"} {
		if _, err := q.Resolve(history, id, remotes, revision); err == nil {
			t.Fatal("substituted another build")
		}
	}
	conflict := next
	conflict.Build = old.Build
	if _, err := q.Resolve(append(history, conflict), "", remotes, revision); err == nil {
		t.Fatal("accepted conflicting evidence for a single build")
	}
	next.Graph[2].Commit = b
	if _, err := q.Resolve(history, "", remotes, revision); err == nil {
		t.Fatal("mixed repository commits")
	}
	next.Graph[2].Commit = c
	delete(remotes, "shared")
	if _, err := q.Resolve(history, "", remotes, revision); err == nil {
		t.Fatal("restored without access")
	}
}
