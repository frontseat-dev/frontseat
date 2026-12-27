package service

import (
	"testing"

	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"
	"google.golang.org/protobuf/proto"
)

// The graph API says how an entity's versions are written as its
// settings resolve: its unit's scheme, marker and history, each writing
// of history whole, its own flavour, and who said each. The control is
// an entity that says nothing, which shows semver and nothing set.
func TestTheGraphSaysHowAnEntitysVersionsAreWritten(t *testing.T) {
	t.Parallel()
	c, _ := releasingClients(t, scripted{}, "release/1.0", func(remote string) {
		write(t, remote, "catalog-info.yaml", "apiVersion: backstage.io/v1alpha1\nkind: System\nmetadata:\n  name: kiosk\nspec:\n  owner: team\n  frontseat:\n    release:\n      scheme: major-minor\n      marker: .Final\n      history:\n        - {tag: 'rel/{unit}-{version}', scheme: semver}\n        - {}\n")
		write(t, remote, "greet/catalog-info.yaml", "apiVersion: backstage.io/v1alpha1\nkind: Component\nmetadata:\n  name: greet\nspec:\n  type: library\n  lifecycle: production\n  owner: team\n  system: kiosk\n  frontseat:\n    release:\n      flavour: -jre\n")
	})
	listed, err := c.daemon.releases.graph.ListEntities(t.Context(), &buildv1.ListEntitiesRequest{})
	if err != nil {
		t.Fatal(err)
	}
	released := map[string]*buildv1.EntityRelease{}
	for _, each := range listed.GetEntities() {
		released[each.GetRef().GetName()] = each.GetRelease()
	}
	greet := released["greet"]
	want := &buildv1.EntityRelease{
		Scheme: typev1.VersionScheme_VERSION_SCHEME_MAJOR_MINOR, Marker: ".Final", Flavour: "-jre", Initial: "0.1",
		History: []*buildv1.ReleaseWriting{{Tag: "rel/{unit}-{version}", Scheme: typev1.VersionScheme_VERSION_SCHEME_SEMVER}, {Tag: "{unit}/v{version}", Scheme: typev1.VersionScheme_VERSION_SCHEME_MAJOR_MINOR}},
	}
	got := &buildv1.EntityRelease{Scheme: greet.GetScheme(), Marker: greet.GetMarker(), Flavour: greet.GetFlavour(), Initial: greet.GetInitial(), History: greet.GetHistory()}
	if !proto.Equal(got, want) {
		t.Errorf("greet is released as %v, want %v", got, want)
	}
	by := map[string]string{}
	for _, origin := range greet.GetSetBy() {
		by[origin.GetKey()] = origin.GetEntity().GetName()
	}
	if by["scheme"] != "kiosk" || by["marker"] != "kiosk" || by["history"] != "kiosk" || by["flavour"] != "greet" {
		t.Errorf("greet's settings are set by %v", by)
	}
	control := released["log"]
	if control.GetScheme() != typev1.VersionScheme_VERSION_SCHEME_SEMVER || control.GetMarker() != "" || control.GetFlavour() != "" || len(control.GetHistory()) != 0 || control.GetInitial() != "0.1.0" {
		t.Errorf("log, which says nothing, is released as %v", control)
	}
}
