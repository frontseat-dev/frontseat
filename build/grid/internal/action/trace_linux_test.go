//go:build frontseat_observation && (amd64 || arm64)

package action

import (
	"os"
	"runtime"
	"slices"
	"syscall"
	"testing"
)

func TestReadSpanningFirstWriteHasUnknownOrder(t *testing.T) {
	root := t.TempDir()
	f, err := os.CreateTemp(root, "data")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	pid, fd := os.Getpid(), int32(f.Fd())
	p := paths{root: root, seen: map[string]map[string]bool{}, remaining: reportLimit}
	// Feed the stops in a fixed order, independent of thread scheduling.
	before := p.read(pid, fd)
	p.finish(pid, before, 1)
	pending := p.read(pid, fd)
	p.finish(pid, lookup{kind: "write", path: pending.path, fd: fd}, 1)
	p.finish(pid, pending, 1)
	if !p.seen["readBeforeWrite"][pending.path] || !p.seen["readOrderUnknown"][pending.path] || p.seen["readAfterWrite"][pending.path] {
		t.Fatalf("overlap: %v", p.seen)
	}
	p.finish(pid, p.read(pid, fd), 1)
	if !p.seen["readAfterWrite"][pending.path] {
		t.Fatalf("later read: %v", p.seen)
	}
}

func TestLookupEvidence(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(root+"/dir", 0700); err != nil {
		t.Fatal(err)
	}
	dir, err := os.Open(root + "/dir")
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	p := paths{root: root, seen: map[string]map[string]bool{}, remaining: reportLimit}
	pid := os.Getpid()
	op := p.enter(pid, &syscallInfo{data: [8]uint64{syscall.SYS_FCHDIR, uint64(dir.Fd())}})
	p.finish(pid, op, 0)
	p.finish(pid, lookup{kind: "lookedUp", path: "invalid"}, -int64(syscall.EINVAL))
	p.finish(pid, lookup{kind: "opened", path: "denied"}, -int64(syscall.EACCES))
	if !p.seen["lookedUp"]["dir"] || !p.seen["uncertainLookup"]["invalid"] || !p.seen["uncertainLookup"]["denied"] {
		t.Fatalf("lookup evidence: %v", p.seen)
	}
}

func TestReadlinkSyscalls(t *testing.T) {
	calls := []uint32{syscall.SYS_READLINKAT}
	if runtime.GOARCH == "amd64" {
		calls = append(calls, 89)
	}
	for _, nr := range calls {
		p := paths{}
		op := p.enter(os.Getpid(), &syscallInfo{data: [8]uint64{uint64(nr)}})
		if !slices.Contains(recordedCalls, nr) || op.kind != "readlink" {
			t.Errorf("readlink syscall %d: %q", nr, op.kind)
		}
	}
}

func TestUnresolvedDescriptorDiscardsEarlierEvidence(t *testing.T) {
	p := paths{root: t.TempDir(), seen: map[string]map[string]bool{}, remaining: reportLimit}
	p.add("opened", "known")
	if p.report() == nil {
		t.Fatal("missing complete report")
	}
	p.read(os.Getpid(), -1)
	if p.report() != nil {
		t.Fatal("lost descriptor left a partial report")
	}
}
