package build_test

import (
	"testing"

	. "github.com/onsi/gomega"
)

// A Go module is built as its checkout builds it. Where its repository
// has a go.work that uses it, the go command builds it under that
// go.work and its go.work.sum; where it has none, the go command builds
// it alone, each module its go.mod replaces by a directory found where
// the directory is. What the go command needs of the repository is
// what it says it needs, and what it needs of outside is what the
// go.work.sum and the go.sums lock.

// untidy writes app, which requires middle alone and replaces middle and
// leaf by their directories, while middle requires leaf: a go.mod that
// builds under a go.work using all three, and that the go command alone
// refuses as untidy.
func untidy(w *Workspace) {
	leafAndMiddle(w)
	w.write("app/go.mod", "module example.org/app\n\ngo 1.27\nrequire example.org/middle v0.0.0\nreplace (\nexample.org/middle => ../middle\nlocal/leaf => ../leaf\n)")
	w.write("app/main.go", "package main\nimport \"example.org/middle\"\nfunc main() { println(middle.Message) }")
}

// leafAndMiddle writes leaf, and middle, which requires leaf and replaces
// it by its directory.
func leafAndMiddle(w *Workspace) {
	w.write("leaf/go.mod", "module local/leaf\n\ngo 1.27")
	w.write("leaf/leaf.go", "package leaf\nconst Message = \"hello\"")
	w.write("middle/go.mod", "module example.org/middle\n\ngo 1.27\nrequire local/leaf v0.0.0\nreplace local/leaf => ../leaf")
	w.write("middle/middle.go", "package middle\nimport \"local/leaf\"\nconst Message = leaf.Message")
}

// Go modules as a checkout builds them / A module is built as its repository's go.work builds it.
func TestAModuleIsBuiltAsItsRepositorysGoWorkBuildsIt(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	w := spec.goWorkspace()
	untidy(w)
	w.write("go.work", "go 1.27\n\nuse (\n\t./app\n\t./middle\n\t./leaf\n)")
	w.build(of("//app:go.compile")).succeeded()

	// The control: with no go.work the go command refuses the go.mod, and
	// so does the build, saying what the go command says.
	alone := spec.goWorkspace()
	untidy(alone)
	built := alone.build(of("//app:go.compile"))
	spec.Expect(built.outcome()).To(Equal("BUILD_FAILURE"))
	spec.Expect(built.diagnostics()).To(ContainSubstring("updates to go.mod needed"))
}

// incompatible writes app, which imports json-patch/v5 and replaces
// middle by its directory, while middle requires json-patch at
// v5.9.11+incompatible and imports nothing of it: app's go.sum, as the
// go command tidies it, locks nothing of the +incompatible module.
func incompatible(w *Workspace) {
	w.write("middle/go.mod", "module example.org/middle\n\ngo 1.27\n\nrequire github.com/evanphx/json-patch v5.9.11+incompatible")
	w.write("middle/m.go", "package middle\n\nconst M = \"m\"")
	w.write("app/go.mod", "module example.org/app\n\ngo 1.27\n\nrequire (\n\texample.org/middle v0.0.0\n\tgithub.com/evanphx/json-patch/v5 v5.9.11\n)\n\nreplace example.org/middle => ../middle")
	w.write("app/go.sum", jsonPatchV5)
	w.write("app/main.go", "package main\n\nimport (\n\tjsonpatch \"github.com/evanphx/json-patch/v5\"\n\t\"example.org/middle\"\n)\n\nfunc main() { _ = jsonpatch.Equal; println(middle.M) }")
}

const (
	jsonPatchV5 = "github.com/evanphx/json-patch/v5 v5.9.11 h1:/8HVnzMq13/3x9TPvjG08wUGqBTmZBsCWzjTM0wiaDU=\ngithub.com/evanphx/json-patch/v5 v5.9.11/go.mod h1:3j+LviiESTElxA4p3EMKAB9HXj3/XEtnUf6OZxqIQTM="
	// What go.work.sum locks of the +incompatible module.
	jsonPatchIncompatible = "github.com/evanphx/json-patch v5.9.11+incompatible h1:ixHHqfcGvxhWkniF1tWxBHA0yb4Z+d1UQi45df52xW8=\ngithub.com/evanphx/json-patch v5.9.11+incompatible/go.mod h1:50XU6AFN0ol/bzJsmQLiYLvXMP4fmwYFNcr97nuDLSk="
	incompatibleFetch     = "github.com/evanphx/json-patch@v5.9.11+incompatible"
)

