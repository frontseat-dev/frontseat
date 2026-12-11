package pluginhost_test

import (
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost/pluginhosttest"
	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost/conformance"
	"github.com/frontseat-dev/frontseat/testsupport/testmodule"
	"google.golang.org/protobuf/proto"
)

// Every plugin directory must register real ecosystem fixtures. Adding a plugin
// without these shared API checks fails validation rather than silently skipping it.
func pluginFixtures(t *testing.T) map[string]conformance.Fixture {
	goReport, goFindings := expectedGoReport()
	return map[string]conformance.Fixture{
		"apko":              apkoFixture(t),
		"backstage":         backstageFixture(t),
		"openapi":           openapiFixture(t),
		"openapi-generator": generatorFixture(t),
		"buf":               bufFixture(t),
		"helm":              helmFixture(t),
		"cargo":             cargoFixture(t),
		"container":         containerFixture(t),
		"crossplane":        crossplaneFixture(t),
		"dotnet":            dotnetFixture(t),
		"gib":               gibFixture(t),
		"uv":                uvFixture(),
		"pnpm":              pnpmFixture(),
		"pytest":            pytestFixture(),
		"maven":             mavenFixture(t),
		"postgres":          postgresFixture(t),
		"npm":               npmFixture(t),
		"jest":              jestFixture(),
		"typescript":        typescriptFixture(t),
		"esbuild":           esbuildFixture(),
		"tsdown":            tsdownFixture(),
		"vite":              viteFixture(),
		"angular":           angularFixture(),
		"yarn":              yarnFixture(),
		"release":           releaseFixture(),
		"github":            githubFixture(),
		"go": {
			ABI: 37, Description: &pluginv1.DescribeResponse{Name: "go", Interests: []string{"**/go.mod", "**/go.sum", "**/*.go", "!**/testdata/**"}, Options: []*pluginv1.OptionDeclaration{{Name: "test-timeout", Default: &typev1.OptionValue{Value: &typev1.OptionValue_StringValue{StringValue: "10m"}}, EntitySettable: true}, {Name: "test-shards", Default: &typev1.OptionValue{Value: &typev1.OptionValue_IntValue{IntValue: 1}}, EntitySettable: true}, {Name: "tags", Default: &typev1.OptionValue{Value: &typev1.OptionValue_StringListValue{StringListValue: &typev1.OptionValue_StringList{}}}, EntitySettable: true}, {Name: "version", Default: &typev1.OptionValue{Value: &typev1.OptionValue_StringListValue{StringListValue: &typev1.OptionValue_StringList{}}}, EntitySettable: true}}},
			Name: "go", Source: fixtureSource(t, "go", "valid"),
			Absent: files{}, Malformed: fixtureSource(t, "go", "malformed"), ErrorCode: "INVALID_MANIFEST",
			Projects:       []*pluginv1.Project{{Root: "app", Name: "example.com/hello", Kind: "go-module", Manifest: "app/go.mod", Actions: slices.Concat(expectedGoStandardLibrary(), expectedGoEvaluations()), InputSets: []*pluginv1.InputSet{{Name: "listed", AcceptsGenerated: true, Inputs: []*pluginv1.Input{{Kind: &pluginv1.Input_SourceAll{SourceAll: "**"}}}}, {Name: "sources", AcceptsGenerated: true, Inputs: []*pluginv1.Input{pluginhost.SourceInput("go.mod"), pluginhost.SourceInput("go.sum"), pluginhost.SourceInput("**/*.go"), pluginhost.SourceInput("**/*.s"), pluginhost.SourceInput("**/*.h"), pluginhost.SourceInput("**/*.syso"), pluginhost.SourceInput("!**/testdata/**")}}, {Name: "module", AcceptsGenerated: true, Inputs: []*pluginv1.Input{pluginhost.SourceInput("go.mod"), pluginhost.SourceInput("go.sum"), pluginhost.SourceInput("**/*.go"), pluginhost.SourceInput("**/*.s"), pluginhost.SourceInput("**/*.h"), pluginhost.SourceInput("**/*.syso"), pluginhost.SourceInput("!**/testdata/**"), pluginhost.SourceInput("!**/*_test.go")}}, {Name: "formatted", AcceptsGenerated: true, Inputs: []*pluginv1.Input{pluginhost.SourceInput("**/*.go"), pluginhost.SourceInput("!**/testdata/**")}}}, Provides: []*pluginv1.Provision{{Coordinate: &pluginv1.Coordinate{Ecosystem: "go", Name: "example.com/hello"}, Sources: "module"}}, Requires: []*pluginv1.Requirement{{Coordinate: &pluginv1.Coordinate{Ecosystem: "go", Name: "example.com/dep"}, Origin: &pluginv1.Origin{Path: "app/go.mod", Line: 5}, Version: "v0.0.0"}}}},
			Reads:          []conformance.Observation{{Import: "read", Argument: "app/go.mod", Found: true}, {Import: "read", Argument: "app/go.sum", Found: false}, {Import: "glob", Argument: "**/go.mod\x00!**/testdata/**", Directory: "app", Found: true}},
			Files:          []*pluginv1.File{{Path: "app/go.work", Content: []byte("go 1.27.3\n\nuse .\n\nreplace (\n\texample.com/dep => ./.frontseat/go/example.com/dep\n)\n")}},
			Analyze:        &pluginv1.AnalyzeRequest{Roots: []string{"app"}, Context: &pluginv1.Context{Profile: typev1.Profile_PROFILE_DEVELOPMENT, Options: map[string]*typev1.OptionValue{"test-timeout": &typev1.OptionValue{Value: &typev1.OptionValue_StringValue{StringValue: "10m"}}, "test-shards": &typev1.OptionValue{Value: &typev1.OptionValue_IntValue{IntValue: 1}}, "tags": &typev1.OptionValue{Value: &typev1.OptionValue_StringListValue{StringListValue: &typev1.OptionValue_StringList{}}}, "version": &typev1.OptionValue{Value: &typev1.OptionValue_StringListValue{StringListValue: &typev1.OptionValue_StringList{}}}}}},
			InvalidArrange: &pluginv1.ArrangeRequest{Root: "app", Context: goContext()}, ArrangeErrorCode: "UNPINNED_TOOL", ArrangeErrorPath: "app/go.mod",
			Report:   goReport,
			Findings: goFindings,
			Arrange:  &pluginv1.ArrangeRequest{Root: "app", Context: &pluginv1.Context{Profile: typev1.Profile_PROFILE_DEVELOPMENT, Options: goContext().Options, Tools: map[string]string{"go": "1.27.3"}}, Actions: []string{"compile"}, Handed: []*pluginv1.Handoff{{Coordinate: &pluginv1.Coordinate{Ecosystem: "go", Name: "example.com/dep"}, Into: ".frontseat/go/example.com/dep"}}},
		},
	}
}

