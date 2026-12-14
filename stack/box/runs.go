package box

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/frontseat-dev/frontseat/core/poll"
	"github.com/frontseat-dev/frontseat/stack/local"
)

// ErrAnothers is that a runner or a confiner of the local stack is, by
// its content, not what this checkout builds: a test run against it
// would run its actions by another build's programs.
var ErrAnothers = errors.New("a program of the local stack is not what this checkout builds, and a test against it would be run by another build's programs; start this checkout's own stack (mise start)")

// ErrUntold is that the local stack did not say what its runners are:
// none served, or a program of one could not be read. Whose it is is
// not known, and nothing is tested against it.
var ErrUntold = errors.New("the local stack did not say what its runners run, so whether they are this checkout's is not known")

// pooled is the runner of the stack's own container, which keeps its
// pool, and served the one every runner sandbox holds and runs.
const (
	pooled = "/opt/frontseat/bin/frontseat-runner"
	served = "/bb/frontseat-runner"
)

// asked says, in the stack's container, what runs there and what is
// installed for what runs next, and judges nothing. A line for each
// process whose program, as the system names the file it runs
// (/proc/<pid>/exe, never what the process says of itself, which is an
// action's to write), is the runner a sandbox holds or the stack's own:
// its number, that name, the digest of the program it runs, as the
// system holds it for the process whatever was installed since, and of
// the confiner it holds open to start around every action (the file it
// holds that was /bb/frontseat-confine when it started, whatever was
// installed since); the pool holds none. Then a line of the
// runner and the confiner installed. A process whose program whoever
// asks may not name is not theirs to say; one that ended while it was
// read is left out; what could not be read of one that still runs,
// asked twice, is said so.
const asked = `digest() { { sha256sum < "$1"; } 2>/dev/null | cut -d' ' -f1; }
twice() { said=$(digest "$1"); [ -n "$said" ] || said=$(digest "$1"); echo "${said:-unread}"; }
for each in /proc/[0-9]*; do
  runs=$(readlink "$each/exe" 2>/dev/null) || continue
  runs=${runs% (deleted)}
  case "$runs" in ` + served + `|` + pooled + `) ;; *) continue ;; esac
  ran=$(twice "$each/exe"); starts=unread
  for held in "$each"/fd/*; do
    to=$(readlink "$held" 2>/dev/null) || continue
    [ "${to% (deleted)}" = /bb/frontseat-confine ] && starts=$(twice "$held")
  done
  readlink "$each/exe" >/dev/null 2>&1 || continue
  echo "running ${each#/proc/} $runs $ran $starts"
done
echo "installed $(twice ` + local.Runners + `/frontseat-runner) $(twice ` + local.Runners + `/frontseat-confine)"
`

// within is how long a stack whose pool has yet to make a runner is
// waited for, a second at a time.
const within = 120

// Runs returns why the local stack is not this checkout's to test
// against: the runner and the confiner this checkout builds, as the box
// holds them, are not, by their content, what every runner there runs
// and starts, what its pool is, and what is installed there for the
// next (ErrAnothers, saying which and both digests); or the stack did
// not say (ErrUntold). A runner starts the confiner it held when it
// started, and no test installs another: so a checkout that changes either
// tests against a stack of its own, and one that changes neither
// against any stack whose programs are the same. A stack in which no
// runner serves yet is waited for, two minutes.
func Runs(ctx context.Context, root string) error { return runs(ctx, tools{}, root, time.Second) }

func runs(ctx context.Context, tools tools, root string, every time.Duration) error {
	goarch, err := goarchOf(ctx, "")
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp("", "frontseat-runs-")
	if err != nil {
		return err
	}
	// The directory is this call's own, made just above.
	defer os.RemoveAll(dir)
	if err := linux(ctx, tools, root, goarch, dir, "frontseat-runner", "frontseat-confine"); err != nil {
		return err
	}
	var built [2]string
	for n, program := range []string{"frontseat-runner", "frontseat-confine"} {
		holds, err := os.ReadFile(filepath.Join(dir, program))
		if err != nil {
			return err
		}
		digest := sha256.Sum256(holds)
		built[n] = hex.EncodeToString(digest[:])
	}
	return waited(ctx, tools, built[0], built[1], every)
}

