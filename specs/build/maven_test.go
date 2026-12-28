package build_test

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"strings"
	"testing"

	. "github.com/onsi/gomega"

	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
	"github.com/frontseat-dev/frontseat/testsupport/testpins"
)

// A directory that holds a pom.xml is a Maven project, planned from what
// Maven says of its reactor on the grid: Maven, run online over the
// reactor's POMs alone, fetches all the reactor's build reads, then
// describes the reactor offline (mojo-io's model), and each module is
// compiled and tested as mojo-io runs a task, observed and given the
// whole repository, so that whatever Maven reads is what keeps it. They
// run one after another: a reactor's fetch is the same action in each, and
// the grid answers the later ones from what the first left.

const (
	mavenFetch      = "//:maven.fetch/maven"
	mavenLibCompile = "//lib:maven.compile"
	mavenLibTest    = "//lib:maven.test"
	mavenAppTest    = "//app:maven.test"
)

// Maven projects / What a reactor's build reads is fetched from Maven Central by Maven itself, using the fetch sandbox’s trusted authorities.
func TestWhatAMavenReactorsBuildReadsIsFetchedFromMavenCentralByMavenItself(t *testing.T) {
	spec := newScenario(t)
	workspace := spec.mavenWorkspace("maven")
	built := workspace.build(of(mavenLibCompile)).succeeded()
	// A JDK trusts its own authorities alone: the fetch is answered by
	// Maven Central through the fetch sandbox's inspected TLS route.
	spec.Expect(built.outcomeOf(mavenFetch)).To(Equal("passed"), built.diagnostics())
	spec.Expect(built.outcomeOf(mavenLibCompile)).To(Equal("passed"), built.diagnostics())
}

// Maven projects / A module is tested on the grid against the module it depends on, and fails where that module makes its test fail.
func TestAMavenModuleIsTestedOnTheGridAgainstTheModuleItDependsOn(t *testing.T) {
	spec := newScenario(t)
	workspace := spec.mavenWorkspace("maven")

	tested := workspace.build(testsOnly()).succeeded()
	spec.Expect(tested.outcomeOf(mavenAppTest)).To(Equal("passed"), tested.diagnostics())
	spec.Expect(tested.outcomeOf(mavenLibTest)).To(Equal("passed"), tested.diagnostics())
	spec.Expect(tested.printed(mavenAppTest)).To(ContainSubstring("Tests run: 1, Failures: 0"))
	// The module requires the one it depends on, as Maven resolved it.
	spec.Expect(workspace.requires("/app")).To(ContainElement(Requirement{
		what:       "maven:com.example.frontseat:lib",
		saidAt:     "app/pom.xml:13",
		providedBy: "lib",
	}))

	// The control: the library changed to greet otherwise, the module
	// that depends on it fails its test, as Maven would fail it.
	workspace.write("lib/src/main/java/com/example/lib/Greeting.java", strings.Replace(workspace.file("lib/src/main/java/com/example/lib/Greeting.java"), "\"Hello, \"", "\"Goodbye, \"", 1))
	failed := workspace.build(testsOnly())
	spec.Expect(failed.outcomeOf(mavenAppTest)).To(Equal("failed"), failed.diagnostics())
}

// Maven projects / What Maven reads, and nothing else, keeps an action: an unrelated file changed runs nothing again, and the library changed runs its dependent's tests again.
func TestWhatMavenReadsKeepsAMavenActionAndNothingElseDoes(t *testing.T) {
	spec := newScenario(t)
	workspace := spec.mavenWorkspace("maven")
	first := workspace.build(testsOnly()).succeeded()
	spec.Expect(first.outcomeOf(mavenAppTest)).To(Equal("passed"), first.diagnostics())

	// A file no tool reads, changed, runs nothing again.
	workspace.write("docs/notes.md", "# Notes\n\nRead by no part of the reactor: "+nonce(spec)+".\n")
	spec.Expect(workspace.build(testsOnly()).succeeded().ranOnAWorker()).To(BeZero())

	// The control: the library changed, by a word no build saw, it is
	// compiled again and the test of the module that depends on it runs
	// again, and passes.
	workspace.write("lib/src/main/java/com/example/lib/Greeting.java", strings.Replace(workspace.file("lib/src/main/java/com/example/lib/Greeting.java"), "    private Greeting() {}", "    private Greeting() {}\n\n    public static String word() {\n        return \""+nonce(spec)+"\";\n    }", 1))
	changed := workspace.build(testsOnly()).succeeded()
	spec.Expect(changed.cameFrom(mavenLibCompile)).To(Equal("executed"), changed.diagnostics())
	spec.Expect(changed.cameFrom(mavenAppTest)).To(Equal("executed"), changed.diagnostics())
	spec.Expect(changed.outcomeOf(mavenAppTest)).To(Equal("passed"), changed.diagnostics())
}

// Maven projects / A version that floats is refused by name when the reactor is fetched.
func TestAVersionThatFloatsIsRefusedByNameWhenTheReactorIsFetched(t *testing.T) {
	spec := newScenario(t)
	workspace := spec.mavenWorkspace("maven")
	// A range resolves to whatever Maven Central holds when it is asked:
	// no fetch can hold it. The control is every other Maven spec, whose
	// versions are exact.
	workspace.write("app/pom.xml", strings.Replace(workspace.file("app/pom.xml"), "  <dependencies>\n", "  <dependencies>\n    <dependency>\n      <groupId>org.apiguardian</groupId>\n      <artifactId>apiguardian-api</artifactId>\n      <version>[1.1,1.2)</version>\n    </dependency>\n", 1))
	// The fetch fails as the reactor is planned, so nothing is built, and
	// the build says what it refused.
	refused := workspace.build(testsOnly())
	spec.Expect(refused.outcome()).NotTo(Equal("SUCCESS"), refused.diagnostics())
	spec.Expect(refused.says()).To(ContainSubstring(mavenFetch))
	spec.Expect(refused.says()).To(ContainSubstring("[mojo-io] REFUSED floating-version: org.apiguardian:apiguardian-api:[1.1,1.2)"))
}

// Maven projects / Tests Maven is configured to skip are not run, and the module's other tests are.
func TestTestsMavenIsConfiguredToSkipAreNotRun(t *testing.T) {
	spec := newScenario(t)
	workspace := spec.mavenWorkspace("maven")
	workspace.write("lib/pom.xml", strings.Replace(workspace.file("lib/pom.xml"), "  <artifactId>lib</artifactId>\n", "  <artifactId>lib</artifactId>\n  <properties>\n    <skipTests>true</skipTests>\n  </properties>\n", 1))
	tested := workspace.build(testsOnly()).succeeded()
	// Whether a test is skipped is Maven's to know as it runs: the module's
	// test runs, and its report says it ran none.
	spec.Expect(tested.outcomeOf(mavenLibTest)).To(Equal("idle"), tested.diagnostics())
	spec.Expect(tested.printed(mavenLibTest)).NotTo(ContainSubstring("Tests run:"), tested.diagnostics())
	// The control: the module that does not skip its tests runs them.
	spec.Expect(tested.outcomeOf(mavenAppTest)).To(Equal("passed"), tested.diagnostics())
}

// mavenPlugins writes a build of the plugins given into a POM, after its
// dependencies, as a project that configures its plugins writes it.
func mavenPlugins(pom string, plugins ...string) string {
	return strings.Replace(pom, "</dependencies>\n", "</dependencies>\n  <build>\n    <plugins>\n"+strings.Join(plugins, "")+"    </plugins>\n  </build>\n", 1)
}

