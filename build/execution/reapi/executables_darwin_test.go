//go:build darwin && frontseat_observation

package reapi

import (
	"crypto/rand"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/bazelbuild/remote-apis-sdks/go/pkg/digest"
	"github.com/bazelbuild/remote-apis-sdks/go/pkg/uploadinfo"
	re "github.com/bazelbuild/remote-apis/build/bazel/remote/execution/v2"

	"github.com/frontseat-dev/frontseat/build/execution"
	"github.com/frontseat-dev/frontseat/common/confine"
	"github.com/frontseat-dev/frontseat/internal/testing/testgrid"
)

func TestSharedExecutableRecordsEachAction(t *testing.T) {
	ctx := t.Context()
	g, err := Dial(ctx, Config{Address: testgrid.Address(t)})
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	tool, err := os.ReadFile(filepath.Join(runtime.GOROOT(), "bin", "gofmt"))
	if err != nil {
		t.Fatal(err)
	}
	setup, err := confine.Encode(confine.Action{Home: "home", Temporary: "tmp"})
	if err != nil {
		t.Fatal(err)
	}
	for _, install := range []string{confine.MiseInstalls + "/gofmt/1", "unmarked"} {
		shared := install != "unmarked"
		a := execution.Action{Root: t.TempDir(), Label: "//test:tool", Observed: true, Platform: execution.Recorded(map[string]string{"OSFamily": "darwin", "ISA": "aarch64"}, ""), Told: setup,
			Arguments: []string{"/bin/sh", "-ec", `/usr/bin/stat -f %i "$1/tool"; "$1/tool" "$1/config" input`, rand.Text(), install}}
		var inode string
		for _, step := range []struct {
			config, input string
			cached        bool
		}{{"a", "1", false}, {"b", "1", false}, {"b", "2", false}, {"b", "2", true}} {
			config := []byte("package " + step.config + "\n")
			dir, err := uploadinfo.EntryFromProto(&re.Directory{Files: []*re.FileNode{{Name: "config", Digest: digest.NewFromBlob(config).ToProto()}, {Name: "tool", Digest: digest.NewFromBlob(tool).ToProto(), IsExecutable: true}}})
			if err != nil {
				t.Fatal(err)
			}
			if _, _, err := g.upload(ctx, dir, uploadinfo.EntryFromBlob(tool), uploadinfo.EntryFromBlob(config)); err != nil {
				t.Fatal(err)
			}
			a.Held = map[string]execution.Held{install: {Directory: true, Digest: execution.Digest{Hash: dir.Digest.Hash, Size: dir.Digest.Size}}}
			a.Written = map[string]execution.Written{"input": {Content: []byte("package input" + step.input + "\n")}}
			got, err := g.Execute(ctx, a)
			if err != nil {
				t.Fatal(err)
			}
			id, value, ok := strings.Cut(string(got.Stdout), "\n")
			if !ok || value != "package "+step.config+"\npackage input"+step.input+"\n" || got.Cached != step.cached || got.ExitCode != 0 || got.Observation == nil {
				t.Fatalf("%+v: stdout=%q stderr=%q cached=%v observation=%v", step, got.Stdout, got.Stderr, got.Cached, got.Observation)
			}
			if !step.cached && inode != "" && (id == inode) != shared {
				t.Fatalf("%s: unexpected executable identities %s and %s", install, inode, id)
			}
			inode = id
			for _, name := range []string{install + "/tool", install + "/config", "input"} {
				if _, ok := got.Observation.Files[name]; !ok {
					t.Errorf("%+v missing read %s", step, name)
				}
			}
		}
	}
}
