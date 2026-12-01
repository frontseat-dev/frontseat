package build_test

import (
	"strings"
	"testing"

	. "github.com/onsi/gomega"
)

// A directory that holds a C# project file is a .NET project, planned
// from what MSBuild says of it on the grid: the restore graph of the
// projects it references, then the project restored offline from the
// packages its locks pin. Its compile and test run on the grid,
// observed, given the whole repository, so that whatever MSBuild reads,
// an import a condition guards and a wildcard that leads above the
// project among it, is what keeps them.

const (
	dotnetTest    = "//tests/Lib.Tests:dotnet.test"
	dotnetCompile = "//tests/Lib.Tests:dotnet.compile"
)

// .NET projects / A test project of MSTest.Sdk on Microsoft.Testing.Platform tests the library it references on the grid.
func TestATestProjectOfMSTestSdkTestsTheLibraryItReferencesOnTheGrid(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	workspace := spec.dotnetWorkspace()

	tested := workspace.build(testsOnly()).succeeded()
	spec.Expect(tested.outcomeOf(dotnetTest)).To(Equal("passed"), tested.diagnostics())
	spec.Expect(tested.printed(dotnetTest)).To(ContainSubstring("succeeded: 1"))
	// The test project requires the library it references, as MSBuild
	// resolved it, and the packages its lock pins.
	spec.Expect(workspace.requires("/tests/Lib.Tests")).To(ContainElement(Requirement{
		what:       "msbuild:src/Lib/Lib.csproj",
		saidAt:     "tests/Lib.Tests/Lib.Tests.csproj:2",
		providedBy: "src/Lib",
	}))

	// What a compile leaves is the same bytes each time it runs, beneath
	// the one root, with no path mapped: the test's compile run again, as
	// a file of a name no build saw, which only its directory listing
	// shows, was added beside it, leaves what it left before, and the test
	// that reads it is not run again.
	workspace.write("tests/Lib.Tests/notes-"+nonce(spec)+".txt", "a note beside the test project")
	again := workspace.build(testsOnly()).succeeded()
	spec.Expect(again.cameFrom(dotnetCompile)).To(Equal("executed"), again.diagnostics())
	spec.Expect(again.cameFrom(dotnetTest)).NotTo(Equal("executed"), again.diagnostics())
}

// .NET projects / What MSBuild reads, and nothing else, keeps an action: an unrelated file changed runs nothing again, and the library changed runs its tests again.
func TestWhatMSBuildReadsKeepsADotnetActionAndNothingElseDoes(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	workspace := spec.dotnetWorkspace()
	first := workspace.build(testsOnly()).succeeded()
	spec.Expect(first.outcomeOf(dotnetTest)).To(Equal("passed"), first.diagnostics())

	workspace.write("docs/notes.md", "# Notes\n\nChanged, and still read by nothing of the build.\n")
	unrelated := workspace.build(testsOnly()).succeeded()
	spec.Expect(unrelated.ranOnAWorker()).To(BeZero(), unrelated.diagnostics())

	// The control: the library changed, by a word no build saw, its test
	// runs again, and passes.
	workspace.write("src/Lib/Greeting.cs", strings.Replace(workspace.file("src/Lib/Greeting.cs"), "}", "    public static string Word() => \""+nonce(spec)+"\";\n}", 1))
	changed := workspace.build(testsOnly()).succeeded()
	spec.Expect(changed.cameFrom(dotnetTest)).To(Equal("executed"), changed.diagnostics())
	spec.Expect(changed.outcomeOf(dotnetTest)).To(Equal("passed"), changed.diagnostics())
}

// .NET projects / An import a condition guards and a wildcard above the project are read as MSBuild reads them.
func TestAGuardedImportAndAWildcardAboveTheProjectAreReadAsMSBuildReadsThem(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	workspace := spec.dotnetWorkspace()
	// The library's prefix is "hi " only where eng/Extra.props, which
	// Directory.Build.props imports where it is there, defines EXTRA, in
	// shared/Shared.cs, which the library compiles from above its
	// directory: the test passes only where both were read.
	read := workspace.build(testsOnly()).succeeded()
	spec.Expect(read.outcomeOf(dotnetTest)).To(Equal("passed"), read.diagnostics())

	// The control: the guarded import gone, the library compiles the
	// other prefix, and its test fails.
	workspace.remove("eng/Extra.props")
	unguarded := workspace.build(testsOnly())
	spec.Expect(unguarded.outcomeOf(dotnetTest)).To(Equal("failed"), unguarded.diagnostics())

	// The file the wildcard takes changed back to the prefix, the test
	// passes again.
	workspace.write("shared/Shared.cs", strings.Replace(workspace.file("shared/Shared.cs"), "\"no extra \"", "\"hi \"", 1))
	shared := workspace.build(testsOnly()).succeeded()
	spec.Expect(shared.outcomeOf(dotnetTest)).To(Equal("passed"), shared.diagnostics())
}

