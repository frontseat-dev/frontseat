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
// what platform its observing and held runners advertise.
const workerFile = "stack/image/rootfs/etc/frontseat/bb/worker.jsonnet"

// routedOtherwise returns what of a worker's configuration does not
// route an action as staging says it: the property the observing
// runners add, the one the held runners say their root by, and the
// root a held runner runs at, beneath its build directory.
func routedOtherwise(worker string) []string {
	said := func(key string) []string {
		var out []string
		for _, match := range regexp.MustCompile(key+`:\s*'([^']*)'`).FindAllStringSubmatch(worker, -1) {
			out = append(out, match[1])
		}
		return out
	}
	var out []string
	if got := said("platformPropertyName"); !slices.Equal(got, []string{exec.ObserveProperty}) {
		out = append(out, fmt.Sprintf("the observing runners add %v, not %s", got, exec.ObserveProperty))
	}
	if got := said("inputRootPlatformPropertyName"); !slices.Equal(got, []string{exec.RootProperty}) {
		out = append(out, fmt.Sprintf("the held runners say their root by %v, not %s", got, exec.RootProperty))
	}
	directories, names := said("runnerBuildDirectoryPath"), said(`fixedActionDirectory:\s*\{\s*name`)
	if len(directories) != 1 || len(names) != 1 || path.Join(directories[0], names[0], "root") != exec.HeldRoot {
		out = append(out, fmt.Sprintf("the held runners run at a root of %v and %v, not %s", directories, names, exec.HeldRoot))
	}
	if !regexp.MustCompile(`recordInputRootAccesses:\s*kind == 'observed'`).MatchString(worker) {
		out = append(out, "no runner records what an action touches")
	}
	return out
}

// An observed action is staged with observe=v1 and the root in its
// platform, and the scheduler sends an action only to a runner of
// exactly its platform: the stack's worker advertises the same names,
// the same root, and records what its observing runners' actions touch.
func TestTheStacksWorkerServesTheRootAndObservationStagingSays(t *testing.T) {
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
	// The controls: a root, a property and a recorder said otherwise.
	for from, to := range map[string]string{
		"name: 'action'":                              "name: 'elsewhere'",
		"platformPropertyName: 'observe'":             "platformPropertyName: 'observed'",
		"inputRootPlatformPropertyName: 'root'":       "inputRootPlatformPropertyName: 'fixed'",
		"recordInputRootAccesses: kind == 'observed'": "recordInputRootAccesses: false",
	} {
		changed := regexp.MustCompile(regexp.QuoteMeta(from)).ReplaceAllLiteralString(string(content), to)
		if changed == string(content) || len(routedOtherwise(changed)) == 0 {
			t.Errorf("%s written %q was not found", workerFile, to)
		}
	}
}