// Go modules as a checkout builds them / A module built without a workspace needs nothing its go.sum does not lock.
func TestAModuleBuiltWithoutAWorkspaceNeedsNothingItsGoSumDoesNotLock(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	w := spec.goWorkspace()
	incompatible(w)
	built := w.build(of("//app:go.compile"))
	built.succeeded()
	spec.Expect(spec.fetches(built)).NotTo(ContainElement(ContainSubstring(incompatibleFetch)))

	// The control: under a go.work, whose go.work.sum locks it, the go
	// command reads the +incompatible module, and it is fetched.
	under := spec.goWorkspace()
	incompatible(under)
	under.write("go.work", "go 1.27\n\nuse (\n\t./app\n\t./middle\n)")
	under.write("go.work.sum", jsonPatchIncompatible)
	built = under.build(of("//app:go.compile"))
	built.succeeded()
	spec.Expect(spec.fetches(built)).To(ContainElement(ContainSubstring(incompatibleFetch)))
}

// Go modules as a checkout builds them / A module of a workspace is built with what its go.work.sum locks, and a sum nothing locks is named.
func TestAModuleOfAWorkspaceIsBuiltWithWhatItsGoWorkSumLocks(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	w := spec.goWorkspace()
	incompatible(w)
	w.write("go.work", "go 1.27\n\nuse (\n\t./app\n\t./middle\n)")
	w.write("go.work.sum", jsonPatchIncompatible)
	w.build(of("//app:go.compile")).succeeded()

	// The control: no go.work.sum, and no go.sum, locks it. The go command
	// of a checkout with nothing in its cache would fetch it; the build
	// fails, and its lint names the module and how its sum is recorded.
	unlocked := spec.goWorkspace()
	incompatible(unlocked)
	unlocked.write("go.work", "go 1.27\n\nuse (\n\t./app\n\t./middle\n)")
	built := unlocked.build(of("//app:go.lint"))
	spec.Expect(built.outcome()).To(Equal("BUILD_FAILURE"))
	var found []string
	for _, diagnostic := range built.result("//app:go.lint").GetDiagnostics() {
		found = append(found, diagnostic.GetMessage())
	}
	spec.Expect(found).To(ContainElement(ContainSubstring("go mod download github.com/evanphx/json-patch@v5.9.11+incompatible")), built.diagnostics())
}

// Go modules as a checkout builds them / A module a go.work above it does not use is built alone.
func TestAModuleAGoWorkDoesNotUseIsBuiltAlone(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	w := spec.goWorkspace()
	// app stands on its own go.mod, which replaces leaf by its directory;
	// the go.work above it claims other alone, and replaces leaf by none.
	w.write("leaf/go.mod", "module local/leaf\n\ngo 1.27")
	w.write("leaf/leaf.go", "package leaf\nconst Message = \"hello\"")
	w.write("app/go.mod", "module example.org/app\n\ngo 1.27\nrequire local/leaf v0.0.0\nreplace local/leaf => ../leaf")
	w.write("app/main.go", "package main\nimport \"local/leaf\"\nfunc main() { println(leaf.Message) }")
	w.write("other/go.mod", "module example.org/other\n\ngo 1.27")
	w.write("other/o.go", "package other")
	w.write("go.work", "go 1.27\n\nuse ./other")
	w.build(of("//app:go.compile")).succeeded()

	// The control: a go.work that uses it builds it in the workspace.
	w.write("go.work", "go 1.27\n\nuse (\n\t./app\n\t./other\n)")
	w.build(of("//app:go.compile")).succeeded()
}

// Go modules as a checkout builds them / A module is handed what a module of its workspace replaces, which no go.work uses.
func TestAReplacementNoUsedModuleNamesIsHanded(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	w := spec.goWorkspace()
	leafAndMiddle(w)
	w.write("app/go.mod", "module example.org/app\n\ngo 1.27\nrequire example.org/middle v0.0.0")
	w.write("app/main.go", "package main\nimport \"example.org/middle\"\nfunc main() { println(middle.Message) }")
	// A module of the workspace another requires at a version is replaced
	// at it, as the go command needs it to be.
	w.write("go.work", "go 1.27\n\nuse (\n\t./app\n\t./middle\n)\n\nreplace (\n\tlocal/leaf => ./leaf\n\texample.org/middle v0.0.0 => ./middle\n)")
	w.build(of("//app:go.compile")).succeeded()

	// The control: a replacement whose packages nothing imports is still
	// read for its go.mod, and the build passes as the checkout's does.
	w.write("middle/middle.go", "package middle\nconst Message = \"hello\"")
	w.build(of("//app:go.compile")).succeeded()
}