// .NET projects / A package whose content is not what the lock says fails the restore, and the lock as NuGet wrote it passes.
func TestAPackageWhoseContentIsNotWhatTheLockSaysFailsTheRestore(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	workspace := spec.dotnetWorkspace()
	const lock = "tests/Lib.Tests/packages.lock.json"
	const hash = "JG78yapjF3r3GUj5UWv3m6r4L5hhdusumlhSoO+bkUakMW4kAInn4q3ulnNy1tqNLiwfumFoukdd+NVGbC3A7g=="
	held := workspace.file(lock)
	spec.Expect(held).To(ContainSubstring(hash))

	// The lock is written as NuGet writes it, with no line at its end,
	// beside what write adds: what NuGet holds to is the content.
	workspace.write(lock, strings.Replace(held, hash, "AAAA"+hash[4:], 1))
	refused := workspace.build(testsOnly())
	spec.Expect(refused.outcome()).To(Equal("BUILD_FAILURE"), refused.diagnostics())
	spec.Expect(refused.says()).To(ContainSubstring("NU1403"))

	// The control: the lock as NuGet wrote it.
	workspace.write(lock, held)
	tested := workspace.build(testsOnly()).succeeded()
	spec.Expect(tested.outcomeOf(dotnetTest)).To(Equal("passed"), tested.diagnostics())
}

// .NET projects / A project that names its one framework by TargetFrameworks is built and tested for it.
func TestAProjectThatNamesItsOneFrameworkByTargetFrameworksIsTested(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	workspace := spec.dotnetWorkspace()
	workspace.write("tests/Lib.Tests/Lib.Tests.csproj", `<Project Sdk="MSTest.Sdk/4.5.3">
  <PropertyGroup>
    <TargetFramework></TargetFramework>
    <TargetFrameworks>net10.0</TargetFrameworks>
  </PropertyGroup>
  <ItemGroup><ProjectReference Include="../../src/Lib/Lib.csproj" /></ItemGroup>
</Project>`)
	tested := workspace.build(testsOnly()).succeeded()
	spec.Expect(tested.outcomeOf(dotnetTest)).To(Equal("passed"), tested.diagnostics())
}

// .NET projects / A project of several frameworks is compiled and tested for each, as a piece of each action.
func TestAProjectOfSeveralFrameworksIsCompiledAndTestedForEach(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	// Both the library and its tests build for net8.0 and net10.0; the
	// tests run on the newest runtime there is (RollForward), as the
	// pinned SDK holds .NET 10's alone.
	workspace := spec.dotnetWorkspace("dotnet-frameworks")
	tested := workspace.build(testsOnly()).succeeded()
	for _, framework := range []string{"net8.0", "net10.0"} {
		label := "//tests/Lib.Tests:dotnet.test/" + framework
		spec.Expect(tested.outcomeOf(label)).To(Equal("passed"), tested.diagnostics())
		spec.Expect(tested.printed(label)).To(ContainSubstring("bin/Debug/" + framework + "/Lib.Tests.dll"))
	}
	compiled := workspace.build(of("//src/Lib:dotnet.compile/net8.0", "//src/Lib:dotnet.compile/net10.0")).succeeded()
	spec.Expect(compiled.outcomeOf("//src/Lib:dotnet.compile/net8.0")).To(Equal("passed"), compiled.diagnostics())
	spec.Expect(compiled.outcomeOf("//src/Lib:dotnet.compile/net10.0")).To(Equal("passed"), compiled.diagnostics())
}

