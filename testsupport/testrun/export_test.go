package testrun

import "io"

// OnMachine is places for so many tests of a program beside each other,
// within so many places of a machine whose lock files are in dir: a
// machine of the test's own, apart from the stack's.
func OnMachine(tests int, dir string, places int) Places {
	return Places{program: make(chan struct{}, tests), machine: machine{dir: dir, places: places}}
}

// Take holds one of so many places of a machine whose lock files are in
// dir, waiting for as long as every one is held, and returns what gives
// it back.
func Take(dir string, places int) (io.Closer, error) {
	return machine{dir: dir, places: places}.take()
}
