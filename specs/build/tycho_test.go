package build_test

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"io"
	"strings"
	"testing"

	. "github.com/onsi/gomega"
)

// A Tycho reactor is a Maven reactor whose projects are bundles: the
// Maven plugin fetches what it reads, the target platform Tycho resolves
// from p2 among it, from the POMs and what Tycho reads beside them, and
// builds each bundle against what the bundles it requires packaged, as p2
// requires them.

const (
	tychoGreetingPackage = "//greeting:maven.compile/package"
	tychoAppTest         = "//app:maven.test"
)

// Tycho reactors / A bundle is tested on the grid against the bundle it requires, and fails where that bundle makes its test fail.
func TestATychoBundleIsTestedOnTheGridAgainstTheBundleItRequires(t *testing.T) {
	spec := newScenario(t)
	workspace := spec.mavenWorkspace("tycho")

	tested := workspace.build(testsOnly()).succeeded()
	spec.Expect(tested.outcomeOf(tychoAppTest)).To(Equal("passed"), tested.diagnostics())
	spec.Expect(tested.outcomeOf(tychoGreetingPackage)).To(Equal("passed"), tested.diagnostics())
	spec.Expect(tested.printed(tychoAppTest)).To(ContainSubstring("Tests run: 1, Failures: 0"))
	// The bundle requires the one its manifest names, as p2 does.
	spec.Expect(workspace.requires("/app")).To(ContainElement(Requirement{
		what:       "p2:osgi.bundle/com.example.greeting",
		saidAt:     "app/src/main/resources/META-INF/MANIFEST.MF:6",
		providedBy: "greeting",
	}))

	// What a build makes is the same each time: a file read by nothing
	// changed runs nothing again, as no qualifier is the time it ran.
	workspace.write("docs/notes.md", "# Notes\n\nRead by no part of the reactor: "+nonce(spec)+".\n")
	spec.Expect(workspace.build(testsOnly()).succeeded().ranOnAWorker()).To(BeZero())

	// The control: the bundle required changed to greet otherwise, the
	// bundle that requires it fails its test, as Tycho would fail it.
	workspace.write("greeting/src/main/java/com/example/greeting/Greeting.java", strings.Replace(workspace.file("greeting/src/main/java/com/example/greeting/Greeting.java"), "\"Hello, \"", "\"Goodbye, \"", 1))
	failed := workspace.build(testsOnly())
	spec.Expect(failed.outcomeOf(tychoAppTest)).To(Equal("failed"), failed.diagnostics())
}

// Tycho reactors / Eclipse's JUnit classpath container is refused by name, since Tycho resolves it only as it compiles the tests.
func TestEclipsesJUnitClasspathContainerIsRefusedByName(t *testing.T) {
	spec := newScenario(t)
	workspace := spec.mavenWorkspace("tycho")
	// The control is the reactor of the spec above, whose JUnit its POM
	// names.
	workspace.write("app/.classpath", "<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<classpath>\n\t<classpathentry kind=\"con\" path=\"org.eclipse.jdt.junit.JUNIT_CONTAINER/5\"/>\n</classpath>\n")
	refused := workspace.build(testsOnly())
	spec.Expect(refused.outcome()).NotTo(Equal("SUCCESS"), refused.diagnostics())
	spec.Expect(refused.says()).To(ContainSubstring("app/.classpath names Eclipse's JUnit container"))
}

// Tycho reactors / Building an Eclipse update site keeps its p2 metadata and tests the bundle in OSGi.
func TestATychoUpdateSiteAndItsOsgiTestsAreBuiltOnTheGrid(t *testing.T) {
	spec := newScenario(t)
	workspace := spec.mavenWorkspace("tycho-site")
	built := workspace.build().succeeded()
	tested := workspace.build(testsOnly()).succeeded()
	spec.Expect(tested.outcomeOf("//hello.tests:maven.test")).To(Equal("passed"), tested.diagnostics())
	spec.Expect(tested.printed("//hello.tests:maven.test")).To(ContainSubstring("Tests run: 1, Failures: 0"))
	const site = "//hello.site:maven.compile/verify"
	archive := func(name string) *zip.Reader {
		data := built.left(site, "target/repository/"+name+".jar")
		jar, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		spec.Expect(err).NotTo(HaveOccurred())
		return jar
	}
	metadata := func(name string) []byte {
		f, err := archive(name).Open(name + ".xml")
		spec.Expect(err).NotTo(HaveOccurred())
		defer f.Close()
		content, err := io.ReadAll(f)
		spec.Expect(err).NotTo(HaveOccurred())
		return content
	}
	var artifacts struct {
		Items []struct {
			ID      string `xml:"id,attr"`
			Version string `xml:"version,attr"`
		} `xml:"artifacts>artifact"`
	}
	spec.Expect(xml.Unmarshal(metadata("artifacts"), &artifacts)).To(Succeed())
	versions := map[string]string{}
	for _, item := range artifacts.Items {
		versions[item.ID] = item.Version
	}
	content := string(metadata("content"))
	for _, item := range []struct{ dir, id, entry string }{
		{"plugins", "hello.bundle", "hello/bundle/Greeter.class"},
		{"features", "hello.feature", "feature.xml"},
	} {
		spec.Expect(versions[item.id]).NotTo(BeEmpty())
		spec.Expect(content).To(ContainSubstring(item.id))
		jar := archive(item.dir + "/" + item.id + "_" + versions[item.id])
		file, err := jar.Open(item.entry)
		spec.Expect(err).NotTo(HaveOccurred())
		bytes, err := io.ReadAll(file)
		file.Close()
		spec.Expect(err).NotTo(HaveOccurred())
		spec.Expect(bytes).NotTo(BeEmpty())
	}
	spec.Expect(workspace.build().succeeded().ranOnAWorker()).To(BeZero())
}