func TestEveryPluginConforms(t *testing.T) {
	t.Parallel()
	fixtures := pluginFixtures(t)
	root, err := testmodule.Root()
	if err != nil {
		t.Fatal(err)
	}
	manifests, err := filepath.Glob(filepath.Join(root, "plugins", "*", "Cargo.toml"))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, manifest := range manifests {
		names = append(names, filepath.Base(filepath.Dir(manifest)))
	}
	if err := conformance.ValidateFixtures(names, fixtures); err != nil {
		t.Fatal(err)
	}
	for _, manifest := range manifests {
		name := filepath.Base(filepath.Dir(manifest))
		fixture, ok := fixtures[name]
		if !ok {
			t.Fatalf("plugin %s has no shared conformance fixture", name)
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var err error
			fixture.Module, err = testmodule.Plugin(name)
			if err != nil {
				t.Fatal(err)
			}
			conformance.Run(t, fixture)
		})
	}
}

// The fixture spells the commands out independently of the Rust
// implementation: the go command asked what the module is made of, on
// each worker's platform, given the module's directory.
func expectedGoEvaluations() []*pluginv1.Action {
	asked := `-f=D{{.Dir}}{{"\x00"}}N{{.Name}}{{"\x00"}}{{if .GoFiles}}I{{.ImportPath}}{{"\x00"}}{{end}}` +
		`{{range .EmbedFiles}}E{{.}}{{"\x00"}}{{end}}` +
		`{{range .TestGoFiles}}F{{.}}{{"\x00"}}{{end}}` +
		`{{range .XTestGoFiles}}F{{.}}{{"\x00"}}{{end}}` +
		`{{range .TestEmbedPatterns}}T{{.}}{{"\x00"}}{{end}}` +
		`{{range .XTestEmbedPatterns}}T{{.}}{{"\x00"}}{{end}}`
	var evaluations []*pluginv1.Action
	for _, arch := range []string{"amd64", "arm64"} {
		evaluations = append(evaluations, &pluginv1.Action{
			Name:    "evaluate/linux-" + arch,
			Command: &pluginv1.Command{Arguments: []string{"go", "list", "-e", "-find", asked, "./..."}, Environment: map[string]string{"GOOS": "linux", "GOARCH": arch, "CGO_ENABLED": "0", "GOPROXY": "off", "GOSUMDB": "off", "GOWORK": "off", "MISE_GO_SET_GOBIN": "false"}},
			Inputs:  []*pluginv1.Input{pluginhost.SetInput("listed")},
			Tools:   []string{"go"},
			Kind:    &pluginv1.Action_Evaluate{Evaluate: &pluginv1.Evaluate{Result: &pluginv1.ResultSource{Source: &pluginv1.ResultSource_Stdout{Stdout: &pluginv1.StandardOutput{}}}}},
		})
	}
	// And what the module is built of, whole, for the platform it is
	// vetted for one package at a time: every package of it and its tests
	// and every one they are built with, under no workspace, as none is
	// above it, over the whole repository; Plan is handed the test mains
	// the go command generates in the cache it is told.
	q := func(letter, value string) string { return letter + value + `{{"\x00"}}` }
	graph := `-f=` + q("P", "{{.ImportPath}}") + `{{if .ForTest}}` + q("Q", "{{.ForTest}}") + `{{end}}` +
		q("N", "{{.Name}}") + `{{if .Standard}}` + q("S", "") + `{{end}}` +
		`{{if .Incomplete}}` + q("!", "") + `{{end}}{{with .Error}}` + q("x", "{{.Err}}") + `{{end}}` +
		`{{with .Module}}` + q("M", "{{.Path}}") + `{{if .Version}}` + q("V", "{{.Version}}") + `{{end}}` +
		`{{if .Main}}` + q("m", "") + `{{end}}{{if .GoVersion}}` + q("G", "{{.GoVersion}}") + `{{end}}` +
		`{{with .Replace}}` + q("R", "{{.Path}}") + `{{end}}{{end}}` +
		`{{if not .Standard}}{{range .Imports}}` + q("I", "{{.}}") + `{{end}}{{end}}` +
		`{{if and .Module .Module.Main}}` + q("D", "{{.Dir}}") + q("O", "{{context.GOOS}}/{{context.GOARCH}}") +
		`{{range .GoFiles}}` + q("g", "{{.}}") + `{{end}}` +
		`{{range .IgnoredGoFiles}}` + q("i", "{{.}}") + `{{end}}{{range .IgnoredOtherFiles}}` + q("i", "{{.}}") + `{{end}}` +
		`{{range .SFiles}}` + q("a", "{{.}}") + `{{end}}{{range .CgoFiles}}` + q("a", "{{.}}") + `{{end}}` +
		`{{range .SysoFiles}}` + q("a", "{{.}}") + `{{end}}{{range .CFiles}}` + q("a", "{{.}}") + `{{end}}` +
		`{{range $k, $v := .ImportMap}}` + q("X", "{{$k}} {{$v}}") + `{{end}}` +
		`{{range .EmbedPatterns}}` + q("e", "{{.}}") + `{{end}}` +
		`{{range .TestEmbedPatterns}}` + q("t", "{{.}}") + `{{end}}{{range .XTestEmbedPatterns}}` + q("t", "{{.}}") + `{{end}}` +
		`{{range .EmbedFiles}}` + q("E", "{{.}}") + `{{end}}` +
		`{{if eq .Name "main"}}` + q("B", "{{.DefaultGODEBUG}}") + `{{end}}{{end}}`
	// First what the go command is told that is built otherwise apart,
	// and each file that sets a //go:debug, which it lists as nothing.
	graphTold := "set -e\n" +
		"go env GOFLAGS GOAMD64 GOARM64 GOEXPERIMENT GOFIPS140 GOVERSION > \"$HOME/told\"\n" +
		"while IFS= read -r told; do printf 'F%s\\0' \"$told\"; done < \"$HOME/told\"\n" +
		"find . -name '*.go' -type f -exec grep -lE '^//go:debug' {} + > \"$HOME/debugged\" || [ $? -eq 1 ]\n" +
		"while IFS= read -r file; do printf 'Y%s\\0' \"$file\"; done < \"$HOME/debugged\"\n" +
		"rm -f \"$HOME/told\" \"$HOME/debugged\"\n" +
		"exec \"$@\"\n"
	return append(evaluations, &pluginv1.Action{
		Name:    "evaluate/graph/linux-amd64",
		Command: &pluginv1.Command{Arguments: []string{"sh", "-c", graphTold, "graph", "go", "list", "-e", "-deps", "-test", graph, "./..."}, Environment: map[string]string{"GOOS": "linux", "GOARCH": "amd64", "CGO_ENABLED": "0", "GOPROXY": "off", "GOSUMDB": "off", "GOWORK": "off", "MISE_GO_SET_GOBIN": "false", "GODEBUG": "goindex=0", "GOCACHE": "app/_evaluated"}},
		Inputs:  []*pluginv1.Input{{Kind: &pluginv1.Input_Repository{Repository: &pluginv1.WholeRepository{}}}, pluginhost.SetInput("listed")},
		Tools:   []string{"go"},
		Kind:    &pluginv1.Action_Evaluate{Evaluate: &pluginv1.Evaluate{Result: &pluginv1.ResultSource{Source: &pluginv1.ResultSource_Stdout{Stdout: &pluginv1.StandardOutput{}}}, Directory: "_evaluated", Files: []string{"**/*-d"}}},
	})
}