// Maven projects / A reactor whose tests a Surefire of any version runs is tested, the providers it picks fetched as it picks them.
func TestAReactorTestedByASurefireOfAnyVersionIsTested(t *testing.T) {
	spec := newScenario(t)
	workspace := spec.mavenWorkspace("maven")
	// Surefire 3.6.0 runs JUnit 3 by no provider of its own, as earlier
	// versions did: what it runs the tests with is what it says.
	workspace.write("pom.xml", strings.Replace(workspace.file("pom.xml"), "  <dependencyManagement>\n", "  <build>\n    <pluginManagement>\n      <plugins>\n        <plugin>\n          <groupId>org.apache.maven.plugins</groupId>\n          <artifactId>maven-surefire-plugin</artifactId>\n          <version>3.6.0</version>\n        </plugin>\n      </plugins>\n    </pluginManagement>\n  </build>\n  <dependencyManagement>\n", 1))
	tested := workspace.build(testsOnly()).succeeded()
	spec.Expect(tested.outcomeOf(mavenAppTest)).To(Equal("passed"), tested.diagnostics())
	spec.Expect(tested.printed(mavenAppTest)).To(ContainSubstring("Tests run: 1, Failures: 0"))
}

// Maven projects / What Maven verifies after a module's tests is run with them, and fails them where it fails.
func TestWhatMavenVerifiesAfterAModulesTestsIsRunWithThem(t *testing.T) {
	spec := newScenario(t)
	workspace := spec.mavenWorkspace("maven")
	// A check bound to verify: no file named forbidden.txt beside the
	// module's POM.
	workspace.write("lib/pom.xml", mavenPlugins(workspace.file("lib/pom.xml"), "      <plugin>\n        <groupId>org.apache.maven.plugins</groupId>\n        <artifactId>maven-enforcer-plugin</artifactId>\n        <version>3.5.0</version>\n        <executions>\n          <execution>\n            <id>no-forbidden-file</id>\n            <phase>verify</phase>\n            <goals>\n              <goal>enforce</goal>\n            </goals>\n            <configuration>\n              <rules>\n                <requireFilesDontExist>\n                  <files>\n                    <file>${project.basedir}/forbidden.txt</file>\n                  </files>\n                </requireFilesDontExist>\n              </rules>\n            </configuration>\n          </execution>\n        </executions>\n      </plugin>\n"))
	tested := workspace.build(testsOnly()).succeeded()
	spec.Expect(tested.outcomeOf(mavenLibTest)).To(Equal("passed"), tested.diagnostics())

	// The control: the file the check forbids is there, and the module's
	// tests fail as `mvn verify` fails.
	workspace.write("lib/forbidden.txt", "forbidden")
	failed := workspace.build(testsOnly())
	spec.Expect(failed.outcomeOf(mavenLibTest)).To(Equal("failed"), failed.diagnostics())
	spec.Expect(failed.printed(mavenLibTest)).To(ContainSubstring("forbidden.txt"))
}

// Maven projects / A module that depends on another's test-jar is tested against what that module's package made.
func TestAModuleThatDependsOnAnothersTestJarIsTestedAgainstIt(t *testing.T) {
	spec := newScenario(t)
	workspace := spec.mavenWorkspace("maven")
	workspace.write("lib/pom.xml", mavenPlugins(workspace.file("lib/pom.xml"), "      <plugin>\n        <groupId>org.apache.maven.plugins</groupId>\n        <artifactId>maven-jar-plugin</artifactId>\n        <version>3.4.1</version>\n        <executions>\n          <execution>\n            <goals>\n              <goal>test-jar</goal>\n            </goals>\n          </execution>\n        </executions>\n      </plugin>\n"))
	workspace.write("lib/src/test/java/com/example/lib/Greetings.java", "package com.example.lib;\n\npublic final class Greetings {\n    private Greetings() {}\n\n    public static String expected(String name) {\n        return \"Hello, \" + name + \"!\";\n    }\n}")
	workspace.write("app/pom.xml", strings.Replace(workspace.file("app/pom.xml"), "    <dependency>\n      <groupId>org.junit.jupiter</groupId>", "    <dependency>\n      <groupId>com.example.frontseat</groupId>\n      <artifactId>lib</artifactId>\n      <version>${project.version}</version>\n      <type>test-jar</type>\n      <scope>test</scope>\n    </dependency>\n    <dependency>\n      <groupId>org.junit.jupiter</groupId>", 1))
	workspace.write("app/src/test/java/com/example/app/AppTest.java", strings.Replace(workspace.file("app/src/test/java/com/example/app/AppTest.java"), "assertEquals(\"Hello, app!\", App.greeting());", "assertEquals(com.example.lib.Greetings.expected(\"app\"), App.greeting());", 1))
	tested := workspace.build(testsOnly()).succeeded()
	spec.Expect(tested.outcomeOf(mavenAppTest)).To(Equal("passed"), tested.diagnostics())
	spec.Expect(tested.printed(mavenAppTest)).To(ContainSubstring("Tests run: 1, Failures: 0"))

	// The control: the test-jar's helper changed to expect otherwise, the
	// module that depends on it fails its test.
	workspace.write("lib/src/test/java/com/example/lib/Greetings.java", strings.Replace(workspace.file("lib/src/test/java/com/example/lib/Greetings.java"), "\"Hello, \"", "\"Goodbye, \"", 1))
	failed := workspace.build(testsOnly())
	spec.Expect(failed.outcomeOf(mavenAppTest)).To(Equal("failed"), failed.diagnostics())
}

// Maven projects / A parent POM that is no module of the reactor is fetched with the reactor that inherits it.
func TestAParentThatIsNoModuleIsFetchedWithTheReactorThatInheritsIt(t *testing.T) {
	spec := newScenario(t)
	workspace := spec.mavenWorkspace("maven")
	// lib inherits a parent of its own, beside it, which no <module> names.
	workspace.write("build-parent/pom.xml", "<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<project xmlns=\"http://maven.apache.org/POM/4.0.0\">\n  <modelVersion>4.0.0</modelVersion>\n  <parent>\n    <groupId>com.example.frontseat</groupId>\n    <artifactId>parent</artifactId>\n    <version>1.0.0</version>\n  </parent>\n  <artifactId>build-parent</artifactId>\n  <packaging>pom</packaging>\n</project>")
	workspace.write("lib/pom.xml", strings.Replace(workspace.file("lib/pom.xml"), "    <artifactId>parent</artifactId>\n    <version>1.0.0</version>\n", "    <artifactId>build-parent</artifactId>\n    <version>1.0.0</version>\n    <relativePath>../build-parent</relativePath>\n", 1))
	tested := workspace.build(testsOnly()).succeeded()
	spec.Expect(tested.outcomeOf(mavenLibTest)).To(Equal("passed"), tested.diagnostics())
	spec.Expect(tested.outcomeOf(mavenAppTest)).To(Equal("passed"), tested.diagnostics())
}

