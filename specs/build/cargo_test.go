package build_test

import (
	"archive/tar"
	"bytes"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	. "github.com/onsi/gomega"

	"github.com/frontseat-dev/frontseat/internal/testing/testgrid"
	"github.com/frontseat-dev/frontseat/internal/testing/testorigin"
	"github.com/frontseat-dev/frontseat/internal/testing/testpins"
	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
)

func TestCargoReusesOnlyTheDependenciesThatStillMatchTheirObservedInputs(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	dir := t.TempDir()
	testpins.Own(t, dir)
	w := &Workspace{scenario: spec, directory: dir}
	w.write("frontseat.yaml", "plugins:\n  cargo: {}")
	w.write("Cargo.toml", "[workspace]\nmembers=['app','dep']\nresolver='2'")
	w.write("Cargo.lock", "version=4\n[[package]]\nname='app'\nversion='0.1.0'\ndependencies=['dep']\n[[package]]\nname='dep'\nversion='0.1.0'")
	w.write("app/Cargo.toml", "[package]\nname='app'\nversion='0.1.0'\nedition='2021'\n[dependencies]\ndep={path='../dep'}")
	w.write("dep/Cargo.toml", "[package]\nname='dep'\nversion='0.1.0'\nedition='2021'")
	w.write("dep/src/lib.rs", "mod selected; pub use selected::VALUE; // "+nonce(spec))
	w.write("dep/src/selected/mod.rs", "pub const VALUE: u8 = 1;")
	w.write("app/src/lib.rs", "const _: () = assert!(dep::VALUE == 1); // a")
	const compile = "//app:cargo.compile"
	const deps = "//app:cargo.compile-dependencies/native"
	w.mountOn(testgrid.Platform(), "cargo")
	spec.Expect(w.build(of(compile)).succeeded().needsOf(compile)).To(BeEmpty())
	if os.Getenv("FRONTSEAT_TEST_COMPOSE") != "1" {
		return
	}
	platform := testgrid.Platform()
	platform["observe"] = "v2"
	w.mountOn(platform, "cargo")
	spec.Expect(w.build(of(compile)).succeeded().needsOf(compile)).To(ConsistOf(deps))
	w.write("app/src/lib.rs", "const _: () = assert!(dep::VALUE == 1); // b")
	edited := w.build(of(compile)).succeeded()
	spec.Expect(edited.cameFrom(deps)).To(Equal("grid_cache"))
	spec.Expect(edited.cameFrom(compile)).To(Equal("executed"))
	w.write("dep/src/selected/mod.rs", "pub const VALUE: u8 = 2;")
	changed := w.build(of(compile))
	spec.Expect(changed.cameFrom(deps)).To(Equal("executed"))
	spec.Expect(changed.outcomeOf(compile)).To(Equal("failed"))
	w.write("app/src/lib.rs", "const _: () = assert!(dep::VALUE == 2); // b")
	w.build(of(compile)).succeeded()
	w.write("dep/src/selected.rs", "pub const VALUE: u8 = 2;")
	spec.Expect(w.build(of(compile)).outcomeOf(deps)).To(Equal("failed"))
	w.remove("dep/src/selected.rs")
	w.build(of(compile)).succeeded()

	const wasm = "//app:cargo.package/wasm32-wasip1"
	const wasmDeps = "//app:cargo.compile-dependencies/wasm32-wasip1"
	w.write("frontseat.yaml", "plugins:\n  cargo:\n    wasm: true")
	w.write("app/Cargo.toml", w.file("app/Cargo.toml")+"\n[lib]\ncrate-type=['cdylib']")
	w.write("app/src/lib.rs", `#[no_mangle] pub extern "C" fn one() -> u8 { dep::VALUE }`)
	first := w.build(of(wasm)).succeeded()
	spec.Expect(first.needsOf(wasm)).To(ConsistOf(wasmDeps))
	w.write("app/src/lib.rs", `#[no_mangle] pub extern "C" fn two() -> u8 { dep::VALUE }`)
	reused := w.build(of(wasm)).succeeded()
	spec.Expect(reused.cameFrom(wasmDeps)).To(Equal("grid_cache"))
	module := reused.left(wasm, ".wasm")
	spec.Expect(module).NotTo(Equal(first.left(wasm, ".wasm")))
	// A configuration file keeps compilation together. An empty one
	// leaves Cargo's flags alone, giving a clean build of the same source.
	w.write("app/.cargo/config.toml", "")
	clean := w.build(of(wasm)).succeeded()
	spec.Expect(clean.needsOf(wasm)).To(BeEmpty())
	spec.Expect(clean.left(wasm, ".wasm")).To(Equal(module))
}

