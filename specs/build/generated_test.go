package build_test

import (
	"strings"
	"testing"

	"github.com/frontseat-dev/frontseat/testsupport/testforge"
	. "github.com/onsi/gomega"
)

// A generator contributes worker-produced source to an existing module. The
// module keeps its handwritten metadata and remains the one provider of its
// coordinate. Both the module and its dependents receive the generated source
// through inferred action dependencies, without changing the checkout.
// Generated source dependencies / Go generator annotations stay worker-owned while consumers receive the selected Go source.
func TestGoGeneratorAnnotationsStayWorkerOwnedWhileConsumersReceiveTheSelectedGoSource(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.generatedGo()
	workspace.write("api/buf.gen.yaml", "version: v2\nplugins:\n  - local: protoc-gen-go\n    out: gen/go\n    opt: paths=source_relative,annotate_code=true\ninputs:\n  - directory: .")
	built := workspace.build(of("//app:go.compile"))
	spec.Expect(built.outcome()).To(Equal("SUCCESS"), built.diagnostics())
}

// Generated source dependencies / Buf lint runs on the worker and a malformed schema fails before generation.
func TestBufLintRunsOnTheWorkerAndAMalformedSchemaFailsBeforeGeneration(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.generatedGo()
	valid := workspace.build(of("//api:buf.lint"))
	spec.Expect(valid.outcome()).To(Equal("SUCCESS"), valid.diagnostics())
	workspace.write("api/hello/v1/hello.proto", "syntax = \"proto3\";\nmessage {")
	invalid := workspace.build(of("//api:buf.lint"))
	spec.Expect(invalid.outcome()).NotTo(Equal("SUCCESS"))
	spec.Expect(invalid.outcomeOf("//api:buf.lint")).To(Equal("failed"))
}

// Generated source dependencies / The worker refuses a generator whose downloaded bytes disagree with the repository lock.
func TestTheWorkerRefusesAGeneratorWhoseDownloadedBytesDisagreeWithTheRepositoryLock(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.generatedGo()
	valid := workspace.build(of("//api:buf.generate"))
	spec.Expect(valid.outcome()).To(Equal("SUCCESS"), valid.diagnostics())
	workspace.breakGeneratorChecksum()
	invalid := workspace.build(of("//api:buf.generate"))
	spec.Expect(invalid.outcome()).NotTo(Equal("SUCCESS"))
	spec.Expect(invalid.diagnostics()).To(ContainSubstring("Checksum mismatch"))
}

// Generated source dependencies / Buf generates this repository's protobuf and Connect API for the real client build.
func TestBufGeneratesThisRepositorySProtobufAndConnectAPIForTheRealClientBuild(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	// The contracts' Buf workspace generates the Go SDK's API into
	// sdk/go/api, which the Go SDK's catalog file says it does, and the
	// client is built from what the worker generated.
	workspace := spec.ownCheckout()
	built := workspace.build(of("//cli:go.compile"))
	spec.Expect(built.outcome()).To(Equal("SUCCESS"), built.diagnostics())
	spec.Expect(built.actions()).To(ContainElement("//api:buf.generate/sdk"))

	// The control: where the Go SDK does not say so, the generator is
	// refused its directory, by name, and nothing runs.
	consenting := workspace.file("sdk/go/catalog-info.yaml")
	silent, _, said := strings.Cut(consenting, "  frontseat:\n")
	spec.Expect(said).To(BeTrue(), "the Go SDK's catalog file says nothing of what generates it")
	workspace.write("sdk/go/catalog-info.yaml", silent)
	refused := workspace.build(of("//cli:go.compile"))
	spec.Expect(refused.outcome()).NotTo(Equal("SUCCESS"))
	spec.Expect(refused.says()).To(SatisfyAll(ContainSubstring("//api:buf.generate/sdk generates sdk/go/api"), ContainSubstring("does not say"), ContainSubstring("spec.frontseat.generated")))
	spec.Expect(refused.actions()).To(BeEmpty())
}

