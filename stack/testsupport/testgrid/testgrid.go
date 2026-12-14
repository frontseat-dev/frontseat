// Package testgrid is the grid tests run their actions on: the Buildbarn
// of the local stack. A test that needs it is skipped where it
// is not up.
package testgrid

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/frontseat-dev/frontseat/common/runner/given"
	"github.com/frontseat-dev/frontseat/core/ports"
	"github.com/frontseat-dev/frontseat/stack/local"
	"github.com/frontseat-dev/frontseat/testsupport/testrequired"
)

// Variable names a grid a test stands in for the local stack's, in its
// own process: the gate takes it out of what it runs, so that one a
// person exported changes nothing.
const Variable = "FRONTSEAT_TEST_GRID"

// Address returns the grid's address, and skips the test where no grid
// answers there, or fails it where the gate runs against the stack
// (testrequired.Missing). It is where the local stack serves the Remote
// Execution API, or FRONTSEAT_TEST_GRID where that is set. The gate
// holds the local stack's runner and confiner to this checkout's
// (box.Runs) before the tests run.
func Address(t testing.TB) string {
	t.Helper()
	testrequired.Stack(t)
	address := net.JoinHostPort("localhost", strconv.Itoa(ports.Grid))
	given := os.Getenv(Variable)
	if given != "" {
		address = given
	}
	conn, err := net.DialTimeout("tcp", address, time.Second)
	if err != nil {
		testrequired.Missing(t, "no grid answers at %s; start it with: mise start", address)
	}
	conn.Close()
	return address
}

// beside is the address of the asset service beside the grid at grid:
// the same host, at the grid's port and the distance the local stack's
// ports are apart (ports.Assets above ports.Grid).
func beside(grid string) (string, error) {
	host, port, err := net.SplitHostPort(grid)
	if err != nil {
		return "", fmt.Errorf("the grid's address %q is no host and port: %w", grid, err)
	}
	number, err := strconv.ParseUint(port, 10, 16)
	if err != nil || number+uint64(ports.Assets-ports.Grid) > 65535 {
		return "", fmt.Errorf("the grid's address %q has no port an asset service can be beside", grid)
	}
	return net.JoinHostPort(host, strconv.FormatUint(number+uint64(ports.Assets-ports.Grid), 10)), nil
}

// InSandbox returns what a supervisor in a sandbox on this machine is
// told of the grid: its address as a container reaches it, its asset service
// and its workers' platform. It skips the test where no grid answers.
func InSandbox(t testing.TB) local.Grid {
	t.Helper()
	_, port, err := net.SplitHostPort(Address(t))
	if err != nil {
		t.Fatal(err)
	}
	grid, err := files(t).Grid(net.JoinHostPort("host.docker.internal", port))
	if err != nil {
		t.Fatal(err)
	}
	return grid
}

// Assets returns the asset service's address, where the local stack
// serves the Remote Asset API: beside the grid Address answers, on the
// same host, as far above the grid's port as the stack's own are apart
// (beside). It skips the test where none answers there, or fails it
// where the gate runs against the stack.
func Assets(t testing.TB) string {
	t.Helper()
	testrequired.Stack(t)
	grid := net.JoinHostPort("localhost", strconv.Itoa(ports.Grid))
	if given := os.Getenv(Variable); given != "" {
		grid = given
	}
	address, err := beside(grid)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := net.DialTimeout("tcp", address, time.Second)
	if err != nil {
		testrequired.Missing(t, "no asset service answers at %s; start the stack with: mise start", address)
	}
	conn.Close()
	return address
}

// GoProxy is where the go command fetches modules from on the grid's
// workers: its own default, since the worker tells an action of no proxy
// and an action that fetches reaches the origin itself.
const GoProxy = "https://proxy.golang.org"

// Platform is what an action asks of the grid's workers: the properties
// the stack's worker advertises, what its runners give an action among
// them, as the stack's runner says it on its kernel (frontseat-runner
// given, asked in its container once); where the stack does not answer,
// the record as this checkout measured it (local.Given).
func Platform() map[string]string {
	platform, err := local.Embedded.Platform()
	if err != nil {
		panic(err)
	}
	if said := stacks(); said != "" {
		platform[given.Property] = said
	}
	return platform
}

// stacks is what the local stack's runner says its runners give an
// action, asked once; empty where it did not answer.
var stacks = sync.OnceValue(func() string {
	if testrequired.Stackless() {
		return ""
	}
	ctx, stop := context.WithTimeout(context.Background(), 30*time.Second)
	defer stop()
	said, err := exec.CommandContext(ctx, "docker", "exec", local.Container, "/opt/frontseat/bin/frontseat-runner", "given").Output()
	if value := strings.TrimSpace(string(said)); err == nil && len(value) == 64 && strings.Trim(value, "0123456789abcdef") == "" {
		return value
	}
	return ""
})

// files are the local stack's files, as package local holds them: built
// into it, and never looked for (local's own test holds them to the
// repository's).
func files(t testing.TB) local.Files {
	t.Helper()
	return local.Embedded
}