// Maven projects / A module an aggregator beside it lists is of that aggregator's reactor alone.
func TestAModuleAnAggregatorBesideItListsIsOfThatReactorAlone(t *testing.T) {
	spec := newScenario(t)
	workspace := spec.mavenWorkspace("maven")
	// The root lists an aggregator, which lists the modules beside it.
	workspace.write("pom.xml", strings.Replace(workspace.file("pom.xml"), "    <module>lib</module>\n    <module>app</module>\n", "    <module>aggregate</module>\n", 1))
	workspace.write("aggregate/pom.xml", "<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<project xmlns=\"http://maven.apache.org/POM/4.0.0\">\n  <modelVersion>4.0.0</modelVersion>\n  <groupId>com.example.frontseat</groupId>\n  <artifactId>aggregate</artifactId>\n  <version>1.0.0</version>\n  <packaging>pom</packaging>\n  <modules>\n    <module>../lib</module>\n    <module>../app</module>\n  </modules>\n</project>")
	tested := workspace.build(testsOnly()).succeeded()
	spec.Expect(tested.outcomeOf(mavenAppTest)).To(Equal("passed"), tested.diagnostics())
	// The module is fetched and described by the reactor's root alone.
	spec.Expect(tested.actions()).To(ContainElement(mavenFetch))
	spec.Expect(tested.actions()).NotTo(ContainElement("//lib:maven.fetch/maven"), tested.diagnostics())
}

// Maven projects / Tests Maven is configured to skip are compiled all the same, and a test that does not compile fails the build.
func TestTestsMavenIsConfiguredToSkipAreCompiled(t *testing.T) {
	spec := newScenario(t)
	workspace := spec.mavenWorkspace("maven")
	workspace.write("lib/pom.xml", strings.Replace(workspace.file("lib/pom.xml"), "  <artifactId>lib</artifactId>\n", "  <artifactId>lib</artifactId>\n  <properties>\n    <skipTests>true</skipTests>\n  </properties>\n", 1))
	workspace.write("lib/src/test/java/com/example/lib/GreetingTest.java", strings.Replace(workspace.file("lib/src/test/java/com/example/lib/GreetingTest.java"), "Greeting.of(\"lib\")", "Greeting.unknown(\"lib\")", 1))
	built := workspace.build()
	spec.Expect(built.outcome()).NotTo(Equal("SUCCESS"), built.diagnostics())
	spec.Expect(built.actions()).NotTo(ContainElement(mavenLibTest))

	// The control: with maven.test.skip, Maven compiles no test either, and
	// the build passes.
	workspace.write("lib/pom.xml", strings.Replace(workspace.file("lib/pom.xml"), "<skipTests>true</skipTests>", "<maven.test.skip>true</maven.test.skip>", 1))
	workspace.build().succeeded()
	spec.Expect(workspace.build(testsOnly()).succeeded().outcomeOf(mavenAppTest)).To(Equal("passed"))
}

// Maven reactors / A reactor with no test to run is tested with nothing found, and one test file gives it a test.
func TestAReactorWithNoTestToRunEndsNoTestsFound(t *testing.T) {
	spec := newScenario(t)
	workspace := spec.mavenWorkspace("maven")
	appTest := workspace.file("app/src/test/java/com/example/app/AppTest.java")
	workspace.remove("lib/src/test/java/com/example/lib/GreetingTest.java")
	workspace.remove("app/src/test/java/com/example/app/AppTest.java")
	none := workspace.build(testsOnly())
	for _, module := range []string{mavenAppTest, mavenLibTest} {
		spec.Expect(none.outcomeOf(module)).To(Equal("idle"), none.diagnostics())
	}
	spec.Expect(none.outcome()).To(Equal("NO_TESTS_FOUND"), none.diagnostics())
	spec.Expect(none.run.GetExitCode()).To(Equal(buildv1.ExitCode_EXIT_CODE_NO_TESTS_FOUND))

	// The control: one test file, and the module that holds it is tested.
	workspace.write("app/src/test/java/com/example/app/AppTest.java", appTest)
	tested := workspace.build(testsOnly()).succeeded()
	spec.Expect(tested.outcomeOf(mavenAppTest)).To(Equal("passed"), tested.diagnostics())
	spec.Expect(tested.outcomeOf(mavenLibTest)).To(Equal("idle"), tested.diagnostics())
}

// Maven projects / A module's integration tests, run by Failsafe, fail its test where one fails, and pass it where they pass.
func TestAModulesIntegrationTestsFailItsTestWhereOneFails(t *testing.T) {
	spec := newScenario(t)
	workspace := spec.mavenWorkspace("maven")
	workspace.write("lib/pom.xml", mavenPlugins(workspace.file("lib/pom.xml"), "      <plugin>\n        <groupId>org.apache.maven.plugins</groupId>\n        <artifactId>maven-failsafe-plugin</artifactId>\n        <version>3.5.2</version>\n        <executions>\n          <execution>\n            <goals>\n              <goal>integration-test</goal>\n              <goal>verify</goal>\n            </goals>\n          </execution>\n        </executions>\n      </plugin>\n"))
	const it = "lib/src/test/java/com/example/lib/GreetingIT.java"
	workspace.write(it, "package com.example.lib;\n\nimport static org.junit.jupiter.api.Assertions.assertEquals;\n\nimport org.junit.jupiter.api.Test;\n\nclass GreetingIT {\n    @Test\n    void greetsWhoeverItIsGiven() {\n        assertEquals(\"Goodbye, it!\", Greeting.of(\"it\"));\n    }\n}")
	failed := workspace.build(testsOnly())
	spec.Expect(failed.outcomeOf(mavenLibTest)).To(Equal("failed"), failed.diagnostics())
	spec.Expect(failed.printed(mavenLibTest)).To(ContainSubstring("GreetingIT"))

	// The control: the integration test expects what the module does, and
	// the module's test passes, its integration test run.
	workspace.write(it, strings.Replace(workspace.file(it), "\"Goodbye, it!\"", "\"Hello, it!\"", 1))
	tested := workspace.build(testsOnly()).succeeded()
	spec.Expect(tested.outcomeOf(mavenLibTest)).To(Equal("passed"), tested.diagnostics())
	spec.Expect(tested.printed(mavenLibTest)).To(ContainSubstring("Running com.example.lib.GreetingIT"))
}

// Maven projects / A module that depends on one whose main jar the Shade plugin replaces compiles and is tested against the shaded jar.
func TestAModuleIsBuiltAgainstTheJarTheShadePluginMadeOfAnother(t *testing.T) {
	spec := newScenario(t)
	workspace := spec.mavenWorkspace("maven")
	// lib shades apiguardian into its main jar, relocated: what app reads
	// of it is in the shaded jar alone.
	lib := strings.Replace(workspace.file("lib/pom.xml"), "  <dependencies>\n", "  <dependencies>\n    <dependency>\n      <groupId>org.apiguardian</groupId>\n      <artifactId>apiguardian-api</artifactId>\n      <version>1.1.2</version>\n    </dependency>\n", 1)
	workspace.write("lib/pom.xml", mavenPlugins(lib, "      <plugin>\n        <groupId>org.apache.maven.plugins</groupId>\n        <artifactId>maven-shade-plugin</artifactId>\n        <version>3.6.0</version>\n        <executions>\n          <execution>\n            <phase>package</phase>\n            <goals>\n              <goal>shade</goal>\n            </goals>\n            <configuration>\n              <relocations>\n                <relocation>\n                  <pattern>org.apiguardian</pattern>\n                  <shadedPattern>shaded.org.apiguardian</shadedPattern>\n                </relocation>\n              </relocations>\n            </configuration>\n          </execution>\n        </executions>\n      </plugin>\n"))
	workspace.write("app/pom.xml", strings.Replace(workspace.file("app/pom.xml"), "      <version>${project.version}</version>\n", "      <version>${project.version}</version>\n      <exclusions>\n        <exclusion>\n          <groupId>*</groupId>\n          <artifactId>*</artifactId>\n        </exclusion>\n      </exclusions>\n", 1))
	workspace.write("app/src/main/java/com/example/app/App.java", strings.Replace(workspace.file("app/src/main/java/com/example/app/App.java"), "    public static String greeting() {", "    public static Class<?> shaded() {\n        return shaded.org.apiguardian.api.API.class;\n    }\n\n    public static String greeting() {", 1))
	tested := workspace.build(testsOnly()).succeeded()
	spec.Expect(tested.outcomeOf(mavenAppTest)).To(Equal("passed"), tested.diagnostics())
	spec.Expect(tested.actions()).To(ContainElement("//lib:maven.compile/package"))

	// When shade replaces the JAR at verify, app must compile against
	// that later output to see the relocated class.
	workspace.write("lib/pom.xml", strings.Replace(workspace.file("lib/pom.xml"), "<phase>package</phase>", "<phase>verify</phase>", 1))
	late := workspace.build(testsOnly()).succeeded()
	spec.Expect(late.outcomeOf(mavenAppTest)).To(Equal("passed"), late.diagnostics())
	spec.Expect(late.needsOf("//app:maven.compile")).To(ContainElement("//lib:maven.compile/verify"))
}