// Go modules as a checkout builds them / A go.work's replacement overrides a module's own.
func TestAGoWorkReplacementOverridesAModulesOwn(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	w := spec.goWorkspace()
	w.write("leaf/go.mod", "module local/leaf\n\ngo 1.27")
	w.write("leaf/leaf.go", "package leaf\nconst Message = \"hello\"")
	w.write("app/go.mod", "module example.org/app\n\ngo 1.27\nrequire local/leaf v0.0.0\nreplace local/leaf => ../gone")
	w.write("app/main.go", "package main\nimport \"local/leaf\"\nfunc main() { println(leaf.Message) }")
	w.write("go.work", "go 1.27\n\nuse ./app\n\nreplace local/leaf => ./leaf")
	w.build(of("//app:go.compile")).succeeded()

	// The control: without the go.work's replacement, app's own names a
	// directory that holds no module, and is refused at its line.
	w.write("go.work", "go 1.27\n\nuse ./app")
	built := w.build(of("//app:go.compile"))
	spec.Expect(built.outcome()).NotTo(Equal("SUCCESS"))
	spec.Expect(built.says() + built.diagnostics()).To(ContainSubstring("replacement of local/leaf by ../gone"))
}

// Go modules as a checkout builds them / A version the go command does not select is still read.
func TestAVersionTheGoCommandDoesNotSelectIsStillRead(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	w := spec.goWorkspace()
	// quote requires sampler v1.3.0; other upgrades it to v1.99.99. The
	// go command reads v1.3.0's go.mod to choose, and builds v1.99.99.
	w.write("go.work", "go 1.27\n\nuse (\n\t./app\n\t./other\n)")
	w.write("other/go.mod", "module example.org/other\n\ngo 1.27\n\nrequire rsc.io/sampler v1.99.99")
	w.write("other/o.go", "package other\n\nimport _ \"rsc.io/sampler\"")
	w.write("other/go.sum", "golang.org/x/text v0.0.0-20170915032832-14c0d48ead0c h1:qgOY6WgZOaTkIIMiVjBQcw93ERBE4m30iBm00nkL0i8=\ngolang.org/x/text v0.0.0-20170915032832-14c0d48ead0c/go.mod h1:NqM8EUOU14njkJ3fqMW+pc6Ldnwhi/IjpwHt7yyuwOQ=\nrsc.io/sampler v1.99.99 h1:7i08f/p5TBU5joCPW3GjWG1ZFCmr28ybGqlXtelhEK8=\nrsc.io/sampler v1.99.99/go.mod h1:T1hPZKmBbMNahiBKFy5HrXp6adAjACjK9JXDnKaTXpA=")
	w.write("app/go.mod", "module example.org/app\n\ngo 1.27\n\nrequire rsc.io/quote v1.5.2\n\nrequire (\n\tgolang.org/x/text v0.0.0-20170915032832-14c0d48ead0c // indirect\n\trsc.io/sampler v1.99.99 // indirect\n)")
	w.write("app/go.sum", "golang.org/x/text v0.0.0-20170915032832-14c0d48ead0c h1:qgOY6WgZOaTkIIMiVjBQcw93ERBE4m30iBm00nkL0i8=\ngolang.org/x/text v0.0.0-20170915032832-14c0d48ead0c/go.mod h1:NqM8EUOU14njkJ3fqMW+pc6Ldnwhi/IjpwHt7yyuwOQ=\nrsc.io/quote v1.5.2 h1:w5fcysjrx7yqtD/aO+QwRjYZOKnaM9Uh2b40tElTs3Y=\nrsc.io/quote v1.5.2/go.mod h1:LzX7hefJvL54yjefDEDHNONDjII0t9xZLPXsUe+TKr0=\nrsc.io/sampler v1.3.0/go.mod h1:T1hPZKmBbMNahiBKFy5HrXp6adAjACjK9JXDnKaTXpA=\nrsc.io/sampler v1.99.99 h1:7i08f/p5TBU5joCPW3GjWG1ZFCmr28ybGqlXtelhEK8=")
	w.write("app/main.go", "package main\n\nimport \"rsc.io/quote\"\n\nfunc main() { println(quote.Hello()) }")
	built := w.build(of("//app:go.compile"))
	built.succeeded()
	spec.Expect(spec.fetches(built)).To(ContainElement(ContainSubstring("rsc.io/sampler@v1.3.0/go.mod")))
}