func TestCargoReusesOnlyTheResolvedRegistryDependenciesAfterALibraryEdit(t *testing.T) {
	t.Parallel()
	if os.Getenv("FRONTSEAT_TEST_COMPOSE") != "1" {
		t.Skip("requires the fixed-root observing worker")
	}
	spec := newScenario(t)
	platform := testgrid.Platform()
	platform["observe"] = "v2"
	w := spec.fixtureWorkspace("cargo", "plugins:\n  cargo: {}\n", platform)
	const compile = "//greet:cargo.compile"
	const deps = "//greet:cargo.compile-dependencies/native"
	w.write("greet/Cargo.toml", w.file("greet/Cargo.toml")+"\n# "+nonce(spec))
	spec.Expect(rootsOf(w.projects())).To(ConsistOf("greet", "hello"))
	first := w.build(of(compile)).succeeded()
	spec.Expect(first.needsOf(compile)).To(ContainElement(deps))
	spec.Expect(first.needsOf(deps)).To(ContainElement(crateOf("itoa@1.0.18")))
	spec.Expect(first.cameFrom(deps)).To(Equal("executed"))
	const format = "//greet:cargo.format"
	spec.Expect(w.build(of(format)).succeeded().actions()).To(Equal([]string{format}))
	w.write("greet/src/lib.rs", strings.Replace(w.file("greet/src/lib.rs"), "hello, caller", "greet, caller", 1))
	edited := w.build(of(compile)).succeeded()
	spec.Expect(edited.cameFrom(deps)).To(Equal("grid_cache"))
	spec.Expect(edited.cameFrom(compile)).To(Equal("executed"))
	direct := w.build(of(deps)).succeeded()
	spec.Expect(direct.cameFrom(deps)).To(Equal("grid_cache"))
	spec.Expect(direct.actions()).NotTo(ContainElement(compile))

	// The lock cannot satisfy this version. Only a consumer needs to
	// resolve it, even when the daemon has already planned that consumer.
	w.write("Cargo.toml", strings.Replace(w.file("Cargo.toml"), `itoa = "1"`, `itoa = "=999.0.0"`, 1))
	for _, project := range w.projects() {
		spec.Expect(project.GetFailure()).To(BeEmpty())
	}
	formatOnly := func(r *buildv1.CreateBuildRequest) { r.Operation = buildv1.BuildOperation_BUILD_OPERATION_FORMAT }
	spec.Expect(w.build(of("greet/"), formatOnly).succeeded().actions()).To(Equal([]string{format}))
	refused := w.build(of(compile))
	spec.Expect(refused.outcome()).To(Equal("BUILD_FAILURE"))
	spec.Expect(refused.diagnostics()).To(ContainSubstring("itoa"))
	spec.Expect(refused.actions()).NotTo(ContainElement(deps))
}

// A Cargo workspace is many packages sharing one lock. Each package is a
// project of its own, requiring the packages it depends on by path; the
// workspace's root is no project. cargo runs in the package's directory
// and walks up to the workspace root, as the repository holds it, every
// member and the lock as they are: cargo resolves the workspace whole,
// whichever package it builds, so each action is given the whole
// repository and kept by what cargo was seen to read of it.
//
// Crates come from the lock alone. cargo cannot fetch one crate by
// itself, so each crate of crates.io a package depends on is a shared
// fetch of its own that runs no tool: the daemon asks the grid's asset
// service for the crate's archive by its URL and the lock's sha256, the
// service fetches it once from its origin, checks the sha256 before it
// keeps anything, and keeps it by URL and checksum for every repository
// and daemon of the grid; the fetch unpacks it into cargo's home with no
// network, beside the checksum file cargo's directory source reads. The
// actions that build read the crates from there, offline, and cargo
// checks each against the lock again. A change to one crate of the lock
// fetches that crate again and no other, a change to the source fetches
// nothing, every package waits for every crate the lock holds, which
// cargo reads to resolve the workspace, two packages that lock a crate
// alike share its fetch, and two repositories that do share its
// download. A crate that is not what the lock says is not kept, and
// nothing is built with it. A lock with a crate from a git repository or
// another registry is fetched whole by cargo, each package under the
// workspace and lock narrowed to it, as before.
// Cargo packages / A Cargo workspace's packages are projects, each requiring the packages it depends on by path.
func TestACargoWorkspaceSPackagesAreProjectsEachRequiringThePackagesItDependsOnByPath(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.cargoWorkspace()
	spec.Expect(rootsOf(workspace.projects())).To(ConsistOf("greet", "hello"))
	spec.Expect(workspace.requires("/hello")).To(Equal(helloRequiresGreet))
	spec.Expect(workspace.requires("/greet")).To(BeEmpty())
}

// Cargo packages / A single Cargo package at a repository's root is one project.
func TestASingleCargoPackageAtARepositorySRootIsOneProject(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.soloCargo("")
	workspace.write("src/main.rs", "fn main() {}\n")
	spec.Expect(rootsOf(workspace.projects())).To(ConsistOf(""))
}

// Cargo packages / A package is built from its lock, with what it requires beside it.
func TestAPackageIsBuiltFromItsLockWithWhatItRequiresBesideIt(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.cargoWorkspace()
	built := workspace.build()
	spec.Expect(built.outcome()).To(Equal("SUCCESS"), built.diagnostics())
	// compile, lint and format of each package, and a fetch of each of
	// the two crates: a build runs no test.
	spec.Expect(built.passed()).To(Equal(8))
}

