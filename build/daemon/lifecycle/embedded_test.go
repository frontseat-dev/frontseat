package lifecycle

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/frontseat-dev/frontseat/build/daemon/service"
	"github.com/frontseat-dev/frontseat/build/execution"
	"github.com/frontseat-dev/frontseat/build/execution/cache"
	"github.com/frontseat-dev/frontseat/common/confine"
)

// No source files are requested. A snapshot enables definition reuse.
type emptySnapshot struct{ execution.Files }

func TestEmbeddedActionsShareOutputsAndCacheOnlySuccess(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	storage, err := OpenStorage(ctx, storageRoot(t))
	if err != nil {
		t.Fatal(err)
	}

	executor, err := service.Embedded(ctx, storage.conn)
	if err != nil {
		storage.Close()
		t.Fatal(err)
	}
	defer executor.Close()
	run := func(t *testing.T, a execution.Action) execution.Result {
		t.Helper()
		r, err := executor.Execute(ctx, a)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	a := execution.Action{Root: t.TempDir(), Arguments: []string{"/bin/sh", "-c", "cat input > output"}, Written: map[string]execution.Written{"input": {Content: []byte("hello")}}, Environment: map[string]string{"PATH": "/usr/bin:/bin"}, Outputs: []string{"output"}}
	cold := run(t, a)
	if cold.Cached || cold.ExitCode != 0 || !cold.Outputs["output"].Digest.Valid() {
		t.Fatalf("cold %+v", cold)
	}
	if warm := run(t, a); !warm.Cached || warm.Action != cold.Action {
		t.Fatalf("warm %+v", warm)
	}
	a.Fresh = true
	if fresh := run(t, a); fresh.Cached || fresh.Action != cold.Action {
		t.Fatalf("fresh %+v", fresh)
	}
	b := execution.Action{Root: t.TempDir(), Held: cold.Outputs, Arguments: []string{"/bin/cat", "output"}}
	if got := run(t, b); string(got.Stdout) != "hello" {
		t.Fatalf("consumer %+v", got)
	}
	b.Arguments = []string{"/bin/sh", "-c", "echo failed >&2; exit 7"}
	for range 2 {
		if got := run(t, b); got.ExitCode != 7 || got.Cached || string(got.Stderr) != "failed\n" {
			t.Fatalf("failure %+v", got)
		}
	}
	a.Fresh = false
	a.Observed = true
	if _, err := executor.Execute(ctx, a); err == nil {
		t.Fatal("accepted observed action")
	}

	a.Observed = false
	a.Platform = map[string]string{"OSFamily": "other"}
	if _, err := executor.Execute(ctx, a); err == nil {
		t.Fatal("ran for a different platform")
	}
	setup, err := confine.Encode(confine.Action{
		Home: ".frontseat/home", Temporary: ".frontseat/tmp", SayRoot: true, NoTests: 5, Cleared: []string{"stale"},
		Environment: []confine.Variable{{Name: "HERE", Parts: []string{"", "/here"}}, {Name: "UNSET"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	report := run(t, execution.Action{Root: t.TempDir(), Told: setup, Environment: map[string]string{"UNSET": "bad"},
		Written:   map[string]execution.Written{"stale": {Content: []byte("old")}},
		Arguments: []string{"/bin/sh", "-c", `test -d "$HOME" && test -d "$TMPDIR" && test ! -e stale && test -z "$UNSET" && echo "$HERE" && exit 5; exit 9`},
		Outputs:   []string{confine.IdleMark}})
	root, out, ok := strings.Cut(string(report.Stdout), "\n")
	if !ok || !filepath.IsAbs(root) || out != root+"/here\n" || report.ExitCode != 0 || !report.Outputs[confine.IdleMark].Digest.Valid() {
		t.Fatalf("report %+v %q", report, report.Stdout)
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Fatalf("scratch root remains: %v", err)
	}

	t.Run("mise from host", func(t *testing.T) {
		bin := t.TempDir()
		if err := os.WriteFile(filepath.Join(bin, "mise"), []byte("#!/bin/sh\necho ready\n"), 0700); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", bin)
		a := execution.Action{Root: t.TempDir(), Arguments: []string{"mise", "env", "--json"}, Environment: map[string]string{"PATH": "/usr/bin:/bin"}}
		if got := run(t, a); string(got.Stdout) != "ready\n" || a.Arguments[0] != "mise" {
			t.Fatalf("mise: %+v", got)
		}
	})
	t.Run("host executable", func(t *testing.T) {
		tool := filepath.Join(t.TempDir(), "tool")
		cache := &cache.Remembering{Executor: executor}
		command := execution.Action{Root: a.Root, Files: emptySnapshot{}, Arguments: []string{"tool"}, Environment: map[string]string{"PATH": filepath.Dir(tool)}}
		for _, word := range []string{"one", "two"} {
			if err := os.WriteFile(tool, []byte("#!/bin/sh\necho "+word+"\n"), 0700); err != nil {
				t.Fatal(err)
			}
			got, err := cache.Execute(ctx, command)
			if err != nil {
				t.Fatal(err)
			}
			if got.Cached || string(got.Stdout) != word+"\n" {
				t.Errorf("after changing executable: %q", got.Stdout)
			}
		}
	})
	t.Run("permission", func(t *testing.T) {
		tool := filepath.Join(t.TempDir(), "tool")
		if err := os.WriteFile(tool, []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
			t.Fatal(err)
		}
		action := execution.Action{Root: a.Root, Arguments: []string{tool}}
		if got := run(t, action); got.ExitCode != 0 {
			t.Fatal(got)
		}
		if err := os.Chmod(tool, 0600); err != nil {
			t.Fatal(err)
		}
		if got, err := executor.Execute(ctx, action); err == nil && got.ExitCode == 0 {
			t.Fatal("used non-executable tool")
		}
	})
	t.Run("background", func(t *testing.T) {
		marker := filepath.Join(t.TempDir(), "left")
		got := run(t, execution.Action{Root: a.Root, Arguments: []string{"/bin/sh", "-c", `(/bin/sleep 0.4; echo leftover > "$1") &`, "sh", marker}})
		if got.ExitCode != 0 {
			t.Errorf("background: %+v", got)
		}
		time.Sleep(600 * time.Millisecond)
		if _, err := os.Stat(marker); !os.IsNotExist(err) {
			t.Error("background child survived")
		}
	})
	if _, err := executor.Execute(ctx, execution.Action{Root: a.Root, Arguments: []string{"/bin/echo", "fetch"}, Platform: execution.Reaching(nil)}); err != nil {
		t.Errorf("fetch: %v", err)
	}
	started := filepath.Join(t.TempDir(), "started")
	running, stop := context.WithCancel(ctx)
	defer stop()
	ended := make(chan error, 1)
	go func() {
		_, err := executor.Execute(running, execution.Action{Root: a.Root, Arguments: []string{"/bin/sh", "-c", `echo "$PWD" > "$1"; /bin/sleep 30 & wait`, "sh", started}})
		ended <- err
	}()
	for {
		if data, err := os.ReadFile(started); err == nil && len(data) > 0 {
			break
		}
		select {
		case err := <-ended:
			t.Fatalf("command ended before cancellation: %v", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(10 * time.Millisecond):
		}
	}
	stop()
	select {
	case err := <-ended:
		if err == nil {
			t.Fatal("cancelled command succeeded")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("command still running")
	}
}
