package build_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	. "github.com/onsi/gomega"
)

// Native tests keep their discovery and sharding while reading a separately
// built fixture, component-local source and a pinned runtime tool.
func TestNativeTestShardsReceiveOnlyTheirComponentsRuntimeInputs(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	workspace := spec.nativeRuntimeInputs()
	const compile = "//app:go.compile-tests"
	const fixture = "//fixture:custom.prepare"
	const first = "//app:go.test/cases@1of2"
	const second = "//app:go.test/cases@2of2"
	// Its producer cannot run yet, but compilation does not need the fixture.
	built := workspace.build(of(compile))
	spec.Expect(built.outcome()).To(Equal("SUCCESS"), built.diagnostics())
	spec.Expect(built.actions()).NotTo(ContainElement(fixture))
	const other = "//app:go.test/other"
	isolated := workspace.build(of(other), testsOnly())
	spec.Expect(isolated.outcome()).To(Equal("SUCCESS"), isolated.diagnostics())
	spec.Expect(isolated.actions()).NotTo(ContainElement(fixture))
	missing := workspace.build(of("//app:go.test/cases"), testsOnly())
	spec.Expect(missing.outcome()).To(Equal("BUILD_FAILURE"), missing.diagnostics())
	spec.Expect(missing.outcomeOf(fixture)).To(Equal("failed"))
	value := fmt.Sprintf("fixture for this run: %d", time.Now().UnixNano())
	workspace.write("fixture/source.txt", value)
	passed := workspace.build(of("//app:go.test/cases"), testsOnly())
	spec.Expect(passed.outcome()).To(Equal("SUCCESS"), passed.diagnostics())
	for _, shard := range []string{first, second} {
		spec.Expect(passed.cameFrom(shard)).To(Equal("executed"), shard)
		spec.Expect(passed.needsOf(shard)).To(ContainElement(fixture), shard)
	}
	spec.Expect(passed.cameFrom(compile)).NotTo(Equal("executed"))
	for _, name := range []string{"TestFirst", "TestSecond", "TestThird", "TestFourth"} {
		spec.Expect(strings.Count(passed.printed(first)+passed.printed(second), "ran "+name+"\n")).To(Equal(1), name)
	}
	workspace.write("README.md", value)
	kept := workspace.build(of("//app:go.test/cases"), testsOnly())
	spec.Expect(kept.outcome()).To(Equal("SUCCESS"), kept.diagnostics())
	for _, shard := range []string{first, second} {
		spec.Expect(kept.cameFrom(shard)).NotTo(Equal("executed"))
	}
	workspace.write("fixture/source.txt", value+" changed")
	changed := workspace.build(of("./app"), testsOnly())
	spec.Expect(changed.cameFrom(other)).NotTo(Equal("executed"))
	spec.Expect(changed.actions()).To(ContainElement(other))
	spec.Expect(changed.outcome()).To(Equal("SUCCESS"), changed.diagnostics())
	spec.Expect(changed.cameFrom(fixture)).To(Equal("executed"))
	spec.Expect(changed.cameFrom(compile)).NotTo(Equal("executed"))
	for _, shard := range []string{first, second} {
		spec.Expect(changed.cameFrom(shard)).To(Equal("executed"))
	}
}

func (spec *scenario) nativeRuntimeInputs() *Workspace {
	spec.Helper()
	workspace := spec.goWorkspace()
	workspace.write("frontseat.yaml", "plugins: {go: {test-shards: 2}, backstage: {}}\n")
	workspace.write("app/go.mod", "module example.com/runtime\n\ngo 1.27.4\n")
	workspace.write("app/catalog-info.yaml", `apiVersion: backstage.io/v1alpha1
kind: Component
metadata: {name: app}
spec:
  type: tests
  lifecycle: experimental
  owner: team
  frontseat:
    test:
      inputsByAction:
        go.test/cases: [config.txt, '//fixture:data.txt']
      tools: [go]
      environment: {FIXTURE: '../../fixture/data.txt', CONFIG: '../config.txt'}
`)
	workspace.write("app/config.txt", "component data")
	workspace.write("fixture/catalog-info.yaml", `apiVersion: backstage.io/v1alpha1
kind: Component
metadata: {name: fixture}
spec:
  type: library
  lifecycle: experimental
  owner: team
  frontseat:
    actions:
      prepare:
        command: [cp, source.txt, data.txt]
        inputs: [source.txt]
        outputs: [data.txt]
`)
	workspace.write("app/other/other_test.go", `package other
import ("os"; "testing")
func TestIsolated(t *testing.T) {
    if _, err := os.Stat("../config.txt"); !os.IsNotExist(err) { t.Fatalf("another package's fixture reached this test: %v", err) }
}
`)
	workspace.write("app/cases/runtime_test.go", `package cases
import ("fmt"; "os"; "os/exec"; "runtime"; "strings"; "testing")
func check(t *testing.T) {
  t.Helper()
  fixture, err := os.ReadFile(os.Getenv("FIXTURE"))
  if err != nil || !strings.HasPrefix(string(fixture), "fixture for this run:") { t.Fatalf("fixture: %q, %v", fixture, err) }
  config, err := os.ReadFile(os.Getenv("CONFIG"))
  if err != nil || string(config) != "component data\n" { t.Fatalf("config: %q, %v", config, err) }
  version, err := exec.Command("go", "version").CombinedOutput()
  if err != nil || !strings.Contains(string(version), runtime.Version()) { t.Fatalf("pinned tool: %q, %v", version, err) }
  fmt.Println("ran " + t.Name())
}
func TestFirst(t *testing.T) { check(t) }
func TestSecond(t *testing.T) { check(t) }
func TestThird(t *testing.T) { check(t) }
func TestFourth(t *testing.T) { check(t) }
`)
	return workspace
}