// Generated source dependencies / Buf-generated Go reaches its module and a downstream consumer without existing generated files.
func TestBufGeneratedGoReachesItsModuleAndADownstreamConsumerWithoutExistingGeneratedFiles(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.generatedGo()
	spec.Expect(workspace.has("api/gen/go/hello/v1/hello.pb.go")).To(BeFalse())
	before := workspace.file("api/gen/go/keep.go")
	module := workspace.build(of("//api/gen/go:go.compile"))
	spec.Expect(module.outcome()).To(Equal("SUCCESS"), module.diagnostics())
	spec.Expect(module.actions()).To(ContainElement("//api:buf.generate"))
	consumer := workspace.build(of("//app:go.compile"))
	spec.Expect(consumer.outcome()).To(Equal("SUCCESS"), consumer.diagnostics())
	spec.Expect(consumer.actions()).To(ContainElement("//api:buf.generate"))
	spec.Expect(workspace.has("api/gen/go/hello/v1/hello.pb.go")).To(BeFalse())
	spec.Expect(workspace.file("api/gen/go/keep.go")).To(Equal(before))
	spec.Expect(spec.fetches(consumer)).NotTo(BeEmpty())
	for _, fetch := range spec.fetches(consumer) {
		spec.Expect(consumer.needsOf(fetch)).To(BeEmpty(), fetch)
	}
}

// Generated source dependencies / Stale generated files cannot inject imports or embed directives into analysis or a downstream build.
func TestStaleGeneratedFilesCannotInjectImportsOrEmbedDirectivesIntoAnalysisOrADownstreamBuild(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.generatedGo()
	const stale = "package hello\nimport _ \"example.com/does-not-exist\"\nimport _ \"embed\"\n//go:embed missing-secret.txt\nvar secret string"
	workspace.write("api/gen/go/hello/v1/hello.pb.go", stale)
	built := workspace.build(of("//app:go.compile"))
	// The copy is out of step, which the generator's action says; the
	// consumer is built from what the worker generated all the same.
	spec.Expect(built.outcomeOf("//api:buf.generate")).To(Equal("rewritten"))
	spec.Expect(built.outcomeOf("//app:go.compile")).To(Equal("passed"), built.diagnostics())
	spec.Expect(workspace.file("api/gen/go/hello/v1/hello.pb.go")).To(Equal(stale))
	// A new snapshot must not revive a cached analysis of a generated file.
	workspace.write("api/gen/go/hello/v1/hello.pb.go", "this is not Go")
	again := workspace.build(of("//app:go.compile"))
	spec.Expect(again.outcomeOf("//app:go.compile")).To(Equal("passed"), again.diagnostics())
}

// Generated source dependencies / A changed protobuf invalidates generation and a deleted message cannot return from stale source.
func TestAChangedProtobufInvalidatesGenerationAndADeletedMessageCannotReturnFromStaleSource(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.generatedGo()
	first := workspace.build(of("//app:go.compile"))
	spec.Expect(first.outcome()).To(Equal("SUCCESS"), first.diagnostics())
	workspace.write("api/hello/v1/hello.proto", "syntax = \"proto3\";\npackage hello.v1;\noption go_package = \"example.com/generated/hello/v1\";\nmessage Goodbye { string message = 1; }")
	workspace.write("api/gen/go/hello/v1/hello.pb.go", "package hello\ntype Hello struct { Message string }")
	failed := workspace.build(of("//app:go.compile"))
	spec.Expect(failed.outcome()).NotTo(Equal("SUCCESS"))
	workspace.write("app/main.go", "package main\n\nimport hello \"example.com/generated/hello/v1\"\n\nfunc main() { _ = hello.Goodbye{Message: \"generated\"} }")
	repaired := workspace.build(of("//app:go.compile"))
	spec.Expect(repaired.outcomeOf("//app:go.compile")).To(Equal("passed"), repaired.diagnostics())
}

// Generated source dependencies / A copy of generated source the checkout holds is kept in step with what the worker generated: out of step, the build fails as a rewrite, and a run asked to fix writes the worker's output.
func TestACopyOfGeneratedSourceTheCheckoutHoldsIsKeptInStepWithWhatTheWorkerGeneratedOutOfStepTheBuildFailsAsARewriteAndARunAskedToFixWritesTheWorkerSOutput(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.generatedGo()
	built := workspace.heldToItsGeneratedCopy()
	spec.Expect(built.saysOf("//api:buf.generate")).To(SatisfyAll(ContainSubstring("hello.pb.go"), ContainSubstring("--fix")))
}

