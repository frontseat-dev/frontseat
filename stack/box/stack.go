package box

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/frontseat-dev/frontseat/stack/local"
	"github.com/go-git/go-git/v5/plumbing/format/gitignore"
)

// StackRepository is the name every image of the local stack is tagged in.
const StackRepository = "frontseat-stack"

// Stack is one build of the local stack's image (stack/image): the stack
// as one container, built on a box, whose programs it runs and which its
// Podman runs for each workspace. Unlike the box, it reaches the network:
// Wolfi's packages and the downloads its Dockerfile names by checksum.
type Stack struct {
	// Root is this repository's root, where stack/image is.
	Root string
	// Box is the box it is built on, by its tag of its content (Build.Run).
	Box string
	// Tag is a name the image is tagged beside the one of its content;
	// empty, none.
	Tag string
	// Architecture is the container runtime's, as for Build; empty, the
	// runtime is asked.
	Architecture string
	// Log is where the build says what it does; nil says nothing.
	Log io.Writer

	// tools is how it runs the container runtime's command; unset, the
	// program itself.
	tools tools
}

// Run builds the stack's image and returns its tag of its content.
func (s Stack) Run(ctx context.Context) (string, error) {
	if s.Root == "" || s.Box == "" {
		return "", fmt.Errorf("a stack build names the repository's root and the box it is built on")
	}
	goarch, err := goarchOf(ctx, s.Architecture)
	if err != nil {
		return "", err
	}
	say := func(format string, args ...any) {
		if s.Log != nil {
			fmt.Fprintf(s.Log, format+"\n", args...)
		}
	}
	dir, err := os.MkdirTemp("", "frontseat-stack-image-")
	if err != nil {
		return "", err
	}
	// The directory is this build's own, made just above.
	defer os.RemoveAll(dir)
	laid := filepath.Join(dir, "context")
	source := filepath.Join(s.Root, "stack", "image")
	if err := os.CopyFS(laid, os.DirFS(source)); err != nil {
		return "", err
	}
	// What the context holds is what the repository holds: a file made
	// executable there (an s6 run file) is executable in the image.
	if err := filepath.WalkDir(source, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(source, path)
		if err != nil {
			return err
		}
		return os.Chmod(filepath.Join(laid, rel), info.Mode().Perm())
	}); err != nil {
		return "", err
	}
	// The portal, which the image builds its backend of, beside the
	// image's files, as its repository holds it and not as a build or an
	// install left it here.
	if err := layPortal(filepath.Join(s.Root, "portal"), filepath.Join(laid, "portal")); err != nil {
		return "", err
	}
	// The box is named by a tag, which says nothing of what it is on
	// now: the image is made of the box that tag names, by its id, and
	// is no image of this build where the tag names another by its end.
	box, err := s.boxed(ctx)
	if err != nil {
		return "", err
	}
	tag, err := image{
		on:         s.Box,
		platform:   "linux/" + goarch,
		bases:      []string{box},
		tools:      s.tools,
		repository: StackRepository,
		what:       "the stack's image",
		dockerfile: filepath.Join(source, "Dockerfile"),
		laid:       laid,
		dir:        dir,
		// The architecture is said: a stage is chosen by it, and a builder
		// need not say it of itself.
		arguments: s.arguments(goarch),
		also:      s.Tag,
		// The first build fetches Wolfi's packages and the downloads.
		within: 20 * time.Minute,
		say:    say,
	}.build(ctx)
	if err != nil {
		return "", err
	}
	if after, err := s.boxed(ctx); err != nil || after != box {
		return "", fmt.Errorf("the box %s was given another image while the stack's image was built on it: build it again", s.Box)
	}
	return tag, nil
}

// boxed is the id of the image the box's name is on now.
func (s Stack) boxed(ctx context.Context) (string, error) {
	said, err := s.tools.run(exec.CommandContext(ctx, "docker", "image", "inspect", "--format", "{{.Id}}", s.Box))
	if err != nil {
		return "", fmt.Errorf("the box %s the stack's image is built on is no image the container runtime holds: %w", s.Box, err)
	}
	return strings.TrimSpace(string(said)), nil
}

// arguments are the stack's build arguments: the box, and the
// architecture as the builder and the grid name it.
func (s Stack) arguments(goarch string) []string {
	return []string{"BOX=" + s.Box, "TARGETARCH=" + goarch, "ISA=" + local.ISA(goarch)}
}

// layPortal copies the portal at from to to, each file at its mode, but
// what the portal's own .gitignore names, as git reads it: what a build
// or an install left there, and what a person keeps beside it, a secret
// among it. A link is no part of the portal: it is refused.
func layPortal(from, to string) error {
	ignored, err := gitignored(filepath.Join(from, ".gitignore"))
	if err != nil {
		return err
	}
	return filepath.WalkDir(from, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(from, path)
		if err != nil {
			return err
		}
		if rel != "." && ignored.Match(strings.Split(filepath.ToSlash(rel), "/"), entry.IsDir()) {
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		at := filepath.Join(to, rel)
		switch {
		case entry.IsDir():
			return os.MkdirAll(at, 0o755)
		case !info.Mode().IsRegular():
			return fmt.Errorf("the portal holds %s, which is no file or directory", filepath.Join("portal", rel))
		}
		content, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if err := os.WriteFile(at, content, info.Mode().Perm()); err != nil {
			return err
		}
		// What the umask took is given back: a file runs in the image
		// where it runs in the repository.
		return os.Chmod(at, info.Mode().Perm())
	})
}

// gitignored reads a .gitignore, each line a pattern as git reads it;
// none there, nothing is ignored.
func gitignored(file string) (gitignore.Matcher, error) {
	content, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return gitignore.NewMatcher(nil), nil
	}
	if err != nil {
		return nil, err
	}
	var patterns []gitignore.Pattern
	for _, line := range strings.Split(string(content), "\n") {
		if line = strings.TrimRight(line, "\r"); strings.TrimSpace(line) != "" && !strings.HasPrefix(line, "#") {
			patterns = append(patterns, gitignore.ParsePattern(line, nil))
		}
	}
	return gitignore.NewMatcher(patterns), nil
}
