// Package reapitest gives a test a client of the grid tests run their
// actions on, closed when the test ends (Dial), and a grid of the test's
// own on the loopback that answers what it serves and keeps what each
// call carried, in the clear or over TLS (Answering), and one that keeps
// what it ran by the instance it ran it for, as Buildbarn does (Keeping).
package reapitest

import (
	"context"
	"testing"

	"github.com/frontseat-dev/frontseat/build/execution/reapi"
	"github.com/frontseat-dev/frontseat/internal/testing/testgrid"
)

// Dial is a client of the test grid. A test that asks for it is skipped
// where the grid is not up, as testgrid skips it.
func Dial(t testing.TB) *reapi.Grid {
	t.Helper()
	grid := Open(t)
	t.Cleanup(func() { grid.Close() })
	return grid
}

// Open gives the caller ownership of the connection for tests that restart the client.
func Open(t testing.TB) *reapi.Grid {
	t.Helper()
	grid, err := reapi.Dial(context.Background(), reapi.Config{Address: testgrid.Address(t)})
	if err != nil {
		t.Fatal(err)
	}
	return grid
}