// Go modules as a checkout builds them / A module of a go before pruned graphs is built with what it reaches through another.
func TestAnUnprunedModuleIsBuiltWithWhatItReachesThroughAnother(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	w := spec.goWorkspace()
	untidy(w)
	// Each module of a go before pruned graphs, as a module may not need
	// a later go than its own.
	w.write("leaf/go.mod", "module local/leaf\n\ngo 1.16")
	w.write("middle/go.mod", "module example.org/middle\n\ngo 1.16\nrequire local/leaf v0.0.0\nreplace local/leaf => ../leaf")
	w.write("app/go.mod", "module example.org/app\n\ngo 1.16\nrequire example.org/middle v0.0.0\nreplace (\nexample.org/middle => ../middle\nlocal/leaf => ../leaf\n)")
	w.build(of("//app:go.compile")).succeeded()

	// The control: the same go.mod for a go whose graphs are pruned is
	// refused as untidy, as the go command refuses it.
	untidy(w)
	built := w.build(of("//app:go.compile"))
	spec.Expect(built.outcome()).To(Equal("BUILD_FAILURE"))
	spec.Expect(built.diagnostics()).To(ContainSubstring("updates to go.mod needed"))
}

// vendored writes app, which requires dep and keeps it in its vendor
// directory, as `go mod vendor` leaves it, and locks nothing: the go
// command builds it from there and fetches nothing.
func vendored(w *Workspace) {
	w.write("app/go.mod", "module example.org/app\n\ngo 1.27\n\nrequire example.com/dep v1.0.0")
	w.write("app/main.go", "package main\n\nimport \"example.com/dep\"\n\nfunc main() { println(dep.M) }")
	w.write("app/vendor/modules.txt", "# example.com/dep v1.0.0\n## explicit\nexample.com/dep")
	w.write("app/vendor/example.com/dep/d.go", "package dep\n\nconst M = \"dep\"")
}

// Go modules as a checkout builds them / A module that vendors is built from its vendor directory, and fetches nothing.
func TestAModuleThatVendorsIsBuiltFromItsVendorDirectory(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	w := spec.goWorkspace()
	vendored(w)
	built := w.build(of("//app:go.compile"))
	built.succeeded()
	spec.Expect(spec.fetches(built)).To(BeEmpty())

	// The control: without its vendor directory the go command would
	// fetch dep, which nothing locks, and the build fails as an offline
	// checkout's does.
	without := spec.goWorkspace()
	vendored(without)
	without.remove("app/vendor/modules.txt").remove("app/vendor/example.com/dep/d.go")
	spec.Expect(without.build(of("//app:go.compile")).outcome()).To(Equal("BUILD_FAILURE"))
}

// Go modules as a checkout builds them / A workspace that vendors builds its modules from its vendor directory.
func TestAWorkspaceThatVendorsBuildsItsModulesFromThere(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	w := spec.goWorkspace()
	w.write("lib/go.mod", "module example.org/lib\n\ngo 1.27")
	w.write("lib/l.go", "package lib\n\nconst M = \"lib\"")
	w.write("app/go.mod", "module example.org/app\n\ngo 1.27\n\nrequire (\n\texample.org/lib v0.0.0\n\texample.com/dep v1.0.0\n)")
	w.write("app/main.go", "package main\n\nimport (\n\t\"example.com/dep\"\n\t\"example.org/lib\"\n)\n\nfunc main() { println(dep.M, lib.M) }")
	w.write("go.work", "go 1.27\n\nuse (\n\t./app\n\t./lib\n)\n\nreplace example.org/lib v0.0.0 => ./lib")
	w.write("vendor/modules.txt", "## workspace\n# example.org/lib v0.0.0 => ./lib\n## explicit; go 1.27\n# example.com/dep v1.0.0\n## explicit\nexample.com/dep")
	w.write("vendor/example.com/dep/d.go", "package dep\n\nconst M = \"dep\"")
	built := w.build(of("//app:go.compile"))
	built.succeeded()
	spec.Expect(spec.fetches(built)).To(BeEmpty())

	// The control: a vendor directory written for a module alone is none
	// the go command builds a workspace from, and dep is then fetched,
	// which nothing locks.
	w.write("vendor/modules.txt", "# example.com/dep v1.0.0\n## explicit\nexample.com/dep")
	spec.Expect(w.build(of("//app:go.compile")).outcome()).To(Equal("BUILD_FAILURE"))
}

