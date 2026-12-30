// Generate each history once, checking both engines against direct indexing.
package main

import (
	"bytes"
	"context"
	"fmt"
	"log"
	"math/rand/v2"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/frontseat-dev/frontseat/dice"
)

type key int

const (
	selector key = iota
	left
	right
	mid
	top
	switching
)

func (k key) Compute(c *dice.Computations[struct{}]) (int, error) {
	switch k {
	case mid:
		return dice.Compute(c, left)
	case top:
		return dice.Compute(c, mid)
	case switching:
		selected, err := dice.Compute(c, selector)
		if err != nil {
			return 0, err
		}
		if selected == 0 {
			return dice.Compute(c, mid)
		}
		return dice.Compute(c, right)
	default:
		panic("missing injected input")
	}
}

func (key) Equal(a, b int) bool { return a == b }

type read struct {
	version, depth, want int
}

func replay(name string, root key) {
	const size = 512
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	e := dice.NewEngine[struct{}]()
	random := rand.New(rand.NewPCG(42, 73))
	var trace bytes.Buffer
	var versions []*dice.Transaction[struct{}]
	var results [size][2]int
	var reads []read
	check := func(i, depth int) {
		fmt.Fprintln(&trace, i, depth)
		k := mid
		if depth == 2 {
			k = root
		}
		r := read{i, depth, results[i][depth-1]}
		got, err := dice.Compute(versions[i], k)
		if err != nil || got != r.want {
			log.Fatalf("%s Go read %d at %+v returned %d, %v", name, len(reads), r, got, err)
		}
		reads = append(reads, r)
	}
	for i := range size {
		u := e.Updater(struct{}{})
		x := random.IntN(7)
		dice.ChangedTo(u, left, x)
		results[i] = [2]int{x, x}
		if root == switching {
			s, y := random.IntN(2), random.IntN(7)
			dice.ChangedTo(u, selector, s)
			dice.ChangedTo(u, right, y)
			results[i][1] = [2]int{x, y}[s]
			fmt.Fprintln(&trace, s, x, y)
		} else {
			fmt.Fprintln(&trace, x)
		}
		tx, err := u.Commit(ctx)
		if err != nil {
			log.Fatalf("%s commit %d failed: %v", name, i, err)
		}
		defer tx.Close()
		versions = append(versions, tx)
		for range 4 {
			check(random.IntN(i+1), 1+random.IntN(2))
		}
	}
	for i := size - 1; i >= 0; i-- {
		check(i, 1)
		check(i, 2)
	}
	engines := "Go"
	if len(os.Args) == 2 {
		cmd := exec.CommandContext(ctx, os.Args[1])
		cmd.Stdin = &trace
		cmd.Stderr = os.Stderr
		out, err := cmd.Output()
		if err != nil {
			log.Fatalf("%s Rust replay failed: %v", name, err)
		}
		var i int
		for line := range strings.Lines(string(out)) {
			if i >= len(reads) {
				log.Fatalf("%s Rust returned extra answers after %d reads", name, i)
			}
			r := reads[i]
			if strings.TrimSuffix(line, "\n") != fmt.Sprint(r.want) {
				log.Fatalf("%s Rust read %d at %+v returned %q", name, i, r, line)
			}
			i++
		}
		if i != len(reads) {
			log.Fatalf("%s Rust returned %d answers, want %d", name, i, len(reads))
		}
		engines = "Go and Rust"
	}
	fmt.Printf("%s: %s matched all %d reads across %d commits\n", name, engines, len(reads), len(versions))
}

func main() {
	replay("Historical reads", top)
	replay("Dependency switching", switching)
}
