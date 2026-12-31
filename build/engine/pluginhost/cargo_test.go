package pluginhost_test

import (
	"testing"

	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost/conformance"
	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"
)

// The Cargo fixture is a workspace of two packages: hello depends on
// greet by path, greet on one locked crate through the workspace's
// dependencies. Everything here is spelled out independently of the
// Rust implementation.
func cargoFixture(t *testing.T) conformance.Fixture {
	t.Helper()
	tools := map[string]string{"rust": "1.99.1"}
	// Its one option, wasm, at its default: nothing is built for wasm.
	options := map[string]*typev1.OptionValue{"wasm": {Value: &typev1.OptionValue_BoolValue{BoolValue: false}}}
	with := &pluginv1.Context{Profile: typev1.Profile_PROFILE_DEVELOPMENT, Tools: tools, Options: options}
	without := &pluginv1.Context{Profile: typev1.Profile_PROFILE_DEVELOPMENT, Options: options}
	return conformance.Fixture{
		ABI: 59, Description: &pluginv1.DescribeResponse{Name: "cargo", Interests: []string{"**/Cargo.toml", "!**/target/**", "!**/testdata/**"}, Options: []*pluginv1.OptionDeclaration{{Name: "wasm", Default: &typev1.OptionValue{Value: &typev1.OptionValue_BoolValue{BoolValue: false}}, EntitySettable: true}}},
		Name: "cargo", Source: fixtureSource(t, "cargo", "valid"),
		Absent: files{}, Malformed: fixtureSource(t, "cargo", "malformed"), ErrorCode: "INVALID_TOML",
		Projects: []*pluginv1.Project{{
			Root: "hello", Name: "hello", Kind: "cargo-package", Manifest: "hello/Cargo.toml",
			Actions:   expectedCargoActions(),
			InputSets: []*pluginv1.InputSet{{Name: "package", AcceptsGenerated: true, Inputs: []*pluginv1.Input{pluginhost.SourceInput("**"), pluginhost.SourceInput(".cargo/config.toml"), pluginhost.SourceInput(".cargo/config"), pluginhost.SourceInput("!target/**")}}},
			// What it requires is what cargo says when it is asked, in its Plan.
			Provides: []*pluginv1.Provision{{Coordinate: &pluginv1.Coordinate{Ecosystem: "cargo", Name: "hello"}, Sources: "package"}},
		}},
		Reads: []conformance.Observation{
			{Import: "read", Argument: "hello/Cargo.toml", Found: true},
			{Import: "read", Argument: "Cargo.toml", Found: true},
			{Import: "read", Argument: "Cargo.lock", Found: true},
			{Import: "read", Argument: ".cargo/config.toml", Found: false},
			{Import: "glob", Argument: "**/Cargo.toml\x00!target/**\x00!**/testdata/**", Directory: "hello", Found: true},
		},
		Analyze: &pluginv1.AnalyzeRequest{Roots: []string{"hello"}, Context: with},
		Arrange: &pluginv1.ArrangeRequest{Root: "hello", Context: with, Actions: []string{"compile"}, Handed: []*pluginv1.Handoff{{Coordinate: &pluginv1.Coordinate{Ecosystem: "cargo", Name: "greet"}, Into: "../greet"}}},
		// Built in place, in the workspace as it is: nothing is written.
		Files:            []*pluginv1.File{},
		InvalidArrange:   &pluginv1.ArrangeRequest{Root: "hello", Context: without},
		ArrangeErrorCode: "UNPINNED_TOOL", ArrangeErrorPath: "hello/Cargo.toml",
		Report: &pluginv1.ReportRequest{
			Context: with, Root: "hello", Action: "lint", Of: checkRun(101, nil, []byte("    Checking hello v0.1.0\nhello/src/main.rs:2:9: warning: unused variable: `x`\nwarning: `hello` (bin \"hello\") generated 1 warning\nerror: could not compile `hello` (bin \"hello\") due to 1 previous error; 1 warning emitted\n")),
		},
		Findings: []*typev1.Diagnostic{{
			RuleId:         "cargo/clippy",
			Message:        "unused variable: `x`",
			SourceLocation: &typev1.SourceLocation{Path: "hello/src/main.rs", Line: 2},
			Help:           "Fix what clippy reports; its lints are explained at https://rust-lang.github.io/rust-clippy/.",
		}},
	}
}

// What a package's Analyze declares: a shared fetch of each crate of
// crates.io the lock holds, which downloads the crate's archive by the
// lock's checksum into cargo's home, and the evaluation that asks cargo
// what the package is, given the repository with target and README placeholders. What
// builds it, its Plan declares from what cargo said.
func expectedCargoActions() []*pluginv1.Action {
	fetch := func(name, version, checksum string) *pluginv1.Action {
		return &pluginv1.Action{
			Name: "fetch/" + name + "@" + version,
			Files: []*pluginv1.File{
				{Path: "~/.cargo/vendor/" + name + "-" + version + "/.cargo-checksum.json", Content: []byte(`{"files":{},"package":"` + checksum + `"}`)},
				{Path: "~/.cargo/config.toml", Content: []byte("[source.crates-io]\nreplace-with = \"vendored\"\n\n[source.vendored]\ndirectory = \".cargo/vendor\"\n")},
			}, Kind: &pluginv1.Action_SharedFetch{SharedFetch: &pluginv1.SharedFetch{Downloads: []*pluginv1.Download{{Url: "https://static.crates.io/crates/" + name + "/" + version + "/download", Sha256: checksum, Into: "~/.cargo/vendor/"}}}},
			Outputs: []*pluginv1.Output{{Path: "~/.cargo/vendor/" + name + "-" + version + "/"}, {Path: "~/.cargo/config.toml"}},
		}
	}
	cfgIf := fetch("cfg-if", "1.0.0", "baf1de4339761588bc0619e3cbc0120ee582ebb74b53b4efbf79117bd2da40fd")
	itoa := fetch("itoa", "1.0.18", "8f42a60cbdf9a97f5d2305f08a87dc4e09308d1276d28c869c684d7777685682")
	evaluate := &pluginv1.Action{
		Name:    "evaluate",
		Command: &pluginv1.Command{Arguments: []string{"cargo", "metadata", "--no-deps", "--offline", "--format-version", "1"}},
		Inputs: []*pluginv1.Input{
			{Kind: &pluginv1.Input_Repository{Repository: &pluginv1.WholeRepository{Placeholders: []string{"**", "!**/*.toml", "!**/.cargo/config", "!**/Cargo.lock", "!**/mise.lock", "!**/rust-toolchain"}}}},
			pluginhost.SourceInput(".cargo/config.toml"),
			pluginhost.SourceInput(".cargo/config"),
		},
		Tools: []string{"rust"},
		Kind:  &pluginv1.Action_Evaluate{Evaluate: &pluginv1.Evaluate{Result: &pluginv1.ResultSource{Source: &pluginv1.ResultSource_Stdout{Stdout: &pluginv1.StandardOutput{}}}}},
	}
	return []*pluginv1.Action{cfgIf, itoa, evaluate}
}