// The standard library, compiled as the module's layers compile what
// it is built with, plain, unoptimized for a development build and for
// the platform the module is vetted for one package at a time: each
// a shared build, which belongs to no module and reaches no network,
// told nothing of the module, compiled where none is, and made alike as
// every layer's cache is.
func expectedGoStandardLibrary() []*pluginv1.Action {
	std := func(name string, flags ...string) *pluginv1.Action {
		return &pluginv1.Action{
			Name: name, Command: &pluginv1.Command{Arguments: append([]string{"sh", "-c", standardAlike, name, "-tags=", "go", "build", "-trimpath", "-tags="}, flags...), Environment: map[string]string{"CGO_ENABLED": "0", "GODEBUG": "goindex=0"}},
			Outputs: []*pluginv1.Output{{Path: "~/.cache/go-build/"}}, Tools: []string{"go"}, Kind: &pluginv1.Action_SharedBuild{SharedBuild: &pluginv1.SharedBuild{}},
		}
	}
	// And for the platform the module is vetted for one package at a
	// time, told it.
	apart := std("compile/std-linux-amd64")
	apart.Command.Environment["GOOS"], apart.Command.Environment["GOARCH"] = "linux", "amd64"
	return []*pluginv1.Action{std("compile/std"), std("compile/std-unoptimized", "-gcflags=all=-N -l"), apart}
}

// What the Go plugin plans of the conformance fixture's module from what
// the go command says of it on each worker (pluginhosttest.GoListed),
// spelled out independently of the Rust implementation.
func TestTheGoPluginPlansTheConformanceModuleFromWhatTheGoCommandSays(t *testing.T) {
	t.Parallel()
	planned := plannedGoModule(t, goContext(), expectedGoPlan())
	// It keeps what analysis said, and hands beside it the files its
	// packages embed: none, here.
	if kept := planned.GetPlannedInterface().GetKeep(); kept == nil || !proto.Equal(kept, &pluginv1.KeepInterface{}) {
		t.Errorf("the plan says %v of the module's interface, want it kept, handing no file", planned.GetPlannedInterface())
	}
}

