package architecture

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"testing"

	"github.com/frontseat-dev/frontseat/internal/testing/testfiles"
)

// A nested go.mod is a boundary to inspect, not a way out of inspection.
// Fixtures remain excluded, because they are input repositories, not this one.
func TestArchitectureScanIncludesNestedGoModules(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	testfiles.Tree(t, root, map[string]string{
		"go.work":                 "go 1.27.3\nuse (\n .\n ./client\n)\n",
		"go.mod":                  "module example.com/root\n",
		"root.go":                 "package root\n",
		"cli/go.mod":              "module example.com/root/client\n",
		"client/build/client.go":  "package client\nimport _ \"github.com/frontseat-dev/frontseat/build/daemon/service\"\n",
		"testdata/fixture/go.mod": "module example.com/fixture\n",
		"testdata/fixture/app.go": "package fixture\n",
	})
	got := importsUnder(t, root, root)
	if _, found := got["root.go"]; !found {
		t.Fatal("the root package control was not inspected")
	}
	if imports, found := got["client/build/client.go"]; !found || len(imports) != 1 || imports[0] != module+"/build/daemon/service" {
		t.Fatalf("nested module was not inspected: %v", got)
	}
	if _, found := got["testdata/fixture/app.go"]; found {
		t.Fatal("an input fixture was treated as repository source")
	}
}

