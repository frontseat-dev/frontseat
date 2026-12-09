// Package box builds the box image: what a workspace's sandbox runs. It
// is the box's supervisor, the command line, which is the build daemon
// it starts too, and the plugins, built from this repository as it
// stands, laid on the sandbox image the local grid's
// workers run (local.Files.Image). Nothing is fetched over the
// network.
//
// It is the one build of the box: `mise run build` (frontseat-stack box),
// the local stack (frontseat-stack up) and the gate before the tests it
// runs all build it here. Every build is tagged by what it holds
// (frontseat-box-image:<the first twelve hex digits of its image id>), a tag no
// other build moves, since another content is another tag: whoever runs
// the box by that tag runs what was built, whatever any checkout tags
// frontseat-box-image:local after.
package box

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/frontseat-dev/frontseat/core/poll"
	"github.com/frontseat-dev/frontseat/stack/local"
)

// built is the moment every box image is of: an image is what it holds,
// not when it was made.
var built = time.Unix(0, 0)

// Build is what one build of the box image is given.
type Build struct {
	// Root is this repository's root: where the supervisor and the
	// command line are built from, and where box is.
	Root string
	// Tag is a name the image is tagged beside the one of its content,
	// for a person to ask for it by (frontseat-box-image:local); empty, none.
	// It is whatever was built last, from any checkout: nothing that must
	// run this build's box names it.
	Tag string
	// Architecture is the container runtime's: "aarch64" or "arm64" for
	// arm64, anything else for amd64. Empty, the runtime is asked.
	Architecture string
	// Plugins are the wasm modules a build loads, by name: the image
	// holds each as plugins/<name>.wasm, and a build daemon in the box
	// loads every one.
	Plugins map[string][]byte
	// Log is where the build says what it does; nil says nothing.
	Log io.Writer

	// tools is how it runs the go command and the container runtime's;
	// unset, the programs themselves.
	tools tools
}

// Repository is the name every box image is tagged in.
const Repository = "frontseat-box-image"

// Run builds the image and returns its tag of its content, once that and
// Tag, where one is given, are on it.
func (b Build) Run(ctx context.Context) (string, error) {
	if b.Root == "" {
		return "", fmt.Errorf("a box build names the repository's root")
	}
	goarch, err := goarchOf(ctx, b.Architecture)
	if err != nil {
		return "", err
	}
	say := func(format string, args ...any) {
		if b.Log != nil {
			fmt.Fprintf(b.Log, format+"\n", args...)
		}
	}
	names := make([]string, 0, len(b.Plugins))
	for name := range b.Plugins {
		if name == "" || strings.ContainsAny(name, "/\\.") {
			return "", fmt.Errorf("a plugin is named %q: a name is a word, not a path", name)
		}
		names = append(names, name)
	}
	sort.Strings(names)
	dir, err := os.MkdirTemp("", "frontseat-box-")
	if err != nil {
		return "", err
	}
	// The directory is this build's own, made just above.
	defer os.RemoveAll(dir)
	laid := filepath.Join(dir, "context")
	if err := os.MkdirAll(filepath.Join(laid, "plugins"), 0o755); err != nil {
		return "", err
	}

	held := slices.Sorted(maps.Keys(programs))
	say("building %s for linux/%s", strings.Join(held, ", "), goarch)
	if err := linux(ctx, b.tools, b.Root, goarch, laid, held...); err != nil {
		return "", err
	}
	for _, name := range names {
		if err := os.WriteFile(filepath.Join(laid, "plugins", name+".wasm"), b.Plugins[name], 0o644); err != nil {
			return "", err
		}
	}
	files, err := local.Read(b.Root)
	if err != nil {
		return "", err
	}
	sandbox, err := files.Image()
	if err != nil {
		return "", err
	}
	// A build that reaches for nothing over the network: the sandbox
	// image is on this machine already, and all else is in the context.
	return image{
		on:         sandbox,
		platform:   "linux/" + goarch,
		tools:      b.tools,
		repository: Repository,
		what:       "the box image",
		dockerfile: filepath.Join(b.Root, "stack", "box.Dockerfile"),
		laid:       laid,
		dir:        dir,
		arguments:  []string{"SANDBOX_IMAGE=" + sandbox},
		also:       b.Tag,
		within:     5 * time.Minute,
		say:        say,
	}.build(ctx)
}