// Where the module ships for a platform, the Go plugin plans besides
// what the module is built with compiled for that platform, as what
// the worker's platform is and told the platform, and a package of its
// program for it, which is given that and the module as its compile is.
// The control is the plan above, of a module that ships for none.
func TestTheGoPluginPlansAPackageOverWhatItIsBuiltWithForItsPlatform(t *testing.T) {
	t.Parallel()
	want := expectedGoPlan()
	shipped := func(like *pluginv1.Action, name string) *pluginv1.Action {
		action := proto.Clone(like).(*pluginv1.Action)
		action.Name = name
		action.Command.Environment["GOOS"], action.Command.Environment["GOARCH"] = "linux", "arm64"
		return action
	}
	layer := shipped(want[1], "compile-dependencies-linux-arm64")
	// Compiled for a package, which vets nothing: it keeps nothing of
	// what vet learns; and the workspace's packages over it. It starts
	// from the standard library compiled for that platform.
	layer.Command.Arguments[2], layer.Command.Arguments[3] = alikeWhicheverRun, layer.Name
	layer.Inputs[1] = pluginhosttest.OutputInput("compile/std-linux-arm64")
	workspace := shipped(want[2], "compile-workspace-linux-arm64")
	workspace.Command.Arguments[2], workspace.Command.Arguments[3] = workspaceAlike, workspace.Name
	workspace.Inputs[1] = pluginhosttest.OutputInput(layer.Name)
	packaged := shipped(want[7], "package/hello-linux-arm64")
	packaged.Command.Arguments = []string{"go", "build", "-trimpath", "-o", "_package/hello-linux-arm64", "."}
	packaged.Inputs[len(packaged.Inputs)-1] = pluginhosttest.OutputInput(workspace.Name)
	packaged.Outputs = []*pluginv1.Output{{Path: "_package/hello-linux-arm64"}}
	packaged.Kind = &pluginv1.Action_Package{Package: &pluginv1.Package{}}
	want = slices.Concat(want[:5], []*pluginv1.Action{layer, workspace}, want[5:8], []*pluginv1.Action{packaged}, want[8:])
	asked := goContext()
	asked.Platforms = []string{"linux/arm64"}
	plannedGoModule(t, asked, want)
}

// plannedGoModule is what the Go plugin plans of the conformance
// fixture's module, asked so, held to the actions wanted.
func plannedGoModule(t *testing.T, asked *pluginv1.Context, want []*pluginv1.Action) *pluginv1.PlanResponse {
	t.Helper()
	source := fixtureSource(t, "go", "valid")
	planned, err := planGo(t, load(t), source, asked, "app")
	if err != nil {
		t.Fatal(err)
	}
	if len(planned.GetActions()) != len(want) {
		t.Fatalf("planned %d actions, want %d", len(planned.GetActions()), len(want))
	}
	for i, action := range planned.GetActions() {
		if !proto.Equal(action, want[i]) {
			t.Errorf("action %d is %v, want %v", i, action, want[i])
		}
	}
	return planned
}

