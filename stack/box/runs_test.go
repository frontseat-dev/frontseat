package box

import (
	"context"
	"errors"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/frontseat-dev/frontseat/stack/local"
)

const (
	runnerBuilt, confinerBuilt = "aaaa", "bbbb"
	ours                       = "running 7 /opt/frontseat/bin/frontseat-runner aaaa unread\ninstalled aaaa bbbb\nrunning 41 /bb/frontseat-runner aaaa bbbb\nrunning 52 /bb/frontseat-runner aaaa bbbb\ninstalled aaaa bbbb\n"
)

// The local stack is this checkout's to test against only where every
// runner that serves there and its pool, by the program each runs, the
// confiner beside each runner, and the runner and the confiner
// installed for the next, are what this checkout builds, by their
// content. One that is another build's is refused as that, saying what
// was found and what this checkout builds. The control is a stack whose
// every program is this checkout's, as its two users say it.
func TestAStackWhoseRunnerOrConfinerIsAnotherBuildsIsAnotherCheckouts(t *testing.T) {
	if err := own(ours, runnerBuilt, confinerBuilt); err != nil {
		t.Fatalf("the control: a stack whose programs are this checkout's is refused: %v", err)
	}
	for name, said := range map[string]string{
		"a runner of another build":          "installed aaaa bbbb\nrunning 41 /bb/frontseat-runner aaaa bbbb\nrunning 52 /bb/frontseat-runner cccc bbbb\n",
		"a runner whose confiner is another": "installed aaaa bbbb\nrunning 41 /bb/frontseat-runner aaaa cccc\n",
		"a pool of another build":            "running 7 /opt/frontseat/bin/frontseat-runner cccc unread\ninstalled aaaa bbbb\nrunning 41 /bb/frontseat-runner aaaa bbbb\n",
		"another runner installed":           "running 41 /bb/frontseat-runner aaaa bbbb\ninstalled cccc bbbb\n",
		"another confiner installed":         "running 41 /bb/frontseat-runner aaaa bbbb\ninstalled aaaa cccc\n",
		"another's, beside one unread":       "running 41 /bb/frontseat-runner unread unread\nrunning 52 /bb/frontseat-runner cccc bbbb\ninstalled aaaa bbbb\n",
	} {
		err := own(said, runnerBuilt, confinerBuilt)
		if !errors.Is(err, ErrAnothers) || errors.Is(err, ErrUntold) {
			t.Errorf("%s: %v, want the stack refused as another build's", name, err)
			continue
		}
		for _, want := range []string{"mise start", "cccc", "this checkout builds"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%s: the refusal does not say %q: %v", name, want, err)
			}
		}
	}
}

// A stack that did not say what its runners run is refused as that, and
// never as another checkout's: nothing was compared. What one of the
// two users asked could not read of a process, the other says, in
// either order, and then nothing is refused.
func TestAStackThatDidNotSayWhatRunsThereIsNotSaidToBeAnothers(t *testing.T) {
	for name, said := range map[string]string{
		"a runner that could not be read":   "running 41 /bb/frontseat-runner unread bbbb\ninstalled aaaa bbbb\n",
		"a confiner that could not be read": "running 41 /bb/frontseat-runner aaaa unread\ninstalled aaaa bbbb\n",
		"a pool that could not be read":     "running 7 /opt/frontseat/bin/frontseat-runner unread unread\nrunning 41 /bb/frontseat-runner aaaa bbbb\ninstalled aaaa bbbb\n",
		"nothing installed that was read":   "running 41 /bb/frontseat-runner aaaa bbbb\ninstalled unread unread\n",
		"no runner serving":                 "running 7 /opt/frontseat/bin/frontseat-runner aaaa unread\ninstalled aaaa bbbb\n",
		"a line that is none asked for":     "running 41 /bb/frontseat-runner aaaa bbbb\ninstalled aaaa bbbb\nserving\n",
		"a program of another name":         "running 41 /slot/build/frontseat-runner aaaa bbbb\ninstalled aaaa bbbb\n",
		"nothing":                           "",
	} {
		err := own(said, runnerBuilt, confinerBuilt)
		if !errors.Is(err, ErrUntold) || errors.Is(err, ErrAnothers) {
			t.Errorf("%s: %v, want it said that the stack did not say, and not that it is another's", name, err)
		}
	}
	for name, said := range map[string]string{
		"unread first": "running 41 /bb/frontseat-runner unread unread\ninstalled unread unread\nrunning 41 /bb/frontseat-runner aaaa bbbb\ninstalled aaaa bbbb\n",
		"read first":   "running 41 /bb/frontseat-runner aaaa bbbb\ninstalled aaaa bbbb\nrunning 41 /bb/frontseat-runner unread unread\ninstalled unread unread\n",
	} {
		if err := own(said, runnerBuilt, confinerBuilt); err != nil {
			t.Errorf("%s: what one user could not read and the other did is refused: %v", name, err)
		}
	}
}

// The stack is asked as its container's root and as the user whose
// rootless Podman runs its sandboxes, from within that user's namespace
// (podman unshare), where alone a runner's open files may be read; and
// a stack whose pool has yet to make a runner
// is asked again until one serves, and not refused. The control is a
// stack asked as root alone, as the container runtime runs a command
// unless told a user, which reads no runner and is waited for in vain.
func TestAStackIsAskedAsTheUserWhoseSandboxesItsRunnersAreInAndWaitedForWhileNoneServes(t *testing.T) {
	asks := 0
	answers := func(as map[string]string) tools {
		return tools{output: func(command *exec.Cmd) ([]byte, error) {
			for n, argument := range command.Args {
				if argument == "-u" && slices.Contains(command.Args[n+2:], local.Container) {
					asks++
					user := command.Args[n+1]
					if user == local.User && !slices.Contains(command.Args, "unshare") {
						return nil, errors.New("frontseat asked outside its namespace, where no runner's open files are read")
					}
					return []byte(as[user]), nil
				}
			}
			return nil, errors.New("a command that asks the stack as no user: " + strings.Join(command.Args[:3], " "))
		}}
	}
	if err := say(context.Background(), answers(map[string]string{
		"root":     "running 7 /opt/frontseat/bin/frontseat-runner aaaa unread\ninstalled aaaa bbbb\n",
		local.User: "running 41 /bb/frontseat-runner aaaa bbbb\ninstalled aaaa bbbb\n",
	}), runnerBuilt, confinerBuilt); err != nil || asks != 2 {
		t.Fatalf("a stack asked as both: %v, asked %d times", err, asks)
	}
	if err := say(context.Background(), answers(map[string]string{"root": "installed aaaa bbbb\n"}), runnerBuilt, confinerBuilt); !errors.Is(err, errNone) {
		t.Fatalf("the control: a stack only root said anything of: %v, want that no runner serves", err)
	}
	// One that serves by the third asking.
	asks = 0
	later := tools{output: func(command *exec.Cmd) ([]byte, error) {
		asks++
		if asks < 5 {
			return []byte("installed aaaa bbbb\n"), nil
		}
		return []byte("installed aaaa bbbb\nrunning 41 /bb/frontseat-runner aaaa bbbb\n"), nil
	}}
	if err := waited(context.Background(), later, runnerBuilt, confinerBuilt, time.Millisecond); err != nil {
		t.Fatalf("a stack whose pool made its first runner by the third asking is refused: %v", err)
	}
	if asks != 6 {
		t.Fatalf("the stack was asked %d times, want 6: twice a round, for three rounds", asks)
	}
}