// image is one build of an image of this repository, tagged by what it
// holds.
type image struct {
	// repository is the name it is tagged in, what is what it is called
	// where it fails, dockerfile what it is built by, and on the image
	// it is built on, as a person is told it.
	repository, what, dockerfile, on string
	// laid is its context, laid out, and dir a directory of the build's
	// own, beside it, where the runtime writes the image's id.
	laid, dir string
	// arguments are its build arguments, each NAME=value.
	arguments []string
	// platform is the system and architecture it is built for, which
	// the runtime is told.
	platform string
	// from is each image it is built on that the file it is built by
	// takes by a build argument: the argument's name, and the image's
	// id. The runtime is told, as that argument, a name of this build's
	// own given to the image of that id, so that it is built on the
	// image its record is of, whatever a tag names by then.
	from map[string]string
	// also is a tag it is given beside its tag of its content; empty, none.
	also string
	// within is how long the runtime is given to build it: a runtime that
	// does not answer is reported, not waited on.
	within time.Duration
	say    func(format string, args ...any)
	tools  tools
}

// Made is what the tag begins with by which a build records what it
// made: <repository>:of-<the first forty hex digits of what the image
// was made of>-<the sixty-four of the id of the image made>, given the
// image last, after its build has ended and its tag of its content is
// on it. What an image was made of is a digest of its context, of the
// very bytes of the file it is built by and of the file beside that
// which says what of the context the runtime leaves out, there or not
// (<file>.dockerignore; one in the context is in the context), of how
// the runtime was told to build it, its build arguments and its
// platform among it, and of the id of each image it is built on that
// is given by a build argument; an image named by a digest is in the
// file or the arguments. The record is a name, and no part of the
// image: an image built on this one, or made from a container of it,
// does not carry it, as it would a label.
//
// Not held: the names of this machine's images are its user's. Whoever
// runs the runtime's command can write such a name on any image, with
// that image's own id in it, and it is then taken for what a build
// made; a name moved to another image is not, since the id in it is
// no longer the image's. What an image is made of says what it was
// built by and of what of this machine, and not everything a build
// resolved: the stack's image installs Wolfi's packages, each named at
// its version, and what those depend on is resolved when it is built,
// so that an image recorded is taken where a build made now, of the
// same, would hold other packages. Nor does it say which builder built
// it: the runtime's version, its builder and the builder's own
// settings are no part of it.
const Made = "of-"

// record is the name by which a build records that the image of an id
// is made of what it says.
func (i image) record(of, id string) string {
	return i.repository + ":" + Made + of[:40] + "-" + strings.TrimPrefix(id, "sha256:")
}