// Cargo packages / Each crate the lock holds is fetched by an action of its own, which belongs to no package and reaches nothing.
func TestEachCrateTheLockHoldsIsFetchedByAnActionOfItsOwnWhichBelongsToNoPackageAndReachesNothing(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	cfgIf := crateOf("cfg-if@1.0.0")
	itoa := crateOf("itoa@1.0.18")

	built := spec.cargoWorkspace().build()
	spec.Expect(built.outcome()).To(Equal("SUCCESS"), built.diagnostics())
	spec.Expect(spec.crates(built)).To(ConsistOf(cfgIf, itoa))
	for _, fetch := range spec.crates(built) {
		spec.Expect(built.ownerOf(fetch)).To(BeEmpty(), fetch)
		spec.Expect(built.needsOf(fetch)).To(BeEmpty(), fetch)
		spec.Expect(built.printed(fetch)).NotTo(ContainSubstring("http"), fetch)
	}
	spec.Expect(built.needsOf("//hello:cargo.compile")).To(ConsistOf(cfgIf, itoa))
	// greet depends on itoa alone, and cargo reads cfg-if too, to resolve
	// the workspace whole.
	spec.Expect(built.needsOf("//greet:cargo.compile")).To(ConsistOf(cfgIf, itoa))
	spec.Expect(built.needsOf("//hello:cargo.format")).To(BeEmpty())
}

// Cargo packages / A crate two packages lock alike is fetched once, for both.
func TestACrateTwoPackagesLockAlikeIsFetchedOnceForBoth(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	itoa := crateOf("itoa@1.0.18")

	built := spec.cargoWorkspace().build()
	spec.Expect(spec.labelled(built, itoa)).To(Equal(1))
	spec.Expect(built.needsOf("//hello:cargo.compile")).To(ContainElement(itoa))
	spec.Expect(built.needsOf("//greet:cargo.compile")).To(ContainElement(itoa))
}

// Cargo packages / A change to the source fetches nothing again.
func TestAChangeToTheSourceFetchesNothingAgain(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.cargoWorkspace()
	before := workspace.build()
	workspace.write("hello/src/main.rs", "fn main() {\n    println!(\"{}!\", greet::greeting(2));\n}")
	after := workspace.build()
	spec.Expect(after.outcome()).To(Equal("SUCCESS"), after.diagnostics())
	for _, fetch := range spec.crates(before) {
		spec.Expect(after.action(fetch)).To(Equal(before.action(fetch)), fetch)
		spec.Expect(after.cameFrom(fetch)).To(Equal("grid_cache"), fetch)
	}
}

// Cargo packages / A crate that is not what the lock says is not kept, and nothing is built with it, no package of the workspace since cargo reads every crate of the lock; the other crates are as they were.
func TestACrateThatIsNotWhatTheLockSaysIsNotKeptAndNothingIsBuiltWithItTheOtherCratesAreAsTheyWere(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	cfgIf := crateOf("cfg-if@1.0.0")
	itoa := crateOf("itoa@1.0.18")

	workspace := spec.cargoWorkspace()
	before := workspace.build()
	workspace.write("Cargo.lock", strings.Replace(workspace.file("Cargo.lock"), "baf1de4339761588bc0619e3cbc0120ee582ebb74b53b4efbf79117bd2da40fd", "baf1de4339761588bc0619e3cbc0120ee582ebb74b53b4efbf79117bd2da40f0", 1))
	after := workspace.build()
	spec.Expect(after.outcome()).NotTo(Equal("SUCCESS"))
	spec.Expect(after.outcomeOf(cfgIf)).To(Equal("errored"))
	spec.Expect(after.result(cfgIf).GetMessage()).To(ContainSubstring("checksum"))
	spec.Expect(after.outcomeOf("//hello:cargo.compile")).To(Equal("skipped"))
	spec.Expect(after.outcomeOf("//greet:cargo.compile")).To(Equal("skipped"))
	// itoa, which did not change, is as it was.
	spec.Expect(after.action(itoa)).To(Equal(before.action(itoa)))
	spec.Expect(after.cameFrom(itoa)).To(Equal("grid_cache"))
}

