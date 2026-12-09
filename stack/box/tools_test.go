package box

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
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
// on it, under the names given them, and a stack whose Podman holds the
// images handed to it.
type machine struct {
	// source is what the go command makes of each program that is not
	// made of its own name.
	source map[string]string
	// names are the ids of the images the runtime holds, by each name
	// given one, and podman the ids the stack's Podman holds, by name.
	names, podman map[string]string
	// ran is each command run and not yet counted, in short, and
	// compiled what the go command was last told.
	ran, compiled []string
	// built is the last build the runtime was asked for.
	built build
}

// build is a build the runtime was asked for: what it was told, the
// bytes of the file it built by and of the file beside it that says
// what is left out, and the id of the image each build argument named.
type build struct {
	told         []string
	file, ignore string
	on           map[string]string
}

func theMachine() *machine {
	return &machine{source: map[string]string{}, names: map[string]string{}, podman: map[string]string{}}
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
	last := arguments[len(arguments)-1]
	switch said {
	case "go build":
		m.compiled = arguments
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
		// An image is of its context, by its name of what it holds, of
		// the file it is built by and of what the runtime is told.
		file, err := os.ReadFile(following("--file"))
		if err != nil {
			return nil, err
		}
		ignore, _ := os.ReadFile(following("--file") + ".dockerignore")
		m.built = build{told: slices.Clone(arguments), file: string(file), ignore: string(ignore), on: map[string]string{}}
		told := slices.Clone(arguments)
		for _, own := range []string{"--iidfile", "--tag", "--file"} {
			told[slices.Index(told, own)+1] = ""
		}
		// An argument that names an image is that image, by any name.
		for at, each := range told {
			if argument, name, _ := strings.Cut(each, "="); m.names[name] != "" {
				m.built.on[argument], told[at] = m.names[name], argument+"="+m.names[name]
			}
		}
		told[len(told)-1] = filepath.Base(last)
		digest := sha256.Sum256(fmt.Appendf(file, "%q %q %q", ignore, told, command.Env[len(command.Env)-1]))
		id := "sha256:" + hex.EncodeToString(digest[:])
		m.names[following("--tag")] = id
		return nil, os.WriteFile(following("--iidfile"), []byte(id+"\n"), 0o644)
	case "docker image ls":
		begins, _ := strings.CutSuffix(strings.TrimPrefix(following("--filter"), "reference="), "*")
		var listed strings.Builder
		for name, id := range m.names {
			if strings.HasPrefix(name, begins) {
				_, tag, _ := strings.Cut(name, ":")
				fmt.Fprintln(&listed, tag, id)
			}
		}
		return []byte(listed.String()), nil
	case "docker tag":
		id, named := m.names[arguments[2]]
		if !named && slices.Contains(slices.Collect(maps.Values(m.names)), arguments[2]) {
			id, named = arguments[2], true
		}
		if !named {
			return nil, errors.New("no such image")
		}
		m.names[arguments[3]] = id
	case "docker image rm":
		delete(m.names, last)
	case "docker image inspect":
		id, named := m.names[last]
		if !named {
			return nil, errors.New("no such image")
		}
		return []byte(id + "\n"), nil
	}
	return nil, nil
}

// recorded are the names by which builds recorded what they made.
func (m *machine) recorded() []string {
	var out []string
	for name := range m.names {
		if strings.Contains(name, ":"+Made) {
			out = append(out, name)
		}
	}
	return out
}

// made is what a probe image is made of.
type made struct{ content, file, ignore, argument, platform, base string }