// build returns the image's tag of its content, once that and the other
// tag, where one is given, are on it. An image a build recorded that it
// made of the same (Made), which the runtime still holds by that id, is
// the image, and nothing is built; otherwise it is built, and recorded.
func (i image) build(ctx context.Context) (string, error) {
	deadline, cancel := context.WithTimeout(ctx, i.within)
	defer cancel()
	// The context's files are of one moment, so that the runtime's
	// builder, which keeps each step it has run, takes the same context
	// for the same steps and answers with the image it made before. A
	// build that changes nothing then leaves the tag on the image it was
	// on, and whoever holds that image by its id, as a runtime does
	// between resolving a tag and starting a container, still finds it.
	// Not held: the same context built where the builder kept nothing
	// is another image, since a step that runs a command (RUN) writes
	// files of the moment it ran (measured: two builds with --no-cache
	// of one context and file have two ids). What holds one image to
	// what it is made of is the record of the build that made it (Made).
	if err := filepath.WalkDir(i.laid, func(path string, _ os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		return os.Chtimes(path, built, built)
	}); err != nil {
		return "", err
	}
	// The runtime's builder keeps what it was given of a context by its
	// directory's name and each file's size and time, which are the same
	// for every build: a plugin changed and of the same size would be
	// built as it was before. The context is named by what it holds, so
	// the same content keeps one name, and so one image, and other
	// content is never taken for it.
	named, err := byContent(i.laid)
	if err != nil {
		return "", err
	}
	if err := os.Rename(i.laid, named); err != nil {
		return "", err
	}
	i.laid = named
	// The file it is built by is read once, and the runtime builds by
	// those very bytes, beside the context in this build's own
	// directory: what is recorded is of the file that was built by,
	// whatever the checkout's becomes meanwhile. So with the file beside
	// it that says what of the context is left out, which the runtime
	// looks for by the file's name.
	file := filepath.Join(i.dir, "Dockerfile")
	dockerfile, err := os.ReadFile(i.dockerfile)
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(file, dockerfile, 0o644); err != nil {
		return "", err
	}
	ignore, err := os.ReadFile(i.dockerfile + ".dockerignore")
	ignores := err == nil
	if ignores {
		err = os.WriteFile(file+".dockerignore", ignore, 0o644)
	} else if errors.Is(err, os.ErrNotExist) {
		err = nil
	}
	if err != nil {
		return "", err
	}
	// How the runtime is told to build it, whichever build it is.
	told := []string{"build",
		"--pull=false",
		// No account of the build is attached: it would say when, and
		// make each build an image of its own.
		"--provenance=false",
		// The platform is said, so that what is recorded and what is
		// built are of one, whatever the runtime or its environment
		// would choose.
		"--platform", i.platform,
	}
	for _, argument := range i.arguments {
		told = append(told, "--build-arg", argument)
	}
	moment := "SOURCE_DATE_EPOCH=" + strconv.FormatInt(built.Unix(), 10)
	on := slices.Sorted(maps.Keys(i.from))
	digest := sha256.New()
	fmt.Fprintf(digest, "%s\n%d\n%s\n%t %d\n%s\n%q %q\n", filepath.Base(i.laid), len(dockerfile), dockerfile, ignores, len(ignore), ignore, told, moment)
	for _, argument := range on {
		fmt.Fprintf(digest, "%q %q\n", argument, i.from[argument])
	}
	of := hex.EncodeToString(digest.Sum(nil))
	if tag, there := i.there(deadline, of); there {
		i.say("%s is there already, made of the same: %s", i.what, tag)
		return tag, nil
	}
	i.say("docker build %s on %s", i.repository, i.on)
	// The build is known by the id the runtime writes of it, and is
	// tagged by its content from that: a tag another build may give too
	// could be moved between this one's end and its reading the tag. It
	// is built under a name no other build gives, which holds it until
	// then, and which is taken off after.
	made := filepath.Join(i.dir, "image")
	own := fmt.Sprintf("%d-%d", os.Getpid(), time.Now().UnixNano())
	building := i.repository + ":building-" + own
	// Each image it is built on is given a name of this build's own, by
	// its id, which the runtime is told and which goes with the build.
	for at, argument := range on {
		name := fmt.Sprintf("%s:on-%s-%d", i.repository, own, at)
		if err := i.tagged(deadline, i.from[argument], name); err != nil {
			return "", err
		}
		defer func() {
			_, _ = i.tools.run(exec.CommandContext(context.WithoutCancel(ctx), "docker", "image", "rm", name))
		}()
		told = append(told, "--build-arg", argument+"="+name)
	}
	arguments := append(told,
		"--file", file,
		"--iidfile", made,
		"--tag", building,
	)
	// The context is what was laid out, and the id is written beside it,
	// in nothing the image holds.
	command := exec.CommandContext(deadline, "docker", append(arguments, i.laid)...)
	command.Env = append(os.Environ(), moment)
	if _, err := i.tools.run(command); err != nil {
		if deadline.Err() != nil {
			return "", fmt.Errorf("building %s: the container runtime did not finish within %s: %w", i.what, i.within, err)
		}
		return "", fmt.Errorf("building %s: %w", i.what, err)
	}
	// The name it was built under is this build's own, and goes with it;
	// the image keeps the tags given it below.
	defer func() {
		_, _ = i.tools.run(exec.CommandContext(context.WithoutCancel(ctx), "docker", "image", "rm", building))
	}()
	read, err := os.ReadFile(made)
	if err != nil {
		return "", fmt.Errorf("building %s: the runtime wrote no id of it: %w", i.what, err)
	}
	id := strings.TrimSpace(string(read))
	tag, err := tagOf(i.repository, id)
	if err != nil {
		return "", err
	}
	// The record last: it says a build ended, with its tags on what it
	// made.
	if err := i.tagged(deadline, building, tag, i.also, i.record(of, id)); err != nil {
		return "", err
	}
	i.say("tagged %s", tag)
	return tag, nil
}

