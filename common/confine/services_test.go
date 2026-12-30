package confine

import (
	"os"
	"path/filepath"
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

func TestNativeApplicationKeepsItsProgramAlias(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(root+"/.frontseat", 0755); err != nil {
		t.Fatal(err)
	}
	setup, err := Encode(Action{Home: "home", Temporary: "tmp"})
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(root+"/"+ActionFile, setup, 0644); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(root+"/app", []byte("app"), 0755); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink("app", root+"/alias"); err != nil {
		t.Fatal(err)
	}
	cmd, err := NativeApplication(root, ".", []string{"./alias"})
	if err != nil {
		t.Fatal(err)
	}
	if cmd.Path != root+"/app" || cmd.Args[0] != "./alias" {
		t.Fatalf("%s %v", cmd.Path, cmd.Args)
	}
}
