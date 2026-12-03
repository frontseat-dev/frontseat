package build_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	. "github.com/onsi/gomega"

	"github.com/frontseat-dev/frontseat/testsupport/testorigin"
)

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
	spec.Expect(workspace.requires("/hello")).To(Equal([]Requirement{{
		what:       "cargo:greet",
		saidAt:     "hello/Cargo.toml:7",
		at:         "0.1.0",
		providedBy: "greet",
	}}))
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
	// compile, test, lint and format of each package, and a fetch of
	// each of the two crates.
	spec.Expect(built.passed()).To(Equal(10))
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

	workspace := spec.cargoWorkspace()
	workspace.write("frontseat.yaml", "plugins:\n  cargo:\n    wasm: true\n")
	workspace.write("Cargo.toml", "[workspace]\nresolver = \"2\"\nmembers = [\"greet\", \"hello\", \"module\"]\n\n[workspace.package]\nedition = \"2021\"\nversion = \"0.1.0\"\n\n[workspace.dependencies]\nitoa = \"1\"\n")
	workspace.write("module/Cargo.toml", "[package]\nname = \"my-module\"\nedition.workspace = true\nversion.workspace = true\n\n[lib]\ncrate-type = [\"cdylib\"]\n\n[dependencies]\ngreet = { path = \"../greet\" }\n")
	workspace.write("module/src/lib.rs", "#[no_mangle]\npub extern \"C\" fn greet_len() -> u32 {\n    greet::greeting(1).len() as u32\n}\n")
	workspace.write("Cargo.lock", workspace.file("Cargo.lock")+"\n[[package]]\nname = \"my-module\"\nversion = \"0.1.0\"\ndependencies = [\n \"greet\",\n]\n")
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
	for _, member := range []string{"logging", "plain"} {
		for _, action := range []string{"compile", "test", "lint", "format"} {
			label := "//" + member + ":cargo." + action
			spec.Expect(built.outcomeOf(label)).To(Equal("passed"), label)
		}
	}
}

// Cargo packages / A member's actions are kept by what cargo read of the
// workspace: a file of another member that cargo never reads, changed,
// builds the member from what was kept, and the other member's manifest,
// which cargo reads of every member to resolve the workspace, changed,
// builds it again.
func TestAMembersCompileIsBuiltAgainForWhatCargoReadOfTheWorkspaceAndNothingElse(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	const compile = "//plain:cargo.compile"
	workspace := spec.featuredCargo()
	workspace.cameFromAfter(compile, func() { workspace.write("logging/notes.md", "Read by no one.\n") })

	spec.Expect(workspace.cameFromAfter(compile, func() {
		workspace.write("logging/notes.md", "Read by no one, still.\n")
	})).To(Equal("grid_cache"))
	spec.Expect(workspace.cameFromAfter(compile, func() {
		workspace.write("logging/Cargo.toml", strings.Replace(workspace.file("logging/Cargo.toml"), "edition = \"2021\"\n", "edition = \"2021\"\ndescription = \"Read by cargo, "+nonce(spec)+".\"\n", 1))
	})).To(Equal("executed"))
}

// Cargo packages / A file outside the package that its build reads is
// what its compile is built from: greet includes ../../shared/notice.txt,
// and a change to it builds greet again, where a change to a file beside
// it that nothing reads builds it from what was kept.
func TestAFileOutsideThePackageThatItsBuildReadsIsWhatItsCompileIsBuiltFrom(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	const compile = "//greet:cargo.compile"
	workspace := spec.cargoWorkspace()
	workspace.cameFromAfter(compile, func() {
		workspace.write("greet/src/lib.rs", workspace.file("greet/src/lib.rs")+"\npub const NOTICE: &str = include_str!(\"../../shared/notice.txt\");")
		workspace.write("shared/notice.txt", "Read by greet, "+nonce(spec)+".")
		workspace.write("shared/unread.txt", "Read by no one.")
	})

	spec.Expect(workspace.cameFromAfter(compile, func() {
		workspace.write("shared/unread.txt", "Read by no one, still.")
	})).To(Equal("grid_cache"))
	spec.Expect(workspace.cameFromAfter(compile, func() {
		workspace.write("shared/notice.txt", "Read by greet, changed, "+nonce(spec)+".")
	})).To(Equal("executed"))
}

// Cargo packages / What cargo built before, in the source, is not what a
// package is built from: the checkout holds the package's own target
// directory, here a file where cargo would keep what it builds, and the
// workspace's, and the package's actions build, test and check it as
// they would without them. The control: what those hold changed, the
// compile is what was kept, since cargo read none of it.
func TestWhatCargoBuiltBeforeInTheSourceIsNotWhatAPackageIsBuiltFrom(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.cargoWorkspace()
	workspace.write("greet/target", "where cargo would keep what it builds, "+nonce(spec))
	workspace.write("target/debug/.fingerprint/greet/stale", "what cargo built before, "+nonce(spec))
	built := workspace.build(of("./greet"))
	spec.Expect(built.outcome()).To(Equal("SUCCESS"), built.diagnostics())
	for _, action := range []string{"compile", "test", "lint", "format"} {
		label := "//greet:cargo." + action
		spec.Expect(built.outcomeOf(label)).To(Equal("passed"), label)
	}

	spec.Expect(workspace.cameFromAfter("//greet:cargo.compile", func() {
		workspace.write("greet/target", "changed, and read by no one")
		workspace.write("target/debug/.fingerprint/greet/stale", "changed, and read by no one")
	})).To(Equal("grid_cache"))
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