// tagged gives an image, by a name or an id it has, each name given
// that is not empty.
func (i image) tagged(ctx context.Context, held string, names ...string) error {
	for _, name := range names {
		if name == "" {
			continue
		}
		if _, err := i.tools.run(exec.CommandContext(ctx, "docker", "tag", held, name)); err != nil {
			return fmt.Errorf("tagging %s %s: %w", i.what, name, err)
		}
	}
	return nil
}

// there is the tag of an image a build recorded that it made of the
// same, once its tags are on it, and whether there is one. The runtime
// is asked for the names that record so, each with the id of the image
// it is on now; a name on the image whose id it says is a record, and
// one on any other image, as one moved to an image built on what was
// made, is none. The first image recorded that takes its tags is the
// image. Where the runtime cannot be asked, holds no record or none
// takes its tags, as one removed meanwhile, there is none, and the
// image is built.
func (i image) there(ctx context.Context, of string) (string, bool) {
	listed, err := i.tools.run(exec.CommandContext(ctx, "docker", "image", "ls", "--no-trunc", "--filter", "reference="+i.record(of, "*"), "--format", "{{.Tag}} {{.ID}}"))
	if err != nil {
		return "", false
	}
	for _, line := range slices.Sorted(strings.Lines(string(listed))) {
		name, id, _ := strings.Cut(strings.TrimSpace(line), " ")
		tag, err := tagOf(i.repository, id)
		if err != nil || i.repository+":"+name != i.record(of, id) {
			continue
		}
		if i.tagged(ctx, id, tag, i.also) == nil {
			return tag, true
		}
	}
	return "", false
}

// byContent is the name, beside laid, of a context that holds what laid
// does: "context-" and a digest of each of its paths, in order, and of
// each file's mode and content.
func byContent(laid string) (string, error) {
	digest := sha256.New()
	err := filepath.WalkDir(laid, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(laid, path)
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		fmt.Fprintf(digest, "%q %v\n", filepath.ToSlash(rel), info.Mode())
		if entry.IsDir() {
			return nil
		}
		content, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		fmt.Fprintf(digest, "%d\n", len(content))
		_, err = digest.Write(content)
		return err
	})
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(laid), "context-"+hex.EncodeToString(digest.Sum(nil))), nil
}

// Of is the tag of the box image of an id (sha256:<64 hex digits>): the
// repository's name and the first twelve hex digits of the id, which is
// a digest of what the image holds.
func Of(id string) (string, error) { return tagOf(Repository, id) }

// tagOf is the tag of an image of a repository by its id.
func tagOf(repository, id string) (string, error) {
	hex, is := strings.CutPrefix(id, "sha256:")
	if !is || len(hex) != 64 || strings.Trim(hex, "0123456789abcdef") != "" {
		return "", fmt.Errorf("the container runtime named the image it built %q, which is no image id", id)
	}
	return repository + ":" + hex[:12], nil
}

// PluginsIn reads each <name>.wasm of a directory, by name. What a
// desktop or a writer leaves there, a name beginning with a dot, is no
// plugin and is not put in the image.
func PluginsIn(plugins string) (map[string][]byte, error) {
	entries, err := os.ReadDir(plugins)
	if err != nil {
		return nil, err
	}
	modules := map[string][]byte{}
	for _, entry := range entries {
		name, isModule := strings.CutSuffix(entry.Name(), ".wasm")
		if !isModule || entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		content, err := os.ReadFile(filepath.Join(plugins, entry.Name()))
		if err != nil {
			return nil, err
		}
		modules[name] = content
	}
	if len(modules) == 0 {
		return nil, fmt.Errorf("%s holds no <name>.wasm: build the plugins first", plugins)
	}
	return modules, nil
}