// heldToItsGeneratedCopy writes a copy of what Buf generates that is out
// of step into the checkout, and holds the build to it: the build fails
// as a rewrite and leaves the copy as it is; a run asked to fix writes
// what is generated; in step, there is nothing to write, and the copy is
// left as it is. It is the build that failed.
func (w *Workspace) heldToItsGeneratedCopy() *Build {
	spec := w.scenario
	spec.Helper()
	const stale = "package hello\n\ntype Hello struct{ Message string }"
	w.write("api/gen/go/hello/v1/hello.pb.go", stale)
	built := w.build(of("//api:buf.generate"))
	spec.Expect(built.outcome()).To(Equal("BUILD_FAILURE"))
	spec.Expect(built.outcomeOf("//api:buf.generate")).To(Equal("rewritten"))
	spec.Expect(w.file("api/gen/go/hello/v1/hello.pb.go")).To(Equal(stale), "a run not asked to fix wrote the checkout")
	fixed := w.build(of("//api:buf.generate"), fixing())
	spec.Expect(fixed.outcome()).To(Equal("SUCCESS"), fixed.diagnostics())
	spec.Expect(fixed.patched()).To(ConsistOf("api/gen/go/hello/v1/hello.pb.go"))
	spec.Expect(w.file("api/gen/go/hello/v1/hello.pb.go")).To(ContainSubstring("Code generated by protoc-gen-go"))
	again := w.build(of("//api:buf.generate"))
	spec.Expect(again.outcome()).To(Equal("SUCCESS"), again.diagnostics())
	spec.Expect(again.rewritesOf("//api:buf.generate")).To(BeEmpty())
	return built
}

// Generated source dependencies / Generated source no project reads is held to the checkout's copy: out of step, the build fails as a rewrite, a run asked to fix writes it, and a checkout that holds no copy keeps none.
func TestGeneratedSourceNoProjectReadsIsHeldToTheCheckoutsCopy(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	// What Buf generates is read by no project: no module is where it
	// goes, and nothing consumes it.
	workspace := spec.generatedGo()
	workspace.remove("api/gen/go/go.mod").remove("api/gen/go/go.sum").remove("api/gen/go/keep.go")
	workspace.remove("app/go.mod").remove("app/go.sum").remove("app/main.go")
	// A checkout that holds no copy keeps none.
	none := workspace.build(of("//api:buf.generate"))
	spec.Expect(none.outcome()).To(Equal("SUCCESS"), none.diagnostics())
	spec.Expect(workspace.has("api/gen/go/hello/v1/hello.pb.go")).To(BeFalse())

	workspace.heldToItsGeneratedCopy()
}

// Generated source dependencies / A generated file the checkout holds and the generator no longer produces is deleted by a run asked to fix; a handwritten file beside it is left.
func TestAGeneratedFileTheCheckoutHoldsAndTheGeneratorNoLongerProducesIsDeletedByARunAskedToFixAHandwrittenFileBesideItIsLeft(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.generatedGo()
	workspace.write("api/gen/go/hello/v1/old.pb.go", "package hello\n")
	workspace.write("api/gen/go/hello/v1/doc.go", "// Package hello is written by hand.\npackage hello")
	built := workspace.build(of("//api:buf.generate"))
	spec.Expect(built.outcomeOf("//api:buf.generate")).To(Equal("rewritten"))
	spec.Expect(built.saysOf("//api:buf.generate")).To(ContainSubstring("old.pb.go"))
	fixed := workspace.build(of("//api:buf.generate"), fixing())
	spec.Expect(fixed.outcome()).To(Equal("SUCCESS"), fixed.diagnostics())
	spec.Expect(workspace.has("api/gen/go/hello/v1/old.pb.go")).To(BeFalse())
	spec.Expect(workspace.has("api/gen/go/hello/v1/doc.go")).To(BeTrue())
	spec.Expect(workspace.has("api/gen/go/keep.go")).To(BeTrue())
}