// greeterPlugin writes into the workspace a module of the reactor that is
// a Maven plugin, greeter-maven-plugin, whose goal greet writes the words
// given into greeting.txt among a project's classes, and lists it among
// the root's modules. It returns the <plugin> that uses it, marked an
// extension where `extension` says so.
func greeterPlugin(workspace *Workspace, words string, extension bool) string {
	workspace.write("pom.xml", strings.Replace(workspace.file("pom.xml"), "    <module>lib</module>\n", "    <module>greeter-maven-plugin</module>\n    <module>lib</module>\n", 1))
	workspace.write("greeter-maven-plugin/pom.xml", "<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<project xmlns=\"http://maven.apache.org/POM/4.0.0\">\n  <modelVersion>4.0.0</modelVersion>\n  <parent>\n    <groupId>com.example.frontseat</groupId>\n    <artifactId>parent</artifactId>\n    <version>1.0.0</version>\n  </parent>\n  <artifactId>greeter-maven-plugin</artifactId>\n  <packaging>maven-plugin</packaging>\n  <dependencies>\n    <dependency>\n      <groupId>org.apache.maven</groupId>\n      <artifactId>maven-plugin-api</artifactId>\n      <version>3.9.11</version>\n      <scope>provided</scope>\n    </dependency>\n    <dependency>\n      <groupId>org.apache.maven.plugin-tools</groupId>\n      <artifactId>maven-plugin-annotations</artifactId>\n      <version>3.15.1</version>\n      <scope>provided</scope>\n    </dependency>\n  </dependencies>\n  <build>\n    <plugins>\n      <plugin>\n        <groupId>org.apache.maven.plugins</groupId>\n        <artifactId>maven-plugin-plugin</artifactId>\n        <version>3.15.1</version>\n      </plugin>\n    </plugins>\n  </build>\n</project>\n")
	workspace.write("greeter-maven-plugin/src/main/java/com/example/greeter/GreetMojo.java", "package com.example.greeter;\n\nimport java.io.File;\nimport java.io.IOException;\nimport java.nio.charset.StandardCharsets;\nimport java.nio.file.Files;\nimport org.apache.maven.plugin.AbstractMojo;\nimport org.apache.maven.plugin.MojoExecutionException;\nimport org.apache.maven.plugins.annotations.LifecyclePhase;\nimport org.apache.maven.plugins.annotations.Mojo;\nimport org.apache.maven.plugins.annotations.Parameter;\n\n@Mojo(name = \"greet\", defaultPhase = LifecyclePhase.GENERATE_RESOURCES, threadSafe = true)\npublic class GreetMojo extends AbstractMojo {\n    @Parameter(defaultValue = \"${project.build.outputDirectory}\", readonly = true)\n    private File classes;\n\n    @Override\n    public void execute() throws MojoExecutionException {\n        try {\n            Files.createDirectories(classes.toPath());\n            Files.writeString(classes.toPath().resolve(\"greeting.txt\"), \""+words+"\", StandardCharsets.UTF_8);\n        } catch (IOException e) {\n            throw new MojoExecutionException(e.getMessage(), e);\n        }\n    }\n}\n")
	extensions := ""
	if extension {
		extensions = "        <extensions>true</extensions>\n"
	}
	return "      <plugin>\n        <groupId>com.example.frontseat</groupId>\n        <artifactId>greeter-maven-plugin</artifactId>\n        <version>1.0.0</version>\n" + extensions + "        <executions>\n          <execution>\n            <goals>\n              <goal>greet</goal>\n            </goals>\n          </execution>\n        </executions>\n      </plugin>\n"
}

// Maven projects / A module uses a plugin its own reactor builds, which is built first and handed to it by path.
func TestAReactorThatBuildsAPluginItUsesIsBuiltOnTheGrid(t *testing.T) {
	spec := newScenario(t)
	workspace := spec.mavenWorkspace("maven")
	workspace.write("lib/pom.xml", mavenPlugins(workspace.file("lib/pom.xml"), greeterPlugin(workspace, "Hello from the reactor", false)))
	const test = "lib/src/test/java/com/example/lib/GreetingFileTest.java"
	workspace.write(test, "package com.example.lib;\n\nimport static org.junit.jupiter.api.Assertions.assertEquals;\n\nimport java.io.IOException;\nimport java.nio.charset.StandardCharsets;\nimport org.junit.jupiter.api.Test;\n\nclass GreetingFileTest {\n    @Test\n    void readsWhatTheReactorsPluginWrote() throws IOException {\n        try (var in = GreetingFileTest.class.getResourceAsStream(\"/greeting.txt\")) {\n            assertEquals(\"Hello from the reactor\", new String(in.readAllBytes(), StandardCharsets.UTF_8));\n        }\n    }\n}\n")
	tested := workspace.build(testsOnly()).succeeded()
	spec.Expect(tested.outcomeOf(mavenLibTest)).To(Equal("passed"), tested.diagnostics())
	spec.Expect(tested.needsOf(mavenLibCompile)).To(ContainElement("//greeter-maven-plugin:maven.compile/package"), tested.diagnostics())

	// The control: the plugin built from this reactor's source is what
	// runs, so the plugin changed, the module's test fails as Maven fails it.
	const mojo = "greeter-maven-plugin/src/main/java/com/example/greeter/GreetMojo.java"
	workspace.write(mojo, strings.Replace(workspace.file(mojo), "Hello from the reactor", "Goodbye from the reactor", 1))
	failed := workspace.build(testsOnly())
	spec.Expect(failed.outcomeOf(mavenLibTest)).To(Equal("failed"), failed.diagnostics())
}

// Maven projects / A plugin its own reactor builds, used as a build extension, is refused by name, and used as a plugin is built.
func TestAPluginTheReactorBuildsUsedAsABuildExtensionIsRefusedByName(t *testing.T) {
	spec := newScenario(t)
	workspace := spec.mavenWorkspace("maven")
	workspace.write("lib/pom.xml", mavenPlugins(workspace.file("lib/pom.xml"), greeterPlugin(workspace, "Hello from the reactor", true)))
	refused := workspace.build(testsOnly())
	spec.Expect(refused.outcome()).NotTo(Equal("SUCCESS"), refused.diagnostics())
	spec.Expect(refused.rules()).To(ContainElement("maven/extension-built-in-reactor-not-served"), refused.says())
	spec.Expect(refused.says()).To(ContainSubstring("com.example.frontseat:greeter-maven-plugin"))

	// The control: the same plugin used as a plugin, and not an extension,
	// is built and used.
	workspace.write("lib/pom.xml", strings.Replace(workspace.file("lib/pom.xml"), "        <extensions>true</extensions>\n", "", 1))
	tested := workspace.build(testsOnly()).succeeded()
	spec.Expect(tested.outcomeOf(mavenLibTest)).To(Equal("passed"), tested.diagnostics())
}