// Cargo packages / A crate two repositories lock alike is downloaded once, for both.
func TestACrateTwoRepositoriesLockAlikeIsDownloadedOnceForBoth(t *testing.T) {
	spec := newScenario(t)

	// The crates are this spec's own origin's, which counts how often
	// each is asked of it, and the daemons are told to fetch them there.
	// Two repositories, each with a daemon of its own, lock the same two
	// crates: the second asks for neither, whatever the first had to,
	// since the grid's asset service kept what it fetched.
	origin := testorigin.Crates(spec.TB)
	spec.rewrites = origin.Rewrites()
	first := spec.cargoWorkspace()
	spec.Expect(first.build().outcome()).To(Equal("SUCCESS"))
	itoaAsked, cfgIfAsked := origin.Asked("itoa", "1.0.18"), origin.Asked("cfg-if", "1.0.0")
	second := spec.cargoWorkspace()
	spec.Expect(second.build().outcome()).To(Equal("SUCCESS"))
	spec.Expect(origin.Asked("itoa", "1.0.18")).To(Equal(itoaAsked))
	spec.Expect(origin.Asked("cfg-if", "1.0.0")).To(Equal(cfgIfAsked))
	// The control: a crate that is not what its lock says is asked of
	// the origin each time, since the service keeps nothing of it.
	third := spec.cargoWorkspace()
	third.write("Cargo.lock", strings.Replace(third.file("Cargo.lock"), "baf1de4339761588bc0619e3cbc0120ee582ebb74b53b4efbf79117bd2da40fd", "baf1de4339761588bc0619e3cbc0120ee582ebb74b53b4efbf79117bd2da40f1", 1))
	spec.Expect(third.build().outcome()).NotTo(Equal("SUCCESS"))
	spec.Expect(origin.Asked("cfg-if", "1.0.0")).To(Equal(cfgIfAsked + 1))
	spec.Expect(origin.Asked("itoa", "1.0.18")).To(Equal(itoaAsked))
}

// Cargo packages / What clippy finds is reported with its file and line, and fails the lint.
func TestWhatClippyFindsIsReportedWithItsFileAndLineAndFailsTheLint(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.cargoWorkspace()
	workspace.write("hello/src/main.rs", "fn main() {\n    let x = 1;\n    println!(\"{}\", greet::greeting(1));\n}\n")
	built := workspace.build(of("//hello:cargo.lint"))
	spec.Expect(built.outcomeOf("//hello:cargo.lint")).To(Equal("failed"))
	found := built.diagnosticsOf("//hello:cargo.lint")
	spec.Expect(found).NotTo(BeEmpty())
	spec.Expect(found[0].GetRuleId()).To(Equal("cargo/clippy"))
	spec.Expect(found[0].GetSourceLocation().GetPath()).To(Equal("hello/src/main.rs"))
	spec.Expect(found[0].GetSourceLocation().GetLine()).To(BeEquivalentTo(2))
}

// Cargo packages / A package rustfmt would change fails its format check, names the file, and is left as it was.
func TestAPackageRustfmtWouldChangeFailsItsFormatCheckNamesTheFileAndIsLeftAsItWas(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.cargoWorkspace()
	const unformatted = "fn main() {\nprintln!(\"{}\",   greet::greeting(1));\n}\n"
	workspace.write("hello/src/main.rs", unformatted)
	built := workspace.build(of("//hello:cargo.format"))
	spec.Expect(built.outcomeOf("//hello:cargo.format")).To(Equal("failed"))
	found := built.diagnosticsOf("//hello:cargo.format")
	spec.Expect(found).To(HaveLen(1))
	spec.Expect(found[0].GetRuleId()).To(Equal("cargo/format"))
	spec.Expect(found[0].GetSourceLocation().GetPath()).To(Equal("hello/src/main.rs"))
	spec.Expect(workspace.file("hello/src/main.rs")).To(Equal(unformatted[:len(unformatted)-1]))
}

// Cargo packages / A library built as a dynamic library is also built for wasm32-wasip1 where the repository says so, and pins its standard library.
func TestALibraryBuiltAsADynamicLibraryIsAlsoBuiltForWasm32Wasip1WhereTheRepositorySaysSo(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.wasmCargo("")
	built := workspace.build(of("//module:cargo.package/wasm32-wasip1"))
	spec.Expect(built.outcome()).To(Equal("SUCCESS"), built.diagnostics())
	spec.Expect(built.outcomeOf("//module:cargo.package/wasm32-wasip1")).To(Equal("passed"))
}

// crateOf is the label of the shared fetch of a crate: name@version.
func crateOf(c string) string { return "//:cargo.fetch/" + c }

// crates are the build's fetches of crates.
func (spec *scenario) crates(b *Build) []string {
	spec.Helper()
	var out []string
	for _, label := range b.actions() {
		if strings.Contains(label, ":cargo.fetch/") {
			out = append(out, label)
		}
	}
	return out
}

// Cargo packages / A standalone package's own configuration of cargo is
// read by its compile: rustflags that deny warnings, written into its
// .cargo/config.toml, fail a compile that warns, and taken out again it
// compiles as it did. The control: built again with nothing changed, the
// compile is not run again.
func TestAStandalonePackagesConfigurationOfCargoIsReadByItsCompile(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.soloCargo("solo/")
	workspace.write("solo/src/main.rs", "fn main() {\n    let unused = 1;\n}")
	const compile = "//solo:cargo.compile"

	built := workspace.build(of(compile))
	spec.Expect(built.outcome()).To(Equal("SUCCESS"), built.diagnostics())
	spec.Expect(workspace.build(of(compile)).cameFrom(compile)).NotTo(Equal("executed"))

	workspace.write("solo/.cargo/config.toml", "[build]\nrustflags = [\"-Dwarnings\"]")
	denied := workspace.build(of(compile))
	spec.Expect(denied.outcome()).To(Equal("BUILD_FAILURE"), denied.diagnostics())
	spec.Expect(denied.printed(compile)).To(ContainSubstring("unused"))

	spec.Expect(os.RemoveAll(filepath.Join(workspace.directory, "solo", ".cargo"))).To(Succeed())
	again := workspace.build(of(compile))
	spec.Expect(again.outcome()).To(Equal("SUCCESS"), again.diagnostics())
}