// The actions planned of the conformance fixture's module.
func expectedGoPlan() []*pluginv1.Action {
	action := func(name string, args []string) *pluginv1.Action {
		return &pluginv1.Action{
			Name: name, Command: &pluginv1.Command{Arguments: args, Environment: map[string]string{"CGO_ENABLED": "0", "GOPROXY": "off", "GOSUMDB": "off", "MISE_GO_SET_GOBIN": "false"}}, Inputs: append([]*pluginv1.Input{pluginhost.SetInput("sources")}, pluginhosttest.AllDependencies(".frontseat/go/{name}")), Tools: []string{"go"}, Kind: &pluginv1.Action_Build{Build: &pluginv1.Build{}},
		}
	}
	// What the module is built with is listed where the module is
	// built, by the go command, whose listing a shell sorts and writes
	// as a module that stands in for this one: the packages by name,
	// and a go.mod that requires each module one is of.
	list := action("list-dependencies", []string{"sh", "-c", listing, "list-dependencies", "go", "list", "-e", "-deps", "-test", builtWithAsked, "./..."})
	list.Command.Environment["LC_ALL"] = "C"
	list.Outputs = []*pluginv1.Output{{Path: "~/built-with/"}, {Path: "~/built-with-workspace"}}
	// It is compiled from what was listed and nothing of the module,
	// into the go command's build cache, which a shell then makes the
	// same as any other run's: as every action but a development
	// compile compiles, and as that does. What lint and the tests'
	// compile are given holds, besides, what vet learnt of each package.
	layer := func(name, std string, flags ...string) *pluginv1.Action {
		script := alikeWhicheverRun
		if name == "compile-dependencies" {
			script = vettedAlike
		}
		return &pluginv1.Action{
			Name: name, Command: &pluginv1.Command{Arguments: append([]string{"sh", "-c", script, name, "-tags=", "go", "build", "-trimpath", "-tags="}, flags...), Environment: map[string]string{"CGO_ENABLED": "0", "GODEBUG": "goindex=0", "GOPROXY": "off", "GOSUMDB": "off", "GOWORK": "off", "MISE_GO_SET_GOBIN": "false"}},
			Inputs: []*pluginv1.Input{pluginhosttest.OutputInput("~/built-with/"), pluginhosttest.OutputInput(std)}, Outputs: []*pluginv1.Output{{Path: "~/.cache/go-build/"}}, Tools: []string{"go"}, Kind: &pluginv1.Action_Build{Build: &pluginv1.Build{}},
		}
	}
	plain, unoptimized := layer("compile-dependencies", "compile/std"), layer("compile-dependencies-unoptimized", "compile/std-unoptimized", "-gcflags=all=-N -l")
	// The module requires a module its go.sum does not lock, which the
	// workspace hands it: what it is built with of the workspace is
	// compiled over each, where the module is, under the workspace
	// arranged for it, of what was listed of it, the module's go.mod
	// (it has no go.sum) and the modules it is handed, and nothing else
	// of the module. The module's actions are given that.
	workspace := func(over *pluginv1.Action, name string) *pluginv1.Action {
		action := proto.Clone(over).(*pluginv1.Action)
		action.Name, action.Command.Arguments[3] = name, name
		action.Command.Arguments[2] = workspaceAlike
		delete(action.Command.Environment, "GOWORK")
		action.Inputs = []*pluginv1.Input{pluginhosttest.OutputInput("~/built-with-workspace"), pluginhosttest.OutputInput(over.Name), pluginhost.SourceInput("go.mod"), pluginhosttest.AllDependencies(".frontseat/go/{name}")}
		return action
	}
	plainWorkspace, unoptimizedWorkspace := workspace(plain, "compile-workspace"), workspace(unoptimized, "compile-workspace-unoptimized")
	lint := action("lint", []string{"go", "vet", "-trimpath", "./..."})
	lint.Kind = &pluginv1.Action_Check{Check: &pluginv1.Check{}}
	lint.Inputs = append(lint.Inputs, pluginhosttest.OutputInput("compile-workspace"))
	// gofmt reads the module's Go files, and is told nothing of the go
	// command's, which it does not run.
	format := &pluginv1.Action{
		Name: "format", Command: &pluginv1.Command{Arguments: []string{"gofmt", "-l", "."}}, Inputs: []*pluginv1.Input{pluginhost.SetInput("formatted")}, Tools: []string{"go"},
		Kind: &pluginv1.Action_Check{Check: &pluginv1.Check{Fix: &pluginv1.Command{Arguments: []string{"gofmt", "-w", "."}}, Rewrites: []string{"**/*.go"}}},
	}
	// A compile is given the module less its tests.
	compile := action("compile", []string{"go", "install", "-trimpath", "-gcflags=all=-N -l", "./..."})
	compile.Inputs[0] = pluginhost.SetInput("module")
	compile.Inputs = append(compile.Inputs, pluginhosttest.OutputInput("compile-workspace-unoptimized"))
	compile.Outputs = []*pluginv1.Output{{Path: "~/go/bin/", Optional: true}}
	// The programs of the tests of the packages the go command says have
	// tests on every worker, and a test for each of the two: its own
	// program, run in its package's directory, with its fixtures and
	// nothing a build is handed.
	build := action("compile-tests", []string{"go", "test", "-c", "-trimpath", "-o", "_tests/0/", ".", "./internal/ledger/..."})
	build.Inputs = append(build.Inputs, pluginhosttest.OutputInput("compile-workspace"))
	build.Outputs = []*pluginv1.Output{{Path: "_tests/0/hello.test"}, {Path: "_tests/0/ledger.test"}}
	own := action("test/.", []string{"./_tests/0/hello.test", "-test.paniconexit0", "-test.timeout=10m"})
	own.Kind = &pluginv1.Action_Test{Test: &pluginv1.Test{}}
	own.Inputs = []*pluginv1.Input{pluginhosttest.OutputInput("_tests/0/hello.test"), pluginhost.SourceInput("**"), pluginhost.SourceInput("!**/vendor/**"), pluginhost.SourceInput("!**/node_modules/**"), pluginhost.SourceInput("!internal/ledger/**"), pluginhost.SourceInput("testdata/**")}
	ledger := action("test/internal/ledger", []string{"../../_tests/0/ledger.test", "-test.paniconexit0", "-test.timeout=10m"})
	ledger.Kind = &pluginv1.Action_Test{Test: &pluginv1.Test{}}
	ledger.Command.Directory = "internal/ledger"
	ledger.Inputs = []*pluginv1.Input{pluginhosttest.OutputInput("_tests/0/ledger.test"), pluginhost.SourceInput("internal/ledger/**"), pluginhost.SourceInput("!internal/ledger/**/vendor/**"), pluginhost.SourceInput("!internal/ledger/**/node_modules/**"), pluginhost.SourceInput("internal/ledger/testdata/**")}

	// The fixture's one directory says package main: a program, which
	// is what its compile left where the go command keeps programs.
	run := &pluginv1.Action{
		Name:    "run/hello",
		Command: &pluginv1.Command{Arguments: []string{"~/go/bin/hello"}},
		Inputs:  []*pluginv1.Input{pluginhosttest.OutputInput("compile")},
		Kind:    &pluginv1.Action_Program{Program: &pluginv1.Program{}},
	}
	return []*pluginv1.Action{list, plain, plainWorkspace, unoptimized, unoptimizedWorkspace, lint, format, compile, build, own, ledger, run}
}

