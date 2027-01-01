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

func TestWorkerWithGivenReceivesSetupOnce(t *testing.T) {
	setup, err := confine.Encode(confine.Action{Home: "home", Temporary: "tmp"})
	if err != nil {
		t.Fatal(err)
	}
	g := new(Grid)
	for _, given := range []string{"", "worker-digest"} {
		a := execution.Action{Arguments: []string{"tool"}, Platform: map[string]string{}, Told: setup}
		if given != "" {
			a.Platform["given"] = given
		}
		staged, err := g.withSetup(a, 0)
		if err != nil {
			t.Fatal(err)
		}
		cmd := g.wireCommand(a)
		if given == "" {
			if len(staged.Written) != 1 || len(staged.Written[setupFile].Content) == 0 || cmd.Arguments[0] != "/bin/sh" {
				t.Fatal("plain worker lost portable setup")
			}
		} else if len(staged.Written) != 1 || string(staged.Written[confine.ActionFile].Content) != string(setup) || cmd.Arguments[0] != "tool" {
			t.Fatal("portable setup overrides the confiner's private temporary directory")
		}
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

func TestFixedRootRequiresMatchingWorkerAndSetup(t *testing.T) {
	a := execution.Action{Arguments: []string{"true"}, Platform: map[string]string{"observe": execution.ObserveVersion}}
	setup := confine.Action{Home: "home", Temporary: "tmp", Root: execution.HeldRoot}
	for _, root := range []string{"", "/another/root", execution.HeldRoot} {
		if root != "" {
			a.Platform["fixedRoot"] = root
		}
		_, err := setupScript(a, setup)
		if (err == nil) != (root == setup.Root) {
			t.Errorf("worker %q, setup %q: %v", root, setup.Root, err)
		}
	}
}

func setupCommand(t *testing.T, root string, a execution.Action, setup confine.Action) *exec.Cmd {
	t.Helper()
	script, err := setupScript(a, setup)
	if err != nil {
		t.Fatal(err)
	}
	at := filepath.Join(root, setupFile)
	if err := os.MkdirAll(filepath.Dir(at), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(at, script, 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "/bin/sh", append([]string{at}, a.Arguments...)...)
	cmd.Dir = root
	return cmd
}

func TestRecordingWorkerChecksPhysicalRootBeforeSetup(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, promised := range []string{root + "-other", root} {
		a := execution.Action{Arguments: []string{"/bin/pwd"}, Platform: execution.Recorded(nil, promised)}
		cmd := setupCommand(t, root, a, confine.Action{Root: promised, Home: "home", Temporary: "tmp"})
		out, err := cmd.CombinedOutput()
		if promised == root {
			if err != nil || string(out) != root+"\n" {
				t.Fatalf("matching root: %v, %s", err, out)
			}
		} else if _, stat := os.Stat(filepath.Join(root, "home")); err == nil || !os.IsNotExist(stat) || string(out) != "unexpected fixed root\n" {
			t.Fatalf("wrong root: %v, %s, home: %v", err, out, stat)
		}
	}
}

func TestLocalRecordingPlatformAllowsExactLookupOnly(t *testing.T) {
	a := execution.Action{Arguments: []string{"./tool"}, Platform: execution.Recorded(nil, "")}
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
	a.Platform = execution.Recorded(nil, "")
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
	a := execution.Action{Told: setup, Arguments: []string{"/bin/sh", "-c", `test "$#" = 1 && test "$1" = "--cas-tree=literal"`, "test", "--cas-tree=literal"}, Observed: true, Platform: execution.Recorded(map[string]string{"OSFamily": "darwin"}, ""), Held: map[string]execution.Held{install: tree("one")}}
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

func TestOnlyEgressReceivesWorkerMirrors(t *testing.T) {
	const replacement = "{\"https://example.org/\":\"http://mirror/a b/* $(exit 42)\"}"
	for _, test := range []struct {
		name    string
		network bool
		worker  []string
		want    string
	}{
		{"offline", false, []string{"GOPROXY=worker"}, "unset"},
		{"absent", true, nil, "unset"},
		{"empty", true, []string{"GOPROXY="}, ""},
		{"mirror", true, []string{"GOPROXY=worker"}, "worker"},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := t.TempDir()
			a := execution.Action{Arguments: []string{"/bin/sh", "-ec", `
test "${UNRELATED+x}" != x
test "$npm_config_registry" = explicit
test "$YARN_NPM_REGISTRY_SERVER" = setup
test "${MAVEN_ARGS+x}" != x
printf '%s|%s|%s' "${GOPROXY-unset}" "${MISE_URL_REPLACEMENTS-unset}" "${YARN_UNSAFE_HTTP_WHITELIST-unset}"
`}, Environment: map[string]string{"npm_config_registry": "explicit"}}
			want := test.want + "|unset|unset"
			if test.network {
				a.Platform = execution.Reaching(nil)
				want = test.want + "|" + replacement + "|mirror"
			}
			cmd := setupCommand(t, root, a, confine.Action{Home: "home", Temporary: "tmp", Environment: []confine.Variable{
				{Name: "MAVEN_ARGS"}, {Name: "YARN_NPM_REGISTRY_SERVER", Parts: []string{"setup"}},
			}})
			cmd.Env = append([]string{"UNRELATED=secret", "npm_config_registry=worker", "YARN_NPM_REGISTRY_SERVER=worker", "MAVEN_ARGS=worker", "MISE_URL_REPLACEMENTS=" + replacement, "YARN_UNSAFE_HTTP_WHITELIST=mirror"}, test.worker...)
			out, err := cmd.CombinedOutput()
			if err != nil || string(out) != want {
				t.Fatalf("got %q (%v), want %q", out, err, want)
			}
		})
	}
}
