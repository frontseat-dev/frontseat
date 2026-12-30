package confine

import (
	"os"
	"testing"
)

func TestServicesUseTheRunningExecutable(t *testing.T) {
	want, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	got, err := Services()
	if err != nil || got.Path != want || len(got.Args) != 1 || got.Args[0] != ServiceProcess {
		t.Fatalf("service executable = %v, %v, want %q", got, err, want)
	}
}
