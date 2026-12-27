package checkout_test

import (
	"testing"

	. "github.com/onsi/gomega"
)

// The repository's real modules are built through the API on the grid. Local
// requirements are inferred from go.mod and handed to Go as source. Each module
// owns its inputs: changing an unrelated module must not change this action,
// while changing what a required module exports must change it. The grid
// uses dynamic worker directories, so the Go plugin compiles the CLI as a module.
func TestTheClientBuildsFromItsLocalModulesAndOnlyTheirInputsAffectItsAction(t *testing.T) {
	t.Parallel()
	spec := ownCheckout(t)

	digest := func() string {
		built := spec.compile("./cli")
		spec.successful(built)
		hash := built.actions["//cli:go.compile"].GetActionDigest().GetHash()
		spec.Expect(hash).NotTo(BeEmpty())
		return hash
	}
	before := digest()
	spec.edit("specs/cmd/prepare-modules/main.go", func(s string) string { return s + "\n// An unrelated test tooling change.\n" })
	spec.Expect(digest()).To(Equal(before))
	spec.edit("sdk/go/entity/reference.go", func(s string) string { return s + "\nconst SpecChanged = 1\n" })
	spec.Expect(digest()).NotTo(Equal(before))
}

// The repository's Go module boundaries / The grid module builds independently of the CLI.
func TestTheGridModuleBuildsIndependentlyOfTheCLI(t *testing.T) {
	t.Parallel()
	spec := ownCheckout(t)

	build := spec.compile("./build/grid")
	spec.successful(build)
	spec.Expect(build.actions).To(HaveKey("//build/grid:go.compile"))
	spec.Expect(build.actions).NotTo(HaveKey(HavePrefix("//cli:")))
}