// buildInfo writes app, of the go.mod `goMod` says, and its test, which
// reads what its program says it was built with, and holds what it says
// of middle to what the go command of a checkout says (`want`).
func buildInfo(w *Workspace, goMod, want string) {
	w.write("middle/go.mod", "module example.org/middle\n\ngo 1.27")
	w.write("middle/m.go", "package middle\n\nconst M = \"m\"")
	w.write("app/go.mod", goMod)
	w.write("app/app_test.go", `package app

import (
	"runtime/debug"
	"testing"

	"example.org/middle"
)

func TestBuiltWith(t *testing.T) {
	_ = middle.M
	info, _ := debug.ReadBuildInfo()
	for _, d := range info.Deps {
		if d.Path != "example.org/middle" {
			continue
		}
		said := d.Path + " " + d.Version
		if d.Replace != nil {
			said += " => " + d.Replace.Path + " " + d.Replace.Version
		}
		if said != `+"`"+want+"`"+` {
			t.Fatalf("built with %q", said)
		}
		return
	}
	t.Fatal("not built with middle")
}
`)
}

// Go modules as a checkout builds them / A program says what it was built with as the checkout's says.
func TestAProgramBuiltInAWorkspaceSaysWhatTheCheckoutsSays(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	w := spec.goWorkspace()
	// app replaces nothing, so what is built of each package apart, and
	// linked by the plugin, is what builds it.
	buildInfo(w, "module example.org/app\n\ngo 1.27\n\nrequire example.org/middle v0.0.0", "example.org/middle (devel)")
	w.write("go.work", "go 1.27\n\nuse (\n\t./app\n\t./middle\n)")
	w.build(of("//app:go.test/."), testsOnly()).succeeded()

	// The control: built alone, the go command says the replacement.
	alone := spec.goWorkspace()
	buildInfo(alone, "module example.org/app\n\ngo 1.27\n\nrequire example.org/middle v0.0.0\n\nreplace example.org/middle => ../middle", "example.org/middle v0.0.0 => ../middle (devel)")
	alone.build(of("//app:go.test/."), testsOnly()).succeeded()
}

// Go modules as a checkout builds them / A module required by its coordinate alone is built with the workspace's, under its repository's go.work too.
func TestAModuleRequiredByItsCoordinateAloneIsBuiltUnderItsRepositorysGoWork(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	w := spec.goWorkspace()
	w.write("greeting/go.mod", "module example.com/greeting\n\ngo 1.27")
	w.write("greeting/greeting.go", "package greeting\nconst Message = \"hello\"")
	w.write("leaf/go.mod", "module local/leaf\n\ngo 1.27")
	w.write("leaf/leaf.go", "package leaf\nconst Message = \"leaf\"")
	w.write("app/go.mod", "module example.org/app\n\ngo 1.27\n\nrequire (\n\texample.com/greeting v0.0.0\n\tlocal/leaf v0.0.0\n)")
	w.write("app/main.go", "package main\nimport (\n\t\"example.com/greeting\"\n\t\"local/leaf\"\n)\nfunc main() { println(greeting.Message, leaf.Message) }")
	// leaf is the go.work's; greeting is no checkout's, and the
	// workspace's alone.
	w.write("go.work", "go 1.27\n\nuse (\n\t./app\n\t./leaf\n)\n\nreplace local/leaf v0.0.0 => ./leaf")
	w.build(of("//app:go.compile")).succeeded()

	// The control: without the go.work, leaf too is required by its
	// coordinate alone, and is the workspace's, as greeting is.
	w.remove("go.work")
	w.build(of("//app:go.compile")).succeeded()
}