// waited asks the stack what runs there (say) until it says anything
// but that no runner serves, as one whose pool is still making its
// sandboxes does, a round every so often and within rounds at most.
func waited(ctx context.Context, tools tools, runner, confiner string, every time.Duration) error {
	var found error
	if _, err := poll.Tries(ctx, within, every, func() bool {
		found = say(ctx, tools, runner, confiner)
		return !errors.Is(found, errNone)
	}); err != nil {
		return err
	}
	return found
}

// say asks the stack once and judges what it said (own). It is asked as
// each of the two users whose processes the runners are: the
// container's root, whose the pool is, and frontseat, whose rootless
// Podman every sandbox runs in, in a user namespace that is frontseat's.
// A runner there runs as a user of that namespace, whose /proc/<pid>/fd
// is that user's alone to list: the container's root, held from
// tracing, may not, nor frontseat as itself, who may name the program
// but not open the directory of what it holds. So frontseat asks from
// within its namespace (podman unshare), as its root, which may read
// what any of the namespace's users holds and nothing outside it.
func say(ctx context.Context, tools tools, runner, confiner string) error {
	var said strings.Builder
	for _, ask := range []*exec.Cmd{
		local.As(ctx, "root", local.Container, "/bin/sh", "-c", asked),
		local.Podman(ctx, local.Container, "unshare", "/bin/sh", "-c", asked),
	} {
		user := ask.Args[4]
		answer, err := tools.run(ask)
		if err != nil {
			return fmt.Errorf("asking the local stack (%s) as %s what runs there: %w", local.Container, user, err)
		}
		said.Write(answer)
	}
	return own(said.String(), runner, confiner)
}

// errNone is that no runner serves in the stack, which one whose pool
// is still making its sandboxes says for a while.
var errNone = fmt.Errorf("%w: no process there runs %s, the runner of a sandbox, after %d seconds (docker logs %s)", ErrUntold, served, within, local.Container)

// own returns why what a stack said runs there and is installed there
// (asked, by each user it was asked as) is not the runner and the
// confiner of these digests: ErrAnothers where a program read is
// another, saying which, what it is and what this checkout builds;
// ErrUntold where a program of a process that runs could not be read,
// or what is installed was not said by anyone; errNone where no runner
// serves. A process is judged once, whoever said it.
func own(said, runner, confiner string) error {
	differs := func(what, of, found, built string) error {
		if found == "unread" {
			return fmt.Errorf("%w: the %s of %s could not be read", ErrUntold, what, of)
		}
		if found != built {
			return fmt.Errorf("%w: the %s of %s is sha256 %s, and this checkout builds %s", ErrAnothers, what, of, found, built)
		}
		return nil
	}
	installed, running, order := false, map[string]error{}, []string{}
	serving := map[string]bool{}
	for _, line := range strings.Split(strings.TrimSpace(said), "\n") {
		words := strings.Fields(line)
		switch {
		case len(words) == 3 && words[0] == "installed":
			// Each user says what is installed; one that could not read
			// it is answered by the other.
			if words[1] == "unread" || words[2] == "unread" {
				continue
			}
			installed = true
			of := "what is installed there (" + local.Runners + ")"
			if err := errors.Join(differs("runner", of, words[1], runner), differs("confiner", of, words[2], confiner)); err != nil {
				return err
			}
		case len(words) == 5 && words[0] == "running" && (words[2] == served || words[2] == pooled):
			of := "process " + words[1] + " there, which runs " + words[2]
			err := differs("program", of, words[3], runner)
			if words[2] == served {
				serving[words[1]] = true
				// A runner starts the confiner it holds; the pool starts none.
				err = errors.Join(err, differs("confiner", of, words[4], confiner))
			}
			if errors.Is(err, ErrAnothers) {
				return err
			}
			// What one user could not read of a process, the other may.
			if earlier, judged := running[words[1]]; !judged {
				order = append(order, words[1])
			} else if earlier == nil {
				continue
			}
			running[words[1]] = err
		default:
			return fmt.Errorf("%w: a line of what it said is none it is asked for", ErrUntold)
		}
	}
	for _, process := range order {
		if err := running[process]; err != nil {
			return err
		}
	}
	switch {
	case !installed:
		return fmt.Errorf("%w: the runner and the confiner installed there (%s) could not be read", ErrUntold, local.Runners)
	case len(serving) == 0:
		return errNone
	}
	return nil
}
