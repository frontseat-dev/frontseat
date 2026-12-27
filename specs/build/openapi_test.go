package build_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/frontseat-dev/frontseat/internal/testing/testpins"
	. "github.com/onsi/gomega"
)

// ordersSpec is an OpenAPI spec whose one operation, on line 5, says
// its summary, and whose pet is a file of its own.
const ordersSpec = `openapi: 3.1.0
info: {title: Orders, version: 1.0.0}
paths:
  /pets:
    get:
      summary: List the pets.
      operationId: listPets
      responses:
        '200':
          description: The pets.
          content:
            application/json:
              schema: {$ref: '#/components/schemas/Pet'}
components:
  schemas:
    Pet: {$ref: 'schemas/pet.yaml'}
`

const petSchema = "type: object\nproperties:\n  name: {type: string}\n"

// generatorWorkspace is the spec of openapiWorkspace, and a Go module in
// client whose openapi-generator configuration generates its package
// gen from it, the generated Go committed as the generator writes it
// (testdata/openapi-generator, each Go file named .golden there, where
// it would be a package of this module), and a program of the module
// that uses it.
func (spec *scenario) generatorWorkspace() *Workspace {
	spec.Helper()
	workspace := spec.goWorkspace(spec.plugins("openapi", "openapi-generator")...)
	testpins.OpenAPIGenerator(spec.TB, workspace.directory)
	workspace.write("frontseat.yaml", "plugins: {go: {}, openapi: {}, openapi-generator: {}, backstage: {}}\n")
	workspace.write("orders/catalog-info.yaml", "apiVersion: backstage.io/v1alpha1\nkind: API\nmetadata: {name: orders-api}\nspec: {type: openapi, lifecycle: production, owner: team, definition: openapi.yaml}\n")
	workspace.write("orders/openapi.yaml", ordersSpec)
	workspace.write("orders/schemas/pet.yaml", petSchema)
	workspace.write("client/catalog-info.yaml", "apiVersion: backstage.io/v1alpha1\nkind: Component\nmetadata: {name: client}\nspec: {type: library, lifecycle: production, owner: team, consumesApis: [api:orders-api]}\n")
	workspace.write("client/go.mod", "module example.com/client\n\ngo 1.27\n")
	workspace.write("client/main.go", "package main\n\nimport orders \"example.com/client/gen\"\n\nfunc main() { _ = orders.Pet{}.Describe() }\n")
	// Written by hand beside what the generator writes, and its author's.
	workspace.write("client/gen/extensions.go", "package orders\n\n// Describe says what a pet is.\nfunc (p Pet) Describe() string { return \"a pet\" }\n")
	workspace.write("client/openapi-generator.yaml", "generatorName: go\ninputSpec: ../orders/openapi.yaml\noutputDir: gen\nadditionalProperties:\n  packageName: orders\n")
	dir := filepath.Join(workspace.directory, "client", "gen")
	spec.copied("testdata/openapi-generator/gen", dir)
	golden, err := filepath.Glob(filepath.Join(dir, "*.go.golden"))
	spec.Expect(err).NotTo(HaveOccurred())
	spec.Expect(golden).NotTo(BeEmpty())
	for _, file := range golden {
		spec.Expect(os.Rename(file, strings.TrimSuffix(file, ".golden"))).To(Succeed())
	}
	return workspace
}

// openapi-generator / Generated Go the checkout holds is held to what the
// generator writes: a copy in step passes and compiles; a file changed,
// one taken away and one the generator does not write fail as a rewrite
// naming each, and a run asked to fix puts each right, leaving a file
// written by hand beside them.
func TestGeneratedGoOutOfStepWithItsSpecIsFoundAndWrittenByFix(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.generatorWorkspace()
	const generate = "//client:openapi-generator.generate"
	// The control: the committed copy is what the generator writes, and
	// the module is compiled from it.
	inStep := workspace.build(of(generate, "//client:go.compile"))
	spec.Expect(inStep.outcome()).To(Equal("SUCCESS"), "%s\n%s", inStep.diagnostics(), inStep.printed(generate))
	spec.Expect(inStep.rewritesOf(generate)).To(BeEmpty())

	committed := workspace.file("client/gen/model_pet.go")
	utilities := workspace.file("client/gen/utils.go")
	hand := workspace.file("client/gen/extensions.go")
	// Out of step three ways: a file changed, one taken away, and one
	// the generator does not write added.
	const stale = "package orders\n\ntype Pet struct{ Name *string }\n"
	workspace.write("client/gen/model_pet.go", stale)
	workspace.remove("client/gen/utils.go")
	workspace.write("client/gen/model_old.go", "package orders\n\ntype Old struct{}\n")
	drifted := workspace.build(of(generate))
	spec.Expect(drifted.outcome()).To(Equal("BUILD_FAILURE"))
	spec.Expect(drifted.outcomeOf(generate)).To(Equal("rewritten"))
	spec.Expect(drifted.saysOf(generate)).To(SatisfyAll(ContainSubstring("gen/model_pet.go"), ContainSubstring("gen/utils.go"), ContainSubstring("gen/model_old.go"), ContainSubstring("--fix"), Not(ContainSubstring("extensions.go"))))
	spec.Expect(workspace.file("client/gen/model_pet.go")).To(Equal(strings.TrimSpace(stale)), "a run not asked to fix wrote the checkout")

	fixed := workspace.build(of(generate), fixing())
	spec.Expect(fixed.outcome()).To(Equal("SUCCESS"), fixed.diagnostics())
	spec.Expect(fixed.patched()).To(ConsistOf("client/gen/model_pet.go", "client/gen/utils.go", "client/gen/model_old.go"))
	spec.Expect(workspace.file("client/gen/model_pet.go")).To(Equal(committed))
	spec.Expect(workspace.file("client/gen/utils.go")).To(Equal(utilities))
	spec.Expect(workspace.has("client/gen/model_old.go")).To(BeFalse())
	spec.Expect(workspace.file("client/gen/extensions.go")).To(Equal(hand), "--fix wrote a file written by hand")
	again := workspace.build(of(generate, "//client:go.compile"))
	spec.Expect(again.outcome()).To(Equal("SUCCESS"), again.diagnostics())
}