// .NET projects / A global.json with comments is read as the SDK reads it, and one with a trailing comma, which the SDK refuses, or that is no JSON is refused by name.
func TestAGlobalJsonWithCommentsIsReadAsTheSDKReadsIt(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	workspace := spec.dotnetWorkspace()
	workspace.write("global.json", `{
  // The SDK this repository builds with.
  "sdk": { "version": "10.0.403" },
  /* Tests run on Microsoft.Testing.Platform. */
  "test": { "runner": "Microsoft.Testing.Platform" }
}`)
	tested := workspace.build(testsOnly()).succeeded()
	spec.Expect(tested.outcomeOf(dotnetTest)).To(Equal("passed"), tested.diagnostics())

	// The controls: a trailing comma, which the SDK refuses, and what is
	// no JSON even so are refused, by name.
	workspace.write("global.json", `{
  // The SDK this repository builds with.
  "sdk": { "version": "10.0.403" },
}`)
	spec.Expect(workspace.build(testsOnly()).says()).To(ContainSubstring("global.json"))
	workspace.write("global.json", `{ "test": , }`)
	spec.Expect(workspace.build(testsOnly()).says()).To(ContainSubstring("global.json"))
}

// .NET projects / An MSBuild SDK that Directory.Build.props imports is fetched before the project is evaluated.
func TestAnMSBuildSDKThatDirectoryBuildPropsImportsIsFetched(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	workspace := spec.dotnetWorkspace()
	props := workspace.file("Directory.Build.props")
	imported := strings.Replace(props, "  <Import Project=\"eng/Extra.props\"", "  <Import Project=\"Sdk.props\" Sdk=\"Microsoft.Build.Artifacts\" Version=\"6.2.1\" />\n  <Import Project=\"eng/Extra.props\"", 1)
	spec.Expect(imported).NotTo(Equal(props))
	workspace.write("Directory.Build.props", imported)
	tested := workspace.build(testsOnly()).succeeded()
	spec.Expect(tested.outcomeOf(dotnetTest)).To(Equal("passed"), tested.diagnostics())

	// The control: an SDK named with no version, which nothing says one
	// of, is no SDK NuGet serves, and MSBuild cannot resolve it.
	workspace.write("Directory.Build.props", strings.Replace(imported, " Version=\"6.2.1\"", "", 1))
	unresolved := workspace.build(testsOnly())
	spec.Expect(unresolved.outcome()).To(Equal("BUILD_FAILURE"), unresolved.diagnostics())
	spec.Expect(unresolved.says()).To(ContainSubstring("Microsoft.Build.Artifacts"))
}

// .NET projects / A project referenced is restored from the feed its own NuGet configuration names, as NuGet restores it.
func TestAReferencedProjectIsRestoredFromItsOwnFeed(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	// The library uses a package only a folder of its own holds, which
	// its nuget.config names and the test project's does not.
	workspace := spec.dotnetWorkspace("dotnet-feed")
	tested := workspace.build(testsOnly()).succeeded()
	spec.Expect(tested.outcomeOf(dotnetTest)).To(Equal("passed"), tested.diagnostics())

	// The control: without the library's own configuration, nothing
	// serves the package, as NuGet would find nothing.
	workspace.remove("src/Lib/nuget.config")
	unserved := workspace.build(testsOnly())
	spec.Expect(unserved.outcome()).To(Equal("BUILD_FAILURE"), unserved.diagnostics())
	spec.Expect(unserved.says()).To(ContainSubstring("Frontseat.Fixture.Tiny"))
}

// .NET projects / A VSTest project's tests run on the grid, and one that discovers none fails, as on Microsoft.Testing.Platform.
func TestAVSTestProjectRunsItsTestsAndOneOfNoTestFails(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	workspace := spec.dotnetFixture("dotnet-vstest")
	const label = "//tests/V.Tests:dotnet.test"
	tested := workspace.build(testsOnly()).succeeded()
	spec.Expect(tested.outcomeOf(label)).To(Equal("passed"), tested.diagnostics())
	spec.Expect(tested.printed(label)).To(ContainSubstring("Passed!"))

	workspace.write("tests/V.Tests/SumTests.cs", "namespace V.Tests;\n\npublic sealed class SumTests\n{\n}")
	none := workspace.build(testsOnly())
	spec.Expect(none.outcomeOf(label)).To(Equal("failed"), none.diagnostics())
	spec.Expect(none.printed(label)).To(ContainSubstring("No test is available"))
}