// Answers returns where the container runtime does not answer, and why.
func Answers(ctx context.Context) error {
	_, err := goarchOf(ctx, "")
	return err
}

// goarchOf is the Go name of the container runtime's architecture, as
// given ("aarch64" or "arm64" for arm64, anything else for amd64), or
// asked of the runtime where none is given.
func goarchOf(ctx context.Context, architecture string) (string, error) {
	if architecture == "" {
		said, err := local.Architecture(ctx)
		if err != nil {
			return "", fmt.Errorf("asking the container runtime its architecture: %w", err)
		}
		architecture = said
	}
	goarch, _ := local.GOARCH(architecture)
	return goarch, nil
}

// programs are the programs the box holds, by their command's name, each
// with its package: cmd/<binary> of the Component that owns it.
var programs = map[string]string{
	"frontseat":         "cli/cmd/frontseat",
	"frontseat-box":     "cmd/frontseat-box",
	"frontseat-runner":  "cmd/frontseat-runner",
	"frontseat-server":  "cmd/frontseat-server",
	"frontseat-stack":   "cmd/frontseat-stack",
	"frontseat-confine": "cmd/frontseat-confine",
}

// linux builds programs of this repository, by their commands' names,
// for Linux on an architecture, each into a directory under its name:
// static, as everything the box holds is. The go command is asked once
// for them all, and builds them beside each other.
func linux(ctx context.Context, tools tools, root, goarch, into string, binaries ...string) error {
	// Without the checkout's path in it, nor its commit and whether it
	// holds changes, which the go command would stamp into each: two
	// checkouts of one source build one box, and a commit that changes
	// none of a program's source builds the program it was. Without the
	// symbol table and debugging information either, a third of each
	// program: a panic still names its functions.
	compile := exec.CommandContext(ctx, "go", "build", "-trimpath", "-buildvcs=false", "-ldflags=-s -w", "-o", into+string(filepath.Separator))
	for _, binary := range binaries {
		program, known := programs[binary]
		if !known {
			return fmt.Errorf("%s is no program the box holds", binary)
		}
		// The go command names what it builds into a directory by the
		// last element of its package: its command's name.
		if path.Base(program) != binary {
			return fmt.Errorf("%s is built of %s, which the go command names otherwise", binary, program)
		}
		compile.Args = append(compile.Args, "./"+program)
	}
	compile.Dir = root
	compile.Env = append(os.Environ(), "GOOS=linux", "GOARCH="+goarch, "CGO_ENABLED=0")
	if _, err := tools.run(compile); err != nil {
		return fmt.Errorf("building %s for linux/%s: %w", strings.Join(binaries, ", "), goarch, err)
	}
	return nil
}