// What the Go plugin has a shell do, and asks the go command of each
// package a module is built with, as its actions say them.
const (
	listing        = "set -e\nat=$HOME/built-with\nmkdir -p \"$at\"\n\"$@\" > \"$at/listed\" || [ $? -eq 1 ]\nsort -u -o \"$at/listed\" \"$at/listed\"\nsed -n 's/^P //p' \"$at/listed\" > \"$at/packages\"\nversion=$(go env GOVERSION)\nprintf 'module frontseat.invalid/built-with\\n\\ngo %s\\n\\n' \"${version#go}\" > \"$at/go.mod\"\nsed -n 's/^M /require /p' \"$at/listed\" >> \"$at/go.mod\"\nsed -n 's/^W //p' \"$at/listed\" > \"$HOME/built-with-workspace\"\nrm \"$at/listed\"\nif [ -f go.sum ]; then cp go.sum \"$at/go.sum\"; fi\n"
	builtWithAsked = "-f={{if not .ForTest}}{{if not .Incomplete}}{{if .Standard}}{{if ne (printf \"%.7s\" .ImportPath) \"vendor/\"}}P {{.ImportPath}}{{end}}{{else}}{{with .Module}}{{if not .Main}}{{if not .Replace}}P {{$.ImportPath}}{{\"\\n\"}}M {{.Path}} {{.Version}}{{else}}W {{$.ImportPath}}{{end}}{{end}}{{end}}{{end}}{{end}}{{end}}"
	// What compiles what the module is built with, in two parts: what
	// is between them, in the one lint and the tests' compile are
	// given, vets each package compiled, as each of those vets.
	compiling         = "set -e\ncache=$HOME/.cache/go-build\nmkdir -p \"$cache\"; export GOCACHE=\"$cache\"\ntouch -t 200001020000 \"$HOME/given\"\ntags=$1; shift\n"
	fromOutside       = "date +%s > \"$cache/trim.txt\"\ncd \"$HOME/built-with\"\nlisted=packages\n"
	compiled          = "if [ -s \"$listed\" ]; then xargs sh -c '\"$@\" || [ $? -eq 1 ]' \"$0\" go list -e \"$tags\" -f '{{if not .Incomplete}}{{.ImportPath}}{{end}}' < \"$listed\" > \"$HOME/loadable\"; fi\nif [ -s \"$listed\" ]; then xargs sh -c '\"$@\" || [ $? -eq 1 ]' \"$0\" \"$@\" < \"$HOME/loadable\"; fi\n"
	compiledApart     = compiling + fromOutside + compiled
	madeAlike         = "rm -f \"$HOME/loadable\"\nfind \"$cache\" -type f -name '*-a' -newer \"$HOME/given\" -exec sed -i.was 's/.\\{20\\}$/                   0/' {} +\nfind \"$cache\" -type f -name '*-a.was' -exec rm -f {} +\nrm -f \"$cache/trim.txt\" \"$HOME/given\"\nunread=$(find \"$cache\" -type f -name '*-a' -exec sh -c 'grep -L -x \"$0\" \"$@\" || [ $? -eq 1 ]' 'v1 [0-9a-f]\\{64\\} [0-9a-f]\\{64\\} [ 0-9]\\{20\\}                    0' {} +)\nif [ -n \"$unread\" ]; then echo \"$0: an entry of the go command's build cache is not as it is known to write one, so none is left: $unread\" >&2; rm -rf \"$cache\"; mkdir \"$cache\"; fi\n"
	vetted            = "if [ -s \"$HOME/loadable\" ]; then\nv=$HOME/vetted; rm -rf \"$v\"; mkdir \"$v\"\ncp go.mod \"$v/go.mod\"\nif [ -f go.sum ]; then cp go.sum \"$v/go.sum\"; fi\nprintf 'package vetted\\n' > \"$v/vetted_test.go\"; printf 'package vetted\\n' > \"$v/vetted.go\"\nsed -e '/^internal$/d' -e '/^internal\\//d' -e '/\\/internal$/d' -e '/\\/internal\\//d' -e 's/.*/import _ \"&\"/' \"$HOME/loadable\" >> \"$v/vetted.go\"\nbare=${tags#-tags=}; if [ -n \"$bare\" ]; then set -- -tags \"$bare\"; else set --; fi\ncd \"$v\"\ngo vet -trimpath \"$@\" . || [ $? -eq 1 ]\ngo test -c -trimpath \"$@\" -o \"$HOME/vetted-tests/\" . || [ $? -eq 1 ]\ncd \"$HOME\"; rm -rf \"$v\" \"$HOME/vetted-tests\"\nfi\n"
	inWorkspace       = "date +%s > \"$cache/trim.txt\"\nlisted=$HOME/built-with-workspace\n"
	standard          = "cd \"$HOME\"\nGOWORK=off \"$@\" std || [ $? -eq 1 ]\nlisted=\n"
	alikeWhicheverRun = compiledApart + madeAlike
	vettedAlike       = compiledApart + vetted + madeAlike
	workspaceAlike    = compiling + inWorkspace + compiled + madeAlike
	standardAlike     = compiling + standard + compiled + madeAlike
)

// arrangingNothing is the fixture of a plugin that arranges nothing:
// asked to arrange the project at app, it gives no file, and asked for an
// arrangement it does not serve, it refuses it by name.
func arrangingNothing(context *pluginv1.Context, fixture conformance.Fixture) conformance.Fixture {
	fixture.Arrange = &pluginv1.ArrangeRequest{Context: context, Root: "app"}
	fixture.Files = []*pluginv1.File{}
	fixture.InvalidArrange = &pluginv1.ArrangeRequest{Context: context, Root: "app", Actions: []string{"invented"}}
	fixture.ArrangeErrorCode = "UNSUPPORTED_ARRANGEMENT"
	return fixture
}

