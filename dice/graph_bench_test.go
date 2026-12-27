package dice

import (
	"context"
	"testing"
)

// One aggregate, 1,000 consumers, and one compiler and input per module.
// Values are synthetic. No filesystem or executor participates.
func BenchmarkThousandModules(b *testing.B) {
	const modules = 1000
	const root = 3 * modules
	for _, mode := range []string{"unchanged", "equal-output", "changed-output"} {
		b.Run(mode, func(b *testing.B) {
			g := New[int, int](func(a, b int) bool { return a == b })
			ctx := b.Context()
			input, calls := 0, 0
			compute := func(ctx context.Context, k int, read Read[int, int]) (int, error) {
				calls++
				switch {
				case k == root:
					sum := 0
					for i := range modules {
						v, err := read(2*modules + i)
						if err != nil {
							return 0, err
						}
						sum += v
					}
					return sum, nil
				case k >= 2*modules:
					return read(k - modules)
				case k >= modules:
					v, err := read(k - modules)
					if mode == "equal-output" {
						return 0, err
					}
					return v, err
				case k == 0:
					return input, nil
				default:
					return k, nil
				}
			}
			roots := []int{root}
			if _, err := g.Evaluate(ctx, nil, roots, compute); err != nil {
				b.Fatal(err)
			}
			var changes []int
			if mode != "unchanged" {
				changes = []int{0}
			}
			calls = 0
			for b.Loop() {
				if len(changes) != 0 {
					input++
				}
				if _, err := g.Evaluate(ctx, changes, roots, compute); err != nil {
					b.Fatal(err)
				}
			}
			b.ReportMetric(float64(calls)/float64(b.N), "computed/op")
		})
	}
}