// Generated source dependencies / A protobuf file buf would format fails the format check, names the file, and is left as it was.
func TestAProtobufFileBufWouldFormatFailsTheFormatCheckNamesTheFileAndIsLeftAsItWas(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.generatedGo()
	const unformatted = "syntax = \"proto3\";\npackage hello.v1;\noption go_package = \"example.com/generated/hello/v1\";\nmessage Hello {string message=1;}"
	workspace.write("api/hello/v1/hello.proto", unformatted)
	built := workspace.build(of("//api:buf.format"))
	spec.Expect(built.outcomeOf("//api:buf.format")).To(Equal("failed"))
	found := built.diagnosticsOf("//api:buf.format")
	spec.Expect(found).To(HaveLen(1))
	spec.Expect(found[0].GetRuleId()).To(Equal("buf/format"))
	spec.Expect(found[0].GetSourceLocation().GetPath()).To(Equal("api/hello/v1/hello.proto"))
	spec.Expect(workspace.file("api/hello/v1/hello.proto")).To(Equal(unformatted))
}

// Generated source dependencies / A generator writes into another Component's module that says it does: the module and its consumer are built from what the worker generated, and the checkout is left as it was.
func TestAGeneratorWritesIntoAnotherComponentsModuleThatSaysItDoes(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.generatedElsewhere()
	module := workspace.build(of("//lib:go.compile"))
	spec.Expect(module.outcome()).To(Equal("SUCCESS"), module.diagnostics())
	spec.Expect(module.actions()).To(ContainElement("//api:buf.generate/lib"))
	built := workspace.build(of("//app:go.compile"))
	spec.Expect(built.outcome()).To(Equal("SUCCESS"), built.diagnostics())
	spec.Expect(built.actions()).To(ContainElement("//api:buf.generate/lib"))
	spec.Expect(workspace.has("lib/gen/hello/v1/hello.pb.go")).To(BeFalse())
	spec.Expect(workspace.has("api/.gen-lib")).To(BeFalse())
}

// Generated source dependencies / A copy the checkout holds in another Component's module is kept in step: out of step, the build fails as a rewrite naming it, and a run asked to fix writes it there.
func TestACopyOfGeneratedSourceInAnotherComponentIsKeptInStepAndARunAskedToFixWritesIt(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.generatedElsewhere()
	const stale = "package hello\n\ntype Hello struct{ Message string }"
	workspace.write("lib/gen/hello/v1/hello.pb.go", stale)
	built := workspace.build(of("//api:buf.generate/lib"))
	spec.Expect(built.outcome()).To(Equal("BUILD_FAILURE"))
	spec.Expect(built.outcomeOf("//api:buf.generate/lib")).To(Equal("rewritten"))
	spec.Expect(built.saysOf("//api:buf.generate/lib")).To(SatisfyAll(ContainSubstring("lib/gen/hello/v1/hello.pb.go"), ContainSubstring("--fix")))
	spec.Expect(workspace.file("lib/gen/hello/v1/hello.pb.go")).To(Equal(stale), "a run not asked to fix wrote the checkout")
	fixed := workspace.build(of("//api:buf.generate/lib"), fixing())
	spec.Expect(fixed.outcome()).To(Equal("SUCCESS"), fixed.diagnostics())
	spec.Expect(fixed.patched()).To(ConsistOf("lib/gen/hello/v1/hello.pb.go"))
	spec.Expect(workspace.file("lib/gen/hello/v1/hello.pb.go")).To(ContainSubstring("Code generated by protoc-gen-go"))
	spec.Expect(workspace.has("api/.gen-lib")).To(BeFalse())
}

// refusedGeneration builds the consumer of what api generates, fixing,
// over a stale copy of the generated file in lib, and expects the build
// refused before any action ran, saying each of what is given, and the
// stale copy left as it was.
func refusedGeneration(spec *scenario, workspace *Workspace, says ...string) {
	spec.Helper()
	const stale = "package hello\n\ntype Hello struct{ Message string }"
	workspace.write("lib/gen/hello/v1/hello.pb.go", stale)
	refused := workspace.build(of("//app:go.compile"), fixing())
	spec.Expect(refused.outcome()).NotTo(Equal("SUCCESS"))
	for _, each := range says {
		spec.Expect(refused.says()).To(ContainSubstring(each))
	}
	spec.Expect(refused.actions()).To(BeEmpty())
	spec.Expect(workspace.file("lib/gen/hello/v1/hello.pb.go")).To(Equal(stale))
}