// vetFailed asks the Go plugin what the lint of the module at app found,
// where vet printed this and failed.
func vetFailed(stderr string) *pluginv1.ReportRequest {
	return &pluginv1.ReportRequest{
		Context: &pluginv1.Context{Profile: typev1.Profile_PROFILE_DEVELOPMENT, Options: goContext().Options, Tools: map[string]string{"go": "1.27.3"}},
		Root:    "app",
		Action:  "lint",
		Of:      checkRun(1, nil, []byte(stderr)),
	}
}

// checkRun is a check that ended by code and printed stdout and stderr,
// as a plugin is asked what it found.
func checkRun(code int32, stdout, stderr []byte) *pluginv1.ReportRequest_Check {
	return &pluginv1.ReportRequest_Check{Check: &pluginv1.CheckRun{ExitCode: code, Stdout: stdout, Stderr: stderr}}
}

// What vet printed of the fixture's module, and what the plugin says it
// found: spelled out independently of the Rust implementation.
func expectedGoReport() (*pluginv1.ReportRequest, []*typev1.Diagnostic) {
	request := vetFailed("# example.com/hello\n./main.go:6:14: fmt.Printf format %d has arg \"x\" of wrong type string\nvet: typecheck failed\n")
	return request, []*typev1.Diagnostic{{
		RuleId:         "go/vet",
		Message:        "fmt.Printf format %d has arg \"x\" of wrong type string",
		SourceLocation: &typev1.SourceLocation{Path: "app/main.go", Line: 6},
		Help:           "Fix what vet reports; see `go doc cmd/vet`.",
	}}
}

