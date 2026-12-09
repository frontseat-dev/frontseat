package box

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"sync"
)

// tools is how a build runs the programs it is made with, the go
// command and the container runtime's: each a command made ready, run
// to its end. Unset, each is the program itself; a test keeps what was
// run, and answers in a program's place.
type tools struct {
	// output runs a command and returns what it printed; piped runs two,
	// the second reading what the first prints.
	output func(*exec.Cmd) ([]byte, error)
	piped  func(from, to *exec.Cmd) error
}

// run runs a command and returns what it printed. Where it fails, what
// it printed and what it complained of are in its error, in the order
// it wrote them.
func (t tools) run(command *exec.Cmd) ([]byte, error) {
	if t.output != nil {
		return t.output(command)
	}
	// One writer for both, so that each is written whole and in turn.
	var printed bytes.Buffer
	all := &inTurn{}
	command.Stdout, command.Stderr = io.MultiWriter(&printed, all), all
	if err := command.Run(); err != nil {
		return nil, fmt.Errorf("%w\n%s", err, strings.TrimSpace(all.written.String()))
	}
	return printed.Bytes(), nil
}

// inTurn keeps what two writers at once write, each write whole.
type inTurn struct {
	one     sync.Mutex
	written bytes.Buffer
}

func (w *inTurn) Write(p []byte) (int, error) {
	w.one.Lock()
	defer w.one.Unlock()
	return w.written.Write(p)
}

// pipe runs two commands at once, the second reading what the first
// prints, and returns where either failed, with what each complained of.
func (t tools) pipe(from, to *exec.Cmd) error {
	if t.piped != nil {
		return t.piped(from, to)
	}
	carried, err := from.StdoutPipe()
	if err != nil {
		return err
	}
	to.Stdin = carried
	// Each says what went wrong into its own buffer: the two run at once.
	var sending, taking bytes.Buffer
	from.Stderr, to.Stderr = &sending, &taking
	if err := from.Start(); err != nil {
		return err
	}
	took := to.Run()
	// What the second did not read is read by no one: the first is told
	// so, rather than writing on into a pipe no one empties.
	_ = carried.Close()
	sent := from.Wait()
	if err := errors.Join(sent, took); err != nil {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(sending.String()+" "+taking.String()))
	}
	return nil
}