func TestFeaturePoliciesHaveAllowedAndForbiddenControls(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		file, dependency string
		allowed          bool
	}{
		// The Go SDK is built on the generated API and its own transport,
		// and on nothing else of this repository: not a server, not the
		// command line, not the shared private libraries.
		{"sdk/go/buildclient/build.go", "sdk/go/api/frontseat/build/v1alpha1/buildv1alpha1connect", true},
		{"sdk/go/buildclient/client.go", "sdk/go/internal/transport", true},
		// The client refuses a token in clear as bearer says it, and the
		// bearer knows nothing of the client.
		{"sdk/go/buildclient/client.go", "sdk/go/bearer", false},
		{"sdk/go/buildclient/build.go", "build/daemon/service", false},
		{"sdk/go/buildclient/build.go", "cli/internal/machine", false},
		{"sdk/go/internal/transport/transport.go", "core/telemetry", false},
		{"sdk/go/entity/proto.go", "sdk/go/api/frontseat/build/v1alpha1", true},
		// The history of runs reads the API, not the plugin contract.
		{"build/engine/history/history.go", "sdk/go/api/frontseat/build/v1alpha1", true},
		{"build/engine/history/history.go", "build/engine/pluginapi/frontseat/plugin/v1alpha1", false},
		// The command line hands the SDK its telemetry; the SDK takes it
		// as an option.
		{"cli/internal/cmd/root.go", "core/telemetry", true},
		{"cli/internal/cmd/root.go", "build/daemon/service", false},
		// A watch asks the build daemon to wait for what a build read
		// to change, which the daemon looks at by the engine's own look
		// (source.Looks), and at what it is made of, through its life:
		// no command looks, or lists, of itself. Its tests wait as a
		// daemon does, through the engine's test support.
		{"build/daemon/lifecycle/serve.go", "build/engine/source", true},
		{"cli/internal/cmd/watch.go", "build/engine/source", false},
		{"cli/internal/machine/builder.go", "build/engine/source", false},
		{"cli/internal/cmd/watch_test.go", "build/engine/source/sourcetest", true},
		{"cli/internal/machine/builder_test.go", "build/engine/source/sourcetest", false},
		{"cli/internal/cmd/watch.go", "build/engine/source/sourcetest", false},
		{"build/daemon/service/yields_test.go", "build/daemon/lifecycle", true},
		{"build/daemon/service/changed_test.go", "build/daemon/lifecycle", false},
		{"build/daemon/service/changed.go", "build/daemon/lifecycle", false},
		{"build/daemon/lifecycle/life_test.go", "build/daemon/lifecycle/lifetest", true},
		{"build/daemon/service/yields_test.go", "build/daemon/lifecycle/lifetest", true},
		{"build/daemon/service/changed_test.go", "build/daemon/lifecycle/lifetest", false},
		{"build/daemon/lifecycle/serve.go", "build/daemon/lifecycle/lifetest", false},
		// A lock for each key is one, the control plane's and the build
		// daemon's, and no other part keeps one.
		{"build/execution/here/here.go", "core/keyed", true},
		// A directory is taken by its lock one way, the build daemon's
		// state and its builds', and no other part takes one so.
		{"build/daemon/lifecycle/life.go", "core/lockfile", true},
		{"build/engine/history/history.go", "core/lockfile", true},
		{"build/engine/pluginhost/host.go", "core/lockfile", false},
		{"core/lockfile/lockfile.go", "build/engine/history", false},
		// A daemon that is ending refuses a call by name, as the build
		// service does, and pages nothing itself.
		{"build/daemon/lifecycle/life.go", "core/refusal", true},
		{"build/daemon/lifecycle/life.go", "core/page", false},
		{"build/daemon/lifecycle/lifetest/lifetest.go", "sdk/go/bearer", true},
		{"build/daemon/lifecycle/lifetest/lifetest.go", "build/daemon/lifecycle", false},
		{"cli/internal/cmd/watch_test.go", "build/engine/source", false},
		// A port a person writes is read by the one reader of it, the
		// control plane's too, so that both read the same port; which
		// ports a box has is none of a command's to know.
		{"cli/internal/cmd/forward.go", "core/plain", true},
		// The binary is a thin main over the commands.
		{"cli/cmd/frontseat/main.go", "cli/internal/cmd", true},
		// The plugin contract's Go is the daemon's: it is generated into
		// the build's internal packages, and the SDK has none of it.
		{"build/engine/pluginhost/host.go", "build/engine/pluginapi/frontseat/plugin/v1alpha1", true},
		{"build/engine/pluginapi/frontseat/plugin/v1alpha1/plugin.pb.go", "sdk/go/api/frontseat/build/v1alpha1", true},
		{"sdk/go/entity/proto.go", "build/engine/pluginapi/frontseat/plugin/v1alpha1", false},
		{"common/vcs/git/git.go", "common/git", true},
		{"cli/internal/machine/open.go", "common/git", false},
		{"build/execution/fix/fix.go", "build/execution/here", true},
		{"build/execution/publish/publish.go", "build/execution/here", true},
		{"build/execution/publish/publish.go", "build/engine/pluginhost", true},
		{"build/execution/here/here.go", "build/execution/fix", false},
		{"build/execution/here/here.go", "build/engine/plan", false},
		{"build/execution/publish/publish.go", "build/execution/fix", false},
		{"build/execution/publish/publish.go", "build/daemon/service", false},
		{"build/execution/run/run.go", "build/execution/publish", false},
		{"common/record/records/records.go", "core/plain", false},
		{"cli/internal/cmd/root.go", "common/record/records", false},
		// A process group is ended by one implementation, which a
		// sandbox's refusal of a signal to a group does not stop: the
		// confiner's, which git, a program and a workspace's shell use.
		{"common/git/stop_unix.go", "common/confine", true},
		{"build/execution/program/program.go", "common/confine", true},
		{"common/git/git.go", "build/execution", false},
		{"common/runner/testservice/testservice.go", "core/plain", true},
		// The plugin host shows what a module printed as plain says
		// text from outside is shown; it reads no secret of the server's.
		{"build/engine/pluginhost/host.go", "core/plain", true},
		// What the command line prints names an entity as the SDK's one
		// reader and writer of references does, and asks no server.
		{"cli/internal/ui/plain/release.go", "sdk/go/entity", true},
		{"build/daemon/service/logs_test.go", "sdk/go/api/frontseat/build/v1alpha1/buildv1alpha1connect", true},
		// The specs are what nothing depends on: they use the rest, and
		// no component's code or test imports them back.
		{"build/daemon/service/logs_test.go", "specs/build", false},
		{"build/daemon/lifecycle/serve.go", "common/vcs/chosen", true},
		{"build/daemon/service/builds_test.go", "common/vcs/chosen", true},
		{"build/daemon/service/runs.go", "common/vcs/chosen", false},
		{"build/engine/pluginhost/host.go", "core/page", false},
		// What a test is told of its repository is said by the host and
		// read by the test support, and a test of the host holds the two
		// to one name; the host itself imports no test support.
		{"build/execution/stage/source_test.go", "internal/testing/testmodule", true},
		{"build/execution/stage/stage.go", "internal/testing/testmodule", false},
		// What a runner gives an action is measured through the confiner.
		// The server asks again until what it asks is done by one loop;
		// a package that waits on nothing does not import it.
		{"build/daemon/service/build.go", "core/poll", true},
		{"build/engine/pluginhost/host.go", "core/poll", false},
		{"core/poll/poll.go", "build/daemon/service", false},
		// A value of the API's enums is said by the SDK's one function,
		// which the command line and the server import without the
		// SDK's client; it imports nothing of the SDK's client.
		{"build/daemon/service/runs.go", "sdk/go/enum", true},
		{"cli/internal/ui/plain/plain.go", "sdk/go/enum", true},
		{"cli/internal/cmd/list.go", "sdk/go/enum", true},
		{"cli/internal/cmd/query.go", "sdk/go/enum", true},
		{"cli/internal/machine/token.go", "sdk/go/bearer", true},
		{"cli/internal/machine/token.go", "sdk/go/internal/transport", false},
		// The shared libraries moved from the server are each one thing.
		{"common/runner/testservice/testservice.go", "core/image", true},
		{"common/runner/testservice/testservice.go", "build/engine/model", false},
		{"core/plain/plain.go", "common/runner/testservice", false},
		{"sdk/go/buildclient/build.go", "sdk/go/testdata/bridge", false},
		{"build/engine/catalog/catalog.go", "build/engine/pluginhost", false},
		{"build/engine/plan/generated.go", "build/engine/pattern", true},
		{"build/engine/graph/project.go", "build/engine/pattern", true},
		{"build/engine/plan/generated.go", "build/engine/pluginhost", false},
		{"build/execution/executor.go", "build/engine/plan", false},
		{"build/daemon/service/runs.go", "build/execution/schedule", false},
		{"sdk/go/build_test.go", "specs/buildtest", false},
		{"core/telemetry/trace.go", "build/daemon/service", false},
		{"build/daemon/service/graph_service.go", "build/engine/wire", true},
		{"sdk/go/buildclient/build.go", "build/engine/wire", false},
		{"build/engine/graph/graph.go", "build/engine/plan", false},
		{"build/engine/graph/graph_test.go", "build/engine/plan", false},
		{"build/engine/evaluate/evaluate.go", "build/execution", false},
		{"build/engine/release/plan.go", "common/vcs", true},
		{"build/engine/release/plan.go", "build/engine/pluginhost", false},
		{"build/engine/evaluate/evaluate.go", "build/engine/pluginhost", true},
		{"build/execution/run/run.go", "build/daemon/service", false},
		{"specs/build/builds_test.go", "specs/buildtest", false},
		{"specs/build/support_test.go", "specs/buildtest", true},
		{"build/daemon/lifecycle/serve.go", "build/engine/pluginhost", false},
		{"build/daemon/lifecycle/serve.go", "build/daemon/settings", true},
		{"build/daemon/lifecycle/serve.go", "common/record/manifest", true},
		{"build/daemon/lifecycle/serve.go", "build/daemon/service", true},
		{"cli/internal/machine/builder.go", "build/daemon/lifecycle", true},
		{"cli/internal/machine/directory.go", "common/record/manifest", true},
		{"cli/internal/cmd/daemon.go", "build/daemon/lifecycle", true},
		{"build/daemon/settings/settings.go", "build/daemon/service", true},
		{"build/daemon/settings/settings.go", "common/record/buildfile", true},
		{"common/record/buildfile/buildfile.go", "common/record/records", true},
		{"common/record/buildfile/buildfile.go", "build/daemon/service", false},
		{"build/daemon/service/service.go", "build/engine/pluginhost/conformance", false},
		{"build/engine/pluginhost/host_test.go", "build/engine/pluginhost/conformance", true},
		{"build/engine/evaluate/catalog_rewrite_test.go", "build/engine/pluginhost/conformance", true},
		{"build/engine/evaluate/evaluate.go", "build/engine/pluginhost/conformance", false},
		{"build/engine/config/config_test.go", "build/engine/pluginhost/conformance", false},
		{"build/engine/config/config_test.go", "build/engine/pluginhost/pluginhosttest", true},
		{"build/engine/pluginhost/host_test.go", "build/engine/pluginhost/pluginhosttest", true},
		{"build/engine/pluginhost/host.go", "build/engine/pluginhost/pluginhosttest", false},
		{"build/engine/config/config.go", "build/engine/pluginhost/pluginhosttest", false},
		// A test program is told where it keeps compiled plugins by the
		// host's test support, which knows nothing of evaluation.
		{"build/engine/pluginhost/pluginhosttest/kept.go", "build/engine/pluginhost", true},
		{"build/engine/pluginhost/pluginhosttest/kept.go", "build/engine/evaluate", false},
		// What reads the catalog files finds them by the name the catalog
		// says once, and knows nothing of how a graph is evaluated.
		{"build/engine/config/config.go", "build/engine/catalog", true},
		{"build/engine/config/config.go", "build/engine/evaluate", false},
		{"build/daemon/service/history_test.go", "sdk/go/internal/transport", false},
		// The architecture test is a spec: it reads the catalog's
		// references with the one parser of them, and starts nothing.
		{"specs/architecture/catalog_test.go", "sdk/go/entity", true},
		{"specs/architecture/catalog_test.go", "build/engine/model", false},
		{"build/daemon/service/retained_session_test.go", "build/engine/catalog/catalogtest", true},
		{"build/engine/evaluate/retained_projection_test.go", "build/engine/catalog/catalogtest", true},
		{"build/engine/catalog/catalog.go", "build/engine/catalog/catalogtest", false},
		{"build/daemon/service/graph_service.go", "build/engine/catalog/catalogtest", false},
		{"build/daemon/service/builds_test.go", "build/execution/tools/toolstest", true},
		{"build/execution/tools/budget_test.go", "build/execution/tools/toolstest", true},
		{"build/execution/tools/tools.go", "build/execution/tools/toolstest", false},
		{"build/daemon/service/runs.go", "build/execution/tools/toolstest", false},
		// The test grid says an action's key, of the action as the build
		// stages it, and knows nothing of what stages it.
		{"build/execution/reapi/reapitest/answering.go", "build/execution", true},
		{"build/execution/reapi/reapitest/answering.go", "build/execution/stage", false},
		{"build/execution/schedule/schedule_test.go", "build/engine/plan/plantest", true},
		{"build/engine/plan/needs_test.go", "build/engine/plan/plantest", true},
		{"build/execution/schedule/schedule.go", "build/engine/plan/plantest", false},
		// How a grid is asked is said once, to the daemon's two dials, by
		// the daemon that was told; nothing that stages or runs an action
		// knows of it.
		{"build/execution/reapi/reapi.go", "build/execution/access", true},
		{"build/execution/download/download.go", "build/execution/access", true},
		{"build/daemon/service/build.go", "build/execution/access", true},
		{"build/execution/stage/stage.go", "build/execution/access", false},
		// Staging asks the grid for what a plugin reads of a run where the
		// contract says its tool writes it (pluginhost.ResultSources).
		{"build/execution/stage/stage.go", "build/engine/pluginhost", true},
		{"build/execution/run/run.go", "build/engine/pluginhost", false},
		{"build/execution/tools/tools.go", "build/execution/access", false},
		{"build/execution/access/access.go", "build/execution", false},
		{"build/daemon/lifecycle/serve.go", "build/execution/access", false},
		// Evaluation writes the source groups of the actions it plans.
		{"build/engine/evaluate/evaluate.go", "build/engine/pattern", true},
		{"build/execution/schedule/schedule.go", "build/engine/pattern", false},
		{"build/daemon/service/runs.go", "build/engine/pattern", false},
	} {
		if got := permits(c.file, module+"/"+c.dependency); got != c.allowed {
			t.Errorf("%s -> %s: allowed=%v, want %v", c.file, c.dependency, got, c.allowed)
		}
	}
}