// All plugin fixture source is loaded the same way. The Go host's existing
// in-memory Source supplies tracked reads and its production glob matcher.
func fixtureSource(t testing.TB, plugin, name string) files {
	t.Helper()
	root, err := testmodule.Root()
	if err != nil {
		t.Fatal(err)
	}
	disk := os.DirFS(filepath.Join(root, "plugins", plugin, "testdata", name))
	out := files{}
	err = fs.WalkDir(disk, ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		raw, err := fs.ReadFile(disk, path)
		if err == nil {
			out[path] = string(raw)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}
func TestConformanceInventoryRejectsMissingPluginsAndMethods(t *testing.T) {
	t.Parallel()
	fixtures := pluginFixtures(t)
	if err := conformance.ValidateFixtures([]string{"go", "backstage", "buf", "cargo", "release", "apko", "container", "crossplane", "postgres", "npm", "yarn", "jest", "github", "helm", "dotnet", "gib", "pnpm", "uv", "pytest", "typescript", "esbuild", "tsdown", "vite", "angular", "maven", "openapi", "openapi-generator"}, fixtures); err != nil {
		t.Fatal(err)
	}
	for _, names := range [][]string{{"go", "unregistered"}, {"unregistered"}, nil} {
		if err := conformance.ValidateFixtures(names, fixtures); err == nil {
			t.Fatalf("accepted plugin inventory %v", names)
		}
	}
	// A plugin that reads no file's content has no malformed source; one
	// that reads one must have, and neither names an error without one.
	unread := fixtures["github"]
	unread.Reads = append(unread.Reads, conformance.Observation{Import: "read", Argument: "frontseat.yaml", Found: true})
	named := fixtures["github"]
	named.ErrorCode = "INVALID_MANIFEST"
	for what, f := range map[string]conformance.Fixture{"a read with no malformed source": unread, "an error with no malformed source": named} {
		if err := conformance.ValidateFixtures([]string{"github"}, map[string]conformance.Fixture{"github": f}); err == nil || !strings.Contains(err.Error(), "Analyze") {
			t.Fatalf("%s was accepted, or refused otherwise: %v", what, err)
		}
	}
	for _, method := range []string{"Describe", "Analyze", "Arrange", "Arrange error"} {
		t.Run(method, func(t *testing.T) {
			f := fixtures["go"]
			switch method {
			case "Describe":
				f.Description = nil
			case "Analyze":
				f.Analyze = nil
			case "Arrange":
				f.Arrange = nil
			case "Arrange error":
				f.InvalidArrange = nil
			}
			err := conformance.ValidateFixtures([]string{"go"}, map[string]conformance.Fixture{"go": f})
			if err == nil || !strings.Contains(err.Error(), strings.Fields(method)[0]) {
				t.Fatalf("missing %s coverage accepted or wrong refusal: %v", method, err)
			}
		})
	}
}

// A strategy plugin's fixture is refused where a plugin that did nothing
// could pass it: a strategy it says and is never asked, asked only what
// it answers one way, never refused, or dressed as a plugin with a source.
func TestAStrategyFixtureThatProvesTooLittleIsRefused(t *testing.T) {
	t.Parallel()
	sound := func() conformance.Fixture { return releaseFixture() }
	valid := func(f conformance.Fixture) error {
		return conformance.ValidateFixtures([]string{"release"}, map[string]conformance.Fixture{"release": f})
	}
	if err := valid(sound()); err != nil {
		t.Fatalf("the release plugin's fixture was refused, so this test proves nothing: %v", err)
	}
	branches := func(f conformance.Fixture, keep func(conformance.BranchCase) bool) []conformance.BranchCase {
		var out []conformance.BranchCase
		for _, c := range f.Branches {
			if keep(c) {
				out = append(out, c)
			}
		}
		return out
	}
	versions := func(f conformance.Fixture, keep func(conformance.VersionCase) bool) []conformance.VersionCase {
		var out []conformance.VersionCase
		for _, c := range f.Versions {
			if keep(c) {
				out = append(out, c)
			}
		}
		return out
	}
	for name, change := range map[string]func(*conformance.Fixture){
		"no branch that releases": func(f *conformance.Fixture) {
			f.Branches = branches(*f, func(c conformance.BranchCase) bool { return !c.Want.GetReleases() })
		},
		"no branch that releases nothing": func(f *conformance.Fixture) {
			f.Branches = branches(*f, func(c conformance.BranchCase) bool { return c.Refused != "" || c.Want.GetReleases() })
		},
		"no unit that moves": func(f *conformance.Fixture) {
			f.Versions = versions(*f, func(c conformance.VersionCase) bool { return c.Want.GetVersion() == "" })
		},
		"no unit that holds": func(f *conformance.Fixture) {
			f.Versions = versions(*f, func(c conformance.VersionCase) bool { return c.Refused != "" || c.Want.GetVersion() != "" })
		},
		"no version refused": func(f *conformance.Fixture) {
			f.Versions = versions(*f, func(c conformance.VersionCase) bool {
				return c.Refused == "" || c.Request.GetStrategy() != "conventional-commits"
			})
		},
		"no strategy it does not serve": func(f *conformance.Fixture) {
			f.Branches = branches(*f, func(c conformance.BranchCase) bool { return c.Request.GetStrategy() == "release-flow" })
			f.Versions = versions(*f, func(c conformance.VersionCase) bool { return c.Request.GetStrategy() == "conventional-commits" })
		},
		"a strategy it says and is never asked": func(f *conformance.Fixture) {
			f.Description = proto.Clone(f.Description).(*pluginv1.DescribeResponse)
			f.Description.Release.Branchings = append(f.Description.Release.Branchings, "github-flow")
		},
		"an answer expected of a strategy it does not say": func(f *conformance.Fixture) {
			f.Branches = append(f.Branches, conformance.BranchCase{Request: &pluginv1.BranchRequest{Strategy: "github-flow"}, Want: &pluginv1.BranchResponse{Releases: true}})
		},
		"a case with an answer and a refusal": func(f *conformance.Fixture) {
			f.Branches = append([]conformance.BranchCase{}, f.Branches...)
			f.Branches[0].Refused = "UNKNOWN_STRATEGY"
		},
		"a case with neither": func(f *conformance.Fixture) {
			f.Versions = append(f.Versions, conformance.VersionCase{Request: &pluginv1.VersionRequest{Strategy: "conventional-commits"}})
		},
		"no release roles": func(f *conformance.Fixture) {
			f.Description = &pluginv1.DescribeResponse{Name: "release"}
		},
		"interests": func(f *conformance.Fixture) {
			f.Description = proto.Clone(f.Description).(*pluginv1.DescribeResponse)
			f.Description.Interests = []string{"**/go.mod"}
		},
		"a source beside its questions": func(f *conformance.Fixture) { f.Source = files{} },
		"projects beside its questions": func(f *conformance.Fixture) { f.Projects = []*pluginv1.Project{{Root: "app"}} },
		"no description":                func(f *conformance.Fixture) { f.Description = nil },
	} {
		f := sound()
		change(&f)
		if err := valid(f); err == nil {
			t.Errorf("a strategy fixture with %s was accepted", name)
		}
	}
}

// githubFixture is the GitHub plugin's: found by the file that lists
// it being there, which it never reads, it has one project at the
// repository's root, whose one action publishes.
func githubFixture() conformance.Fixture {
	context := &pluginv1.Context{Profile: typev1.Profile_PROFILE_PRODUCTION, Tools: map[string]string{"gh": "2.105.0"}}
	fixture := arrangingNothing(context, conformance.Fixture{
		Name: "github", ABI: 37, Description: &pluginv1.DescribeResponse{Name: "github", Interests: []string{"frontseat.yaml", "!**/testdata/**"}},
		Source: files{"frontseat.yaml": "plugins:\n  github: {}\n"}, Absent: files{},
		Analyze: &pluginv1.AnalyzeRequest{Context: context, Roots: []string{""}},
		Projects: []*pluginv1.Project{{Kind: "github-repository", Name: "github", Manifest: "frontseat.yaml", Actions: []*pluginv1.Action{{
			Name: "publish", Tools: []string{"gh"}, Kind: &pluginv1.Action_Publish{Publish: &pluginv1.Publish{Environment: []string{"GH_TOKEN"}}},
			Command: &pluginv1.Command{Arguments: []string{"gh", "release", "create", "{frontseat.tag}", "{frontseat.artifacts}", "--repo", "{frontseat.remote}", "--verify-tag", "--title", "{frontseat.tag}", "--notes-file", "{frontseat.notes}", "--prerelease={frontseat.prerelease}"}},
		}}}},
		Reads: []conformance.Observation{{Import: "glob", Argument: "frontseat.yaml", Found: true}},
	})
	fixture.Arrange.Root, fixture.InvalidArrange.Root = "", ""
	return fixture
}
