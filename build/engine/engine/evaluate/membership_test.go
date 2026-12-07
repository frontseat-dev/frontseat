package evaluate

import (
	"errors"
	"strings"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/engine/config"
	"github.com/frontseat-dev/frontseat/build/engine/engine/plan"
	"github.com/frontseat-dev/frontseat/build/engine/model"
	"github.com/frontseat-dev/frontseat/common/record"
	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"
	"github.com/frontseat-dev/frontseat/sdk/go/entity"
)

func TestABuildRequiresItsDeclaredCatalogParents(t *testing.T) {
	root := t.TempDir()
	retainedWrite(t, root, "frontseat.yaml", "plugins: {backstage: {}}")
	component := func(name, parent, moreActions string) {
		retainedWrite(t, root, name+"/catalog-info.yaml", "apiVersion: backstage.io/v1alpha1\nkind: Component\nmetadata: {name: "+name+"}\nspec:\n  type: service\n  lifecycle: production\n  owner: team\n"+parent+"  frontseat:\n    actions:\n      check: {command: [touch, checked], outputs: [checked]}\n"+moreActions)
	}
	component("member", "  system: fleet\n", "")
	component("standalone", "", "      read: {command: [echo, reading], inputs: ['//member:custom.check']}\n")
	s, files := buildSession(t, root)
	build := func(targets ...string) error {
		_, err := s.Build(t.Context(), retainedTake(t, files, root), typev1.Profile_PROFILE_DEVELOPMENT, nil, targets, nil)
		return err
	}
	check := func(file, parent string) {
		t.Helper()
		facts, err := s.Facts(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		unresolved := false
		for _, node := range facts.Catalog.Nodes(nil) {
			for _, edge := range node.Relations {
				if edge.Target.String() == parent && !edge.TargetPresent {
					unresolved = true
				}
			}
		}
		if !unresolved {
			t.Fatalf("query lost unresolved %s", parent)
		}
		for _, targets := range [][]string{nil, {"member"}, {"member/"}} {
			err := build(targets...)
			var mistake *model.Mistake
			if !errors.As(err, &mistake) || mistake.File != file || !strings.Contains(mistake.Message, parent) {
				t.Errorf("build %v: %v, want %s to identify %s", targets, err, file, parent)
			}
		}
		const independent = "//standalone:custom.check"
		if err := build(independent); err != nil {
			t.Fatal(err)
		}
		if err := build("//standalone:custom.read"); err == nil || !strings.Contains(err.Error(), parent) {
			t.Errorf("building an action that reads the affected member: %v", err)
		}
		plan, err := s.Build(t.Context(), retainedTake(t, files, root), typev1.Profile_PROFILE_DEVELOPMENT, nil, []string{independent}, nil)
		if !plan.Work.PlanRetained {
			t.Error("a refused dependency displaced the valid selection")
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	check("member/catalog-info.yaml", "system:default/fleet")
	retainedWrite(t, root, "organization/catalog-info.yaml", "apiVersion: backstage.io/v1alpha1\nkind: System\nmetadata: {name: fleet}\nspec: {owner: team, domain: commerce}\n")
	check("organization/catalog-info.yaml", "domain:default/commerce")
	if err := build("system:fleet"); err == nil || !strings.Contains(err.Error(), "domain:default/commerce") {
		t.Errorf("building a System that owns no actions: %v", err)
	}
	retainedWrite(t, root, "domain/catalog-info.yaml", "apiVersion: backstage.io/v1alpha1\nkind: Domain\nmetadata: {name: commerce}\nspec: {owner: team}\n")
	if err := build(); err != nil {
		t.Fatal(err)
	}
}

func TestMembershipFollowsOnlyTheSourcesAndServicesAnActionUses(t *testing.T) {
	broken := entity.New("component", "", "lib")
	e := Evaluation{
		missingParents: []config.MissingParent{{Member: broken, Declaring: broken, Parent: entity.New("system", "", "missing"), Repository: "upstream", File: "lib/catalog-info.yaml"}},
		Entities:       []record.Located{{Ref: broken, Repository: "upstream", Root: "lib"}},
	}
	read := plan.Action{Label: model.Label{Path: "downstream/app"}, Handed: []plan.Handed{{Repository: "upstream", Root: "lib"}}}
	service := plan.Action{Label: model.Label{Path: "downstream/app"}, Beside: &plan.Beside{Programs: map[string]plan.Action{"server": read}}}
	for _, action := range []plan.Action{read, service} {
		err := e.NeedsUnplanned([]plan.Action{action})
		if err == nil || !strings.Contains(err.Error(), "upstream/lib/catalog-info.yaml") {
			t.Errorf("the action reaches the incomplete upstream Component: %v", err)
		}
	}
	read.Handed = []plan.Handed{{Repository: "downstream", Root: "lib"}}
	if err := e.NeedsUnplanned([]plan.Action{read}); err != nil {
		t.Fatal(err)
	}
}
