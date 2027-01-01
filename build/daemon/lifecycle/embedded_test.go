package lifecycle

import (
	"context"
	"crypto/sha256"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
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

func embeddedExecutor(t *testing.T) (context.Context, execution.Executor, *Storage) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	t.Cleanup(cancel)
	storage, err := OpenStorage(ctx, storageRoot(t))
	if err != nil {
		t.Fatal(err)
	}

	executor, err := service.Embedded(ctx, storage.conn)
	if err != nil {
		storage.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() { executor.Close() })
	return ctx, executor, storage
}

func embeddedShell(t *testing.T, script, file string) execution.Action {
	t.Helper()
	setup, err := confine.Encode(confine.Action{Home: ".frontseat/home", Temporary: ".frontseat/tmp"})
	if err != nil {
		t.Fatal(err)
	}
	return execution.Action{
		Root: t.TempDir(), Told: setup, Arguments: []string{"/bin/sh", "-ec", script},
		Written:     map[string]execution.Written{file: {Content: []byte(file)}},
		Environment: map[string]string{"PATH": "/usr/bin:/bin"},
	}
}

// A comparison stages fresh inputs, keeping the same pre-execution values
// for Observation.Holds. Links come from an output tree so the SDK does
// not dereference them when constructing the action.
type comparisonInputs map[string]string

func (comparisonInputs) directories() []string { return []string{"tmp"} }

func (in comparisonInputs) cone() execution.Cone {
	c := execution.Cone{Files: map[string]execution.Entry{}, Links: map[string]string{}, Directories: in.directories()}
	for name, data := range in {
		if target, link := strings.CutPrefix(data, "->"); link {
			c.Links[name] = target
		} else {
			c.Files[name] = execution.Entry{Digest: execution.Digest{Hash: fmt.Sprintf("%x", sha256.Sum256([]byte(data))), Size: int64(len(data))}}
		}
	}
	return c
}

func compilerInputs(t *testing.T, result execution.Result) []string {
	t.Helper()
	deps, ok := execution.DepfileInputs(result.Stdout, "tmp/out")
	if !ok {
		t.Fatalf("invalid compiler report %q", result.Stdout)
	}
	return deps
}

func (in comparisonInputs) prediction(t *testing.T, paths map[string][]string) (func(comparisonInputs) bool, bool) {
	t.Helper()
	c := in.cone()
	o, ok := execution.ProjectAccesses(c.Staged(), paths)
	if !o.Holds(c) {
		t.Fatal("prediction rejects its own inputs")
	}
	return func(next comparisonInputs) bool { return o.Holds(next.cone()) }, !ok
}

func (in comparisonInputs) run(t *testing.T, ctx context.Context, grid execution.Executor, command string) execution.Result {
	t.Helper()
	// Measure the tool directly. The recorder starts before any setup
	// script, so its race runtime needs its options in the wire command.
	probe := func(script string) execution.Action {
		return execution.Action{
			Root: t.TempDir(), Arguments: []string{"/bin/sh", "-ec", script},
			Written:     map[string]execution.Written{},
			Environment: map[string]string{"PATH": "/usr/bin:/bin", "GORACE": "atexit_sleep_ms=0"},
		}
	}
	a := probe(command)
	a.Outputs = []string{"tmp/out"}
	a.Directories = in.directories()
	a.Fresh = true
	var links []string
	for _, name := range slices.Sorted(maps.Keys(in)) {
		value := in[name]
		if target, link := strings.CutPrefix(value, "->"); link {
			// Fixture links have clean targets relative to links/. Never
			// collapse an interior link/.. pair when projecting a path.
			if path.Dir(name) != "links" || strings.ContainsAny(name+target, "'") ||
				path.Clean(target) != target || !filepath.IsLocal(path.Join("links", target)) || path.IsAbs(target) {
				t.Fatal("invalid fixture link")
			}
			links = append(links, fmt.Sprintf("ln -s -- '%s' '%s'", target, name))
			continue
		}
		a.Written[name] = execution.Written{Content: []byte(value)}
	}
	if len(links) > 0 {
		producer := probe("mkdir -p links; " + strings.Join(links, "; "))
		producer.Outputs = []string{"links"}
		r, err := grid.Execute(ctx, producer)
		if err != nil || r.ExitCode != 0 || !r.Outputs["links"].Directory {
			t.Fatalf("staging links: %v %s", err, r.Stderr)
		}
		a.Held = r.Outputs
	}
	r, err := grid.Execute(ctx, a)
	if err != nil || r.Cached || r.ExitCode != 0 || r.Observation != nil || !r.Outputs["tmp/out"].Digest.Valid() {
		t.Fatalf("fresh run: %v cached=%t exit=%d stderr=%s", err, r.Cached, r.ExitCode, r.Stderr)
	}
	return r
}

