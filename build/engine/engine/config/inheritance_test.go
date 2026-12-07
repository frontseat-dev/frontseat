package config_test

import (
	"github.com/frontseat-dev/frontseat/build/engine/engine/catalog"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/sdk/go/entity"
	"slices"
	"strings"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/engine/config"
)

func member(repository, root, kind, name, parentKind, parentName string) catalog.Node {
	ref := entity.New(kind, "", name)
	node := catalog.Node{Entity: catalog.Entity{Ref: ref, Repository: repository, Roots: []string{root}}}
	if parentName != "" {
		node.Relations = []catalog.Relation{{Type: "partOf", Target: entity.New(parentKind, "", parentName), TargetPresent: true}}
	}
	if kind != "component" && root == "" {
		node.Roots = nil
	}
	return node
}

func TestPlatformsAndPluginOptionsFollowMembershipWhereverTheComponentIs(t *testing.T) {
	for _, at := range []string{"services/api", "elsewhere/api"} {
		files := files{
			config.File:                      "plugins: {tool: {jobs: 2}}",
			"org/catalog-info.yaml":          "kind: Domain\nmetadata: {name: product}\nspec: {frontseat: {platforms: [linux/arm64], plugins: {tool: {jobs: 4}}}}\n---\nkind: System\nmetadata: {name: fleet}\nspec: {domain: product, frontseat: {plugins: {tool: {strict: true}}}}",
			at + "/catalog-info.yaml":        "kind: Component\nmetadata: {name: api}\nspec: {system: wrong}",
			"other/catalog-info.yaml":        "kind: System\nmetadata: {name: other}",
			at + "/nested/catalog-info.yaml": "kind: Component\nidentity: &identity {name: unrelated}\nmetadata: *identity\nspec: {system: other}",
		}
		r, err := config.Read(t.Context(), "enterprise", files)
		if err != nil {
			t.Fatal(err)
		}
		joined, _, err := config.Workspace([]*config.Repository{r}, []catalog.Node{
			member("enterprise", at, "component", "api", "system", "fleet"),
			member("enterprise", "", "system", "fleet", "domain", "product"),
			member("enterprise", "", "domain", "product", "", ""),
			member("enterprise", at+"/nested", "component", "unrelated", "system", "other"),
		}, map[string]bool{"enterprise": true})
		if err != nil {
			t.Fatal(err)
		}
		r = joined[0]
		for _, dir := range []string{at, at + "/src", at + "/nested"} {
			related := dir != at+"/nested"
			var platforms []string
			jobs := int64(2)
			if related {
				platforms = []string{"linux/arm64"}
				jobs = 4
			}
			if got := r.Platforms(dir); !slices.Equal(got, platforms) {
				t.Errorf("%s got %v, want %v", dir, got, platforms)
			}
			options, err := r.Options("tool", declared, dir)
			if err != nil {
				t.Fatal(err)
			}
			if options[1].Value.GetIntValue() != jobs || options[2].Value.GetBoolValue() != related {
				t.Errorf("%s: %v", dir, options)
			}
		}
	}
}

