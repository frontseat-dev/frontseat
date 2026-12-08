package exec

import (
	"errors"
	"fmt"
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/frontseat-dev/frontseat/testsupport/testbudget"
)

// file is a file that holds a word.
func file(word string) Entry { return Entry{Digest: Digest{Hash: word, Size: int64(len(word))}} }

// staged is what is staged for an observed compile of a .NET project
// given the whole repository: its project, its sources, a file above it
// its tool imports, one beside it a wildcard includes, a file no tool
// reads, the project its graph references, a source of that project, a
// link and an empty directory.
func staged() Cone {
	return Cone{
		Files: map[string]Entry{
			"app/app.csproj":        file("project"),
			"app/Program.cs":        file("program"),
			"Directory.Build.props": file("props"),
			"shared/Extra.cs":       file("extra"),
			"README.md":             file("readme"),
			"lib/lib.csproj":        file("lib"),
			"lib/Lib.cs":            file("lib source"),
			"tools/run.sh":          {Digest: Digest{Hash: "script", Size: 6}, Executable: true},
		},
		Links:       map[string]string{"app/link.props": "../Directory.Build.props"},
		Directories: []string{"shared/empty"},
	}
}

// seen is what the worker saw the compile touch of it: the files it
// read, the referenced project its graph read, the import MSBuild looked
// for and did not find, the directory its wildcard listed and the link
// it followed.
func seen() Observation {
	return Observation{
		Files: map[string]Entry{
			"app/app.csproj":        file("project"),
			"app/Program.cs":        file("program"),
			"Directory.Build.props": file("props"),
			"shared/Extra.cs":       file("extra"),
			"lib/lib.csproj":        file("lib"),
			"tools/run.sh":          {Digest: Digest{Hash: "script", Size: 6}, Executable: true},
		},
		Absent:   []string{"Directory.Packages.props", "app/Generated"},
		Listings: map[string][]Member{"shared": {{"Extra.cs", File}, {"empty", Directory}}},
		Links:    map[string]string{"app/link.props": "../Directory.Build.props"},
	}
}

// changed is staged, as edit leaves it.
func changed(edit func(*Cone)) Cone {
	cone := staged()
	cone.Files, cone.Links = maps.Clone(cone.Files), maps.Clone(cone.Links)
	edit(&cone)
	return cone
}

// An observed action is kept by what it was seen to touch of what was
// staged for it: a file it never read changes nothing, and it is found
// again. A file it read that holds otherwise, may be run otherwise, is
// gone or is now a directory or a link; a name it found absent that is
// now there, as a file, an empty directory or a link; a directory it
// listed that lists otherwise or lists a thing of another kind; and a
// link that leads elsewhere are each another action. The control is the same
// staging, which holds.
func TestAnObservedActionIsKeptByWhatItTouched(t *testing.T) {
	for name, c := range map[string]struct {
		cone  Cone
		holds bool
	}{
		"the control: nothing changed":          {staged(), true},
		"a file it never read was edited":       {changed(func(c *Cone) { c.Files["README.md"] = file("edited") }), true},
		"a file it read was edited":             {changed(func(c *Cone) { c.Files["app/Program.cs"] = file("edited") }), false},
		"a file it read may no longer be run":   {changed(func(c *Cone) { c.Files["tools/run.sh"] = Entry{Digest: c.Files["tools/run.sh"].Digest} }), false},
		"a file it read is gone":                {changed(func(c *Cone) { delete(c.Files, "Directory.Build.props") }), false},
		"a name it found absent is a file":      {changed(func(c *Cone) { c.Files["Directory.Packages.props"] = file("pins") }), false},
		"a name it found absent is a directory": {changed(func(c *Cone) { c.Directories = append(c.Directories, "app/Generated") }), false},
		"a directory it listed lists more":      {changed(func(c *Cone) { c.Files["shared/More.cs"] = file("more") }), false},
		"an empty directory it listed is gone":  {changed(func(c *Cone) { c.Directories = nil }), false},
		"a link leads elsewhere":                {changed(func(c *Cone) { c.Links["app/link.props"] = "../shared/Extra.cs" }), false},
		"a name it found absent is a link":      {changed(func(c *Cone) { c.Links["Directory.Packages.props"] = "Directory.Build.props" }), false},
		"a file it read is a directory": {changed(func(c *Cone) {
			delete(c.Files, "app/Program.cs")
			c.Directories = append(c.Directories, "app/Program.cs")
		}), false},
		"a file it read is a link": {changed(func(c *Cone) {
			delete(c.Files, "app/Program.cs")
			c.Links["app/Program.cs"] = "../shared/Extra.cs"
		}), false},
		"a directory it listed lists a file in its place": {changed(func(c *Cone) {
			c.Directories = nil
			c.Files["shared/empty"] = file("empty")
		}), false},
	} {
		if got := seen().Holds(c.cone); got != c.holds {
			t.Errorf("%s: what the compile touched holds: %v, want %v", name, got, c.holds)
		}
	}
}