// Generated source dependencies / A generator is refused, by name, a directory outside its project whose Component does not say it generates it.
func TestAGeneratorIsRefusedADirectoryWhoseComponentDoesNotSayItGeneratesIt(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.generatedElsewhere()
	workspace.write("lib/catalog-info.yaml", testforge.ConsentingComponent("lib", ""))
	refusedGeneration(spec, workspace, "//api:buf.generate/lib generates lib/gen", "component:default/lib does not say", "spec.frontseat.generated")
}

// Generated source dependencies / A generator is refused a directory whose Component says another Component generates it.
func TestAGeneratorIsRefusedADirectoryWhoseComponentSaysAnotherGeneratesIt(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.generatedElsewhere()
	workspace.write("other/catalog-info.yaml", testforge.ConsentingComponent("other", ""))
	workspace.write("lib/catalog-info.yaml", testforge.ConsentingComponent("lib", "    generated:\n      - directory: gen\n        by: component:other\n"))
	refusedGeneration(spec, workspace, "//api:buf.generate/lib generates lib/gen", "component:default/lib does not say that component:default/api generates it")
}

// Generated source dependencies / A Component that says a System generates its directory is refused by name: only a Component generates.
func TestAComponentThatSaysASystemGeneratesItsDirectoryIsRefused(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.generatedElsewhere()
	workspace.write("lib/catalog-info.yaml", testforge.ConsentingComponent("lib", "    generated:\n      - directory: gen\n        by: system:api\n"))
	refusedGeneration(spec, workspace, "lib/catalog-info.yaml", "generated by names what is no Component", "only a Component")
}

// Generated source dependencies / A generator that writes outside the repository is refused by the Buf plugin, and its repository with it.
func TestAGeneratorThatWritesOutsideTheRepositoryIsRefused(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.generatedElsewhere()
	// The control: as the fixture has it, into lib/gen, it runs.
	inside := workspace.build(of("//api:buf.generate/lib"))
	spec.Expect(inside.outcome()).To(Equal("SUCCESS"), inside.diagnostics())
	workspace.write("api/buf.gen.lib.yaml", "version: v2\nplugins:\n  - local: protoc-gen-go\n    out: ../../outside\n    opt: paths=source_relative\ninputs:\n  - directory: .\n")
	refused := workspace.build(of("//api:buf.generate/lib"))
	spec.Expect(refused.outcome()).To(Equal("BUILD_FAILURE"))
	spec.Expect(refused.says()).To(SatisfyAll(ContainSubstring("//api:buf.generate/lib"), ContainSubstring("api/buf.gen.lib.yaml"), ContainSubstring("outside the repository")))
	spec.Expect(refused.actions()).To(BeEmpty())
	spec.Expect(workspace.has("outside")).To(BeFalse())
}

// Generated source dependencies / A Component cannot say a generator writes into a directory of another Component beneath it.
func TestAComponentCannotSayAGeneratorWritesIntoAnotherComponentsDirectory(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.generatedElsewhere()
	workspace.write("api/buf.gen.lib.yaml", "version: v2\nplugins:\n  - local: protoc-gen-go\n    out: ../lib/inner/gen\n    opt: paths=source_relative\ninputs:\n  - directory: .\n")
	workspace.write("lib/inner/catalog-info.yaml", testforge.ConsentingComponent("inner", ""))
	workspace.write("lib/catalog-info.yaml", testforge.ConsentingComponent("lib", "    generated:\n      - directory: inner/gen\n        by: component:api\n"))
	refusedGeneration(spec, workspace, "lib/catalog-info.yaml", "lib/inner/gen", "component:default/inner")
}

