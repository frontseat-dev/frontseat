package source_test

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/source"
	"github.com/frontseat-dev/frontseat/dice"
)

// This fixture reads two exact paths in the ordinary listing. A glob or
// hidden path also needs its own listing or named lookup dependency.
func TestSnapshotChangesInvalidateOnlyConsumedFiles(t *testing.T) {
	tree := repository(t)
	keeper := new(source.Keeper)
	type key struct{ file string }
	target := key{}
	graph := dice.New[key, string](func(a, b string) bool { return a == b })
	var previous *source.Looks
	build := func(want string, expected ...string) {
		t.Helper()
		snapshot, err := keeper.Take(t.Context(), tree)
		if err != nil {
			t.Fatal(err)
		}
		now := snapshot.Looks()
		var changed []key
		if previous != nil {
			for _, file := range now.Since(previous) {
				changed = append(changed, key{file})
			}
		}
		var ran []string
		values, err := graph.Evaluate(t.Context(), changed, []key{target}, func(ctx context.Context, k key, read dice.Read[key, string]) (string, error) {
			if k == target {
				ran = append(ran, "target")
				a, err := read(key{"inside"})
				if err != nil {
					return "", err
				}
				b, err := read(key{"optional"})
				return a + b, err
			}
			ran = append(ran, k.file)
			content, found, err := snapshot.Read(ctx, "", k.file)
			if err != nil {
				return "", err
			}
			if !found {
				return "-", nil
			}
			return "+" + string(content), nil
		})
		if err != nil || !slices.Equal(values, []string{want}) || !slices.Equal(ran, expected) {
			t.Fatalf("got %q, %v, ran %q, want %q, %q", values, err, ran, want, expected)
		}
		previous = now
	}
	build("+inside-", "target", "inside", "optional")
	write(t, filepath.Join(tree.Root, "README"), "unrelated")
	build("+inside-")
	write(t, filepath.Join(tree.Root, "inside"), "different")
	build("+different-", "inside", "target")
	optional := filepath.Join(tree.Root, "optional")
	write(t, optional, "")
	build("+different+", "optional", "target")
	if err := os.Remove(optional); err != nil {
		t.Fatal(err)
	}
	build("+different-", "optional", "target")
}