// An evaluation traverses its project's graph, so it reads the projects
// its project references: where the lib comes to reference another
// project, the app's evaluation is another action, runs again, and the
// app is planned again. The control is an edit to a source of the lib,
// which no evaluation reads, which leaves the app's evaluation as it
// was.
func TestAnEvaluationRunsAgainWhenAProjectItsGraphReachesChanges(t *testing.T) {
	if seen().Holds(changed(func(c *Cone) { c.Files["lib/lib.csproj"] = file("lib, referencing d") })) {
		t.Error("the lib came to reference d, and the app's evaluation was not run again")
	}
	if !seen().Holds(changed(func(c *Cone) { c.Files["lib/Lib.cs"] = file("edited") })) {
		t.Error("the control: an edit to a source of the lib ran the app's evaluation again")
	}
}

// An observed action's observations are kept under its command as the
// grid holds it, its platform, the grid's instance and the version of
// what recorded them, and nothing of what is staged for it: another
// staging of the same command is the same weak key; another argument,
// environment, directory, output, platform, instance or recorder is
// another.
func TestTheWeakKeyIsTheCommandThePlatformTheInstanceAndTheRecorder(t *testing.T) {
	compile := func(change func(*Action)) Action {
		action := Action{
			Arguments:   []string{"dotnet", "build", "--no-restore"},
			Environment: map[string]string{"DOTNET_NOLOGO": "1"},
			Outputs:     []string{"bin/"},
			Platform:    map[string]string{"OSFamily": "Linux", ObserveProperty: ObserveVersion},
			Held:        map[string]Held{"app/obj": {Digest: Digest{Hash: "restored", Size: 8}, Directory: true}},
			Observed:    true,
		}
		change(&action)
		return action
	}
	weak := func(action Action, instance, recorder string) Digest {
		t.Helper()
		key, err := WeakDigest(action, instance, recorder)
		if err != nil {
			t.Fatal(err)
		}
		return key
	}
	base := weak(compile(func(*Action) {}), "frontseat/b", ObserveVersion)
	if got := weak(compile(func(a *Action) {
		a.Held = map[string]Held{"app/obj": {Digest: Digest{Hash: "other", Size: 5}, Directory: true}}
	}), "frontseat/b", ObserveVersion); got != base {
		t.Errorf("another staging of the same command is the weak key %v, and the first %v", got, base)
	}
	for name, change := range map[string]func(*Action){
		"another argument":    func(a *Action) { a.Arguments = append(a.Arguments, "-c", "Release") },
		"another environment": func(a *Action) { a.Environment = map[string]string{"DOTNET_NOLOGO": "0"} },
		"another directory":   func(a *Action) { a.WorkingDirectory = "app" },
		"another output":      func(a *Action) { a.Outputs = []string{"out/"} },
		"another platform": func(a *Action) {
			a.Platform = map[string]string{"OSFamily": "Windows", ObserveProperty: ObserveVersion}
		},
	} {
		if weak(compile(change), "frontseat/b", ObserveVersion) == base {
			t.Errorf("%s is the same weak key", name)
		}
	}
	if weak(compile(func(*Action) {}), "frontseat/p", ObserveVersion) == base || weak(compile(func(*Action) {}), "frontseat/b", "v2") == base {
		t.Error("another instance or another recorder is the same weak key")
	}
}

// An action a release builds fresh is looked for in neither way, by its
// exact key nor among what was seen of its weak key. The controls are
// the same action not fresh, looked for both ways, and one that is not
// observed, looked for by its exact key alone.
func TestAFreshObservedActionIsLookedForInNeitherWay(t *testing.T) {
	for name, c := range map[string]struct {
		action          Action
		exact, observed bool
	}{
		"fresh":                     {Action{Observed: true, Fresh: true}, false, false},
		"the control: not fresh":    {Action{Observed: true}, true, true},
		"the control: not observed": {Action{}, true, false},
	} {
		if exact, observed := Lookups(c.action); exact != c.exact || observed != c.observed {
			t.Errorf("%s: looked for by its key %v and by what was seen %v, want %v and %v", name, exact, observed, c.exact, c.observed)
		}
	}
}