// soloCargo is the Cargo fixture with its workspace taken out and one
// package, solo, standing alone beneath the directory at ("" or one that
// ends in a slash), its source still to be written.
func (spec *scenario) soloCargo(at string) *Workspace {
	spec.Helper()
	workspace := spec.cargoWorkspace()
	for _, gone := range []string{"Cargo.toml", "Cargo.lock", "greet", "hello"} {
		spec.Expect(os.RemoveAll(filepath.Join(workspace.directory, gone))).To(Succeed())
	}
	workspace.write(at+"Cargo.toml", "[package]\nname = \"solo\"\nversion = \"0.1.0\"\nedition = \"2021\"\n")
	workspace.write(at+"Cargo.lock", "# This file is automatically @generated by Cargo.\n# It is not intended for manual editing.\nversion = 4\n\n[[package]]\nname = \"solo\"\nversion = \"0.1.0\"\n")
	return workspace
}

// Cargo packages / Members that turn on different features of a crate they
// share are each built from the workspace's own lock: logging turns on
// memchr's logging, which brings log, and plain does not, so a lock
// narrowed to what plain depends on is one cargo would not write for
// plain alone, and cargo refuses it under --locked. Each is built by
// cargo in the workspace as it is, the package chosen by the directory
// cargo runs in.
func TestMembersThatTurnOnDifferentFeaturesOfACrateTheyShareAreEachBuiltFromTheWorkspacesLock(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.featuredCargo()
	built := workspace.build()
	spec.Expect(built.outcome()).To(Equal("SUCCESS"), built.diagnostics())
	tested := workspace.build(testsOnly())
	spec.Expect(tested.outcome()).To(Equal("SUCCESS"), tested.diagnostics())
	for _, member := range []string{"logging", "plain"} {
		for _, action := range []string{"compile", "lint", "format"} {
			label := "//" + member + ":cargo." + action
			spec.Expect(built.outcomeOf(label)).To(Equal("passed"), label)
		}
		label := "//" + member + ":cargo.test"
		spec.Expect(tested.outcomeOf(label)).To(Equal("passed"), label)
	}
}

// Cargo packages / A workspace manifest change invalidates the member compile.
func TestAWorkspaceManifestChangeInvalidatesTheCargoMemberCompile(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	const compile = "//plain:cargo.compile"
	workspace := spec.featuredCargo()
	workspace.write("logging/notes.md", "Read by no one.\n")
	first := workspace.build(of(compile)).succeeded()
	workspace.write("logging/notes.md", "Read by no one, still.\n")
	first.afterUnreadChange(of(compile))
	spec.Expect(workspace.cameFromAfter(compile, func() {
		workspace.write("logging/Cargo.toml", strings.Replace(workspace.file("logging/Cargo.toml"), "edition = \"2021\"\n", "edition = \"2021\"\ndescription = \"Read by cargo, "+nonce(spec)+".\"\n", 1))
	})).To(Equal("executed"))
}

// Cargo packages / A file outside the package that its build reads is
// what its compile is built from: greet includes ../../shared/notice.txt,
// and a change to it builds greet again after a cache hit.
func TestAFileOutsideThePackageThatItsBuildReadsIsWhatItsCompileIsBuiltFrom(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	collector := spec.observeBuilds()

	const compile = "//greet:cargo.compile"
	workspace := spec.cargoWorkspace()
	workspace.write("greet/src/lib.rs", workspace.file("greet/src/lib.rs")+"\npub const NOTICE: &str = include_str!(\"../../shared/notice.txt\");")
	workspace.write("shared/notice.txt", "Read by greet, "+nonce(spec)+".")
	workspace.write("shared/unread.txt", "Read by no one.")
	first := workspace.build(of(compile)).succeeded()
	span := spec.actionSpans(collector, first)[compile]
	spec.Expect(spec.requiredSpanInt(span, "frontseat.action.compiler_inputs")).To(BeNumerically(">=", 2))
	workspace.write("shared/unread.txt", "Read by no one, still.")
	first.afterUnreadChange(of(compile))
	spec.Expect(workspace.cameFromAfter(compile, func() {
		workspace.write("shared/notice.txt", "Read by greet, changed, "+nonce(spec)+".")
	})).To(Equal("executed"))
}

// Cargo packages / What cargo built before, in the source, is not what a
// package's test is built from: the checkout holds, in the workspace's
// target directory and in the package's, what cargo built of greet's
// test when the test failed, and the test, mended, passes. The control:
// built with what failed unchanged, it fails as its source says.
func TestWhatCargoBuiltBeforeInTheSourceIsNotWhatAPackageIsBuiltFrom(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	const test = "//greet:cargo.test"
	workspace := spec.builtBefore()
	failed := workspace.build(of(test), testsOnly())
	spec.Expect(failed.outcomeOf(test)).To(Equal("failed"), failed.diagnostics())

	workspace.write("greet/src/lib.rs", strings.Replace(workspace.file("greet/src/lib.rs"), "marker-one", "marker-two", 1))
	mended := workspace.build(of(test), testsOnly())
	spec.Expect(mended.outcome()).To(Equal("SUCCESS"), mended.diagnostics())
	spec.Expect(mended.outcomeOf(test)).To(Equal("passed"))
}

