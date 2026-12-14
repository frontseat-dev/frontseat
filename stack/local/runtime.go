package local

import (
	"context"
	"os/exec"
	"strings"
)

// ArchitectureAsked are the arguments of the container runtime's command
// (docker) that ask it its architecture: the one asking of it, which
// says too whether the runtime answers.
func ArchitectureAsked() []string { return []string{"info", "--format", "{{.Architecture}}"} }

// Architecture asks the container runtime its architecture, as it says
// it: aarch64, x86_64.
func Architecture(ctx context.Context) (string, error) {
	out, err := exec.CommandContext(ctx, "docker", ArchitectureAsked()...).Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// GOARCH is Go's name of an architecture the container runtime says
// (Architecture), and whether it is one it is known to say: arm64 for
// aarch64 or arm64, amd64 for x86_64 or amd64, and amd64, not known, for
// any other.
func GOARCH(said string) (goarch string, known bool) {
	switch said {
	case "aarch64", "arm64":
		return "arm64", true
	case "x86_64", "amd64":
		return "amd64", true
	}
	return "amd64", false
}

// User is the user of a container of the stack's image whose rootless
// Podman runs every sandbox there: the owner of the user namespace every
// process of a sandbox is in, and so, of the container's users, the one
// the system lets read such a process (its /proc), which the
// container's root, held from tracing, is not.
const User = "frontseat"

// As is a command run in a container of the stack's image as one of its
// users, with what it is given on its standard input passed on.
func As(ctx context.Context, user, container string, command ...string) *exec.Cmd {
	return exec.CommandContext(ctx, "docker", append([]string{"exec", "-i", "-u", user, container}, command...)...)
}

// Podman is a command of the Podman of a container of the stack's image
// (Container, or a test's stack beside it), run as frontseat, whose
// Podman it is, with what it is given on its standard input passed on:
// arguments are Podman's.
func Podman(ctx context.Context, container string, arguments ...string) *exec.Cmd {
	return exec.CommandContext(ctx, "docker", append([]string{"exec", "-i", "-u", "frontseat", "-e", "XDG_RUNTIME_DIR=/run/user/1000", "-e", "HOME=/home/frontseat", container, "podman"}, arguments...)...)
}
