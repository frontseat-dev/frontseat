// Compare actual key executions, including computations that return an
// unchanged value. A counter in Equal would miss fresh computations.
package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"

	"github.com/frontseat-dev/frontseat/dice"
)

type key int

const (
	selector key = iota
	left
	right
	selected
	consumer
)

type counts struct{ selections, projections, consumers int }

type parity struct{}

func (parity) Project(v int, c *counts) int {
	c.projections++
	return v % 2
}
func (parity) Equal(a, b int) bool { return a == b }

func (k key) Compute(c *dice.Computations[*counts]) (int, error) {
	switch k {
	case selected:
		c.Input.selections++
		side, err := dice.Compute(c, selector)
		if err != nil {
			return 0, err
		}
		return dice.Compute(c, left+key(side))
	case consumer:
		c.Input.consumers++
		base, err := dice.ComputeOpaque(c, selected)
		if err != nil {
			return 0, err
		}
		value, err := dice.Projection(c, base, parity{})
		return 10 + value, err
	default:
		panic("uninjected input")
	}
}

func (key) Equal(a, b int) bool { return a == b }

// Each row supplies all three inputs. Zero in the result column commits
// without a read. Counts are per row, so extra work cannot cancel out.
var trace = []struct {
	side, left, right                          int
	result, selections, projections, consumers int
}{
	{0, 2, 3, 10, 1, 1, 1},
	{0, 2, 3, 10, 0, 0, 0}, // identical assertions
	{0, 2, 4, 10, 0, 0, 0}, // inactive input
	{0, 6, 4, 10, 1, 1, 0}, // different bytes, equal projection
	{1, 6, 4, 10, 1, 1, 0}, // equal answer, new dependency
	{1, 7, 4, 10, 0, 0, 0}, // dropped dependency
	{1, 7, 5, 11, 1, 1, 1},
	{1, 7, 8, 0, 0, 0, 0},
	{1, 7, 5, 11, 0, 0, 0}, // unobserved edit reverted
	{0, 7, 5, 11, 1, 1, 0},
	{0, 7, 6, 11, 0, 0, 0},
	{0, 8, 6, 10, 1, 1, 1},
	{0, 9, 6, 0, 0, 0, 0},
	{0, 11, 6, 11, 1, 1, 1}, // skipped edit followed by another edit
	{1, 10, 8, 10, 1, 1, 1},
	{1, 12, 8, 10, 0, 0, 0},
	{1, 12, 10, 10, 1, 1, 0},
	{1, 12, 10, 10, 0, 0, 0},
	{1, 10, 10, 10, 0, 0, 0}, // make the inactive provider equal
	{0, 10, 10, 10, 1, 0, 0}, // switch providers, equal base
	{0, 10, 11, 10, 0, 0, 0}, // old provider no longer matters
	{0, 11, 11, 11, 1, 1, 1}, // new provider now drives the consumer
}

func main() {
	engine := dice.NewEngine[*counts]()
	var input, expected, reference, observed bytes.Buffer
	var extra []int
	for i, row := range trace {
		fmt.Fprintln(&input, row.side, row.left, row.right, row.result != 0)
		fmt.Fprintln(&expected, row.result, row.selections, row.projections, row.consumers)
		// The pinned Rust runtime evaluates the projection again on the
		// synchronous consumer path after validation changed its value.
		// Go shares the result. Hold both counts to an exact expectation.
		rust := row.projections
		if i > 0 && row.consumers != 0 {
			rust++
			extra = append(extra, i+1)
		}
		fmt.Fprintln(&reference, row.result, row.selections, rust, row.consumers)
		n := new(counts)
		u := engine.Updater(n)
		dice.ChangedTo(u, selector, row.side)
		dice.ChangedTo(u, left, row.left)
		dice.ChangedTo(u, right, row.right)
		tx, err := u.Commit(context.Background())
		if err != nil {
			panic(err)
		}
		var result int
		if row.result != 0 {
			result, err = dice.Compute(tx, consumer)
		}
		tx.Close()
		if err != nil {
			panic(err)
		}
		fmt.Fprintln(&observed, result, n.selections, n.projections, n.consumers)
	}
	check("Go", observed.Bytes(), expected.Bytes())
	if len(os.Args) == 2 {
		cmd := exec.Command(os.Args[1])
		cmd.Stdin, cmd.Stderr = &input, os.Stderr
		out, err := cmd.Output()
		if err != nil {
			panic(err)
		}
		check("Rust", out, reference.Bytes())
		fmt.Printf("Rust made one additional projection call on steps %v\n", extra)
	}
}

func check(name string, got, want []byte) {
	if !bytes.Equal(got, want) {
		fmt.Fprintf(os.Stderr, "%s counts differ (result, selection calls, projection calls, consumer calls)\ngot\n%swant\n%s", name, got, want)
		os.Exit(1)
	}
	fmt.Printf("%s matched %d recomputation steps\n", name, len(trace))
}