// Cargo packages / What cargo built before, in the source, is not what a
// wasm module is built from: the checkout holds, in the workspace's
// target directory and in the module's, the module cargo built when it
// was marked otherwise, and the module built is marked as its source
// is. The control: built with its source as it was, it is marked so.
func TestWhatCargoBuiltBeforeInTheSourceIsNotTheModuleAPackageShips(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	const module = "//module:cargo.package/wasm32-wasip1"
	workspace := spec.builtBefore()
	spec.Expect(workspace.marked(module)).To(Equal("marker-one"))

	workspace.write("module/src/lib.rs", strings.Replace(workspace.file("module/src/lib.rs"), "marker-one", "marker-two", 1))
	spec.Expect(workspace.marked(module)).To(Equal("marker-two"))
}

// builtBefore is the Cargo fixture with a wasm module, my-module, beside
// greet, each marked "marker-one", greet's test asking for "marker-two",
// and what cargo built of them, on the grid as a package's actions
// build, held in the checkout where cargo keeps what it builds: the
// workspace's target directory, and each package's own, under any name.
func (spec *scenario) builtBefore() *Workspace {
	spec.Helper()
	workspace := spec.wasmCargo("  backstage: {}\n")
	workspace.write("greet/src/lib.rs", workspace.file("greet/src/lib.rs")+"\npub const MARK: &str = \"marker-one\";\n\n#[test]\nfn marked() {\n    assert_eq!(MARK, \"marker-two\");\n}")
	workspace.write("module/src/lib.rs", workspace.file("module/src/lib.rs")+"\n#[no_mangle]\npub static MARK: [u8; 10] = *b\"marker-one\";")
	const cargo = "CARGO_TARGET_DIR=target CARGO_INCREMENTAL=0 cargo"
	workspace.write("maker/catalog-info.yaml", "apiVersion: backstage.io/v1alpha1\nkind: Component\nmetadata:\n  name: maker\nspec:\n  type: tool\n  lifecycle: production\n  owner: team\n  frontseat:\n    actions:\n      built:\n        command: [sh, -c, 'cd .. && "+cargo+" build --locked --offline --release --target wasm32-wasip1 -p my-module && "+cargo+" test --locked --offline --no-run -p greet && tar -cf maker/built.tar target']\n        tools: [rust, rust-std-wasm32-wasip1]\n        inputs: [\"/Cargo.toml\", \"/Cargo.lock\", \"/greet/**\", \"/hello/**\", \"/module/**\", \""+crateOf("itoa@1.0.18")+"\", \""+crateOf("cfg-if@1.0.0")+"\"]\n        outputs: [built.tar]\n")
	const maker = "//maker:custom.built"
	built := workspace.build(of(maker))
	spec.Expect(built.outcome()).To(Equal("SUCCESS"), built.diagnostics())
	archive := built.left(maker, "built.tar")
	spec.Expect(os.RemoveAll(filepath.Join(workspace.directory, "maker"))).To(Succeed())
	for _, at := range []string{"target", "greet/target", "greet/.frontseat-cargo", "module/target", "module/.frontseat-cargo"} {
		reader := tar.NewReader(bytes.NewReader(archive))
		for {
			header, err := reader.Next()
			if err == io.EOF {
				break
			}
			spec.Expect(err).NotTo(HaveOccurred())
			if header.Typeflag != tar.TypeReg {
				continue
			}
			rel, _ := strings.CutPrefix(header.Name, "target/")
			file := filepath.Join(workspace.directory, filepath.FromSlash(at), filepath.FromSlash(rel))
			spec.Expect(os.MkdirAll(filepath.Dir(file), 0o755)).To(Succeed())
			content, err := io.ReadAll(reader)
			spec.Expect(err).NotTo(HaveOccurred())
			spec.Expect(os.WriteFile(file, content, fs.FileMode(header.Mode)&0o777)).To(Succeed())
		}
	}
	return workspace
}

// wasmCargo is the Cargo fixture with a member, my-module, that is a
// wasm module of greet's, and the option that builds it so, beside the
// plugins named.
func (spec *scenario) wasmCargo(plugins string) *Workspace {
	spec.Helper()
	workspace := spec.cargoWorkspace()
	workspace.write("frontseat.yaml", "plugins:\n  cargo:\n    wasm: true\n"+plugins)
	workspace.write("Cargo.toml", "[workspace]\nresolver = \"2\"\nmembers = [\"greet\", \"hello\", \"module\"]\n\n[workspace.package]\nedition = \"2021\"\nversion = \"0.1.0\"\n\n[workspace.dependencies]\nitoa = \"1\"\n")
	workspace.write("module/Cargo.toml", "[package]\nname = \"my-module\"\nedition.workspace = true\nversion.workspace = true\n\n[lib]\ncrate-type = [\"cdylib\"]\n\n[dependencies]\ngreet = { path = \"../greet\" }\n")
	workspace.write("module/src/lib.rs", "#[no_mangle]\npub extern \"C\" fn greet_len() -> u32 {\n    greet::greeting(1).len() as u32\n}\n")
	workspace.write("Cargo.lock", workspace.file("Cargo.lock")+"\n[[package]]\nname = \"my-module\"\nversion = \"0.1.0\"\ndependencies = [\n \"greet\",\n]\n")
	return workspace
}

