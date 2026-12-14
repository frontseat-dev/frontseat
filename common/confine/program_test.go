package confine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A service's program, told so by the services runner (Program), is
// what was prepared for it alone: a tool it names is one of its declared
// installs, and a path is beneath its prepared inputs. The controls are
// a prepared tool, which is run, and the same command told as no
// program, which runs what the image holds; and a program whose root
// says nothing of it is refused.
func TestAServiceProgramComesFromItsPreparedInputs(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, ".frontseat/mise/installs/probe/1/bin")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "probe"), []byte("#!/bin/sh\nprintf prepared"), 0755); err != nil {
		t.Fatal(err)
	}
	action := valid()
	action.Environment = []Variable{{Name: "PATH", Parts: []string{"", "/.frontseat/mise/installs/probe/1/bin:/usr/bin:/bin"}}}
	toldIn(t, root, encoded(t, action))
	for _, item := range []struct {
		word, want string
		allowed    bool
	}{{"probe", "probe", true}, {"env", "prepared tool", false}, {"/usr/bin/env", "prepared input", false}} {
		t.Run(item.word, func(t *testing.T) {
			t.Chdir(root)
			real, err := filepath.EvalSymlinks(root)
			if err != nil {
				t.Fatal(err)
			}
			a, err := prepare(told{root: real, up: ".", program: true, command: []string{item.word}})
			if item.allowed {
				if err != nil || filepath.Base(a.program) != item.want {
					t.Fatalf("prepared control: %q %v", a.program, err)
				}
			} else if err == nil || !strings.Contains(err.Error(), item.want) {
				t.Fatalf("ambient program was not refused: %q %v", a.program, err)
			}
		})
	}
	t.Chdir(root)
	real, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := prepare(told{root: real, up: ".", command: []string{"/usr/bin/env"}}); err != nil {
		t.Errorf("the control: a command told as no program was refused what the image holds: %v", err)
	}
	bare, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(bare)
	if _, err := prepare(told{root: bare, up: ".", program: true, command: []string{"probe"}}); err == nil || !strings.Contains(err.Error(), "says nothing") {
		t.Errorf("a program whose root says nothing of it was prepared: %v", err)
	}
}
