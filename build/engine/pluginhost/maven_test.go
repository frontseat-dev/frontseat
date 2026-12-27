package pluginhost_test

import (
	"testing"
	"time"

	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost/conformance"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost/pluginhosttest"
	"github.com/frontseat-dev/frontseat/internal/testing/testbudget"
	"github.com/frontseat-dev/frontseat/internal/testing/testmodule"
	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"
)

func mavenContext() *pluginv1.Context {
	named := func(variable string) *typev1.OptionValue {
		return &typev1.OptionValue{Value: &typev1.OptionValue_StringValue{StringValue: variable}}
	}
	return &pluginv1.Context{Profile: typev1.Profile_PROFILE_DEVELOPMENT, Tools: map[string]string{"java": "21.0.9+10", "maven": "3.9.11"}, Root: "/slot/build/action/root",
		Options: map[string]*typev1.OptionValue{"publish-username": named("MAVEN_USERNAME"), "publish-password": named("MAVEN_PASSWORD"), "publish-mirror": named("MAVEN_MIRROR")}}
}

// mavenExtensions is where every action of the Maven plugin finds
// mojo-io's jars, beneath the home of the root it runs at.
const mavenExtensions = "-Dmaven.ext.class.path=/slot/build/action/root/.frontseat/home/mojo-io/mojo-io-maven-extension.jar:/slot/build/action/root/.frontseat/home/mojo-io/mojo-io-spec.jar"

