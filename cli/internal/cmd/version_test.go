package cmd

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// frontseat version says what it was released at, as the release that
// built it wrote it in, and asks no server; built by anything else it
// says so, by the version every build that is no release is given.
func TestVersionSaysWhatItWasReleasedAt(t *testing.T) {
	d := &daemonOf{}
	if got, _, err := run(t, d, "version"); err != nil || got != "frontseat 0.0.0-dev\n" {
		t.Errorf("a program no release built said %q, %v", got, err)
	}
	released := func(v, c string) {
		before, was := version, commit
		version, commit = v, c
		t.Cleanup(func() { version, commit = before, was })
	}
	released("1.4.0", "0123abcd")
	if got, _, err := run(t, d, "version"); err != nil || got != "frontseat 1.4.0 (0123abcd)\n" {
		t.Errorf("a released program said %q, %v", got, err)
	}
	if _, _, err := run(t, d, "version", "extra"); err == nil {
		t.Error("version took an argument")
	}
	if len(d.created) != 0 {
		t.Errorf("a daemon was asked: %v", d.created)
	}
}

// frontseat alone prints its help and is no mistake; a word that is no
// command is one, and says what was meant where one is near it.
func TestTheRootSaysItsHelpAndWhatWasMeant(t *testing.T) {
	d := &daemonOf{}
	printed := &strings.Builder{}
	rootCmd.SetOut(printed)
	t.Cleanup(func() { rootCmd.SetOut(os.Stdout) })
	if _, code, err := run(t, d); err != nil || code != 0 || !strings.Contains(printed.String(), "Usage:") {
		t.Errorf("frontseat alone: %d, %v, printing %q", code, err, printed)
	}
	if _, _, err := run(t, d, "biuld"); err == nil || !strings.Contains(err.Error(), "did you mean build?") {
		t.Errorf("a word near a command: %v", err)
	}
	if _, _, err := run(t, d, "zzzzzz"); err == nil || strings.Contains(err.Error(), "did you mean") {
		t.Errorf("a word near no command: %v", err)
	}
}

func TestRootHelpGroupsPublicCommandsBeforeDetails(t *testing.T) {
	var printed strings.Builder
	rootCmd.SetOut(&printed)
	defer rootCmd.SetOut(os.Stdout)
	original := directory
	defer func() { directory = original }()
	directory = func() (string, error) {
		t.Fatal("help tried to locate a build root")
		return "", nil
	}
	var first string
	for _, args := range [][]string{{}, {"--help"}, {"help"}} {
		printed.Reset()
		if code, err := Execute(t.Context(), args); err != nil || code != 0 {
			t.Fatalf("%v: %d, %v", args, code, err)
		}
		got := printed.String()
		if first != "" && got != first {
			t.Fatalf("%v differs from bare help\n%s", args, got)
		}
		first = got
	}
	rest := first
	for _, marker := range []string{"Frontseat\nBuild orchestrator for the AI age", "Usage:", "\nBuild\n", "  build ", "  test ", "  run ", "  check ", "  lint ", "  format ", "  generate ", "  release ", "\nExplore\n", "  query ", "  execution ", "\nSystem\n", "  status ", "  completion ", "  version ", "  help ", "build.yaml", "Exit codes:"} {
		var found bool
		_, rest, found = strings.Cut(rest, marker)
		if !found {
			t.Fatalf("missing or misplaced %q in\n%s", marker, first)
		}
	}
	commands, _, _ := strings.Cut(first, "Exit codes:")
	for _, sub := range rootCmd.Commands() {
		count := strings.Count(commands, "\n  "+sub.Name()+" ")
		if sub.Hidden && count != 0 || !sub.Hidden && count != 1 {
			t.Errorf("command %q (hidden %t) appeared %d times", sub.Name(), sub.Hidden, count)
		}
	}
}

func TestHelpUsesTheInvokedName(t *testing.T) {
	if os.Args[0] == "fs" {
		code, err := Execute(t.Context(), []string{"build", "--help"})
		if err != nil || code != 0 {
			t.Fatalf("build help: %d, %v", code, err)
		}
		return
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), self, "-test.run=^TestHelpUsesTheInvokedName$")
	cmd.Args[0] = "fs"
	got, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(got), "fs build [TARGET...]") || !strings.Contains(string(got), "fs build --watch gateway") || strings.Contains(string(got), "frontseat build ") {
		t.Fatalf("fs build --help: %v\n%s", err, got)
	}
}