// Maven projects / A module reads an output produced by its parent's validate phase.
func TestAMavenModuleCompilesSourceGeneratedByItsReactorParent(t *testing.T) {
	spec := newScenario(t)
	workspace := spec.mavenWorkspace("maven")
	const produce = `<build><plugins><plugin>
  <groupId>org.apache.maven.plugins</groupId><artifactId>maven-resources-plugin</artifactId><version>3.3.1</version>
  <inherited>false</inherited><executions><execution><id>parent-sources</id><phase>validate</phase>
  <goals><goal>copy-resources</goal></goals><configuration>
  <outputDirectory>${project.build.directory}/generated</outputDirectory>
  <resources><resource><directory>templates</directory></resource></resources>
  </configuration></execution></executions></plugin></plugins></build>`
	workspace.write("pom.xml", strings.Replace(workspace.file("pom.xml"), "</project>", produce+"</project>", 1))
	workspace.write("templates/com/example/lib/Greeting.java", workspace.file("lib/src/main/java/com/example/lib/Greeting.java"))
	const consume = `<build><sourceDirectory>${project.basedir}/../target/generated</sourceDirectory></build>`
	workspace.write("lib/pom.xml", strings.Replace(workspace.file("lib/pom.xml"), "</project>", consume+"</project>", 1))
	built := workspace.build(of("//app:maven.compile")).succeeded()
	spec.Expect(built.needsOf(mavenLibCompile)).To(ContainElement("//:maven.compile"))
}

// Maven projects / A project's tests are compiled, and its package made, by a build, and run by a test alone.
// A build runs what `mvn verify` runs after a project's compile, with the
// goals that run tests left out: it compiles its tests and makes its
// package, so a test that does not compile fails it, and runs no test; a
// test runs them, and what `mvn verify` runs after the compile, in one
// Maven. The control: the test mended, the build passes having run no
// test, and a test runs it.
func TestAMavenProjectsTestsAreCompiledByABuildAndRunByATest(t *testing.T) {
	spec := newScenario(t)
	workspace := spec.mavenWorkspace("maven")
	const packaged = "//app:maven.compile/verify"
	source := "app/src/test/java/com/example/app/AppTest.java"
	good := workspace.file(source)

	broken := workspace.write(source, strings.Replace(good, "App.greeting()", "App.unknown()", 1)).build()
	spec.Expect(broken.outcome()).To(Equal("BUILD_FAILURE"), broken.diagnostics())
	spec.Expect(broken.failed()).To(ContainElement(packaged))
	spec.Expect(broken.actions()).NotTo(ContainElement(mavenAppTest))

	workspace.write(source, good)
	built := workspace.build().succeeded()
	spec.Expect(built.outcomeOf(packaged)).To(Equal("passed"))
	spec.Expect(built.actions()).NotTo(Or(ContainElement(mavenLibTest), ContainElement(mavenAppTest)))
	tested := workspace.tested(mavenAppTest).succeeded()
	spec.Expect(tested.printed(mavenAppTest)).To(ContainSubstring("Tests run: 1, Failures: 0"))
}

// Maven projects / An image layers the jar a Maven module packages, which the module provides by its path from the build's package.
func TestAnImageLayersTheJarAMavenModulePackages(t *testing.T) {
	spec := newScenario(t)
	workspace := spec.mavenWorkspace("maven", "gib")
	testpins.Gib(spec.TB, workspace.directory)
	workspace.write("frontseat.yaml", "plugins:\n  maven: {}\n  gib: {}\n")
	image := func(jar string) string {
		return "apiVersion: jib/v1alpha1\nkind: BuildFile\nfrom:\n  image: scratch\nlayers:\n  entries:\n    - name: jar\n      files:\n        - src: " + jar + "\n          dest: /app.jar\n"
	}
	// The jar Maven names by the module's final name, which Maven's
	// packaging leaves in its build directory.
	workspace.write("app/jib.yaml", image("target/app-1.0.0.jar"))
	const packaged = "//app:gib.package"
	built := workspace.build(of(packaged)).ended()
	// Handed the jar by what the build runs after the compile, which runs
	// no test.
	spec.Expect(built.needsOf(packaged)).To(ContainElement("//app:maven.compile/verify"))
	spec.Expect(built.outcome()).To(Equal("SUCCESS"), built.diagnostics())
	jar := layered(spec, built.left(packaged, "app.tar"), "app.jar")
	classes, err := zip.NewReader(bytes.NewReader(jar), int64(len(jar)))
	spec.Expect(err).NotTo(HaveOccurred())
	_, err = classes.Open("com/example/app/App.class")
	spec.Expect(err).NotTo(HaveOccurred(), "the layer holds the module's jar")

	// The control: a jar the module's packaging does not leave is
	// provided by nothing, and the image is refused by name before
	// anything runs.
	workspace.write("app/jib.yaml", image("target/other.jar"))
	failed := workspace.build(of(packaged)).ended()
	spec.Expect(failed.outcome()).To(Equal("BUILD_FAILURE"), failed.diagnostics())
	spec.Expect(failed.rules()).To(ContainElement(fileProvidedByNothing), failed.diagnostics())
	spec.Expect(failed.diagnostics()).To(ContainSubstring("app/target/other.jar"))
	spec.Expect(failed.actions()).NotTo(ContainElement(packaged))
}

// layered is a file an image's layer holds, by its name, of the image's
// tarball as gib writes it: each layer a gzipped tar beside the
// manifest.
func layered(spec *scenario, tarball []byte, name string) []byte {
	spec.Helper()
	entries := func(archive io.Reader, each func(*tar.Header, io.Reader) bool) {
		reader := tar.NewReader(archive)
		for {
			header, err := reader.Next()
			if err == io.EOF {
				return
			}
			spec.Expect(err).NotTo(HaveOccurred())
			if each(header, reader) {
				return
			}
		}
	}
	var found []byte
	entries(bytes.NewReader(tarball), func(layer *tar.Header, content io.Reader) bool {
		if !strings.HasSuffix(layer.Name, ".tar.gz") {
			return false
		}
		unzipped, err := gzip.NewReader(content)
		spec.Expect(err).NotTo(HaveOccurred())
		entries(unzipped, func(file *tar.Header, content io.Reader) bool {
			if strings.TrimPrefix(file.Name, "/") != name {
				return false
			}
			found, err = io.ReadAll(content)
			spec.Expect(err).NotTo(HaveOccurred())
			return true
		})
		return found != nil
	})
	spec.Expect(found).NotTo(BeNil(), "no layer of the image holds %s", name)
	return found
}