// asked asks the machine for the probe image made of what is said, as a
// build asks for an image, and returns its tag.
func (m *machine) asked(t *testing.T, of made, also string) string {
	t.Helper()
	dir := t.TempDir()
	testfiles.Tree(t, dir, map[string]string{"context/program": of.content, "checkout/Dockerfile": of.file})
	if of.ignore != "" {
		testfiles.Tree(t, dir, map[string]string{"checkout/Dockerfile.dockerignore": of.ignore})
	}
	from := map[string]string{}
	if of.base != "" {
		// The runtime holds the image it is built on, under a tag.
		from["BASE"], m.names["base:latest"] = of.base, of.base
	}
	tag, err := image{
		repository: "probe", what: "the probe", dockerfile: filepath.Join(dir, "checkout", "Dockerfile"), laid: filepath.Join(dir, "context"), dir: dir,
		arguments: []string{of.argument}, platform: of.platform, from: from,
		also: also, within: time.Minute, say: func(string, ...any) {}, tools: m.tools(),
	}.build(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return tag
}

// An image is built once of what it is made of: asked for again with
// the same context, file, arguments, platform and image to build on,
// the runtime that holds what a build recorded is asked for no build,
// and the image has its tags again. The controls: other content in the
// context, another file to build it by, a file beside that one which
// says what is left out, another argument, another platform, another
// image to build on, and an image whose record is gone are each built.
func TestAnImageABuildRecordedMadeOfTheSameIsNotBuiltAgain(t *testing.T) {
	on := theMachine()
	asked := func(of made) string {
		t.Helper()
		tag := on.asked(t, of, "probe:local")
		if on.names[tag] == "" || on.names["probe:local"] != on.names[tag] {
			t.Fatalf("the image is tagged %s, and the runtime names %v", tag, on.names)
		}
		return tag
	}
	one := made{content: "one", file: "FROM scratch\n", argument: "A=1", platform: "linux/arm64", base: "sha256:base"}
	first := asked(one)
	if built := on.did("docker build"); built != 1 {
		t.Fatalf("the control: an image the runtime does not hold was built %d times", built)
	}
	delete(on.names, first)
	on.names["probe:local"] = "sha256:another"
	if again := asked(one); again != first {
		t.Errorf("made of the same, the image is %s and then %s", first, again)
	}
	if built := on.did("docker build"); built != 0 {
		t.Errorf("an image a build recorded, made of the same, was built %d times more", built)
	}
	for what, change := range map[string]func(*made){
		"other content":                      func(other *made) { other.content = "two" },
		"another file":                       func(other *made) { other.file = "FROM scratch\nUSER 1\n" },
		"a file beside that leaves out":      func(other *made) { other.ignore = "program\n" },
		"another argument":                   func(other *made) { other.argument = "A=2" },
		"another platform":                   func(other *made) { other.platform = "linux/amd64" },
		"another image where it is built on": func(other *made) { other.base = "sha256:moved" },
	} {
		other := one
		change(&other)
		asked(other)
		if built := on.did("docker build"); built != 1 {
			t.Errorf("the control: an image of %s was built %d times", what, built)
		}
	}
	if again := asked(one); again != first || on.did("docker build") != 0 {
		t.Errorf("the image built first, asked for again after others, is %s and not %s, or was built again", again, first)
	}
	for _, record := range on.recorded() {
		delete(on.names, record)
	}
	asked(one)
	if built := on.did("docker build"); built != 1 {
		t.Errorf("the control: an image whose record is gone was built %d times", built)
	}
}

// Only the image a build made is taken for what it recorded. An image
// built on it carries none of its names, and a record moved onto one,
// which then names an image by another's id, is no record: the image is
// built, and the one built on it is never taken for it. The control: the
// record as the build left it, by which nothing is built.
func TestAnImageBuiltOnWhatWasMadeIsNotTakenForIt(t *testing.T) {
	on := theMachine()
	asked := func() string {
		t.Helper()
		return on.asked(t, made{content: "one", file: "FROM scratch\n"}, "")
	}
	first := asked()
	built, records := on.names[first], on.recorded()
	if len(records) != 1 || on.did("docker build") != 1 {
		t.Fatalf("a build recorded %q", records)
	}
	if again := asked(); again != first || on.did("docker build") != 0 {
		t.Fatalf("the control: by the record its build left, the image is %s after %s, or was built again", again, first)
	}
	// An image built on the first, as `FROM probe:<tag>` makes one, to
	// which the record is moved; the first image keeps its other names.
	const derived = "sha256:00000000000000000000000000000000000000000000000000000000000000d1"
	on.names["another:latest"], on.names[records[0]] = derived, derived
	again := asked()
	if built := on.did("docker build"); built != 1 {
		t.Errorf("a record moved onto an image built on what was made was taken, and nothing was built (%d builds)", built)
	}
	if on.names[again] != built || on.names[again] == derived {
		t.Errorf("asked for again, the image is %s, which names %s; the build made %s and the other is %s", again, on.names[again], built, derived)
	}
}

// The runtime builds what is recorded: by the very bytes of the file
// that were read, and of the file beside it that says what is left out,
// from this build's own directory and not the checkout's, where either
// may change meanwhile; for the platform said; and on the image whose
// id is recorded, by a name of this build's own that goes with it,
// whatever a tag names by then. The control: the checkout's own file is
// there, and is not what the runtime is told.
func TestTheRuntimeBuildsByAndOnWhatIsRecorded(t *testing.T) {
	on := theMachine()
	const base = "sha256:00000000000000000000000000000000000000000000000000000000000000ba"
	on.asked(t, made{content: "one", file: "FROM scratch\n", ignore: "left-out\n", platform: "linux/arm64", base: base}, "")
	built := on.built
	at := built.told[slices.Index(built.told, "--file")+1]
	if filepath.Base(filepath.Dir(at)) == "checkout" || built.file != "FROM scratch\n" || built.ignore != "left-out\n" {
		t.Errorf("the runtime built by %s, holding %q and leaving out %q", at, built.file, built.ignore)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(at), "checkout", "Dockerfile")); err != nil {
		t.Errorf("the control: the checkout's file is not where this test put it: %v", err)
	}
	if told := slices.Index(built.told, "--platform"); told < 0 || built.told[told+1] != "linux/arm64" {
		t.Errorf("the runtime was told %q, and no platform", built.told)
	}
	if built.on["BASE"] != base {
		t.Errorf("the runtime built on %q, and the image recorded is %s", built.on, base)
	}
	for name := range on.names {
		if strings.HasPrefix(name, "probe:on-") || strings.HasPrefix(name, "probe:building-") {
			t.Errorf("the build left its own name %s", name)
		}
	}
}

