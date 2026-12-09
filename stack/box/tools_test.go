package box

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/frontseat-dev/frontseat/testsupport/testfiles"
	"github.com/frontseat-dev/frontseat/testsupport/testmodule"
)

// machine answers in the place of the go command and of the container
// runtime, and keeps what was run: a runtime that holds the images built
// on it, each by what it said it was made of, and a stack whose Podman
// holds the images handed to it.
type machine struct {
	// source is what the go command makes of each program that is not
	// made of its own name.
	source map[string]string
	// images are the ids of the images the runtime holds, by what each
	// says it was made of; names are the ids by each name given one; and
	// podman the ids the stack's Podman holds, by name.
	images, names, podman map[string]string
	// ran is each command run since it was last read, in short.
	ran []string
}

func theMachine() *machine {
	return &machine{source: map[string]string{}, images: map[string]string{}, names: map[string]string{}, podman: map[string]string{}}
}

func (m *machine) tools() tools {
	return tools{output: m.output, piped: func(from, to *exec.Cmd) error {
		m.ran = append(m.ran, "docker save")
		id, named := m.names[from.Args[2]]
		if !named {
			return errors.New("no such image")
		}
		m.podman[from.Args[2]] = id
		return nil
	}}
}

// did returns how often a command was run since this was last asked of
// that command, and forgets those runs of it.
func (m *machine) did(command string) int {
	before := len(m.ran)
	m.ran = slices.DeleteFunc(m.ran, func(each string) bool { return each == command })
	return before - len(m.ran)
}

func (m *machine) output(command *exec.Cmd) ([]byte, error) {
	arguments := command.Args
	following := func(flag string) string {
		if at := slices.Index(arguments, flag); at >= 0 && at+1 < len(arguments) {
			return arguments[at+1]
		}
		return ""
	}
	if at := slices.Index(arguments, "podman"); at >= 0 {
		m.ran = append(m.ran, "podman "+arguments[at+1])
		if arguments[at+1] != "image" {
			return nil, nil
		}
		id, held := m.podman[arguments[len(arguments)-1]]
		if !held {
			return nil, errors.New("image not known")
		}
		return []byte("0000 " + id + "\n"), nil
	}
	said := strings.Join(arguments[:2], " ")
	if arguments[1] == "image" {
		said += " " + arguments[2]
	}
	m.ran = append(m.ran, said)
	switch said {
	case "go build":
		into := following("-o")
		for _, each := range arguments {
			if program, is := strings.CutPrefix(each, "./"); is {
				made, changed := m.source[path.Base(program)]
				if !changed {
					made = path.Base(program)
				}
				if err := os.WriteFile(filepath.Join(into, path.Base(program)), []byte(made), 0o755); err != nil {
					return nil, err
				}
			}
		}
	case "docker build":
		_, of, _ := strings.Cut(following("--label"), "=")
		digest := sha256.Sum256([]byte(of))
		id := "sha256:" + hex.EncodeToString(digest[:])
		m.images[of], m.names[following("--tag")] = id, id
		return nil, os.WriteFile(following("--iidfile"), []byte(id+"\n"), 0o644)
	case "docker image ls":
		_, of, _ := strings.Cut(strings.TrimPrefix(following("--filter"), "label="), "=")
		return []byte(m.images[of] + "\n"), nil
	case "docker tag":
		id, named := m.names[arguments[2]]
		if !named && slices.Contains(slices.Collect(maps.Values(m.images)), arguments[2]) {
			id, named = arguments[2], true
		}
		if !named {
			return nil, errors.New("no such image")
		}
		m.names[arguments[3]] = id
	case "docker image rm":
		delete(m.names, arguments[3])
	case "docker image inspect":
		id, named := m.names[arguments[len(arguments)-1]]
		if !named {
			return nil, errors.New("no such image")
		}
		return []byte(id + "\n"), nil
	}
	return nil, nil
}