// Maven projects / A release ships a Maven project's jar and POM at the release's version, and refuses before it tags one whose POM says another version.
func TestAReleaseShipsAMavenProjectsJarAndPomAtTheReleasesVersion(t *testing.T) {
	spec := newScenario(t)
	artifactsOf := func(shipped *Shipped, unit string) []string {
		var names []string
		for _, released := range shipped.release.GetUnits() {
			if released.GetEntity().GetName() == unit {
				for _, artifact := range released.GetArtifacts() {
					names = append(names, artifact.GetName())
				}
			}
		}
		return names
	}
	shipped := spec.releasable().holdsMavenProject("keycloak", "1.0.0", "", "").releaseWorkspace().
		onBranch("services", "release/1.0").release(spec.releaseOf("keycloak"))
	spec.Expect(shipped.state()).To(Equal("succeeded"), shipped.release.GetFailure())
	spec.Expect(shipped.tagsOf("keycloak")).To(Equal([]string{"services:keycloak/v1.0.0"}))
	spec.Expect(artifactsOf(shipped, "keycloak")).To(ConsistOf("keycloak.jar", "keycloak.pom"))

	// Its POM at another version than the release's: refused by name as
	// the release's build packages it, and nothing is tagged.
	spec.expectReleaseVersionRefused(spec.releasable().holdsMavenProject("keycloak", "2.0.0", "", ""))
}

// Maven projects / A Maven project whose POM is versioned by ${revision} is released at the version it says, a filtered resource of its jar saying it; at another version its release is refused by name before it tags.
func TestAMavenProjectVersionedByRevisionIsReleasedAtTheVersionItSays(t *testing.T) {
	spec := newScenario(t)
	filtered := "  <build>\n    <resources>\n      <resource>\n        <directory>src/main/resources</directory>\n        <filtering>true</filtering>\n      </resource>\n    </resources>\n  </build>\n"
	revisioned := func(revision string) *Source {
		source := spec.releasable().holdsMavenProject("keycloak", "${revision}", "    <revision>"+revision+"</revision>\n", filtered)
		source.says("services", "keycloak/src/main/resources/version.properties", "version=${project.version}\n")
		return source
	}
	said := func(jar []byte) string {
		read, err := zip.NewReader(bytes.NewReader(jar), int64(len(jar)))
		spec.Expect(err).NotTo(HaveOccurred())
		file, err := read.Open("version.properties")
		spec.Expect(err).NotTo(HaveOccurred())
		defer file.Close()
		content, err := io.ReadAll(file)
		spec.Expect(err).NotTo(HaveOccurred())
		return strings.TrimSpace(string(content))
	}

	w := revisioned("1.0.0").releaseWorkspace().onBranch("services", "release/1.0")
	shipped := w.release(spec.releaseOf("keycloak"))
	spec.Expect(shipped.state()).To(Equal("succeeded"), shipped.release.GetFailure())
	spec.Expect(shipped.tagsOf("keycloak")).To(Equal([]string{"services:keycloak/v1.0.0"}))
	spec.Expect(said(shipped.built().left("//services/keycloak:maven.package", "keycloak.jar"))).To(Equal("version=1.0.0"))

	// Its revision another version than the release's: refused by name,
	// and nothing is tagged.
	spec.expectReleaseVersionRefused(revisioned("0.1.0"))
}

// Maven projects / A release of a Maven project its POM says is deployed, of no main artifact that can be said (one of a classifier), is refused before it tags; every other build of it builds.
func TestAReleaseOfADeployedMavenProjectOfNoMainArtifactIsRefusedBeforeItTags(t *testing.T) {
	spec := newScenario(t)
	classified := mavenDeployed + "  <build>\n    <plugins>\n      <plugin>\n        <artifactId>maven-jar-plugin</artifactId>\n        <executions>\n          <execution>\n            <id>default-jar</id>\n            <configuration><classifier>runtime</classifier></configuration>\n          </execution>\n        </executions>\n      </plugin>\n    </plugins>\n  </build>\n"
	checkout := spec.releasable().holdsMavenProject("keycloak", "1.0.0", "", classified).checkoutOn("services", "release/1.0")

	spec.expectReleaseNotServed(checkout, "com.example.services:keycloak")
}

// Maven projects / A release from a workspace of a Maven project its POM says is deployed is refused before it builds, naming what would publish it; one its POM deploys nowhere is released.
func TestAReleaseFromAWorkspaceOfADeployedMavenProjectIsRefusedBeforeItBuilds(t *testing.T) {
	spec := newScenario(t)
	w := spec.releasable().holdsMavenProject("keycloak", "1.0.0", "", mavenDeployed).releaseWorkspace().onBranch("services", "release/1.0")
	_, err := w.plan(spec.releaseOf("keycloak")).releasing()
	spec.Expect(spec.refusedAs(err)).To(Equal("unimplemented"))
	spec.Expect(err.Error()).To(ContainSubstring("//services/keycloak:maven.publish/maven publishes"))
	spec.Expect(w.tagsAtHead("services")).To(BeEmpty())
	// The control, a project its POM deploys nowhere, is released
	// (TestAReleaseShipsAMavenProjectsJarAndPomAtTheReleasesVersion).
}

// Maven projects / A release of a Maven project that inherits from a POM project of its reactor, and is deployed, is refused before it tags, the POM project being published by nothing; every other build of it builds.
func TestAReleaseOfADeployedMavenProjectThatInheritsAPomProjectIsRefusedBeforeItTags(t *testing.T) {
	spec := newScenario(t)
	source := spec.releasable().holdsMavenProject("keycloak", "1.0.0", "", "  <packaging>pom</packaging>\n  <modules>\n    <module>app</module>\n  </modules>\n"+mavenDeployed)
	source.says("services", "keycloak/app/pom.xml", "<project xmlns=\"http://maven.apache.org/POM/4.0.0\">\n  <modelVersion>4.0.0</modelVersion>\n  <parent>\n    <groupId>com.example.services</groupId>\n    <artifactId>keycloak</artifactId>\n    <version>1.0.0</version>\n  </parent>\n  <artifactId>keycloak-app</artifactId>\n</project>\n")
	source.says("services", "keycloak/app/src/main/java/com/example/services/Greeting.java", "package com.example.services;\n\npublic final class Greeting {\n    public static String hello() {\n        return \"hello\";\n    }\n}\n")
	source.Remove(spec.TB, "services", "keycloak/src/main/java/com/example/services/Greeting.java")
	checkout := source.checkoutOn("services", "release/1.0")

	spec.expectReleaseNotServed(checkout, "com.example.services:keycloak")
}

// mavenDeployed is what a POM says in its <project> of the repository
// its releases are deployed to: GitHub's packages, over https.
const mavenDeployed = "  <distributionManagement>\n    <repository>\n      <id>github</id>\n      <url>https://maven.pkg.github.com/example/services</url>\n    </repository>\n  </distributionManagement>\n"

// expectReleaseVersionRefused holds that a release of keycloak at 1.0.0,
// from a workspace of source on a release branch, is refused as the
// release's build packages it, its POM saying another version,
// and that nothing is tagged.
func (spec *scenario) expectReleaseVersionRefused(source *Source) {
	spec.Helper()
	other := source.releaseWorkspace().onBranch("services", "release/1.0")
	refused := other.release(spec.releaseOf("keycloak"))
	spec.Expect(refused.state()).To(Equal("failed"))
	spec.Expect(refused.built().diagnostics()).To(ContainSubstring("REFUSED release-version"))
	spec.Expect(other.tagsAtHead("services")).To(BeEmpty())
}

// expectReleaseNotServed holds that a checkout of keycloak builds for
// production, its versioned actions told 0.0.0-dev, which is the
// control, and that its release is refused as not served,
// naming the project, before anything is tagged.
func (spec *scenario) expectReleaseNotServed(checkout *Workspace, project string) {
	spec.Helper()
	checkout.build(production()).succeeded()
	refused := checkout.release(spec.releaseOf("keycloak"))
	spec.Expect(refused.state()).To(Equal("failed"))
	diagnostics := refused.built().diagnostics()
	spec.Expect(diagnostics).To(ContainSubstring("REFUSED release-not-served"))
	spec.Expect(diagnostics).To(ContainSubstring(project))
	spec.Expect(checkout.tagsAtHead("")).To(BeEmpty())
}

