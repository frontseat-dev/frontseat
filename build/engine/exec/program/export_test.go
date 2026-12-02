package program

import (
	"os"
	"time"
)

// Hurried makes a program told to end, and what it printed, waited for
// only so long, for a test, and returns what puts it back.
func Hurried(told, read time.Duration) func() {
	was, wasRead := grace, drain
	grace, drain = told, read
	return func() { grace, drain = was, wasRead }
}

// PipesFail makes every pipe a program's output would be read through
// fail to be made, for a test, and returns what puts it back.
func PipesFail(err error) func() {
	was := pipe
	pipe = func() (*os.File, *os.File, error) { return nil, nil, err }
	return func() { pipe = was }
}
