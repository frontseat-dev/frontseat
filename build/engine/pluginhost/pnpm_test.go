package pluginhost_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost/conformance"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost/pluginhosttest"
	"github.com/frontseat-dev/frontseat/internal/testing/testbudget"
	"github.com/frontseat-dev/frontseat/internal/testing/testmodule"
	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"
)

// pnpmLock is a workspace's lock as pnpm 9 and later write it: app, which links
// lib and depends on is-number 7, and lib, on is-number 6.
const pnpmLock = `lockfileVersion: '9.0'

settings:
  autoInstallPeers: true
  excludeLinksFromLockfile: false

importers:

  .: {}

  packages/app:
    dependencies:
      is-number:
        specifier: 7.0.0
        version: 7.0.0
      lib:
        specifier: workspace:*
        version: link:../lib

  packages/lib:
    dependencies:
      is-number:
        specifier: 6.0.0
        version: 6.0.0

packages:

  is-number@6.0.0:
    resolution: {integrity: sha512-Wu1VHeILBK8KAWJUAiSZQX94GmOE45Rg6/538fKwiloUu21KncEkYGPqob2oSZ5mUT73vLGrHQjKw3KMPwfDzg==}
    engines: {node: '>=0.10.0'}

  is-number@7.0.0:
    resolution: {integrity: sha512-41Cifkg6e8TylSpdtTpeLVMqvSBEVzTttHvERD741+pnZ8ANv0004MRL43QKPDlK9cGvNp6NZWZUBlbGXYxxng==}
    engines: {node: '>=0.12.0'}

snapshots:

  is-number@6.0.0: {}

  is-number@7.0.0: {}
`

func pnpmContext() *pluginv1.Context {
	return &pluginv1.Context{Profile: typev1.Profile_PROFILE_DEVELOPMENT, Tools: map[string]string{"pnpm": "11.29.0"}}
}

func pnpmSource() files {
	return files{
		"app/package.json":                       `{"private":true}`,
		"app/pnpm-lock.yaml":                     pnpmLock,
		"app/pnpm-workspace.yaml":                "packages:\n  - packages/*\n",
		"app/packages/app/package.json":          `{"name":"app","dependencies":{"lib":"workspace:*","is-number":"7.0.0"}}`,
		"app/packages/lib/package.json":          `{"name":"lib","dependencies":{"is-number":"6.0.0"}}`,
		"app/packages/app/jest.config.cjs":       "throw new Error('analysis must never execute JavaScript');",
		"app/packages/app/testdata/package.json": `{"name":"fixture"}`,
	}
}

func pnpmFixture(t *testing.T) conformance.Fixture {
	t.Helper()
	launch, err := testmodule.Read("plugins/pnpm/src/registry.cjs")
	if err != nil {
		t.Fatal(err)
	}
	six := expectedArchive(t, "is-number/-/is-number-6.0.0.tgz", "sha512-Wu1VHeILBK8KAWJUAiSZQX94GmOE45Rg6/538fKwiloUu21KncEkYGPqob2oSZ5mUT73vLGrHQjKw3KMPwfDzg==")
	seven := expectedArchive(t, "is-number/-/is-number-7.0.0.tgz", npmIntegrity)
	context := pnpmContext()
	pnpm := func(arguments ...string) []string {
		return append(append([]string{"node", "--input-type=commonjs", "-e", string(launch)}, arguments...), "--store-dir", ".pnpm-store", "--cache-dir", ".pnpm-cache")
	}
	read := []*pluginv1.Input{
		pluginhost.SourceInput("package.json"), pluginhost.SourceInput("pnpm-lock.yaml"),
		pluginhost.SourceInput("pnpm-workspace.yaml"), pluginhost.SourceInput("packages/app/package.json"), pluginhost.SourceInput("packages/lib/package.json"),
	}
	malformed := pnpmSource()
	malformed["app/pnpm-lock.yaml"] = strings.Replace(pnpmLock, "{integrity: sha512-Wu1V", "{integrity: sha256-Wu1V", 1)
	install := &pluginv1.Command{
		Arguments:   append([]string{"node", "-e", yarnLaunch}, pnpm("install", "--offline", "--frozen-lockfile")...),
		Environment: map[string]string{"npm_config_build_from_source": "true"},
	}
	return arrangingNothing(context, conformance.Fixture{
		Name: "pnpm",
		ABI:  58, Description: &pluginv1.DescribeResponse{Name: "pnpm", Interests: []string{"**/package.json", "!**/node_modules/**", "!**/testdata/**"}},
		Source: pnpmSource(),
		Absent: files{"package.json": `{"name":"root"}`, "pnpm-lock.yaml": pnpmLock, "app/package.json": `{"name":"web"}`}, Malformed: malformed, ErrorCode: "INVALID_LOCK",
		Analyze: &pluginv1.AnalyzeRequest{Context: context, Roots: []string{"app"}},
		Projects: []*pluginv1.Project{{Root: "app", Name: "./app", Kind: "pnpm-install", Manifest: "app/package.json", Provides: []*pluginv1.Provision{{Coordinate: &pluginv1.Coordinate{Ecosystem: "javascript-install", Name: "./app"}, Artifacts: []*pluginv1.OutputRef{{Action: "install", Output: "node_modules/"}, {Action: "install", Output: "packages/app/node_modules/"}, {Action: "install", Output: "packages/lib/node_modules/"}}}}, Actions: []*pluginv1.Action{
			six, seven,
			{Name: "fetch", Command: &pluginv1.Command{Arguments: pnpm("install", "--frozen-lockfile", "--ignore-pnpmfile", "--ignore-scripts")}, Inputs: append(read, pluginhosttest.OutputInput(six.Name), pluginhosttest.OutputInput(seven.Name)), Outputs: []*pluginv1.Output{{Path: ".pnpm-store/", Optional: true}, {Path: ".pnpm-cache/", Optional: true}}, Tools: []string{"node", "pnpm"}, Kind: &pluginv1.Action_Fetch{Fetch: &pluginv1.Fetch{}}},
			{Name: "install", Command: install, Inputs: append(append([]*pluginv1.Input{}, read...), pluginhosttest.OutputInput("fetch")), Outputs: []*pluginv1.Output{{Path: "node_modules/", Optional: true}, {Path: "packages/app/node_modules/", Optional: true}, {Path: "packages/lib/node_modules/", Optional: true}}, Tools: []string{"node", "pnpm"}, Kind: &pluginv1.Action_Build{Build: &pluginv1.Build{}}},
		}}},
		Reads: []conformance.Observation{
			{Import: "read", Argument: "app/yarn.lock"},
			{Import: "read", Argument: "app/pnpm-lock.yaml", Found: true},
			{Import: "read", Argument: "app/package.json", Found: true},
			{Import: "glob", Argument: ".npmrc\x00.pnpmfile.cjs\x00.pnpmfile.mjs", Directory: "app", Found: true},
			{Import: "read", Argument: "app/pnpm-workspace.yaml", Found: true},
			{Import: "read", Argument: "app/packages/app/package.json", Found: true},
			{Import: "read", Argument: "app/packages/lib/package.json", Found: true},
		},
	})
}

