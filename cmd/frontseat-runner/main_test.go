package main

import (
	"bytes"
	"flag"
	"strings"
	"testing"
)

// A registry's flag mistaken says what is mistaken and nothing of what
// was given, which may hold a credential, neither by itself nor through
// the flag package, which repeats a value its Set refuses. The control
// is the flag given well, which is taken.
func TestAMistakenRegistryFlagSaysTheMistakeAlone(t *testing.T) {
	for _, given := range [][]string{{"https://user:Secret@mirror.example"}, {"docker.io=https://Secret@a", "docker.io=https://Secret@b"}} {
		mirrors := &registries{flag: "registry-mirror", given: map[string]string{}}
		var said bytes.Buffer
		options := flag.NewFlagSet("frontseat-runner", flag.ContinueOnError)
		options.SetOutput(&said)
		options.Var(mirrors, "registry-mirror", "")
		var args []string
		for _, g := range given {
			args = append(args, "--registry-mirror", g)
		}
		if err := options.Parse(args); err != nil {
			t.Errorf("%v: %v", given, err)
		}
		err := mirrors.mistaken()
		if err == nil || strings.Contains(err.Error(), "Secret") || strings.Contains(said.String(), "Secret") {
			t.Errorf("%v: said %v %q, want the mistake alone", given, err, said.String())
		}
	}
	control := &registries{flag: "registry-mirror", given: map[string]string{}}
	if err := control.Set("docker.io=https://mirror.example/dockerhub"); err != nil || control.mistaken() != nil || control.given["docker.io"] != "https://mirror.example/dockerhub" {
		t.Errorf("the control: %v %v %v", err, control.mistaken(), control.given)
	}
}
