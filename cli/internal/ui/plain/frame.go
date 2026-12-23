package plain

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

// clear removes only the temporary rows. Permanent output starts below
// the last permanent line, even when a failure interrupts the frame.
func (d *Display) clear() {
	if d.rows > 0 {
		fmt.Fprint(d.stream, strings.Repeat("\x1b[1A\r\x1b[2K", d.rows))
		d.rows = 0
	}
}

func (d *Display) refresh(now time.Time) {
	elapsed := now.Sub(d.start).Truncate(time.Second)
	active := make([]string, 0, len(d.active))
	for label := range d.active {
		active = append(active, label)
	}
	slices.SortFunc(active, func(a, b string) int {
		if order := d.active[a].Compare(d.active[b]); order != 0 {
			return order
		}
		return strings.Compare(a, b)
	})
	percent := 0
	if d.total > 0 {
		percent = min(100, 100*d.done/d.total)
	}
	phase := "Building"
	if d.command == "test" {
		phase = "Testing"
	}
	pending := max(0, d.total-d.done-len(active))
	waiting := ""
	if d.planned && pending > 0 && len(d.pending) == pending {
		ready := 0
		for _, needs := range d.pending {
			if _, ok := d.readyAt(needs); ok {
				ready++
			}
		}
		waiting = fmt.Sprintf("%d ready  %d waiting on dependencies", ready, pending-ready)
	}
	var width, height int
	if d.mode == "live" {
		width, height = d.size()
		if width < 48 || height < 5 {
			d.clear()
			d.mode = "plain"
		}
	}
	if d.mode == "plain" {
		if !d.planned {
			fmt.Fprintf(d.stream, "[%s] Planning %s  %s\n", elapsed, d.command, d.id)
			return
		}
		fmt.Fprintf(d.stream, "[%s] %s %d%%  %d/%d complete  %d cached  %d active  %d pending  %d failed\n", elapsed, phase, percent, d.done, d.total, d.cached, len(active), pending, d.failed)
		if waiting != "" {
			fmt.Fprintln(d.stream, "  "+waiting)
		}
		if d.measured > 0 {
			fmt.Fprintln(d.stream, "  "+d.queueLine())
		}
		if len(active) > 0 {
			fmt.Fprintf(d.stream, "  Longest active  %s  %s\n", shown(active[0]), max(0, now.Sub(d.active[active[0]])).Truncate(time.Second))
		}
		return
	}

	var frame strings.Builder
	frame.WriteString(strings.Repeat("\x1b[1A\r\x1b[2K", d.rows))
	d.rows = 0
	// Use single-cell ASCII in the live region, including for labels supplied
	// by the server. Never wrap a row into the area above the cursor.
	row := func(line string) {
		line = ascii(line)
		if len(line) >= width {
			line = line[:width-4] + "..."
		}
		switch d.rows {
		case 0:
			frame.WriteString("\x1b[1m")
		case 1:
			frame.WriteString("\x1b[36m")
		}
		frame.WriteString(line)
		if d.rows < 2 {
			frame.WriteString("\x1b[0m")
		}
		frame.WriteString("\r\n")
		d.rows++
	}
	if !d.planned {
		phase = "Planning"
	}
	row(fmt.Sprintf("%s  %s   %s", phase, elapsed, d.id))
	if d.planned {
		cells := min(36, width-30)
		filled := cells * percent / 100
		row(fmt.Sprintf("[%s%s] %3d%%  %d/%d complete", strings.Repeat("=", filled), strings.Repeat(" ", cells-filled), percent, d.done, d.total))
		row(fmt.Sprintf("%d active  %d pending  %d failed  %d cached", len(active), pending, d.failed, d.cached))
		if waiting != "" && height >= 6 {
			row(waiting)
		}
		if d.measured > 0 && height >= d.rows+3 {
			row(d.queueLine())
		}
		limit := min(5, height-d.rows-1)
		for _, label := range active[:min(limit, len(active))] {
			row(fmt.Sprintf("  %8s  %s", max(0, now.Sub(d.active[label])).Truncate(time.Second), shown(label)))
		}
		if len(active) > limit && height > d.rows+1 {
			row(fmt.Sprintf("            + %d more active", len(active)-limit))
		}
	}
	fmt.Fprint(d.stream, frame.String())
}

func ascii(label string) string {
	quoted := strconv.QuoteToASCII(label)
	return quoted[1 : len(quoted)-1]
}