// What pnpm reads and the plugin does not build yet is refused by its own
// reason through the real module; the control is the workspace, which is
// built; and npm and Yarn refuse a pnpm workspace by name.
func TestPnpmRefusesWhatItDoesNotServeAndNpmAndYarnRefuseItsWorkspaces(t *testing.T) {
	t.Parallel()
	pnpm := conformance.Plugin(t, "pnpm")
	analyze := func(plugin *pluginhost.Plugin, s files, context *pluginv1.Context, roots ...string) error {
		var answer pluginv1.AnalyzeResponse
		_, err := plugin.Call(t.Context(), s, "Analyze", &pluginv1.AnalyzeRequest{Roots: roots, Context: context}, &answer)
		return err
	}
	if err := analyze(pnpm, pnpmSource(), pnpmContext(), "app"); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		file, content, reason string
	}{
		"npmrc": {"app/.npmrc", "registry=https://example.com/\n", "NPMRC_NOT_SERVED"},
		"store": {"app/pnpm-workspace.yaml", "packages:\n  - packages/*\nstoreDir: /tmp/store\n", "SETTINGS_NOT_SERVED"},
		"git":   {"app/pnpm-lock.yaml", strings.Replace(pnpmLock, "{integrity: sha512-Wu1V", "{type: git, integrity: sha512-Wu1V", 1), "RESOLUTION_NOT_SERVED"},
	} {
		t.Run(name, func(t *testing.T) {
			source := pnpmSource()
			source[c.file] = c.content
			var failure *pluginhost.Error
			if err := analyze(pnpm, source, pnpmContext(), "app"); !errors.As(err, &failure) || failure.Reason != c.reason {
				t.Fatalf("not refused by %s: %v", c.reason, err)
			}
		})
	}
	for _, other := range []string{"npm", "yarn"} {
		plugin := conformance.Plugin(t, other)
		for _, root := range []string{"app", "app/packages/app"} {
			var failure *pluginhost.Error
			if err := analyze(plugin, pnpmSource(), yarnContext(), root); !errors.As(err, &failure) || failure.Reason != "PNPM_NOT_SERVED" {
				t.Fatalf("%s did not refuse %s as pnpm's: %v", other, root, err)
			}
		}
	}
}

func BenchmarkPnpmAnalyze(b *testing.B) {
	plugin := conformance.Plugin(b, "pnpm")
	request := &pluginv1.AnalyzeRequest{Roots: []string{"app"}, Context: pnpmContext()}
	benchmarkAnalysis(b, plugin, "pnpm", pnpmSource(), request)
}

// `go test -run '^$' -bench '^BenchmarkPnpmAnalyze$' -benchmem -count=3
// ./pluginhost` (in build/engine) measured 203–214 us and 986–987
// allocations on 2026-12-01: the lock read line by line, the root's and
// each package's manifest and pnpm-workspace.yaml read, and two actions
// held by the host.
func TestBudgetOfPnpmAnalysis(t *testing.T) {
	testbudget.Hold(t, testbudget.Budget{Time: 1500 * time.Microsecond, Allocs: 1040}, BenchmarkPnpmAnalyze)
}
