package pluginhost

import (
	"slices"
	"strings"
	"testing"

	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
)

func publishing(change func(*pluginv1.Action)) *pluginv1.Action {
	action := &pluginv1.Action{
		Name: "publish/release", Tools: []string{"gh"},
		Command: &pluginv1.Command{Arguments: []string{"gh", "release", "create", "{frontseat.tag}", "{frontseat.artifacts}", "--repo", "{frontseat.remote}", "--notes-file", "{frontseat.notes}", "--prerelease={frontseat.prerelease}"}},
		Kind:    &pluginv1.Action_Publish{Publish: &pluginv1.Publish{Environment: []string{"GH_TOKEN"}}},
	}
	change(action)
	return action
}

// An action that publishes is given a release: its version, and what it
// is to publish, each artifact an argument of its own. The action as it
// was declared is left as it was.
func TestAnActionThatPublishesIsGivenTheReleaseAndItsArtifacts(t *testing.T) {
	t.Parallel()
	declared := publishing(func(a *pluginv1.Action) { a.Command.Environment = map[string]string{"GH_REPO": "{frontseat.remote}"} })
	filled := FillPublish(declared, Version{Version: "1.4.0", Tag: "greet/v1.4.0", Commit: "0123abcd", Unit: "component:lab/greet"},
		Published{Artifacts: []string{"/given/checksums.txt", "/given/greet-linux-amd64"}, Notes: "/given/notes.md", Remote: "https://forge.example/acme/code", Prerelease: true})
	want := []string{"gh", "release", "create", "greet/v1.4.0", "/given/checksums.txt", "/given/greet-linux-amd64", "--repo", "https://forge.example/acme/code", "--notes-file", "/given/notes.md", "--prerelease=true"}
	if !slices.Equal(filled.GetCommand().GetArguments(), want) {
		t.Errorf("it is run as %q, want %q", filled.GetCommand().GetArguments(), want)
	}
	if filled.GetCommand().GetEnvironment()["GH_REPO"] != "https://forge.example/acme/code" || declared.GetCommand().GetArguments()[4] != Artifacts || declared.GetCommand().GetEnvironment()["GH_REPO"] != Remote {
		t.Errorf("it is told %v, and the action as declared is %v", filled.GetCommand().GetEnvironment(), declared.GetCommand())
	}
	// With nothing to publish it is given no artifact, and is run all
	// the same: its tool says what it makes of that.
	none := FillPublish(declared, Version{Tag: "t"}, Published{})
	if got := none.GetCommand().GetArguments(); !slices.Equal(got[:5], []string{"gh", "release", "create", "t", "--repo"}) {
		t.Errorf("with no artifact it is run as %q", got)
	}
}

// An action that publishes runs something and leaves nothing; what it is given of where it runs is named as a tool reads
// it, and is nothing the host sets; it names the directory of its own
// files where it is given any, and only then; and only one that
// publishes names what one is given. The controls are ones that do.
func TestAnActionThatPublishesRunsSomethingAndLeavesNothing(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		action *pluginv1.Action
		says   string
	}{
		"said to be versioned":         {publishing(func(a *pluginv1.Action) { a.Versioned = true }), "the action p publishes, and is said to be versioned, which one that publishes is"},
		"runs nothing":                 {publishing(func(a *pluginv1.Action) { a.Command = nil }), "the action p publishes and runs nothing"},
		"a program to be filled":       {publishing(func(a *pluginv1.Action) { a.Command.Arguments = []string{"{frontseat.artifacts}"} }), "names what it runs by something to be filled"},
		"leaves something":             {publishing(func(a *pluginv1.Action) { a.Outputs = []*pluginv1.Output{{Path: "out/x"}} }), `the action p publishes and says it leaves "out/x"`},
		"reads something":              {publishing(func(a *pluginv1.Action) { a.Inputs = []*pluginv1.Input{SourceInput("**")} }), "the action p publishes and says what it reads"},
		"says where it runs":           {publishing(func(a *pluginv1.Action) { a.Command.Directory = "x" }), "the action p publishes and says where it runs"},
		"a variable not one":           {publishing(func(a *pluginv1.Action) { a.GetPublish().Environment = []string{"gh token"} }), `is given the variable "gh token", which is no name a tool reads one by`},
		"a variable in small letters":  {publishing(func(a *pluginv1.Action) { a.GetPublish().Environment = []string{"gh_token"} }), "which is no name a tool reads one by"},
		"the path":                     {publishing(func(a *pluginv1.Action) { a.GetPublish().Environment = []string{"PATH"} }), "is given the variable PATH, which the host sets or keeps"},
		"a stand-in":                   {publishing(func(a *pluginv1.Action) { a.GetPublish().Environment = []string{"FRONTSEAT_CRED_A"} }), "is given the variable FRONTSEAT_CRED_A, which the host sets or keeps"},
		"a variable twice":             {publishing(func(a *pluginv1.Action) { a.GetPublish().Environment = []string{"GH_TOKEN", "GH_TOKEN"} }), "is given the variable GH_TOKEN twice"},
		"given and set":                {publishing(func(a *pluginv1.Action) { a.Command.Environment = map[string]string{"GH_TOKEN": "x"} }), "is given the variable GH_TOKEN, and sets it too"},
		"artifacts within an argument": {publishing(func(a *pluginv1.Action) { a.Command.Arguments[4] = "--files={frontseat.artifacts}" }), "names {frontseat.artifacts} within an argument: it is an argument by itself"},
		"artifacts in a value":         {publishing(func(a *pluginv1.Action) { a.Command.Environment = map[string]string{"FILES": "{frontseat.artifacts}"} }), "names {frontseat.artifacts} in the value of FILES"},
		"files named nowhere":          {publishing(func(a *pluginv1.Action) { a.Files = settings }), "the action p publishes and is given files, and names {frontseat.files} nowhere"},
		"files named and none given": {publishing(func(a *pluginv1.Action) {
			a.Command.Arguments = append(a.Command.Arguments, "{frontseat.files}/settings.xml")
		}), "the action p publishes and names {frontseat.files}, and is given no files"},
	} {
		refusedAs(t, name, CheckPublish("the action p", c.action), c.says)
	}
	for name, action := range map[string]*pluginv1.Action{
		"one that publishes":             publishing(func(*pluginv1.Action) {}),
		"given nothing of where it runs": publishing(func(a *pluginv1.Action) { a.GetPublish().Environment = nil }),
		"given files it names":           publishedWithFiles(),
		"given files named in a value": publishing(func(a *pluginv1.Action) {
			a.Files = settings
			a.Command.Environment = map[string]string{"SETTINGS": "{frontseat.files}/settings.xml"}
		}),
		"one that does not": {Name: "compile", Kind: &pluginv1.Action_Test{Test: &pluginv1.Test{}}, Outputs: []*pluginv1.Output{{Path: "out/"}}},
	} {
		if err := CheckPublish("the action p", action); err != nil {
			t.Errorf("%s: refused, %v", name, err)
		}
		if err := CheckVersion("the action p", action); err != nil {
			t.Errorf("%s: what it names is refused, %v", name, err)
		}
	}
	// What one that publishes is given, no other names: not a versioned
	// action, which is given the version alone.
	versioned := versionedAction(true, []string{"tool", "{frontseat.version}", "{frontseat.notes}"}, nil)
	if err := CheckVersion("the action p", versioned); err == nil || !strings.Contains(err.Error(), "the action p names {frontseat.notes}, which only an action that publishes is given") {
		t.Errorf("a versioned action that names what a publish is given: %v", err)
	}
	plain := versionedAction(false, []string{"tool", "{frontseat.artifacts}"}, nil)
	if err := CheckVersion("the action p", plain); err == nil || !strings.Contains(err.Error(), "which only an action that publishes is given") {
		t.Errorf("an action that names what a publish is given: %v", err)
	}
}

