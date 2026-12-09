package box

import (
	"bytes"
	"errors"
	"fmt"
	"os/exec"
	"strings"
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
// it printed and what it complained of are in its error.
func (t tools) run(command *exec.Cmd) ([]byte, error) {
	if t.output != nil {
		return t.output(command)
	}
	var complained bytes.Buffer
	command.Stderr = &complained
	printed, err := command.Output()
	if err != nil {
		return nil, fmt.Errorf("%w\n%s", err, strings.TrimSpace(complained.String()+string(printed)))
	}
	return printed, nil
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
