package checkout_test

import (
	"context"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
	"github.com/frontseat-dev/frontseat/sdk/go/buildclient"
	"github.com/frontseat-dev/frontseat/sdk/go/entity"

	. "github.com/onsi/gomega"
)

// Frontseat builds itself. The workspace is what a clone of this repository
// holds, and nothing is written into it for the spec: its committed
// frontseat.yaml says which plugins build it, its .frontseatignore what
// they must not see, and its catalog files what it is: the domain
// frontseat, its systems, and a component for each area that holds
// projects, every entity in the namespace frontseat.
// Everything frontseat finds here is built through the API on the grid,
// the way any repository is built.
//
// What is built is what the plugins can build today: the Go modules, with
// Buf generating the API's Go and Connect source for the Go SDK and the
// plugin contract's Go for the engine, each into the Component that says
// so, the plugin SDK and the plugins as Cargo packages, each plugin to
// wasm, and the catalog,
// whose files are held to what the source says each component depends
// on. Its tests are run by the spec after this one.
// Frontseat builds itself / builds this repository's modules and API from its committed configuration.
func TestBuildsThisRepositorySModulesAndAPIFromItsCommittedConfiguration(t *testing.T) {
	// Run alone. This repository can occupy every grid worker beyond a fixture build's deadline.
	spec := ownCheckout(t)

	started := time.Now()
	built := spec.run(30*time.Minute, buildclient.BuildRequest{Only: []string{"compile", "lint", "generate", "package", "depends-on"}})
	spec.Logf("the self-build ended %s after %s\n", built.GetExitCode(), time.Since(started).Round(time.Second))
	spec.successful(built)
	spec.Expect(slices.Sorted(maps.Keys(built.actions))).To(ContainElements(
		"//cli:go.compile", "//cli:go.lint",
		"//build/engine:go.compile", "//build/engine:go.lint",
		"//build/execution:go.compile", "//build/daemon:go.compile", "//build/grid:go.compile",
		"//core:go.compile", "//core:go.lint",
		"//sdk/go:go.compile", "//sdk/go:go.lint",
		"//api:buf.lint", "//api:buf.generate/sdk", "//api:buf.generate/daemon", "//api:buf.generate/runner", "//api:buf.generate/observe",
		"//sdk/plugin:cargo.compile/native", "//sdk/plugin:cargo.compile/wasm32-wasip1-examples", "//sdk/plugin:cargo.lint",
		"//plugins/go:cargo.compile", "//plugins/go:cargo.package/wasm32-wasip1", "//plugins/cargo:cargo.package/wasm32-wasip1",
		"//plugins/npm:cargo.compile", "//plugins/npm:cargo.package/wasm32-wasip1",
		"//plugins/jest:cargo.compile", "//plugins/jest:cargo.package/wasm32-wasip1",
		"//plugins/playwright:cargo.compile", "//plugins/playwright:cargo.package/wasm32-wasip1",
		"//plugins/storybook:cargo.compile", "//plugins/storybook:cargo.package/wasm32-wasip1",
		"//specs:catalog.depends-on", "//cli:catalog.depends-on",
		"//build/engine:catalog.depends-on",
	))
}

// Frontseat tests itself: what `frontseat test` asks of this repository,
// every test its plugins find, Go's by package and Cargo's by crate, run
// on the grid as actions, each given its program, its package files,
// dependencies and the runtime inputs its Component declares. Tests that
// require a grid endpoint skip when the test process has none.
// Frontseat builds itself / runs this repository's own tests on the grid.
func TestRunsThisRepositorysOwnTestsOnTheGrid(t *testing.T) {
	// Run alone. This repository can occupy every grid worker beyond a fixture build's deadline.
	spec := ownCheckout(t)

	started := time.Now()
	tested := spec.run(45*time.Minute, buildclient.BuildRequest{Operation: buildv1.BuildOperation_BUILD_OPERATION_TEST})
	spec.Logf("the self-test ended %s after %s\n", tested.GetExitCode(), time.Since(started).Round(time.Second))
	spec.successful(tested)
	// Tests that passed, not a build that ended well: a build whose tests
	// were all skipped by the build or idle ends SUCCESS too. (A test
	// program that skips every case of its own passes, to the go command
	// as here: what holds a test's cases to running is its own package.) Each of Go's and Cargo's,
	// of a package that tests itself alone and of one that reads beyond
	// it (its Component's test.inputsByAction), and the repository's rules.
	for _, label := range []string{
		"//sdk/go:go.test/buildclient", "//build/engine:go.test/pluginhost", "//build/engine:go.test/pattern",
		"//common/confine:go.test/.", "//specs:go.test/architecture",
		"//sdk/plugin/generate:cargo.test", "//plugins/go:cargo.test",
		// The command line's own package's tests, which wait more than
		// they compute and each of which runs alone, are cut into shards
		// its catalog file asks for, each its own action.
		"//cli:go.test/internal/cmd@1of4", "//cli:go.test/internal/cmd@2of4",
		"//cli:go.test/internal/cmd@3of4", "//cli:go.test/internal/cmd@4of4",
	} {
		spec.Expect(tested.actions[label].GetOutcome()).To(Equal(buildv1.Outcome_OUTCOME_PASSED), label)
	}
	var passed int
	for _, result := range tested.actions {
		if name := result.GetName(); name != "test" && !strings.HasPrefix(name, "test/") {
			continue
		}
		spec.Expect(result.GetOutcome()).To(Equal(buildv1.Outcome_OUTCOME_PASSED), result.GetLabel())
		passed++
	}
	// Measured 2026-11-18: 91 passing test actions.
	spec.Expect(passed).To(BeNumerically(">=", 91))
}

