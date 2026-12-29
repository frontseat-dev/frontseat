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
	if err := d.localAction(a, &repb.Action{}); err != nil {
		t.Fatal(err)
	}
	if !d.record {
		t.Fatal("exact-only action would eagerly stage the input tree")
	}
	a.Platform = execution.Reaching(a.Platform)
	if err := d.localAction(a, &repb.Action{}); err == nil {
		t.Fatal("allowed network access on recording platform")
	}
	a.Platform = execution.Recorded(nil)
	a.Platform[execution.ObserveProperty] = "unknown"
	if err := d.localAction(a, &repb.Action{}); err == nil {
		t.Fatal("accepted unknown recording protocol")
	}
}
