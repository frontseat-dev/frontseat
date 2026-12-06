package testgrid

import "testing"

// The asset service a test is given is the one beside its grid: the same
// host, as far above the grid's port as the local stack's ports are, for
// the stack's own grid and one a test is told of alike. The control: an
// address with no port, or one too high to have a port beside it, is
// refused.
func TestTheAssetServiceIsBesideTheGrid(t *testing.T) {
	for grid, want := range map[string]string{
		"localhost:8980":  "localhost:8983",
		"localhost:18910": "localhost:18913",
		"10.0.0.7:8980":   "10.0.0.7:8983",
		"[::1]:8980":      "[::1]:8983",
	} {
		got, err := beside(grid)
		if err != nil || got != want {
			t.Errorf("beside(%q) = %q, %v; want %q", grid, got, err, want)
		}
	}
	for _, grid := range []string{"localhost", "localhost:http", "localhost:65535"} {
		if got, err := beside(grid); err == nil {
			t.Errorf("beside(%q) = %q; want it refused", grid, got)
		}
	}
}
