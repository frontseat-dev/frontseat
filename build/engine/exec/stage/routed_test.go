package stage

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/exec"
	"github.com/frontseat-dev/frontseat/testsupport/testmodule"
)

// workerFile is the local stack's worker's configuration, which says
// what platform its runners advertise and where they run an action.
const workerFile = "stack/image/rootfs/etc/frontseat/bb/worker.jsonnet"

// routedOtherwise returns what of a worker's configuration does not
// route an action as staging says it: every slot that reaches no
// network runs each action in one directory of a fixed name, the one
// the grid's root is in (exec.HeldRoot, the slot's build directory
// being /slot/build in its sandbox), and records what it touches, its
// recorder adding the property staging adds (exec.ObserveProperty), and
// one of them gives an action its root to write and keeps what it
// changed, adding the property staging adds of an action that generates
// in place (exec.ChangesProperty); a slot that reaches the network does
// neither; and no runner says its
// root by a property, which the worker no longer reads.
func routedOtherwise(worker string) []string {
	said := func(key string) []string {
		var out []string
		for _, match := range regexp.MustCompile(key+`:\s*'([^']*)'`).FindAllStringSubmatch(worker, -1) {
			out = append(out, match[1])
		}
		return out
	}
	var out []string
	if got := said("platformPropertyName"); !slices.Equal(got, []string{exec.ObserveProperty, exec.ChangesProperty}) {
		out = append(out, fmt.Sprintf("the recording runners add %v, not %s and %s", got, exec.ObserveProperty, exec.ChangesProperty))
	}
	if got := said(`fixedActionDirectory:\s*\{\s*name`); len(got) != 1 || path.Join("/slot/build", got[0], "root") != exec.HeldRoot {
		out = append(out, fmt.Sprintf("the slots run at a root of %v, not %s", got, exec.HeldRoot))
	}
	if !regexp.MustCompile(`if egressing then \{\} else \{ fixedActionDirectory:`).MatchString(worker) {
		out = append(out, "a slot that reaches the network runs at the root, or one that reaches none does not")
	}
	if !regexp.MustCompile(`recordInputRootAccesses:\s*!egressing`).MatchString(worker) {
		out = append(out, "the runners of the slots that reach no network do not record what an action touches")
	}
	if regexp.MustCompile(`inputRootPlatformPropertyName|announceFixedInputRoot|runnerBuildDirectoryPath`).MatchString(worker) {
		out = append(out, "a runner says its root by a property")
	}
	return out
}

// Every action that reaches no network is staged with observe=v1 in its
// platform and run at the root, and the scheduler sends an action only
// to a runner of exactly its platform: the stack's worker runs every
// action of a slot that reaches no network at that root, recording what
// it touches under that property, and an action of a slot that reaches
// the network as Buildbarn runs one.
func TestTheStacksWorkerRunsWhatReachesNoNetworkAtTheRootRecorded(t *testing.T) {
	root, err := testmodule.Root()
	if err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(workerFile)))
	if err != nil {
		t.Fatal(err)
	}
	if wrong := routedOtherwise(string(content)); len(wrong) > 0 {
		t.Errorf("%s routes otherwise than staging: %v", workerFile, wrong)
	}
	// The controls: a root, a property and a recorder said otherwise, a
	// slot that reaches the network run at the root, and a root said by
	// a property.
	for from, to := range map[string]string{
		"name: 'action'":                                    "name: 'elsewhere'",
		"platformPropertyName: 'observe'":                   "platformPropertyName: 'observed'",
		"platformPropertyName: 'changes'":                   "platformPropertyName: 'changed'",
		"recordInputRootAccesses: !egressing":               "recordInputRootAccesses: true",
		"if egressing then {} else { fixedActionDirectory:": "{ fixedActionDirectory:",
		"maximumWeakIndexSize: 12,":                         "maximumWeakIndexSize: 12, inputRootPlatformPropertyName: 'root',",
	} {
		changed := regexp.MustCompile(regexp.QuoteMeta(from)).ReplaceAllLiteralString(string(content), to)
		if changed == string(content) || len(routedOtherwise(changed)) == 0 {
			t.Errorf("%s written %q was not found", workerFile, to)
		}
	}
}