// A box asked for again with nothing changed asks the go command once
// for all its programs, which says itself whether their source is as it
// was, and the runtime for no build. The go command is told to leave
// out of each program where its checkout is and what commit it is at.
// The controls: a program whose source changed, and a plugin that
// changed, are each one build more, and what was built first is built
// no more when it is asked for again.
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
	for _, flag := range []string{"-trimpath", "-buildvcs=false"} {
		if !slices.Contains(on.compiled, flag) {
			t.Errorf("the go command is told %q, without %s", on.compiled, flag)
		}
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
	if handed, err := give(ctx, on.tools(), "a-stack", "probe:0123"); err != nil || !handed {
		t.Fatal(handed, err)
	}
	if handed := on.did("docker save"); handed != 1 {
		t.Fatalf("the control: an image the stack's Podman does not hold was handed over %d times", handed)
	}
	if handed, err := give(ctx, on.tools(), "a-stack", "probe:0123"); err != nil || handed {
		t.Fatal(handed, err)
	}
	if handed := on.did("docker save"); handed != 0 {
		t.Errorf("an image the stack's Podman holds was handed over %d times more", handed)
	}
	on.podman["probe:0123"] = "sha256:4567"
	if handed, err := give(ctx, on.tools(), "a-stack", "probe:0123"); err != nil || !handed {
		t.Fatal(handed, err)
	}
	if handed := on.did("docker save"); handed != 1 || on.podman["probe:0123"] != "sha256:0123" {
		t.Errorf("the control: an image the stack's Podman holds another under the name of was handed over %d times", handed)
	}
}