// Generated source dependencies / TypeScript Buf generates into a package of a Yarn workspace is given to the workspace's root, whose configuration includes the package's sources: the root's compile imports the generated message, and the checkout holds no copy of it. The control: the message renamed in the schema, the same compile fails as tsc fails an import of what was not generated.
func TestTypeScriptGeneratedIntoAPackageOfAYarnWorkspaceIsGivenToTheWorkspacesRoot(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.generatedTypeScript()
	// What this run compiles is its own, so that its compiles run.
	workspace.write("web/packages/api/src/index.ts", workspace.file("web/packages/api/src/index.ts")+"\n// "+nonce(spec))
	givenToTheRoot(spec, workspace, "//api:buf.generate/web")
}

// Generated source dependencies / TypeScript a Buf template inside a package of a Yarn workspace generates into that package is given to the workspace's root, whose configuration includes the package's sources, as it is where the template is elsewhere. The control: the message renamed in the schema, the same compile fails as tsc fails an import of what was not generated.
func TestTypeScriptATemplateInsideAPackageGeneratesIntoItIsGivenToTheWorkspacesRoot(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.generatedTypeScript()
	// The template is the package's own, run in its directory, as a
	// package that generates its client keeps it; the Component web
	// generates into itself, and says nothing of it.
	workspace.remove("api/buf.gen.web.yaml")
	workspace.write("web/packages/api/buf.gen.yaml", "version: v2\nplugins:\n  - local: protoc-gen-es\n    out: src/gen\n    opt: [target=ts]\ninputs:\n  - directory: ../../../api\n")
	workspace.write("web/catalog-info.yaml", strings.Replace(workspace.file("web/catalog-info.yaml"), "    generated:\n      - directory: packages/api/src/gen\n        by: component:api\n", "", 1))
	workspace.write("web/packages/api/src/index.ts", workspace.file("web/packages/api/src/index.ts")+"\n// "+nonce(spec))
	givenToTheRoot(spec, workspace, "//web/packages/api:buf.generate")
}

// givenToTheRoot builds the Yarn workspace's root compile of
// generatedTypeScript, which imports what generate makes into the
// package api, and its control: the message renamed in the schema, the
// same compile fails as tsc fails an import of what was not generated.
// The checkout holds no copy of what is generated, either time.
func givenToTheRoot(spec *scenario, workspace *Workspace, generate string) {
	spec.Helper()
	built := workspace.build(of(typescriptCompile))
	spec.Expect(built.says()).To(BeEmpty(), built.diagnostics())
	spec.Expect(built.actions()).To(ContainElement(generate), built.diagnostics())
	spec.Expect(built.outcome()).To(Equal("SUCCESS"), "%s\n%s", built.diagnostics(), built.printed(typescriptCompile))
	spec.Expect(workspace.has("web/packages/api/src/gen")).To(BeFalse())

	workspace.write("api/hello/v1/hello.proto", strings.Replace(workspace.file("api/hello/v1/hello.proto"), "message Hello", "message Goodbye", 1))
	renamed := workspace.build(of(typescriptCompile))
	spec.Expect(renamed.outcome()).To(Equal("BUILD_FAILURE"), renamed.diagnostics())
	spec.Expect(renamed.outcomeOf(generate)).To(Equal("passed"))
	spec.Expect(renamed.printed(typescriptCompile)).To(SatisfyAll(ContainSubstring("TS2305"), ContainSubstring("./gen/hello/v1/hello_pb"), ContainSubstring("'Hello'")))
	spec.Expect(workspace.has("web/packages/api/src/gen")).To(BeFalse())
}

// Generated source dependencies / A Yarn workspace whose only TypeScript is what Buf generates into a package of it is compiled: TypeScript's evaluation lists what is generated.
func TestAWorkspaceWhoseOnlyTypeScriptIsGeneratedIsCompiled(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.generatedTypeScript()
	workspace.remove("web/packages/api/src/index.ts")
	// What this run generates is its own, so that its evaluation runs.
	workspace.write("api/hello/v1/hello.proto", workspace.file("api/hello/v1/hello.proto")+"\n// "+nonce(spec)+"\n")
	built := workspace.build(of(typescriptCompile))
	spec.Expect(built.outcome()).To(Equal("SUCCESS"), built.diagnostics())
	spec.Expect(built.actions()).To(ContainElements("//api:buf.generate/web", typescriptCompile))
	spec.Expect(string(built.left(typescriptCompile, "hello_pb.js"))).To(ContainSubstring("HelloSchema"))
}