// mavenFixture is a reactor of one project: the shared fetch of mojo-io,
// the fetch of what the reactor's build reads, by Maven over its POM,
// and the reactor's evaluation, given the whole repository and what both
// fetches left. It has no check, and reads no findings.
func mavenFixture(t *testing.T) conformance.Fixture {
	program, err := testmodule.Read("plugins/maven/src/Fetch.java")
	if err != nil {
		t.Fatal(err)
	}
	context := mavenContext()
	maven := func(arguments ...string) []string {
		return append([]string{"mvn", "-B", "-ntp", "-Dorg.slf4j.simpleLogger.logFile=System.err"}, arguments...)
	}
	return conformance.Fixture{
		Arrange: &pluginv1.ArrangeRequest{Context: context, Root: "app", Actions: []string{"compile"}, Handed: []*pluginv1.Handoff{{Coordinate: &pluginv1.Coordinate{Ecosystem: "maven", Name: "com.example:lib"}, Into: "lib"}}},
		Files:   []*pluginv1.File{}, InvalidArrange: &pluginv1.ArrangeRequest{Context: context, Root: "app", Actions: []string{"invented"}},
		ArrangeErrorCode: "UNSUPPORTED_ARRANGEMENT", ArrangeErrorPath: "app/pom.xml",
		Name: "maven", ABI: 53, Description: &pluginv1.DescribeResponse{Name: "maven", Interests: []string{"**/pom.xml", "**/.classpath", "!**/testdata/**"}, Options: []*pluginv1.OptionDeclaration{
			{Name: "publish-username", Default: &typev1.OptionValue{Value: &typev1.OptionValue_StringValue{StringValue: "MAVEN_USERNAME"}}, EntitySettable: true},
			{Name: "publish-password", Default: &typev1.OptionValue{Value: &typev1.OptionValue_StringValue{StringValue: "MAVEN_PASSWORD"}}, EntitySettable: true},
			{Name: "publish-mirror", Default: &typev1.OptionValue{Value: &typev1.OptionValue_StringValue{StringValue: "MAVEN_MIRROR"}}, EntitySettable: true},
		}},
		Source: fixtureSource(t, "maven", "valid"), Absent: files{}, Malformed: fixtureSource(t, "maven", "malformed"), ErrorCode: "INVALID_MANIFEST",
		Analyze: &pluginv1.AnalyzeRequest{Context: context, Roots: []string{"app"}},
		Projects: []*pluginv1.Project{{Root: "app", Name: "app", Kind: "maven-project", Manifest: "app/pom.xml",
			Actions: []*pluginv1.Action{
				{Name: "fetch/mojo-io@0.8.0", Outputs: []*pluginv1.Output{{Path: "~/mojo-io/"}}, Files: []*pluginv1.File{{Path: "~/mojo-io/Fetch.java", Content: program}}, Kind: &pluginv1.Action_SharedFetch{SharedFetch: &pluginv1.SharedFetch{Downloads: []*pluginv1.Download{{
					Url: "https://github.com/frontseat-dev/frontseat-maven/releases/download/v0.8.0/mojo-io-0.8.0.tar.gz", Sha256: "2d7d8899a423154034ee1d74a9c3ae34d125c790b7031f85f08fbe6737d55551", Into: "~/mojo-io/"}}}}},
				{Name: "fetch/maven", Command: &pluginv1.Command{Arguments: append([]string{"java", "../.frontseat/home/mojo-io/Fetch.java", "../.frontseat/home"}, maven("-f", "pom.xml", "-Dmaven.repo.local=.frontseat-maven/repository",
					"-Dmaven.ext.class.path=../.frontseat/home/mojo-io/mojo-io-maven-extension.jar:../.frontseat/home/mojo-io/mojo-io-spec.jar", "-Djava.io.tmpdir=../.frontseat/home",
					"-Dmojoio.resolve=build", "-Dmojoio.describe=.frontseat-maven/fetched.json", "-Declipse.p2.mirrors=false", "-DforceContextQualifier=qualifier", "-b", "mojoio-describe", "validate")...)},
					Tools: []string{"java", "maven"}, Inputs: append(pluginhosttest.SourceInputs("{pom.xml,build.properties,.classpath,feature.xml,category.xml,*.target,*.product}", ".mvn/**"), pluginhosttest.OutputInput("fetch/mojo-io@0.8.0")),
					Outputs: []*pluginv1.Output{{Path: ".frontseat-maven/repository/"}}, Kind: &pluginv1.Action_Fetch{Fetch: &pluginv1.Fetch{}}},
				{Name: "evaluate", Command: &pluginv1.Command{Environment: map[string]string{"JAVA_TOOL_OPTIONS": `-Djava.io.tmpdir="/slot/build/action/root/.frontseat/home"`}, Arguments: maven("-o", "-f", "/slot/build/action/root/app/pom.xml",
					"-Dmaven.repo.local=/slot/build/action/root/app/.frontseat-maven/repository",
					mavenExtensions, "-Djava.io.tmpdir=/slot/build/action/root/.frontseat/home", "-Declipse.p2.mirrors=false", "-DforceContextQualifier=qualifier", "-Dmojoio.resolve=dependencies", "-Dmojoio.describe=/slot/build/action/root/app/.frontseat-maven.model.json", "-b", "mojoio-describe", "validate")},
					Tools: []string{"java", "maven"}, Inputs: []*pluginv1.Input{{Kind: &pluginv1.Input_Repository{Repository: &pluginv1.WholeRepository{}}}, pluginhosttest.OutputInput("fetch/maven"), pluginhosttest.OutputInput("fetch/mojo-io@0.8.0")},
					Kind: &pluginv1.Action_Evaluate{Evaluate: &pluginv1.Evaluate{Result: &pluginv1.ResultSource{Source: &pluginv1.ResultSource_File{File: ".frontseat-maven.model.json"}}}}},
			},
		}},
		Reads: []conformance.Observation{
			{Import: "read", Argument: "app/pom.xml", Found: true},
		},
	}
}

func BenchmarkMavenAnalyze(b *testing.B) {
	plugin := conformance.Plugin(b, "maven")
	source := fixtureSource(b, "maven", "valid")
	request := &pluginv1.AnalyzeRequest{Roots: []string{"app"}, Context: mavenContext()}
	benchmarkAnalysis(b, plugin, "maven", source, request)
}

// `go test -run '^$' -bench '^BenchmarkMavenAnalyze$' -benchmem -count=3
// ./pluginhost` (in build/engine) measured 169–211 us and 613
// allocations on 2026-12-01: a POM read whole as XML, the POMs above it
// looked for, a .mvn above it listed, and three actions held by the
// host. The .NET plugin's, beside it, measured 141–146 us and 717.
func TestBudgetOfMavenAnalysis(t *testing.T) {
	testbudget.Hold(t, testbudget.Budget{Time: 1500 * time.Microsecond, Allocs: 640}, BenchmarkMavenAnalyze)
}