// A release must not replay resources filtered at the checkout's version.
func TestAMavenReleaseFiltersAtThePlannedVersionAfterAWarmBuild(t *testing.T) {
	spec := newScenario(t)
	const filtered = "  <build><resources><resource><directory>src/main/resources</directory><filtering>true</filtering></resource></resources></build>\n"
	source := spec.releasable().holdsMavenProject("keycloak", "${revision}", "    <revision>0.0.0</revision>\n", filtered)
	source.says("services", "keycloak/src/main/resources/version.properties", "version=${project.version}\nprotocol=0.1.0-SNAPSHOT\n")
	w := source.releaseWorkspace().onBranch("services", "release/1.0")
	const label = "//services/keycloak:maven.package"
	const pom = "services/keycloak/pom.xml"
	original := w.file(pom)
	warm := w.build(of(label), production())
	spec.Expect(warm.outcome()).To(Equal("SUCCESS"), warm.diagnostics())
	check := func(b *Build, version string) {
		jar := b.left(label, "keycloak.jar")
		read, err := zip.NewReader(bytes.NewReader(jar), int64(len(jar)))
		spec.Expect(err).NotTo(HaveOccurred())
		entry := func(path string) string {
			file, err := read.Open(path)
			spec.Expect(err).NotTo(HaveOccurred())
			defer file.Close()
			data, err := io.ReadAll(file)
			spec.Expect(err).NotTo(HaveOccurred())
			return string(data)
		}
		spec.Expect(entry("version.properties")).To(Equal("version=" + version + "\nprotocol=0.1.0-SNAPSHOT\n"))
		spec.Expect(entry("META-INF/maven/com.example.services/keycloak/pom.properties")).To(ContainSubstring("version=" + version + "\n"))
		spec.Expect(string(b.left(label, "keycloak.pom"))).To(ContainSubstring("<version>" + version + "</version>"))
	}
	check(warm, "0.0.0")
	shipped := w.release(spec.releaseOf("keycloak"))
	spec.Expect(shipped.state()).To(Equal("succeeded"), shipped.built().diagnostics())
	check(shipped.built(), "1.0.0")
	spec.Expect(w.file(pom)).To(Equal(original))
	spec.Expect(shipped.tagsOf("keycloak")).To(Equal([]string{"services:keycloak/v1.0.0"}))
	check(w.build(of(label), production()), "0.0.0")
}

// mavenFlattens has a project's POM flattened as it is built.
const mavenFlattens = `<plugins><plugin>
  <groupId>org.codehaus.mojo</groupId>
  <artifactId>flatten-maven-plugin</artifactId>
  <version>1.6.0</version>
  <configuration><updatePomFile>true</updatePomFile></configuration>
  <executions><execution>
    <id>flatten</id><phase>process-resources</phase>
    <goals><goal>flatten</goal></goals>
  </execution></executions>
 </plugin></plugins>`

// Maven's flatten goal replaces the project POM before compilation.
// The consumer POM has no build section. Its version must match the JAR.
func TestAMavenReleaseShipsThePomSelectedByFlatten(t *testing.T) {
	for _, tc := range []struct {
		name, version, properties string
		update                    bool
	}{
		{"fixed", "1.0.0", "", true},
		{"keep-original", "1.0.0", "", false},
		{"revision", "${revision}", "    <revision>0.0.0</revision>\n", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := newScenario(t)
			configuration := "<build>" + mavenFlattens + "</build>"
			if !tc.update {
				configuration = strings.Replace(configuration, "<updatePomFile>true", "<updatePomFile>false", 1)
			}
			source := spec.releasable().holdsMavenProject("keycloak", tc.version, tc.properties, configuration)
			w := source.releaseWorkspace().onBranch("services", "release/1.0")
			const path = "services/keycloak/pom.xml"
			original := w.file(path)
			shipped := w.release(spec.releaseOf("keycloak"))
			spec.Expect(shipped.state()).To(Equal("succeeded"), shipped.built().diagnostics())
			pom := string(shipped.built().left("//services/keycloak:maven.package", "keycloak.pom"))
			spec.Expect(pom).To(ContainSubstring("<version>1.0.0</version>"))
			spec.Expect(strings.Contains(pom, "<build>")).To(Equal(!tc.update), pom)
			spec.Expect(pom).NotTo(ContainSubstring("<version>0.0.0</version>"))
			spec.Expect(w.file(path)).To(Equal(original))
		})
	}
}

// Maven projects / A release packages the modules of a reactor at its version over what a build compiled, and compiles none of them again.
func TestAMavenReleaseCompilesNothingABuildCompiled(t *testing.T) {
	spec := newScenario(t)
	const flattened = "<build><resources><resource><directory>src/main/resources</directory><filtering>true</filtering></resource></resources>" + mavenFlattens + "</build>"
	source := spec.releasable().
		holdsMavenProject("library", "0.0.0", "", flattened).
		holdsMavenModule("consumer", "library", "<dependencies><dependency><groupId>com.example.services</groupId><artifactId>library</artifactId><version>0.0.0</version></dependency></dependencies>"+flattened)
	for _, module := range []string{"library", "consumer"} {
		source.says("services", module+"/src/main/resources/"+module+".properties", "version=${project.version}\n")
	}
	source.says("services", "pom.xml", mavenReactor("library", "consumer"))
	w := source.releaseWorkspace().onBranch("services", "release/1.0")
	w.build(production()).succeeded()

	shipped := w.release(spec.releaseOf("library", "consumer"))
	spec.Expect(shipped.state()).To(Equal("succeeded"), shipped.built().diagnostics())
	for _, module := range []string{"library", "consumer"} {
		label := "//services/" + module + ":maven."
		spec.Expect(shipped.built().cameFrom(label+"compile")).NotTo(Equal("executed"), module)
		spec.Expect(shipped.built().cameFrom(label+"package")).To(Equal("executed"), module)
		spec.Expect(string(spec.inJar(shipped.built().left(label+"package", module+".jar"), module+".properties"))).To(Equal("version=1.0.0\n"))
		pom := string(shipped.built().left(label+"package", module+".pom"))
		spec.Expect(pom).To(ContainSubstring("<version>1.0.0</version>"))
		spec.Expect(pom).NotTo(ContainSubstring("0.0.0"))
		spec.Expect(pom).NotTo(ContainSubstring("<build>"))
	}
}