func TestGroupSettingsCrossRepositoriesAndAnEmptyListOverridesTheGroup(t *testing.T) {
	org, err := config.Read(t.Context(), "org", files{
		config.File:         "plugins: {}",
		"catalog-info.yaml": "kind: System\nmetadata: {name: team, namespace: org}\nspec: {frontseat: {platforms: [linux/amd64], plugins: {tool: {jobs: 7}}}}",
	})
	if err != nil {
		t.Fatal(err)
	}
	project, err := config.Read(t.Context(), "code", files{
		config.File:         "plugins: {tool: {}}",
		"catalog-info.yaml": "kind: Component\nmetadata: {name: demo}\nspec: {system: 'system:org/team', frontseat: {platforms: []}}",
	})
	if err != nil {
		t.Fatal(err)
	}
	demo := member("code", "", "component", "demo", "system", "team")
	demo.Relations[0].Target.Namespace = "org"
	team := member("org", "", "system", "team", "", "")
	team.Ref.Namespace = "org"
	joined, _, err := config.Workspace([]*config.Repository{project, org}, []catalog.Node{demo, team}, map[string]bool{"org": true, "code": true})
	if err != nil {
		t.Fatal(err)
	}
	resolved := joined[0]
	if got := resolved.Platforms(""); got == nil || len(got) != 0 {
		t.Errorf("explicit empty platforms: %v", got)
	}
	opts, err := resolved.Options("tool", declared, "")
	if err != nil {
		t.Fatal(err)
	}
	if opts[1].Value.GetIntValue() != 7 || opts[1].Repository != "org" || opts[1].File != "catalog-info.yaml" {
		t.Errorf("inherited option: %v", opts)
	}
	local, err := project.Options("tool", declared, "")
	if err != nil || local[1].Value.GetIntValue() != 1 {
		t.Errorf("another workspace leaked into the cached repository: %v, %v", local, err)
	}
}

func TestOnlyProviderRootsGovernProjectsWhenAProviderIsEnabled(t *testing.T) {
	r, err := config.Read(t.Context(), "app", files{
		config.File:                    "plugins: {tool: {}}",
		"org/catalog-info.yaml":        "kind: Component\nmetadata: {name: web}\nspec: {frontseat: {platforms: [linux/arm64]}}",
		"src/nested/catalog-info.yaml": "kind: Component\nmetadata: {name: stray}",
	})
	if err != nil {
		t.Fatal(err)
	}
	joined, _, err := config.Workspace([]*config.Repository{r}, []catalog.Node{
		member("app", "src", "component", "web", "", ""),
		member("app", "src/vendor", "resource", "vendor", "", ""),
	}, map[string]bool{"app": true})
	if err != nil {
		t.Fatal(err)
	}
	for _, at := range []string{"src", "src/nested"} {
		if !slices.Equal(joined[0].Platforms(at), []string{"linux/arm64"}) {
			t.Errorf("%s should belong to web", at)
		}
	}
	for _, at := range []string{"org", "src/vendor/tools"} {
		if p := joined[0].Platforms(at); len(p) > 0 {
			t.Errorf("%s got web's platforms %v", at, p)
		}
	}
}

func TestDeclarativeMetadataWithoutSettingsNeedsNoProvider(t *testing.T) {
	const component = "kind: Component\nmetadata: {name: one}\n"
	r, err := config.Read(t.Context(), "app", files{config.File: "plugins: {tool: {}}", "catalog-info.yaml": component + "---\n" + component})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := config.Workspace([]*config.Repository{r}, nil, nil); err != nil {
		t.Fatal(err)
	}
}

func TestGroupOptionsAreCheckedEvenWithoutALocalConsumer(t *testing.T) {
	for _, tc := range []struct{ setting, problem string }{
		{"tool: {jobs: 3}", ""},
		{"unknown: {jobs: 3}", "there is no plugin unknown"},
		{"tool: {misspelled: 3}", "the tool plugin takes no option misspelled"},
		{"tool: {jobs: wrong}", "jobs is a whole number"},
	} {
		r, err := config.Read(t.Context(), "org", files{config.File: "plugins: {}", "catalog-info.yaml": "kind: System\nmetadata: {name: fleet}\nspec: {frontseat: {plugins: {" + tc.setting + "}}}"})
		if err != nil {
			t.Fatal(err)
		}
		err = r.CheckScopes(map[string][]*pluginv1.OptionDeclaration{"tool": declared})
		if tc.problem == "" {
			if err != nil {
				t.Fatal(err)
			}
		} else if err == nil || !strings.Contains(err.Error(), tc.problem) || !strings.Contains(err.Error(), "org/catalog-info.yaml") {
			t.Errorf("%s: got %v, want declaration location and %q", tc.setting, err, tc.problem)
		}
	}
}