// marked builds the wasm module label names and says how what it left
// is marked: the first "marker-" it holds and the word after it.
func (w *Workspace) marked(label string) string {
	w.scenario.Helper()
	built := w.build(of(label))
	w.scenario.Expect(built.outcome()).To(Equal("SUCCESS"), built.diagnostics())
	module := built.left(label, ".wasm")
	at := bytes.Index(module, []byte("marker-"))
	w.scenario.Expect(at).To(BeNumerically(">=", 0), "the module is marked nowhere")
	return string(module[at : at+len("marker-one")])
}

// cameFromAfter makes a change, builds what label names again and says
// where its result came from: run again, or what the grid kept.
func (w *Workspace) cameFromAfter(label string, change func()) string {
	w.scenario.Helper()
	change()
	built := w.build(of(label))
	w.scenario.Expect(built.outcome()).To(Equal("SUCCESS"), built.diagnostics())
	return built.cameFrom(label)
}

// featuredCargo is the Cargo fixture with its workspace replaced by one
// of two members that share memchr: logging turns on its feature
// logging, which depends on log, and plain takes its defaults. The lock
// is cargo's own for the two.
func (spec *scenario) featuredCargo() *Workspace {
	spec.Helper()
	workspace := spec.cargoWorkspace()
	for _, gone := range []string{"greet", "hello"} {
		spec.Expect(os.RemoveAll(filepath.Join(workspace.directory, gone))).To(Succeed())
	}
	const found = "pub fn found() -> Option<usize> {\n    memchr::memchr(b'x', b\"axb\")\n}"
	workspace.write("Cargo.toml", "[workspace]\nresolver = \"2\"\nmembers = [\"logging\", \"plain\"]\n")
	workspace.write("logging/Cargo.toml", "[package]\nname = \"logging\"\nversion = \"0.1.0\"\nedition = \"2021\"\n\n[dependencies]\nmemchr = { version = \"2\", features = [\"logging\"] }\n")
	workspace.write("logging/src/lib.rs", found)
	workspace.write("plain/Cargo.toml", "[package]\nname = \"plain\"\nversion = \"0.1.0\"\nedition = \"2021\"\n\n[dependencies]\nmemchr = \"2\"\n")
	workspace.write("plain/src/lib.rs", found)
	workspace.write("Cargo.lock", "# This file is automatically @generated by Cargo.\n# It is not intended for manual editing.\nversion = 4\n\n[[package]]\nname = \"log\"\nversion = \"0.4.35\"\nsource = \"registry+https://github.com/rust-lang/crates.io-index\"\nchecksum = \"5d15f86d12da44cd8d4ec3c73984537eb7f4cadcb9776a575a0a8a05ca11005c\"\n\n[[package]]\nname = \"logging\"\nversion = \"0.1.0\"\ndependencies = [\n \"memchr\",\n]\n\n[[package]]\nname = \"memchr\"\nversion = \"2.8.3\"\nsource = \"registry+https://github.com/rust-lang/crates.io-index\"\nchecksum = \"cf8baf1c55e62ffcace7a9f06f4bd9cd3f0c4beb022d3b367256b91b87513d98\"\ndependencies = [\n \"log\",\n]\n\n[[package]]\nname = \"plain\"\nversion = \"0.1.0\"\ndependencies = [\n \"memchr\",\n]\n")
	return workspace
}

// Cargo packages / A package a member depends on by path, beneath the
// workspace's root, is a member as cargo has it, though the workspace's
// members do not name it: cargo, asked by the package's evaluation
// (`cargo metadata`), says so, and it is built in the workspace from its
// lock, as hello requires it. The control: the fixture, whose members
// name both, is built alike.
func TestAPackageAMemberDependsOnByPathIsAMemberAsCargoHasIt(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	for _, members := range []string{`["hello"]`, `["greet", "hello"]`} {
		workspace := spec.cargoWorkspace()
		workspace.write("Cargo.toml", "[workspace]\nresolver = \"2\"\nmembers = "+members+"\n\n[workspace.package]\nedition = \"2021\"\nversion = \"0.1.0\"\n\n[workspace.dependencies]\nitoa = \"1\"\n")
		spec.Expect(rootsOf(workspace.projects())).To(ConsistOf("greet", "hello"), members)
		spec.Expect(workspace.requires("/hello")).To(Equal(helloRequiresGreet), members)
		built := workspace.build()
		spec.Expect(built.outcome()).To(Equal("SUCCESS"), built.diagnostics())
	}
}