// An image is built once of what it is made of: asked for again with
// the same context, file and arguments, the runtime that holds it is
// asked for no build, and the image has its tags. The controls: other
// content in the context, another file to build it by, another argument
// and an image the runtime holds no longer are each built.
func TestAnImageTheRuntimeHoldsMadeOfTheSameIsNotBuiltAgain(t *testing.T) {
	on := theMachine()
	dockerfile := filepath.Join(t.TempDir(), "Dockerfile")
	asked := func(content, file, argument string) string {
		t.Helper()
		dir := t.TempDir()
		testfiles.Tree(t, dir, map[string]string{"context/program": content})
		if err := os.WriteFile(dockerfile, []byte(file), 0o644); err != nil {
			t.Fatal(err)
		}
		tag, err := image{
			repository: "probe", what: "the probe", dockerfile: dockerfile, laid: filepath.Join(dir, "context"), dir: dir,
			arguments: []string{argument}, also: "probe:local", within: time.Minute, say: func(string, ...any) {}, tools: on.tools(),
		}.build(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if on.names[tag] == "" || on.names["probe:local"] != on.names[tag] {
			t.Fatalf("the image is tagged %s, and the runtime names %v", tag, on.names)
		}
		return tag
	}
	first := asked("one", "FROM scratch\n", "A=1")
	if built := on.did("docker build"); built != 1 {
		t.Fatalf("the control: an image the runtime does not hold was built %d times", built)
	}
	delete(on.names, first)
	on.names["probe:local"] = "sha256:another"
	if again := asked("one", "FROM scratch\n", "A=1"); again != first {
		t.Errorf("made of the same, the image is %s and then %s", first, again)
	}
	if built := on.did("docker build"); built != 0 {
		t.Errorf("an image the runtime holds, made of the same, was built %d times more", built)
	}
	seen := map[string]bool{first: true}
	for what, other := range map[string][3]string{
		"other content":    {"two", "FROM scratch\n", "A=1"},
		"another file":     {"one", "FROM scratch\nUSER 1\n", "A=1"},
		"another argument": {"one", "FROM scratch\n", "A=2"},
	} {
		tag := asked(other[0], other[1], other[2])
		if built := on.did("docker build"); built != 1 || seen[tag] {
			t.Errorf("the control: an image of %s was built %d times, as %s", what, built, tag)
		}
		seen[tag] = true
	}
	clear(on.images)
	asked("one", "FROM scratch\n", "A=1")
	if built := on.did("docker build"); built != 1 {
		t.Errorf("the control: an image the runtime holds no longer was built %d times", built)
	}
}

// A box asked for again with nothing changed asks the go command once
// for all its programs, which says itself whether their source is as it
// was, and the runtime for no build. The controls: a program whose
// source changed, and a plugin that changed, are each one build more,
// and what was built first is built no more when it is asked for again.
func TestABoxAskedForAgainWithNothingChangedIsNotBuilt(t *testing.T) {
	root, err := testmodule.Root()
	if err != nil {
		t.Fatal(err)
	}
	on := theMachine()
	box := func(plugin string) string {
		t.Helper()
		tag, err := Build{Root: root, Architecture: "arm64", Plugins: map[string][]byte{"go": []byte(plugin)}, tools: on.tools()}.Run(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return tag
	}
	first := box("a plugin")
	if on.did("docker build") != 1 {
		t.Fatal("the control: a box the runtime does not hold was not built once")
	}
	on.ran = nil
	again := box("a plugin")
	if compiled, built := on.did("go build"), on.did("docker build"); again != first || compiled != 1 || built != 0 {
		t.Errorf("with nothing changed the box is %s after %s, the go command was asked %d times and the runtime for %d builds", again, first, compiled, built)
	}
	on.source["frontseat-box"] = "changed"
	changed := box("a plugin")
	if built := on.did("docker build"); built != 1 || changed == first {
		t.Errorf("the control: a box whose program changed was built %d times, as %s", built, changed)
	}
	other := box("another plugin")
	if built := on.did("docker build"); built != 1 || other == changed {
		t.Errorf("the control: a box whose plugin changed was built %d times, as %s", built, other)
	}
	delete(on.source, "frontseat-box")
	if back := box("a plugin"); back != first || on.did("docker build") != 0 {
		t.Errorf("the box built first, asked for again after others, is %s and not %s, or was built again", back, first)
	}
}

// An image is handed to the stack's Podman once: where that Podman
// holds it under its name, by the digest the runtime names it by, it is
// not handed over again. The control: one Podman holds under that name
// by another digest is not the image, and is handed over.
func TestAnImageTheStacksPodmanHoldsIsNotHandedOverAgain(t *testing.T) {
	on := theMachine()
	on.names["probe:0123"] = "sha256:0123"
	ctx := context.Background()
	if err := give(ctx, on.tools(), "a-stack", "probe:0123"); err != nil {
		t.Fatal(err)
	}
	if handed := on.did("docker save"); handed != 1 {
		t.Fatalf("the control: an image the stack's Podman does not hold was handed over %d times", handed)
	}
	if err := give(ctx, on.tools(), "a-stack", "probe:0123"); err != nil {
		t.Fatal(err)
	}
	if handed := on.did("docker save"); handed != 0 {
		t.Errorf("an image the stack's Podman holds was handed over %d times more", handed)
	}
	on.podman["probe:0123"] = "sha256:4567"
	if err := give(ctx, on.tools(), "a-stack", "probe:0123"); err != nil {
		t.Fatal(err)
	}
	if handed := on.did("docker save"); handed != 1 || on.podman["probe:0123"] != "sha256:0123" {
		t.Errorf("the control: an image the stack's Podman holds another under the name of was handed over %d times", handed)
	}
}
