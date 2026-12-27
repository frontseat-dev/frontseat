package build_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/frontseat-dev/frontseat/internal/testing/testpins"
	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
	"github.com/frontseat-dev/frontseat/sdk/go/buildclient"

	. "github.com/onsi/gomega"
)

// A local program sees its declared source snapshot and the arguments of
// this invocation. Writing a staged file leaves the checkout unchanged.
func TestLocalProgramStagesItsDeclaredSources(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	root := t.TempDir()
	w := &Workspace{scenario: spec, directory: root, at: spec.mountedWith(root, "backstage")}
	w.write("frontseat.yaml", "plugins: {backstage: {}}")
	w.write("mise.toml", "[env]\nLOCAL_MESSAGE = 'hello'\n")
	w.write("app/catalog-info.yaml", greeterComponent(false)+`  frontseat:
    actions:
      serve:
        kind: program
        command: ["bin/serve"]
        inputs: [bin/serve, message]
`)
	w.write("app/bin/serve", `#!/bin/sh
set -eu
test "$1" = "two words" || exit 11
test "$LOCAL_MESSAGE" = hello || exit 12
test "$(cat message)" = "$LOCAL_MESSAGE" || exit 13
test "$HOME" -ef ../.frontseat/home || exit 14
test ! -e secret || exit 15
echo changed > message
exit 17
`)
	spec.Expect(os.Chmod(filepath.Join(root, "app", "bin", "serve"), 0o755)).To(Succeed())
	w.write("app/message", "hello")
	w.write("app/secret", "private")
	done := w.localProgram("//app:custom.serve")
	spec.Expect(done.GetState()).To(Equal(buildv1.Run_STATE_SUCCEEDED), "%v", done)
	spec.Expect(int(done.GetExitCode())).To(Equal(17))
	spec.Expect(w.file("app/message")).To(HavePrefix("hello"))
}

// An interpreter can be the program itself or run a script from its
// declared sources. A system program is never substituted for a tool.
func TestLocalProgramRunsWithItsPinnedTools(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	root := t.TempDir()
	testpins.Own(t, root)
	w := &Workspace{scenario: spec, directory: root, at: spec.mountedWith(root, "backstage")}
	w.write("frontseat.yaml", "plugins: {backstage: {}}")
	w.write("app/catalog-info.yaml", greeterComponent(false)+`  frontseat:
    actions:
      serve:
        kind: program
        command: [node, bin/server]
        tools: [node]
        inputs: [bin/server]
      script:
        kind: program
        command: [bin/server]
        tools: [node]
        inputs: [bin/server]
      wrong:
        kind: program
        command: [sh]
        tools: [node]
`)
	w.write("app/bin/server", `#!/usr/bin/env node
if (process.argv[2] === "two words") process.exit(23)
`)
	spec.Expect(os.Chmod(filepath.Join(root, "app", "bin", "server"), 0o755)).To(Succeed())
	for _, name := range []string{"serve", "script"} {
		done := w.localProgram("//app:custom." + name)
		spec.Expect(done.GetState()).To(Equal(buildv1.Run_STATE_SUCCEEDED), "%v", done)
		spec.Expect(int(done.GetExitCode())).To(Equal(23))
	}
	wrong := w.localProgram("//app:custom.wrong")
	spec.Expect(wrong.GetState()).To(Equal(buildv1.Run_STATE_FAILED), "%v", wrong)
	spec.Expect(wrong.GetFailure()).To(ContainSubstring("not of the tools"))
}

func (w *Workspace) localProgram(label string) *buildv1.Run {
	spec := w.scenario
	spec.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	run, err := w.daemon().Run(ctx, buildclient.RunRequest{Target: label, Arguments: []string{"two words"}})
	spec.Expect(err).NotTo(HaveOccurred())
	defer func() { _, _ = run.Cancel(context.Background()) }()
	done, err := run.Wait(ctx)
	spec.Expect(err).NotTo(HaveOccurred())
	return done
}