// Frontseat builds itself / is the domain its catalog files declare, whose components own every project.
func TestIsTheDomainItsCatalogFilesDeclareWhoseComponentsOwnEveryProject(t *testing.T) {
	t.Parallel()
	spec := ownCheckout(t)

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	listed, err := buildclient.Collect(spec.client.Entities(ctx))
	spec.Expect(err).NotTo(HaveOccurred())
	entities := map[string]*buildv1.Entity{}
	for _, e := range listed {
		name := entity.FromProto(e.GetRef()).String()
		spec.Expect(entities).NotTo(HaveKey(name))
		entities[name] = e
	}
	spec.Expect(entities).To(HaveKey("domain:frontseat/frontseat"))
	systems := []string{"system:frontseat/build", "system:frontseat/plugins", "system:frontseat/grid", "system:frontseat/clients"}
	for _, system := range systems {
		spec.Expect(entities).To(HaveKey(system))
		spec.Expect(relatedBy(entities[system], "partOf")).To(ConsistOf("domain:frontseat/frontseat"), system)
	}
	// Every entity is in the namespace frontseat, and a component is part
	// of one of the domain's systems or, released by none, of no system:
	// the specs.
	shared := []string{"component:frontseat/specs"}
	var components []string
	for ref, described := range entities {
		spec.Expect(entity.FromProto(described.GetRef()).Namespace).To(Equal("frontseat"), ref)
		if !strings.HasPrefix(ref, "component:") {
			continue
		}
		components = append(components, ref)
		var in []string
		for _, target := range relatedBy(described, "partOf") {
			if strings.HasPrefix(target, "system:") {
				in = append(in, target)
			}
		}
		if slices.Contains(shared, ref) {
			spec.Expect(in).To(BeEmpty(), ref)
			continue
		}
		spec.Expect(in).To(HaveLen(1), ref)
		spec.Expect(systems).To(ContainElement(in[0]), ref)
	}
	spec.Expect(components).To(ContainElements(append(shared, "component:frontseat/api", "component:frontseat/cli", "component:frontseat/build-engine", "component:frontseat/internal-testing", "component:frontseat/build-grid", "component:frontseat/build-daemon", "component:frontseat/core", "component:frontseat/go-sdk", "component:frontseat/plugin-sdk", "component:frontseat/go-plugin", "component:frontseat/backstage-plugin")))
	// The APIs, the Resources and the Location are entities that own no
	// source, and what is said of the APIs comes out as Backstage's
	// relations, both ways.
	for _, ref := range []string{"api:frontseat/build-api", "api:frontseat/plugin-api", "location:frontseat/frontseat-catalog"} {
		spec.Expect(entities).To(HaveKey(ref))
		spec.Expect(entities[ref].GetRoots()).To(BeEmpty(), ref)
	}
	for _, edge := range [][3]string{
		{"component:frontseat/build-daemon", "providesApi", "api:frontseat/build-api"},

		{"component:frontseat/build-engine", "consumesApi", "api:frontseat/plugin-api"},

		{"api:frontseat/plugin-api", "apiProvidedBy", "component:frontseat/go-plugin"},
		{"component:frontseat/build-daemon", "partOf", "system:frontseat/build"},
		{"component:frontseat/api", "partOf", "system:frontseat/clients"},

		{"system:frontseat/build", "partOf", "domain:frontseat/frontseat"},
	} {
		var targets []bool
		for _, r := range entities[edge[0]].GetRelations() {
			if r.GetType() == edge[1] && entity.FromProto(r.GetTarget()).String() == edge[2] {
				targets = append(targets, r.GetTargetPresent())
			}
		}
		spec.Expect(targets).To(Equal([]bool{true}), "%v", edge)
	}
	// The GitHub plugin's one project, at the repository's root, is the
	// repository's and no Component's (plugins/github): its publish is each
	// unit's of the repository. Every other project is a Component's.
	for project, err := range spec.client.Projects(ctx) {
		spec.Expect(err).NotTo(HaveOccurred())
		named := project.GetRef().GetRepository() + "/" + project.GetRef().GetRoot()
		if project.GetRef().GetPlugin() == "github" && project.GetRef().GetRoot() == "" {
			spec.Expect(project.GetOwner()).To(BeNil(), named)
			continue
		}
		spec.Expect(components).To(ContainElement(entity.FromProto(project.GetOwner()).String()), named)
	}
}

// relatedBy names the targets of an entity's relations of one type.
func relatedBy(described *buildv1.Entity, relation string) []string {
	var targets []string
	for _, each := range described.GetRelations() {
		if each.GetType() == relation {
			targets = append(targets, entity.FromProto(each.GetTarget()).String())
		}
	}
	return targets
}