func TestEscapedImportsCannotBypassOwnership(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	dir := filepath.Join(root, "client")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	// Go permits escapes in import literals; the checker must inspect their value.
	source := "package client\nimport _ \"github.com/frontseat-dev/frontseat/server/internal/\\x62uild\"\n"
	if err := os.WriteFile(filepath.Join(dir, "bad.go"), []byte(source), 0644); err != nil {
		t.Fatal(err)
	}
	got := importsUnder(t, root, dir)["client/bad.go"]
	if len(got) != 1 || permits("client/bad.go", got[0]) {
		t.Fatalf("escaped forbidden import accepted: %v", got)
	}
}

func TestPublicSignatureControlsFollowAliasesAndValues(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, source string
		leaks        bool
	}{
		{"direct", "type Public struct {Value model.Private}", true},
		{"hidden alias", "type hidden = model.Private; type Public struct {Value hidden}", true},
		{"alias chain return", "type first = model.Private; type second = first; func Public() second {panic(0)}", true},
		{"inferred variable", "var hidden = model.Private{}; var Public = hidden", true},
		{"inferred call", "func hidden() model.Private {panic(0)}; var Public = hidden()", true},
		{"private field", "type Public struct {hidden model.Private}", false},
		{"recursive public value", "type Public struct {Next *Public; Name string}", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			file, err := parser.ParseFile(token.NewFileSet(), "entry.go", "package entry\nimport model \"github.com/frontseat-dev/frontseat/build/engine/model\"\n"+tc.source, 0)
			if err != nil {
				t.Fatal(err)
			}
			if got := len(publicLeaks([]*ast.File{file})) > 0; got != tc.leaks {
				t.Fatalf("leaks=%v, want %v", got, tc.leaks)
			}
		})
	}
}
