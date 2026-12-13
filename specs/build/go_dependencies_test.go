package build_test

import (
	"strings"
	"testing"
	"time"

	. "github.com/onsi/gomega"
)

// What a Go module is built with, the standard library's packages and
// those of the modules it fetches, is listed by an action of its own
// (go.list-dependencies), which reads the module's source and leaves
// the packages by name, and compiled by another
// (go.compile-dependencies), which reads what was listed and nothing of
// the module's source and leaves the go command's build cache; the
// actions that compile the module are given that cache. What lists reads
// the module's Go files only as far as their imports. So a change to the
// module's source that keeps its imports lists nothing again, and
// compiles the module again and nothing it is built with.

// listedOf is what lists what a module is built with; builtWithOf what
// compiles it, as its lint and its tests' compile have it;
// unoptimizedWithOf, as a development build's compile has it, which
// leaves the compiler's optimisations off; packagedWithOf, as the
// packages of a platform have it, compiled for that platform. A module
// has them where it has a package, and the last where it has a program
// to package for the platform. workspacedOf is what compiles, over
// builtWithOf, what a module is built with of another module of its
// workspace, as its lint has it; a module has it where it is built
// with one.
func listedOf(module string) string { return module + ":go.list-dependencies" }

func builtWithOf(module string) string { return module + ":go.compile-dependencies" }

func workspacedOf(module string) string { return module + ":go.compile-workspace" }

func unoptimizedWithOf(module string) string { return builtWithOf(module) + "-unoptimized" }

// standardOf is the standard library compiled once for every module of
// a repository that compiles it alike (a shared build), as a module's
// lint has it; standardUnoptimizedOf is the same as its compile has it.
func standardOf(repository string) string { return "//" + repository + ":go.compile/std" }

func standardUnoptimizedOf(repository string) string { return standardOf(repository) + "-unoptimized" }

func packagedWithOf(module, os, arch string) string {
	return builtWithOf(module) + "-" + os + "-" + arch
}

// A Go module's dependencies, compiled apart / A change to the module's source compiles the module again, and not what it is built with.
func TestWhatAGoModuleIsBuiltWithIsNotCompiledAgainWhenItsSourceChanges(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.testedPackages()
	first := workspace.build().succeeded()
	// What compiles them is one action whatever the module's source is,
	// for as long as the packages listed are the same: a grid that
	// built the fixture's packages before kept it.
	was := first.result(builtWithOf("//lab/fixtures")).GetActionDigest().GetHash()
	spec.Expect(was).NotTo(BeEmpty())

	second := workspace.write("lab/fixtures/ledger/ledger.go", strings.TrimSuffix(ledger(time.Now().Format(time.RFC3339Nano)), "\n")).build().succeeded()

	spec.Expect(second.cameFrom("//lab/fixtures:go.compile")).To(Equal("executed"))
	spec.Expect(second.cameFrom("//lab/fixtures:go.compile-tests")).To(Equal("executed"))
	// The change keeps the file's imports, so what lists is the same
	// action, and nothing is listed again.
	listed := first.result(listedOf("//lab/fixtures")).GetActionDigest().GetHash()
	spec.Expect(second.cameFrom(listedOf("//lab/fixtures"))).NotTo(Equal("executed"))
	spec.Expect(second.result(listedOf("//lab/fixtures")).GetActionDigest().GetHash()).To(Equal(listed))
	spec.Expect(second.cameFrom(builtWithOf("//lab/fixtures"))).NotTo(Equal("executed"))
	spec.Expect(second.result(builtWithOf("//lab/fixtures")).GetActionDigest().GetHash()).To(Equal(was))

	// The control: a package of the standard library the module did
	// not import before is one more it is built with, and what compiles
	// them is another action.
	third := workspace.write("lab/fixtures/orders/orders.go", "package orders\n\nimport \"net/http\"\n\nfunc Count() int { return len(http.MethodGet) - 3 }").build().succeeded()

	spec.Expect(third.result(listedOf("//lab/fixtures")).GetActionDigest().GetHash()).NotTo(Equal(listed))
	spec.Expect(third.result(builtWithOf("//lab/fixtures")).GetActionDigest().GetHash()).NotTo(Equal(was))
}
