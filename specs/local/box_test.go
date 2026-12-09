package local

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"os/exec"
	"strings"
	"testing"

	"github.com/frontseat-dev/frontseat/stack/box"
	"github.com/frontseat-dev/frontseat/stack/testsupport/testbox"
	"github.com/frontseat-dev/frontseat/testsupport/testmodule"
	"github.com/frontseat-dev/frontseat/testsupport/testrequired"
)

// A box holds the plugins it was built with, whatever a build before it
// held: two plugins of one size and of different content, each laid out
// at the one moment every box is of, are each read back from their own
// image. The container runtime's builder keeps what it was given of a
// context by each file's size and time, so a plugin that changed and
// kept its size was once built into the box as it was before. The
// first plugin asked for again is the image its build recorded, and
// nothing is built. The control is the first plugin built again, after
// the record of its build is taken off, so that the runtime builds it:
// its builder, which kept each step it ran, makes the very image it
// made the first time. Not held: a builder that kept nothing makes
// another image of the same context, since a step that runs a command
// writes files of the moment it ran.
func TestABoxHoldsThePluginsItWasBuiltWithWhateverABuildBeforeItHeld(t *testing.T) {
	places.Beside(t)
	testrequired.Stack(t)
	testbox.Runtime(t)
	ctx := context.Background()
	root, err := testmodule.Root()
	if err != nil {
		t.Fatal(err)
	}
	// Of this run's own: no build before it was given either.
	first, second := make([]byte, 4096), make([]byte, 4096)
	_, _ = rand.Read(first)
	_, _ = rand.Read(second)
	// recorded are the names by which a build recorded what it made
	// (box.Made), of those an image has.
	recorded := func(tag string) []string {
		t.Helper()
		out, err := exec.Command("docker", "image", "inspect", "--format", "{{range .RepoTags}}{{println .}}{{end}}", tag).Output()
		if err != nil {
			t.Fatalf("reading the names of %s: %v", tag, err)
		}
		var records []string
		for _, name := range strings.Fields(string(out)) {
			if strings.HasPrefix(name, box.Repository+":"+box.Made) {
				records = append(records, name)
			}
		}
		return records
	}
	var said bytes.Buffer
	built := func(plugin []byte) string {
		t.Helper()
		said.Reset()
		tag, err := box.Build{Root: root, Plugins: map[string][]byte{"probe": plugin}, Log: &said}.Run(ctx)
		if err != nil {
			t.Fatal(err)
		}
		// Its tag is of its content, which holds this run's own plugin:
		// no other build made it, and nothing else runs it; nor its
		// record, which is of the same.
		records := recorded(tag)
		t.Cleanup(func() { _ = exec.Command("docker", append([]string{"image", "rm", tag}, records...)...).Run() })
		return tag
	}
	held := func(tag string) [32]byte {
		t.Helper()
		out, err := exec.Command("docker", "run", "--rm", "--network=none", "--entrypoint", "cat", tag, "/opt/frontseat/plugins/probe.wasm").Output()
		if err != nil {
			t.Fatalf("reading the plugin %s holds: %v", tag, err)
		}
		return sha256.Sum256(out)
	}

	one := built(first)
	two := built(second)

	if got := held(one); got != sha256.Sum256(first) {
		t.Errorf("%s holds %x, want the first plugin, %x", one, got, sha256.Sum256(first))
	}
	if got := held(two); got != sha256.Sum256(second) {
		t.Errorf("%s holds %x, want the second plugin, %x, not the first, %x", two, got, sha256.Sum256(second), sha256.Sum256(first))
	}
	if again := built(bytes.Clone(first)); again != one || strings.Contains(said.String(), "docker build") {
		t.Errorf("the first plugin asked for again is %s, want the image its build recorded, %s, and nothing built:\n%s", again, one, said.String())
	}
	records := recorded(one)
	if len(records) != 1 {
		t.Fatalf("the build of %s recorded %q, want one record", one, records)
	}
	if out, err := exec.Command("docker", "image", "rm", records[0]).CombinedOutput(); err != nil {
		t.Fatalf("taking the record off %s: %v: %s", one, err, out)
	}
	if again := built(bytes.Clone(first)); again != one || !strings.Contains(said.String(), "docker build") {
		t.Errorf("the first plugin built again is %s, want the image it made before, %s, built by the runtime:\n%s", again, one, said.String())
	}
}