// Cargo packages / A package a member depends on by path that the
// workspace excludes is read by cargo before the member is planned to
// require it: cargo says what the workspace's members are without it
// (`--no-deps`), so a further evaluation asks cargo of it, and the member
// is built with it beside it. The control: greet a member, read by the
// member's own evaluation.
func TestAPackageAMemberDependsOnByPathThatTheWorkspaceExcludesIsRequiredAsCargoReadsIt(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	for _, table := range []string{"members = [\"hello\"]\nexclude = [\"greet\"]", "members = [\"greet\", \"hello\"]"} {
		workspace := spec.cargoWorkspace()
		workspace.write("Cargo.toml", "[workspace]\nresolver = \"2\"\n"+table+"\n\n[workspace.package]\nedition = \"2021\"\nversion = \"0.1.0\"\n\n[workspace.dependencies]\nitoa = \"1\"\n")
		if strings.Contains(table, "exclude") {
			// Excluded, greet is a package of its own, with a lock of its own.
			workspace.write("greet/Cargo.toml", "[package]\nname = \"greet\"\nversion = \"0.1.0\"\nedition = \"2021\"\n\n[dependencies]\nitoa = \"1\"\n")
			workspace.write("greet/Cargo.lock", "version = 4\n\n[[package]]\nname = \"greet\"\nversion = \"0.1.0\"\ndependencies = [\n \"itoa\",\n]\n\n[[package]]\nname = \"itoa\"\nversion = \"1.0.18\"\nsource = \"registry+https://github.com/rust-lang/crates.io-index\"\nchecksum = \"8f42a60cbdf9a97f5d2305f08a87dc4e09308d1276d28c869c684d7777685682\"\n")
		}
		spec.Expect(workspace.requires("/hello")).To(HaveLen(1), table)
		built := workspace.build(of("//hello:cargo.compile"))
		spec.Expect(built.outcome()).To(Equal("SUCCESS"), table+"\n"+built.diagnostics())
	}
}

// Cargo packages / A package of no workspace that depends on another by
// path is planned from what cargo reads: with no [workspace], cargo reads
// nothing of the package depended on to say what the first is, so a
// further evaluation asks cargo of it, and hello is built with greet
// beside it, each from its own lock.
func TestAPackageOfNoWorkspaceDependedOnByPathIsRequiredAsCargoReadsIt(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.cargoWorkspace()
	workspace.remove("Cargo.toml").remove("Cargo.lock")
	workspace.write("hello/Cargo.toml", "[package]\nname = \"hello\"\nversion = \"0.1.0\"\nedition = \"2021\"\n\n[dependencies]\ngreet = { path = \"../greet\" }")
	workspace.write("hello/Cargo.lock", "version = 4\n\n[[package]]\nname = \"greet\"\nversion = \"0.1.0\"\n\n[[package]]\nname = \"hello\"\nversion = \"0.1.0\"\ndependencies = [\n \"greet\",\n]")
	workspace.write("greet/Cargo.toml", "[package]\nname = \"greet\"\nversion = \"0.1.0\"\nedition = \"2021\"")
	workspace.write("greet/Cargo.lock", "version = 4\n\n[[package]]\nname = \"greet\"\nversion = \"0.1.0\"")
	workspace.write("greet/src/lib.rs", `pub fn greeting(n: u32) -> String { format!("hello, caller {n}") }`)
	spec.Expect(rootsOf(workspace.projects())).To(ConsistOf("greet", "hello"))
	spec.Expect(workspace.requires("/hello")).To(Equal(helloRequiresGreet))
	built := workspace.build(of("//hello:cargo.compile"))
	spec.Expect(built.outcome()).To(Equal("SUCCESS"), built.diagnostics())
}

// helloRequiresGreet is what the fixture's hello requires: greet, by
// path, on the line of its manifest that says so.
var helloRequiresGreet = []Requirement{{
	what:       "cargo:greet",
	saidAt:     "hello/Cargo.toml:7",
	at:         "0.1.0",
	providedBy: "greet",
}}

func TestCargoResolvesAnExcludedDependencyOfAnotherMember(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	w := spec.cargoWorkspace()
	w.write("Cargo.toml", strings.Replace(w.file("Cargo.toml"), "members = [\"greet\", \"hello\"]", "members = [\"hello\", \"other\"]\nexclude = [\"greet\"]", 1))
	w.write("greet/Cargo.toml", "[package]\nname = \"greet\"\nversion = \"0.1.0\"\nedition = \"2021\"\n[dependencies]\nitoa = \"1\"\n")
	w.write("greet/Cargo.lock", w.file("Cargo.lock"))
	w.write("other/Cargo.toml", "[package]\nname = \"other\"\nversion = \"0.1.0\"\nedition = \"2021\"\n")
	w.write("other/src/lib.rs", "")
	w.write("Cargo.lock", w.file("Cargo.lock")+"\n[[package]]\nname = \"other\"\nversion = \"0.1.0\"\n")
	w.build(of("//other:cargo.compile")).succeeded()
}