// settings is a file an action that publishes is given.
var settings = []*pluginv1.File{{Path: "settings.xml", Content: []byte("<settings/>")}}

// publishedWithFiles is an action that publishes, given a file of its
// own that its command names in its directory.
func publishedWithFiles() *pluginv1.Action {
	return publishing(func(a *pluginv1.Action) {
		a.Files = settings
		a.Command.Arguments = append(a.Command.Arguments, "-s", "{frontseat.files}/settings.xml")
	})
}

// An action that publishes is given files of its own directory, which is
// {frontseat.files}, and of no home, as only a build, a package, a check
// with no fix and a shared fetch are besides. The controls: one given a
// file of its directory, and a test, which is given none, refused.
func TestAnActionThatPublishesIsGivenFilesOfItsOwnDirectoryAlone(t *testing.T) {
	t.Parallel()
	if err := CheckFiles(publishedWithFiles()); err != nil {
		t.Errorf("one that publishes given a file of its own directory was refused: %v", err)
	}
	home := publishedWithFiles()
	home.Files = []*pluginv1.File{{Path: "~/settings.xml", Content: []byte("<settings/>")}}
	refusedAs(t, "a file of its home", CheckFiles(home), `the action "publish/release" publishes and is given a file of its home (entry 1 of its files), which it has none of: its files are in its own directory, {frontseat.files}`)
	above := publishedWithFiles()
	above.Files = []*pluginv1.File{{Path: "../settings.xml", Content: []byte("<settings/>")}}
	refusedAs(t, "a file above its directory", CheckFiles(above), `which is not a file of its own directory`)
	test := &pluginv1.Action{Name: "t", Kind: &pluginv1.Action_Test{Test: &pluginv1.Test{}}, Files: settings}
	refusedAs(t, "a test given files", CheckFiles(test), "only a build, a package, a check with no fix, a fresh fetch, a shared fetch and what publishes are given files")
}

// An action that publishes names a prerelease where an argument, or a
// value of its environment, holds {frontseat.prerelease}; the control
// is one that names it nowhere, or only in a name of its environment,
// which is never filled.
func TestAnActionThatPublishesNamesAPrereleaseInAnArgumentOrAValue(t *testing.T) {
	t.Parallel()
	unaware := func(a *pluginv1.Action) { a.Command.Arguments = a.Command.Arguments[:len(a.Command.Arguments)-1] }
	for action, want := range map[*pluginv1.Action]bool{
		publishing(func(*pluginv1.Action) {}): true,
		publishing(func(a *pluginv1.Action) {
			unaware(a)
			a.Command.Environment = map[string]string{"PRERELEASE": "{frontseat.prerelease}"}
		}): true,
		publishing(unaware): false,
		publishing(func(a *pluginv1.Action) {
			unaware(a)
			a.Command.Environment = map[string]string{"{frontseat.prerelease}": "x"}
		}): false,
	} {
		if got := NamesPrerelease(action); got != want {
			t.Errorf("%v names a prerelease: %v, want %v", action.GetCommand(), got, want)
		}
	}
}