// An observed action one of whose outputs is something staged for it,
// at the output or within it, is looked for by its exact key alone: the
// worker brings back what is at an output whether or not the action
// read it, so what it was seen to read does not hold what it left there,
// and a result of the same command over another file would be taken for
// it. The control is an output where nothing is staged.
func TestAnObservedActionThatLeavesWhatWasStagedForItIsLookedForByItsKeyAlone(t *testing.T) {
	leaving := func(change func(*Action)) Action {
		action := Action{Observed: true, WorkingDirectory: "web", Outputs: []string{"out/index.yaml"}}
		change(&action)
		return action
	}
	for name, c := range map[string]struct {
		action   Action
		observed bool
	}{
		"a file written for it":          {leaving(func(a *Action) { a.Written = map[string]Written{"web/out/index.yaml": {}} }), false},
		"a file it reads":                {leaving(func(a *Action) { a.Inputs = []string{"web/out/index.yaml"} }), false},
		"a file within an output":        {leaving(func(a *Action) { a.Outputs, a.Written = []string{"out"}, map[string]Written{"web/out/index.yaml": {}} }), false},
		"an output within what it holds": {leaving(func(a *Action) { a.Held = map[string]Held{"web/out": {Directory: true}} }), false},
		"a file copied there":            {leaving(func(a *Action) { a.Copies = map[string]Copy{"web/out": {Files: []string{"index.yaml"}}} }), false},
		"a root prepared there":          {leaving(func(a *Action) { a.Prepared = map[string]Action{"web/out": {}} }), false},
		"a directory given empty there":  {leaving(func(a *Action) { a.Outputs, a.Directories = []string{"out"}, []string{"web/out"} }), false},
		"a file copied into the root":    {leaving(func(a *Action) { a.Copies = map[string]Copy{"": {Files: []string{"web/out/index.yaml"}}} }), false},
		"files copied within an output": {leaving(func(a *Action) {
			a.Outputs, a.Copies = []string{"out"}, map[string]Copy{"web/out/data": {Files: []string{"a.yaml"}}}
		}), false},
		"an output that is the root":    {leaving(func(a *Action) { a.WorkingDirectory, a.Outputs, a.Inputs = "", []string{"."}, []string{"README.md"} }), false},
		"an output above its directory": {leaving(func(a *Action) { a.Outputs, a.Inputs = []string{"../shared/index.yaml"}, []string{"shared/index.yaml"} }), false},
		"the control: nothing staged at an output": {leaving(func(a *Action) {
			a.Written, a.Inputs = map[string]Written{"web/other.yaml": {}}, []string{"web/out.yaml", "web/outside/index.yaml"}
			a.Copies, a.Directories = map[string]Copy{"web/out": {Files: []string{"other.yaml"}}, "web": {Files: []string{"out.yaml"}}}, []string{"web/outside"}
		}), true},
	} {
		if exact, observed := Lookups(c.action); !exact || observed != c.observed {
			t.Errorf("%s: looked for by its key %v and by what was seen %v, want true and %v", name, exact, observed, c.observed)
		}
	}
}

// A grid none of whose workers serves an observed action's platform
// refuses the first Execute of it, as of any platform none serves: the
// build then refuses the action by name, and never runs it unobserved.
// The controls are another refusal, and the same refusal of an action
// that is not observed, each as it was.
func TestAnObservedActionIsRefusedWhereNoWorkerSeesWhatItTouches(t *testing.T) {
	compile := Action{Label: "//app:dotnet.compile", Observed: true, Platform: map[string]string{"OSFamily": "Linux", ObserveProperty: ObserveVersion}}
	refused := fmt.Errorf("execute: %w", ErrNoWorkers)
	if err := Observable(compile, refused); err == refused || err == nil || !strings.Contains(err.Error(), "//app:dotnet.compile") || !strings.Contains(err.Error(), ObserveProperty) {
		t.Errorf("an observed action the grid has no worker for: %v, want it refused naming it and what it needs of a worker", err)
	}
	other := errors.New("execute: unavailable")
	if err := Observable(compile, other); err != other {
		t.Errorf("the control: another refusal became %v", err)
	}
	plain := Action{Label: "//app:dotnet.lint"}
	if err := Observable(plain, refused); err != refused {
		t.Errorf("the control: the refusal of an action that is not observed became %v", err)
	}
}

// BenchmarkLookingUpAnActionThatLeavesNothingStaged is what deciding how
// an observed action is looked up costs, where it is decided whole: two
// outputs against two thousand files it reads, twenty trees it holds and
// a copy.
func BenchmarkLookingUpAnActionThatLeavesNothingStaged(b *testing.B) {
	action := Action{Observed: true, WorkingDirectory: "services/web", Outputs: []string{"bazel-out/web.tar", "bazel-out/report"}}
	for i := range 2000 {
		action.Inputs = append(action.Inputs, fmt.Sprintf("services/web/src/package%d/file%d.go", i/20, i))
	}
	action.Held = map[string]Held{}
	for i := range 20 {
		action.Held[fmt.Sprintf(".frontseat/mise/installs/tool%d", i)] = Held{Directory: true}
	}
	action.Copies = map[string]Copy{"services/web/assets": {Files: []string{"logo.svg", "styles.css"}}}
	for b.Loop() {
		if _, observed := Lookups(action); !observed {
			b.Fatal("an action that leaves nothing staged was not looked for by what was seen")
		}
	}
}

// Measured 2026-12-08 on an Apple M4 Max, three runs of `go test -run XX
// -bench LookingUp -benchmem -count=3 ./exec/` in build/engine: 8.1 to
// 8.4 µs and 2 allocations, the path of each output. The time allowed is
// ten times that, the allocations what they are.
func TestBudgetOfLookingUpAnActionThatLeavesNothingStaged(t *testing.T) {
	testbudget.Hold(t, testbudget.Budget{Time: 84 * time.Microsecond, Allocs: 2}, BenchmarkLookingUpAnActionThatLeavesNothingStaged)
}
