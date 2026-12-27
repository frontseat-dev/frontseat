package reapi_test

import (
	"context"
	"testing"

	"github.com/frontseat-dev/frontseat/build/execution"
	"github.com/frontseat-dev/frontseat/build/execution/reapi/reapitest"
)

func TestPreparedRuntimeRootsAreIndependentInputs(t *testing.T) {
	grid := reapitest.Dial(t)
	program := execution.Action{Root: t.TempDir(), Written: map[string]execution.Written{"config": {Content: []byte("one")}}, Directories: []string{"home", "tmp"}}
	action := shell(root(t, map[string]string{"config": "consumer"}), "cat config runtime/config && test -d runtime/home && test -d runtime/tmp")
	action.Prepared = map[string]execution.Action{"runtime": program}
	key, err := keyOf(grid, action)
	if err != nil {
		t.Fatal(err)
	}
	result, err := grid.Execute(context.Background(), action)
	if err != nil || result.ExitCode != 0 || string(result.Stdout) != "consumerone" {
		t.Fatalf("independent prepared inputs: %v %v", result, err)
	}
	program.Written["config"] = execution.Written{Content: []byte("two")}
	changed, err := keyOf(grid, action)
	if err != nil || changed == key {
		t.Fatalf("runtime configuration did not change the key: %q %v", changed, err)
	}
	for _, at := range []string{"", ".", "../elsewhere", "/outside", "runtime/../other", "config"} {
		action.Prepared = map[string]execution.Action{at: program}
		if _, err := keyOf(grid, action); err == nil {
			t.Errorf("prepared root %q replaced or escaped an input", at)
		}
	}
	action.Prepared = map[string]execution.Action{"runtime": program}
	action.Copies = map[string]execution.Copy{"runtime": {From: program.Root, Files: []string{"."}}}
	if _, err := keyOf(grid, action); err == nil {
		t.Fatal("prepared root replaced a copied tree")
	}
	delete(action.Copies, "runtime")
	program.Prepared = map[string]execution.Action{}
	program.Prepared["recursive"] = program
	action.Prepared["runtime"] = program
	if _, err := keyOf(grid, action); err == nil {
		t.Fatal("unbounded prepared-root recursion was accepted")
	}
}
