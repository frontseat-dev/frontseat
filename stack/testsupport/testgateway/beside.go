package testgateway

import "testing"

// Places are how many tests of a package that make sandboxes at the
// gateway run beside each other. One gateway and one Podman make every
// sandbox, and the gateway gives up on one it has not made within 60 s,
// so a package says how many of its tests it asks of them at once.
type Places chan struct{}

// AtOnce is places for so many tests.
func AtOnce(tests int) Places { return make(Places, tests) }

// Beside runs the test beside others (t.Parallel), once a place is free,
// and keeps the place until the test and its cleanup, its sandboxes'
// deletion among it, have ended. It bounds the tests running at once,
// not the sandboxes the gateway holds: one still ending after its delete
// is the gateway's for a while.
func (p Places) Beside(t *testing.T) {
	t.Helper()
	t.Parallel()
	p <- struct{}{}
	t.Cleanup(func() { <-p })
}