func TestEmbeddedActionsShareOutputsAndCacheOnlySuccess(t *testing.T) {
	ctx, executor, _ := embeddedExecutor(t)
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
	checkEmbeddedCancellation(t, ctx, executor, execution.Action{Root: a.Root})
}

func checkEmbeddedCancellation(t *testing.T, ctx context.Context, executor execution.Executor, a execution.Action) {
	t.Helper()
	started := filepath.Join(t.TempDir(), "started")
	running, stop := context.WithCancel(ctx)
	defer stop()
	ended := make(chan error, 1)
	go func() {
		a.Arguments = []string{"/bin/sh", "-c", `echo "$PWD" > "$1"; /bin/sleep 30 & wait`, "sh", started}
		_, err := executor.Execute(running, a)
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

func TestEmbeddedRecordingUsesTheActionCache(t *testing.T) {
	ctx, g, _ := embeddedExecutor(t)
	if !g.(interface{ RecordsLocally() bool }).RecordsLocally() {
		t.Skip("no usable recording mount")
	}
	setup, err := confine.Encode(confine.Action{
		Home: ".frontseat/home", Temporary: ".frontseat/tmp",
		Environment: []confine.Variable{{Name: "DEMO", Parts: []string{"ready"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	a := execution.Action{
		Root: t.TempDir(), Observed: true, Platform: execution.Recorded(nil, ""), Label: "//demo:read", Told: setup,
		Arguments:   []string{"/bin/sh", "-ec", "test -d \"$HOME\" && test -d \"$TMPDIR\" && test \"$DEMO\" = ready || exit 13; cat read; if test -e absent;then cat absent;fi; ls d; echo ok > out"},
		Environment: map[string]string{"PATH": "/bin:/usr/bin"}, Outputs: []string{"out"},
		Written: map[string]execution.Written{"unused": {Content: []byte("other")}, "d/one": {Content: []byte("one")}},
	}
	for i, content := range []string{"first ", "first ", "first ", "second "} {
		if i == 2 {
			a.Written["unused"] = execution.Written{Content: []byte("changed")}
		}
		a.Written["read"] = execution.Written{Content: []byte(content)}
		r, err := g.Execute(ctx, a)
		if err != nil {
			t.Fatal(err)
		}
		if r.Cached != (i == 1 || i == 2) || r.ExitCode != 0 || string(r.Stdout) != content+"one\n" || r.Observation == nil || !r.Outputs["out"].Digest.Valid() {
			t.Fatalf("run %d: %+v", i, r)
		}
		o := r.Observation
		_, read := o.Files["read"]
		_, unused := o.Files["unused"]
		if !read || unused || len(o.Listings["d"]) != 1 || !slices.Contains(o.Absent, "absent") {
			t.Fatalf("incorrect recording: %+v", o)
		}
	}

	a.Fresh = true
	if got, err := g.Execute(ctx, a); err != nil || got.Cached || got.ExitCode != 0 {
		t.Fatalf("fresh recorded action: %+v %v", got, err)
	}
	a.Fresh = false
	a.Written["absent"] = execution.Written{Content: []byte("now ")}
	if got, err := g.Execute(ctx, a); err != nil || got.Cached || got.ExitCode != 0 || string(got.Stdout) != "second now one\n" {
		t.Fatalf("previously absent input: %+v %v", got, err)
	}
	a.Written["d/two"] = execution.Written{}
	if got, err := g.Execute(ctx, a); err != nil || got.Cached || got.ExitCode != 0 || string(got.Stdout) != "second now one\ntwo\n" {
		t.Fatalf("listing changed: %+v %v", got, err)
	}
	a.Told, err = confine.Encode(confine.Action{
		Home: ".frontseat/home", Temporary: ".frontseat/tmp",
		Environment: []confine.Variable{{Name: "DEMO", Parts: []string{"changed"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := g.Execute(ctx, a); err != nil || got.Cached || got.ExitCode != 13 {
		t.Fatalf("setup changed: %+v %v", got, err)
	}
	a.Told = setup
	a.Arguments = []string{"/bin/sh", "-ec", "echo diagnostic >&2; exit 23"}
	for range 2 {
		r, err := g.Execute(ctx, a)
		if err != nil || r.Cached || r.ExitCode != 23 || string(r.Stderr) != "diagnostic\n" || r.Observation != nil {
			t.Fatalf("failed recorded action: %+v %v", r, err)
		}
	}
	checkEmbeddedCancellation(t, ctx, g, execution.Action{Root: a.Root, Observed: true, Platform: a.Platform})
}

func TestEmbeddedRecordingSeparatesHostExecutables(t *testing.T) {
	ctx, g, _ := embeddedExecutor(t)
	if !g.(interface{ RecordsLocally() bool }).RecordsLocally() {
		t.Skip("no usable recording mount")
	}
	tool := filepath.Join(t.TempDir(), "tool")
	a := execution.Action{Root: t.TempDir(), Observed: true, Platform: execution.Recorded(nil, ""), Arguments: []string{tool}, Written: map[string]execution.Written{"unused": {}}}
	for i, word := range []string{"first", "first", "other"} {
		if err := os.WriteFile(tool, []byte("#!/bin/sh\necho "+word+"\n"), 0700); err != nil {
			t.Fatal(err)
		}
		a.Written["unused"] = execution.Written{Content: []byte{byte(i)}}
		r, err := g.Execute(ctx, a)
		if err != nil || r.Cached != (i == 1) || string(r.Stdout) != word+"\n" {
			t.Fatalf("host tool run %d: %+v %v", i, r, err)
		}
	}
}

func TestEmbeddedRecordingOutputInputs(t *testing.T) {
	ctx, g, _ := embeddedExecutor(t)
	if !g.(interface{ RecordsLocally() bool }).RecordsLocally() {
		t.Skip("no usable recording mount")
	}
	t.Run("removed staged output", func(t *testing.T) {
		a := execution.Action{Root: t.TempDir(), Observed: true, Platform: execution.Recorded(nil, ""), Arguments: []string{"/bin/sh", "-ec", "mkdir -p out; echo done > out/new"}, Outputs: []string{"out"}, Written: map[string]execution.Written{"out/old": {}, "out/keep": {}}}
		first, err := g.Execute(ctx, a)
		if err != nil || first.ExitCode != 0 || !first.Outputs["out"].Digest.Valid() {
			t.Fatalf("%+v %v", first, err)
		}
		delete(a.Written, "out/old")
		next, err := g.Execute(ctx, a)
		if err != nil || next.Cached || next.ExitCode != 0 || !next.Outputs["out"].Digest.Valid() || next.Outputs["out"].Digest == first.Outputs["out"].Digest {
			t.Fatalf("removed file retained: %+v %v", next, err)
		}
	})
	t.Run("new input in output parent", func(t *testing.T) {
		a := execution.Action{Root: t.TempDir(), Observed: true, Platform: execution.Recorded(nil, ""), Arguments: []string{"/bin/sh", "-ec", "if test -f d/in; then cat d/in; else echo absent; fi; echo ok > d/out"}, Outputs: []string{"d/out"}, Written: map[string]execution.Written{"unused": {}}}
		first, err := g.Execute(ctx, a)
		if err != nil || first.ExitCode != 0 || string(first.Stdout) != "absent\n" {
			t.Fatalf("%+v %v", first, err)
		}
		a.Written["d/in"] = execution.Written{Content: []byte("present")}
		next, err := g.Execute(ctx, a)
		if err != nil || next.Cached || next.ExitCode != 0 || string(next.Stdout) != "present" {
			t.Fatalf("new input missed: %+v %v", next, err)
		}
	})
}
