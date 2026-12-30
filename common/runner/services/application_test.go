package services

import (
	"context"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/frontseat-dev/frontseat/common/confine"
	runnerv1 "github.com/frontseat-dev/frontseat/common/runner/runnerapi/frontseat/runner/v1alpha1"
	"github.com/frontseat-dev/frontseat/common/runner/testservice"
	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
)

func TestNativeApplicationProcess(t *testing.T) {
	if os.Getenv("TEST_APP_PORT") == "" {
		return
	}
	if os.Getenv("MODE") == "quit" {
		return
	}
	l, err := net.Listen("tcp4", "127.0.0.1:"+os.Getenv("TEST_APP_PORT"))
	if err != nil {
		t.Fatal(err)
	}
	for {
		c, err := l.Accept()
		if err != nil {
			return
		}
		c.Close()
	}
}

func TestNativeApplicationReadinessAndCleanup(t *testing.T) {
	for _, mode := range []string{"ready", "quit", "cancel", "running"} {
		t.Run(mode, func(t *testing.T) {
			t.Chdir(t.TempDir())
			d := programFixture()
			r := d.Services[0]
			r.Name = "application"
			r.Program.Image = ""
			r.Program.Platform = nil
			r.Program.Root = ".frontseat/runtime/application"
			r.Program.Directory = "."
			r.Program.Arguments = []string{"./test-app", "-test.run=^TestNativeApplicationProcess$"}
			l, err := net.Listen("tcp4", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			port := l.Addr().(*net.TCPAddr).Port
			l.Close()
			r.Service.Apis = nil
			r.Service.Writable = nil
			r.Service.Ports["http"] = int32(port)
			r.Service.Ready = []*typev1.ServiceReady{{Check: &typev1.ServiceReady_Port{Port: "http"}}}
			r.Service.Timeout = durationpb.New(5 * time.Second)
			if err := validate(&runnerv1.RunnerSandbox{Application: r}); err != nil {
				t.Fatal(err)
			}
			root := r.Program.Root
			stageApplicationEnv(t, root, []confine.Variable{{Name: "TEST_APP_PORT", Parts: []string{strconv.Itoa(port)}}, {Name: "MODE", Parts: []string{mode}}})
			exe, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(exe)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(root+"/test-app", data, 0755); err != nil {
				t.Fatal(err)
			}
			if mode == "running" {
				cancelRunningApplication(t, exe, r)
			} else {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				if mode == "cancel" {
					cancel()
				}
				app, err := startApplication(ctx, r)
				if app != nil {
					defer app.close()
				}
				if mode != "ready" {
					if err == nil {
						t.Fatal("unexpected readiness")
					}
					return
				}
				if err != nil {
					t.Fatal(err)
				}
				if err := app.close(); err != nil {
					t.Fatal(err)
				}
			}
			if l, err := net.Listen("tcp4", loopback(int32(port))); err != nil {
				t.Fatal(err)
			} else {
				l.Close()
			}
		})
	}
}

func TestNativePortReservationCoversRoutesAndApplication(t *testing.T) {
	dir := t.TempDir()
	r := programFixture().Services[0]
	d := &runnerv1.RunnerSandbox{Application: r}
	release, err := holdPorts(t.Context(), dir, d)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if free, err := holdPorts(ctx, dir, fixture()); err == nil {
		free()
		t.Fatal("route took an application port")
	}
	release()
	free, err := holdPorts(t.Context(), dir, fixture())
	if err != nil {
		t.Fatal(err)
	}
	free()
}

// Closing the control pipe cancels a running attempt even if its daemon dies.
func cancelRunningApplication(t *testing.T, exe string, app *runnerv1.RunnerService) {
	t.Helper()
	data, err := proto.Marshal(&runnerv1.RunnerSandbox{Application: app})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(testservice.RunnerDescription, data, 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "-test.run=^TestNativeApplicationSession$")
	cmd.Env = append(os.Environ(), "TEST_APP_SESSION=1", "HOME="+t.TempDir(), "XDG_CACHE_HOME="+t.TempDir())
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	var status [1]byte
	_, readErr := io.ReadFull(out, status[:])
	in.Close()
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	if readErr != nil || status[0] != confine.ServiceReady {
		t.Fatalf("application readiness %v: %v", status, readErr)
	}
}

func TestNativeApplicationSession(t *testing.T) {
	if os.Getenv("TEST_APP_SESSION") != "1" {
		return
	}
	if err := Run(t.Context(), func() ([]byte, error) {
		t.Fatal("loaded a container bridge for a standalone application")
		return nil, nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestNativeApplicationCannotListenOnARoutedPort(t *testing.T) {
	d := fixture()
	app := programFixture().Services[0]
	d.Application = app
	app.Name = "application"
	app.Program.Root = testservice.RuntimeDirectory + "/application"
	app.Program.Image = ""
	app.Program.Platform = nil
	app.Service.Apis = nil
	app.Service.Writable = nil
	app.Service.Ports["http"] = d.Routes[0].LocalPort + 1
	if err := validate(d); err != nil {
		t.Fatal(err)
	}
	app.Service.Ports["http"] = d.Routes[0].LocalPort
	if validate(d) == nil {
		t.Fatal("accepted a routed port")
	}
}

func TestNativeWindowProbeUsesApplicationEnvironment(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	stageApplicationEnv(t, root, []confine.Variable{{Name: "WINDOW", Parts: []string{"visible"}}})
	for _, tc := range []struct {
		script string
		ok     bool
	}{
		{`test "$WINDOW" = visible`, true},
		{"exit 1", false},
		{"sleep 20", false},
	} {
		limit := 10 * time.Second
		if tc.script == "sleep 20" {
			limit = 300 * time.Millisecond
		}
		ctx, cancel := context.WithTimeout(t.Context(), limit)
		if err := os.WriteFile(root+"/probe", []byte("#!/bin/sh\n"+tc.script+"\n"), 0755); err != nil {
			t.Fatal(err)
		}
		got, err := commandProbe(ctx, root, ".", []string{"./probe"})
		cancel()
		if got != tc.ok || (tc.ok && err != nil) {
			t.Fatalf("%s: %v %v", tc.script, got, err)
		}
	}
}

func stageApplicationEnv(t *testing.T, root string, env []confine.Variable) {
	t.Helper()
	file := filepath.Join(root, confine.ActionFile)
	if err := os.MkdirAll(filepath.Dir(file), 0755); err != nil {
		t.Fatal(err)
	}
	setup, err := confine.Encode(confine.Action{Home: "home", Temporary: "tmp", Environment: env})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, setup, 0644); err != nil {
		t.Fatal(err)
	}
}
