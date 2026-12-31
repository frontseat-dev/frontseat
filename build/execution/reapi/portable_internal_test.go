package reapi

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/bazelbuild/remote-apis-sdks/go/pkg/client"
	repb "github.com/bazelbuild/remote-apis/build/bazel/remote/execution/v2"
	"google.golang.org/protobuf/proto"

	"github.com/frontseat-dev/frontseat/build/execution"
	"github.com/frontseat-dev/frontseat/common/confine"
)

// Run the wire command directly, with no Frontseat or Buildbarn runner.
func TestActionSetupTravelsWithTheCommand(t *testing.T) {
	root := t.TempDir()
	const literal = "a ' quote $(exit 42) $HOME\n*"
	setup, err := confine.Encode(confine.Action{Home: "home", Temporary: "tmp", SayRoot: true, NoTests: 5, Cleared: []string{"old"},
		Environment: []confine.Variable{{Name: "VALUE", Parts: []string{literal, "/suffix"}}, {Name: "DROP"}}})
	if err != nil {
		t.Fatal(err)
	}
	a := execution.Action{Root: root, WorkingDirectory: "nested/pkg", Told: setup, Environment: map[string]string{"DROP": "ignored"}, Arguments: []string{"/bin/sh", "-ec", `test -d "$HOME" && test -d "$TMPDIR" && test ! -e ../../old && test -z "${DROP+x}" || exit 9
printf '%s' "$VALUE"
exit 5`}}
	if err := os.MkdirAll(filepath.Join(root, a.WorkingDirectory), 0755); err != nil {
		t.Fatal(err)
	}
	made, err := (&Grid{client: new(client.Client)}).described(t.Context(), &a)
	if err != nil {
		t.Fatal(err)
	}
	var cmd repb.Command
	if err := proto.Unmarshal(made.command.Contents, &cmd); err != nil {
		t.Fatal(err)
	}
	staged, err := new(Grid).withSetup(a, 0)
	if err != nil {
		t.Fatal(err)
	}
	for name, file := range staged.Written {
		at := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(at), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(at, file.Content, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "old"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	run := exec.CommandContext(t.Context(), cmd.Arguments[0], cmd.Arguments[1:]...)
	run.Dir = filepath.Join(root, cmd.WorkingDirectory)
	run.Env = []string{}
	for _, v := range cmd.EnvironmentVariables {
		run.Env = append(run.Env, v.Name+"="+v.Value)
	}
	out, err := run.CombinedOutput()
	physical, _ := filepath.EvalSymlinks(root)
	if err != nil || string(out) != physical+"\n"+literal+physical+"/suffix" {
		t.Fatalf("command output %q, %v", out, err)
	}
	if mark, err := os.ReadFile(filepath.Join(root, confine.IdleMark)); err != nil || string(mark) != "5" {
		t.Fatalf("mark %q, %v", mark, err)
	}
}

func TestServiceRunnerReceivesItsOwnSetup(t *testing.T) {
	setup, err := confine.Encode(confine.Action{Home: "home", Temporary: "tmp"})
	if err != nil {
		t.Fatal(err)
	}
	a := execution.Action{Arguments: []string{"service"}, Platform: map[string]string{execution.RunnerProperty: execution.RunnerSandboxes}, Told: setup}
	staged, err := new(Grid).withSetup(a, 0)
	if err != nil || string(staged.Written[confine.ActionFile].Content) != string(setup) {
		t.Fatalf("lost service setup: %v", err)
	}
	a.Prepared = map[string]execution.Action{".frontseat/runtime/app": {Told: setup}}
	g := Grid{local: serviceRunner{}}
	if !g.portable(a) || new(Grid).portable(a) {
		t.Fatal("only the embedded test needs local setup")
	}
	if g.wireAction(a).PlatformMessage().GetProperties()[0].Value != execution.RunnerSandboxes {
		t.Fatal("lost sandbox platform")
	}
}

func TestFailedLaunchCannotReportNoTests(t *testing.T) {
	for _, code := range []int{125, 126, 127} {
		a := execution.Action{Arguments: []string{"./missing"}}
		setup, err := confine.Encode(confine.Action{Home: "home", Temporary: "tmp", NoTests: code})
		if err != nil {
			t.Fatal(err)
		}
		a.Told = setup
		staged, err := new(Grid).withSetup(a, 0)
		if err != nil {
			t.Fatal(err)
		}
		root := t.TempDir()
		at := filepath.Join(root, ".frontseat/action.sh")
		if err := os.MkdirAll(filepath.Dir(at), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(at, staged.Written[".frontseat/action.sh"].Content, 0600); err != nil {
			t.Fatal(err)
		}
		run := exec.CommandContext(t.Context(), "/bin/sh", at, "./missing")
		run.Dir = root
		if err := run.Run(); err == nil {
			t.Errorf("missing command reported success with no-tests code %d", code)
		}
	}
}

func TestLocalRecordingPlatformAllowsExactLookupOnly(t *testing.T) {
	a := execution.Action{Arguments: []string{"./tool"}, Platform: execution.Recorded(nil)}
	var d description
	if err := d.localAction(a, &repb.Action{}, &hostReads{}); err != nil {
		t.Fatal(err)
	}
	if !d.record {
		t.Fatal("exact-only action would eagerly stage the input tree")
	}
	a.Platform = execution.Reaching(a.Platform)
	if err := d.localAction(a, &repb.Action{}, &hostReads{}); err == nil {
		t.Fatal("allowed network access on recording platform")
	}
	a.Platform = execution.Recorded(nil)
	a.Platform[execution.ObserveProperty] = "unknown"
	if err := d.localAction(a, &repb.Action{}, &hostReads{}); err == nil {
		t.Fatal("accepted unknown recording protocol")
	}
}

func TestDarwinToolTreesArePartOfTheCommand(t *testing.T) {
	setup, err := confine.Encode(confine.Action{Home: "home", Temporary: "tmp"})
	if err != nil {
		t.Fatal(err)
	}
	const install = confine.MiseInstalls + "/compiler/1"
	tree := func(hash string) execution.Held {
		return execution.Held{Directory: true, Digest: execution.Digest{Hash: hash, Size: 7}}
	}
	a := execution.Action{Told: setup, Arguments: []string{"/bin/sh", "-c", `test "$#" = 1 && test "$1" = "--cas-tree=literal"`, "test", "--cas-tree=literal"}, Observed: true, Platform: execution.Recorded(map[string]string{"OSFamily": "darwin"}), Held: map[string]execution.Held{install: tree("one")}}
	g := new(Grid)
	cmd := g.wireCommand(a)
	a.Held["out"] = tree("other")
	if !proto.Equal(cmd, g.wireCommand(a)) {
		t.Fatal("unrelated output changed command")
	}
	a.Held[install] = tree("two")
	if proto.Equal(cmd, g.wireCommand(a)) {
		t.Fatal("changed installation reused command")
	}
	staged, err := g.withSetup(a, 0)
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, ".frontseat"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, setupFile), staged.Written[setupFile].Content, 0600); err != nil {
		t.Fatal(err)
	}
	args := g.wireCommand(a).Arguments
	run := exec.CommandContext(t.Context(), args[0], args[1:]...)
	run.Dir = root
	if out, err := run.CombinedOutput(); err != nil {
		t.Fatalf("argv: %v %s", err, out)
	}
	a.Platform["OSFamily"] = "linux"
	if len(g.wireCommand(a).Arguments) != len(a.Arguments)+2 {
		t.Fatal("marked Linux command")
	}
}

type serviceRunner struct{ LocalRunner }

func TestNativeAndEmbeddedWorkersSupplyTheLocalServiceImage(t *testing.T) {
	local := Grid{local: serviceRunner{}}
	if local.ServiceImage(false) == "" || new(Grid).ServiceImage(false) != "" || new(Grid).ServiceImage(true) != local.ServiceImage(true) {
		t.Fatal("incorrect service image selection")
	}
}

func TestNativeWorkerUsesPortableTestSetup(t *testing.T) {
	a := execution.Action{Arguments: []string{"test"}, Told: []byte("setup"), Platform: map[string]string{execution.RunnerProperty: "native-v1"}, Prepared: map[string]execution.Action{"app": {}}}
	for _, g := range []*Grid{{}, {local: serviceRunner{}}} {
		if !g.portable(a) || g.wireAction(a).Arguments[0] != "/bin/sh" {
			t.Fatal("native worker received a bare test command")
		}
	}
}