// Maven projects / A module that uses a plugin of its reactor whose POM says no version is released, the plugin run at its release's version.
func TestAMavenReleaseRunsAPluginOfItsReactorAtTheReleasesVersion(t *testing.T) {
	spec := newScenario(t)
	const greeter = "greeter-maven-plugin"
	const provided = "<version>%s</version><scope>provided</scope></dependency>"
	source := spec.releasable().
		holdsMavenProject(greeter, "0.0.0", "", "<packaging>maven-plugin</packaging><dependencies>"+
			"<dependency><groupId>org.apache.maven</groupId><artifactId>maven-plugin-api</artifactId>"+fmt.Sprintf(provided, "3.9.11")+
			"<dependency><groupId>org.apache.maven.plugin-tools</groupId><artifactId>maven-plugin-annotations</artifactId>"+fmt.Sprintf(provided, "3.15.1")+
			"</dependencies><build><plugins><plugin><groupId>org.apache.maven.plugins</groupId><artifactId>maven-plugin-plugin</artifactId><version>3.15.1</version></plugin></plugins></build>").
		holdsMavenModule("greeted", greeter, "<build><plugins><plugin><groupId>com.example.services</groupId><artifactId>"+greeter+"</artifactId><version>0.0.0</version><executions><execution><goals><goal>greet</goal></goals></execution></executions></plugin></plugins></build>")
	source.says("services", greeter+"/src/main/java/com/example/greeter/GreetMojo.java", `package com.example.greeter;

import java.io.File;
import java.io.IOException;
import java.nio.file.Files;
import org.apache.maven.plugin.AbstractMojo;
import org.apache.maven.plugin.MojoExecutionException;
import org.apache.maven.plugins.annotations.LifecyclePhase;
import org.apache.maven.plugins.annotations.Mojo;
import org.apache.maven.plugins.annotations.Parameter;

@Mojo(name = "greet", defaultPhase = LifecyclePhase.GENERATE_RESOURCES, threadSafe = true)
public class GreetMojo extends AbstractMojo {
    @Parameter(defaultValue = "${project.build.outputDirectory}", readonly = true)
    private File classes;

    @Parameter(defaultValue = "${plugin.version}", readonly = true)
    private String version;

    @Override
    public void execute() throws MojoExecutionException {
        try {
            Files.createDirectories(classes.toPath());
            Files.writeString(classes.toPath().resolve("greeting.txt"), "greeted by " + version);
        } catch (IOException e) {
            throw new MojoExecutionException(e.getMessage(), e);
        }
    }
}
`)
	source.says("services", "pom.xml", mavenReactor(greeter, "greeted"))
	w := source.releaseWorkspace().onBranch("services", "release/1.0")
	greeting := func(b *Build) string {
		return string(spec.inJar(b.left("//services/greeted:maven.package", "greeted.jar"), "greeting.txt"))
	}
	spec.Expect(greeting(w.build(production()).succeeded())).To(Equal("greeted by 0.0.0"))

	shipped := w.release(spec.releaseOf(greeter, "greeted"))
	spec.Expect(shipped.state()).To(Equal("succeeded"), shipped.built().diagnostics())
	spec.Expect(greeting(shipped.built())).To(Equal("greeted by 1.0.0"))
}

// holdsMavenModule has services hold, beside a project of
// holdsMavenProject, another of no version that needs it: a jar of one
// class, with what its POM says besides.
func (s *Source) holdsMavenModule(name, needs, extra string) *Source {
	s.says("services", name+"/pom.xml", "<project><modelVersion>4.0.0</modelVersion><groupId>com.example.services</groupId><artifactId>"+name+"</artifactId><version>0.0.0</version><properties><maven.compiler.release>21</maven.compiler.release><project.build.sourceEncoding>UTF-8</project.build.sourceEncoding></properties>"+extra+"</project>\n")
	s.says("services", name+"/src/main/java/com/example/"+name+"/Module.java", "package com.example."+name+";\n\npublic final class Module {}\n")
	s.says("services", name+"/catalog-info.yaml", "apiVersion: backstage.io/v1alpha1\nkind: Component\nmetadata:\n  name: "+name+"\nspec:\n  type: library\n  lifecycle: production\n  owner: team\n  dependsOn: [component:default/"+needs+"]\n")
	return s
}

// mavenReactor is the POM of a reactor of modules, which inherit nothing
// of it.
func mavenReactor(modules ...string) string {
	return "<project><modelVersion>4.0.0</modelVersion><groupId>com.example.services</groupId><artifactId>reactor</artifactId><version>1.0.0</version><packaging>pom</packaging><modules><module>" + strings.Join(modules, "</module><module>") + "</module></modules></project>"
}

// inJar is an entry of a jar.
func (spec *scenario) inJar(jar []byte, entry string) []byte {
	spec.Helper()
	read, err := zip.NewReader(bytes.NewReader(jar), int64(len(jar)))
	spec.Expect(err).NotTo(HaveOccurred())
	file, err := read.Open(entry)
	spec.Expect(err).NotTo(HaveOccurred())
	defer file.Close()
	content, err := io.ReadAll(file)
	spec.Expect(err).NotTo(HaveOccurred())
	return content
}

// A held library and a moving application in one reactor have separate versions.
func TestAMavenReleaseNamesTheHeldLibraryAtItsLastRelease(t *testing.T) {
	spec := newScenario(t)
	const version = "0.0.0"
	source := spec.releasable()
	source.holdsMavenProject("consumer", version, "", `<dependencies><dependency>
  <groupId>com.example.services</groupId>
  <artifactId>lib</artifactId>
  <version>0.0.0</version>
 </dependency></dependencies>`)
	source.says("services", "consumer/catalog-info.yaml", "apiVersion: backstage.io/v1alpha1\nkind: Component\nmetadata:\n  name: consumer\nspec:\n  type: library\n  lifecycle: production\n  owner: team\n  dependsOn: [component:default/lib]\n  frontseat:\n    actions:\n      versions:\n        kind: package\n        versioned: true\n        command: [sh, -ec, 'echo \"$1 $2\" > versions.txt', versions, '{frontseat.version}', '{frontseat.version:maven:com.example.services:lib}']\n        outputs: [versions.txt]\n")
	source.says("services", "lib/catalog-info.yaml", "apiVersion: backstage.io/v1alpha1\nkind: Component\nmetadata:\n  name: lib\nspec:\n  type: library\n  lifecycle: production\n  owner: team\n")
	source.says("services", "lib/pom.xml", `<project>
 <modelVersion>4.0.0</modelVersion>
 <groupId>com.example.services</groupId><artifactId>lib</artifactId>
 <version>0.0.0</version>
 <properties><maven.compiler.release>21</maven.compiler.release></properties></project>`)
	source.says("services", "lib/src/main/java/example/Library.java", "package example; public class Library {}")
	source.says("services", "pom.xml", `<project>
 <modelVersion>4.0.0</modelVersion>
 <groupId>com.example.services</groupId><artifactId>reactor</artifactId>
 <version>1.0.0</version><packaging>pom</packaging>
 <modules><module>lib</module><module>consumer</module></modules></project>`)
	w := source.releaseWorkspace().onBranch("services", "release/1.0").released("services", "consumer/v1.0.0")
	w.appends("services/consumer/src/main/java/com/example/services/Greeting.java", "// next\n").commitsAll("services", "fix: change only the consumer")
	w.released("services", "lib/v1.0.0")
	original := w.file("services/consumer/pom.xml")
	plan := w.plan(spec.releaseOf("consumer"))
	spec.Expect(plan.unit("lib").why()).To(Equal([]string{"released"}))
	spec.Expect(plan.unit("lib").last()).To(Equal("1.0.0"))
	shipped := plan.release()
	spec.Expect(shipped.state()).To(Equal("unpushed"), shipped.built().diagnostics())
	spec.Expect(w.tagsAtHead("services")).To(ConsistOf("consumer/v1.0.1", "lib/v1.0.0"))
	spec.Expect(string(shipped.built().left("//services/consumer:custom.versions", "versions.txt"))).To(Equal("1.0.1 1.0.0\n"))
	pom := string(shipped.built().left("//services/consumer:maven.package", "consumer.pom"))
	spec.Expect(pom).To(ContainSubstring("<version>1.0.1</version>"))
	spec.Expect(pom).To(ContainSubstring("<version>1.0.0</version>"))
	spec.Expect(pom).NotTo(ContainSubstring("SNAPSHOT"))
	spec.Expect(w.file("services/consumer/pom.xml")).To(Equal(original))
}