// InstallConfiner installs the confiner, frontseat-confine, as this
// repository builds it, where the local stack's runner sandboxes find it
// (local.Confiners, in the stack's container), beside the forms already
// there and never over one (confine.Install), as the stack's installer
// does with its box's. It copies the program into the stack's container
// and runs its own install there, and returns the path a worker runs it
// by.
func InstallConfiner(ctx context.Context, root string) (string, error) {
	goarch, err := goarchOf(ctx, "")
	if err != nil {
		return "", err
	}
	dir, err := os.MkdirTemp("", "frontseat-confine-")
	if err != nil {
		return "", err
	}
	// The directory is this call's own, made just above.
	defer os.RemoveAll(dir)
	if err := linux(ctx, tools{}, root, goarch, dir, "frontseat-confine"); err != nil {
		return "", err
	}
	// Into a place of the container's that is this call's own, named by
	// this process; it is installed from there and removed after.
	carried := fmt.Sprintf("/tmp/frontseat-confine-%d-%d", os.Getpid(), time.Now().UnixNano())
	if out, err := exec.CommandContext(ctx, "docker", "cp", filepath.Join(dir, "frontseat-confine"), local.Container+":"+carried).CombinedOutput(); err != nil {
		return "", fmt.Errorf("carrying frontseat-confine into the stack (%s): %w: %s", local.Container, err, strings.TrimSpace(string(out)))
	}
	// What it carried in is its own, under the name made above.
	defer func() {
		_ = exec.CommandContext(context.WithoutCancel(ctx), "docker", "exec", local.Container, "rm", "-f", "--", carried).Run()
	}()
	var said strings.Builder
	install := exec.CommandContext(ctx, "docker", "exec", local.Container, carried, "install", local.Confiners)
	install.Stderr = &said
	out, err := install.Output()
	if err != nil {
		return "", fmt.Errorf("installing frontseat-confine in %s: %w: %s", local.Confiners, err, strings.TrimSpace(said.String()))
	}
	// Where a runner sandbox runs it: each holds local.Confiners at /bb
	// (runner.Pool), and its runner runs nothing else.
	return path.Join("/bb", path.Base(strings.TrimSpace(string(out)))), nil
}

// Give hands an image to the stack's Podman (local.Container's), as
// frontseat, whose Podman it is: the box, which each workspace's sandbox
// runs. It says whether it handed it over: an image that Podman holds
// already is not handed over again.
func Give(ctx context.Context, image string) (handed bool, err error) {
	return GiveTo(ctx, local.Container, image)
}

// GiveTo hands an image to the Podman of a container of the stack's
// image, as Give does to the stack's own: a test's stack beside it.
func GiveTo(ctx context.Context, container, image string) (handed bool, err error) {
	return give(ctx, tools{}, container, image)
}

// give hands an image to a container's Podman, unless that Podman holds
// it already, and says whether it did: an image is named by its digest,
// and one Podman holds under the image's name and by that digest is the
// image.
func give(ctx context.Context, tools tools, container, image string) (handed bool, err error) {
	// The stack's Podman answers once the container has laid out what is
	// frontseat's, which a container just started has yet to do.
	answered, err := poll.Tries(ctx, 120, time.Second, func() bool {
		_, err := tools.run(local.Podman(ctx, container, "info", "--format", "{{.Host.Arch}}"))
		return err == nil
	})
	if err != nil {
		return false, err
	}
	if !answered {
		return false, fmt.Errorf("the stack's Podman did not answer in two minutes: docker logs %s", container)
	}
	if held(ctx, tools, container, image) {
		return false, nil
	}
	if err := tools.pipe(exec.CommandContext(ctx, "docker", "save", image), local.Podman(ctx, container, "load", "-q")); err != nil {
		return false, fmt.Errorf("handing %s to the stack's Podman: %w", image, err)
	}
	return true, nil
}

// held reports whether a container's Podman holds an image the runtime
// holds: under its name, and by the digest the runtime names it by, its
// id. Where the runtime keeps images as containerd does, that id is the
// digest of the image's manifest, which Podman says as the image's
// digest (measured here, on Docker 29 with containerd's store); where
// it keeps them by the digest of their configuration, Podman says that
// as the image's id, which was not tried: there, where neither is the
// runtime's id, the image is handed over every time, as it was. Where
// either cannot be asked, or says otherwise, it is not known to hold
// it.
func held(ctx context.Context, tools tools, container, image string) bool {
	id, err := tools.run(exec.CommandContext(ctx, "docker", "image", "inspect", "--format", "{{.Id}}", image))
	if err != nil {
		return false
	}
	digest, is := strings.CutPrefix(strings.TrimSpace(string(id)), "sha256:")
	if !is || digest == "" {
		return false
	}
	said, err := tools.run(local.Podman(ctx, container, "image", "inspect", "--format", "{{.Id}} {{.Digest}}", image))
	if err != nil {
		return false
	}
	for _, each := range strings.Fields(string(said)) {
		if strings.TrimPrefix(each, "sha256:") == digest {
			return true
		}
	}
	return false
}
