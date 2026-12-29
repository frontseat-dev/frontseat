//go:build frontseat_observation && (amd64 || arm64)

package action

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	pb "github.com/buildbarn/bb-remote-execution/pkg/proto/runner"
	"google.golang.org/protobuf/types/known/structpb"
)

// The REAPI integration test stages this test binary as a normal input.
// Run the same tracer as embedded execution, without the runner bridge.
func TestMain(m *testing.M) {
	if os.Args[0] != "./record-test" || len(os.Args) < 2 {
		os.Exit(m.Run())
	}
	root, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(125)
	}
	code, report, err := trace(root, os.Args[1], os.Args[1:])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(125)
	}
	if code != 0 {
		os.Exit(code)
	}
	if report == nil {
		// With no report to create, O_EXCL cannot detect a collision.
		// Lstat also detects a dangling symlink at the reserved name.
		if _, err := os.Lstat("access.json"); !os.IsNotExist(err) {
			fmt.Fprintln(os.Stderr, "frontseat recorder: cannot confirm access.json is absent")
			os.Exit(125)
		}
		os.Exit(0)
	}
	data, err := report.MarshalJSON()
	if err == nil {
		var f *os.File
		f, err = os.OpenFile("access.json", os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err == nil {
			_, err = f.Write(data)
			if closeErr := f.Close(); err == nil {
				err = closeErr
			}
		}
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(125)
	}
	os.Exit(0)
}

func filesystemReport(res *pb.RunResponse) *structpb.Struct {
	for _, item := range res.ResourceUsage {
		var s structpb.Struct
		if item.MessageIs(&s) && item.UnmarshalTo(&s) == nil {
			if report := s.Fields["frontseat.filesystem.v1"].GetStructValue(); report != nil {
				return report
			}
		}
	}
	return nil
}

func recordedNames(report *structpb.Struct, kind string) []string {
	var names []string
	for _, path := range report.GetFields()[kind].GetListValue().GetValues() {
		names = append(names, path.GetStringValue())
	}
	return names
}

func init() {
	checkScan = func(t testing.TB, res *pb.RunResponse, count int) {
		for _, kind := range []string{"opened", "readBeforeWrite"} {
			names := recordedNames(filesystemReport(res), kind)
			for i := range count {
				if _, ok := slices.BinarySearch(names, "data"+strconv.Itoa(i)); !ok {
					t.Fatalf("missing %s of data%d", kind, i)
				}
			}
		}
	}
}

func TestWorkerTracksReadsAcrossWrites(t *testing.T) {
	w := newWorkerFixture(t)
	for _, name := range []string{"changed", "untouched", "truncated", "appended"} {
		if err := os.WriteFile(filepath.Join(w.root, name), []byte("old\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("changed", filepath.Join(w.root, "alias")); err != nil {
		t.Fatal(err)
	}
	res, err := w.run(t.Context(), `
		read old < alias
		printf 'new\n' > changed
		( read new < alias && test "$new" = new )
		: >> untouched
		read original < untouched
		printf 'more\n' >> appended
		read first < appended
		: > truncated
		read empty < truncated || true
		printf 'created\n' > generated
		read value < generated
		test "$old:$original:$value" = old:old:created
	`)
	if err != nil || res.ExitCode != 0 {
		t.Fatalf("run: %v %v", res, err)
	}
	report := filesystemReport(res)
	for kind, want := range map[string][]string{
		"readBeforeWrite": {"changed", "untouched"},
		"written":         {"appended", "changed", "generated", "truncated"},
		"readAfterWrite":  {"appended", "changed", "generated"},
	} {
		got := recordedNames(report, kind)
		if !slices.Equal(got, want) {
			t.Errorf("%s: got %q, want %q", kind, got, want)
		}
	}
}

func TestWorkerRecordsNamesEvenWhenCreationFails(t *testing.T) {
	w := newWorkerFixture(t)
	for _, name := range []string{"source", "taken", "obsolete"} {
		if err := os.WriteFile(filepath.Join(w.root, name), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	w.checkNames(t, `
		mkdir folder
		ln -T source folder/alias
		ln -sT literal folder/link
		mv folder/alias moved
		rm obsolete
		if mkdir taken 2>/dev/null; then exit 1; fi
		if ln -T absent other 2>/dev/null; then exit 1; fi
		if mkdir taken/child 2>/dev/null; then exit 1; fi
		if ./missing-program 2>/dev/null; then exit 1; fi
	`, map[string][]string{
		"attemptedMutation": {"folder", "folder/alias", "folder/link", "moved", "obsolete", "source", "taken"},
		"missingMutation":   {"absent", "other"},
		"renamed":           {"folder/alias", "moved"},
		"linked":            {"folder/literal", "folder/link"},
		"uncertainMutation": {"folder/alias", "source", "taken/child"},
		"attemptedExec":     {"missing-program"},
	})
}

func TestWorkerDoesNotAssumeReadOrderAcrossNames(t *testing.T) {
	w := newWorkerFixture(t)
	res, err := w.run(t.Context(), `
		printf 'changed\n' > original
		ln original second
		read linked < second
		mv original moved
		read renamed < moved
		test "$linked:$renamed" = changed:changed
	`)
	if err != nil || res.ExitCode != 0 {
		t.Fatalf("run: %v %v", res, err)
	}
	report := filesystemReport(res)
	if got := recordedNames(report, "readOrderUnknown"); !slices.Equal(got, []string{"moved", "second"}) {
		t.Errorf("uncertain reads: %v", got)
	}
	if got := recordedNames(report, "readBeforeWrite"); len(got) != 0 {
		t.Errorf("false early reads: %v", got)
	}
}

func filesystemWorker(t *testing.T) workerFixture {
	t.Helper()
	w := newWorkerFixture(t)
	for name, src := range map[string]string{"probe": "/proc/self/exe", "tool": "/bin/true"} {
		exe, err := os.ReadFile(src)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(w.root, name), exe, 0700); err != nil {
			t.Fatal(err)
		}
	}
	return w
}

func TestWorkerDiscardsPartialPathReports(t *testing.T) {
	for _, probe := range []string{"empty", "statx", "fstatat", "null", "unreadable", "overlong", "statfs", "watch"} {
		t.Run(probe, func(t *testing.T) {
			if probe == "statx" || probe == "fstatat" {
				if err := statByDescriptor(probe, os.Stdin.Fd()); err == syscall.EFAULT {
					t.Skip("kernel requires a non-null path")
				}
			}
			w := filesystemWorker(t)
			res, err := w.run(t.Context(), "./probe -test.run '^TestPathArgumentProbe$/^"+probe+"$' && echo done > completed")
			if err != nil || res.ExitCode != 0 {
				t.Fatalf("probe: %v %v", res, err)
			}
			if data, err := os.ReadFile(filepath.Join(w.root, "completed")); err != nil || string(data) != "done\n" {
				t.Fatalf("output %q: %v", data, err)
			}
			report := filesystemReport(res)
			if probe == "empty" || probe == "statx" || probe == "fstatat" {
				if !slices.Contains(recordedNames(report, "lookedUp"), "tool") {
					t.Fatalf("missing descriptor lookup: %v", report)
				}
			} else if report != nil {
				t.Fatal("published partial report")
			}
		})
	}
}

func statByDescriptor(call string, fd uintptr) syscall.Errno {
	var result [32]uint64
	if call == "statx" {
		_, _, err := syscall.Syscall6(uintptr(statx), fd, 0, atEmptyPath, 0, uintptr(unsafe.Pointer(&result[0])), 0)
		return err
	}
	_, _, err := syscall.Syscall6(uintptr(fstatat), fd, 0, uintptr(unsafe.Pointer(&result[0])), atEmptyPath, 0, 0)
	return err
}

func TestPathArgumentProbe(t *testing.T) {
	if os.Args[0] != "./probe" {
		t.Skip("worker subprocess")
	}
	f, err := os.Open("tool")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	t.Run("empty", func(t *testing.T) {
		empty, _ := syscall.BytePtrFromString("")

		if _, _, err := syscall.Syscall6(439, f.Fd(), uintptr(unsafe.Pointer(empty)), 0, atEmptyPath, 0, 0); err != 0 {
			t.Fatal(err)
		}
	})
	for _, name := range []string{"statx", "fstatat"} {
		t.Run(name, func(t *testing.T) {
			if err := statByDescriptor(name, f.Fd()); err != 0 {
				t.Fatal(err)
			}
		})
	}
	t.Run("watch", func(t *testing.T) {
		// No recorder implementation for inotify. The command must
		// still run, and the rest of its report must be discarded.
		fd, err := syscall.InotifyInit1(syscall.IN_CLOEXEC)
		if err != nil {
			t.Fatal(err)
		}
		defer syscall.Close(fd)
		if _, err := syscall.InotifyAddWatch(fd, "tool", syscall.IN_ATTRIB); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("statfs", func(t *testing.T) {
		// statfs depends on a path and on filesystem state that cannot
		// be recovered from an input digest.
		var st syscall.Statfs_t
		if err := syscall.Statfs("tool", &st); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("null", func(t *testing.T) {
		if _, _, err := syscall.Syscall(syscall.SYS_OPENAT, f.Fd(), 0, 0); err != syscall.EFAULT {
			t.Fatalf("openat: %v", err)
		}
	})
	t.Run("unreadable", func(t *testing.T) {
		if _, _, err := syscall.Syscall(syscall.SYS_OPENAT, f.Fd(), 1, 0); err != syscall.EFAULT {
			t.Fatalf("openat: %v", err)
		}
	})
	t.Run("overlong", func(t *testing.T) {
		if _, err := syscall.Openat(int(f.Fd()), strings.Repeat("x", syscall.PathMax), 0, 0); err != syscall.ENAMETOOLONG {
			t.Fatalf("openat: %v", err)
		}
	})
}

func TestWorkerRecordsSuccessfulFilesystemOperations(t *testing.T) {
	w := filesystemWorker(t)
	sub := filepath.Join(w.root, "sub")
	if err := os.Mkdir(sub, 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"target", "rooted", "mapped", "shared", "source", "empty", "pipeIn", "rangeIn"} {
		if err := os.WriteFile(filepath.Join(sub, name), []byte("data"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("target", filepath.Join(sub, "alias")); err != nil {
		t.Fatal(err)
	}
	res, err := w.run(t.Context(), "./tool; ./probe -test.run '^TestFilesystemProbe$'")
	if err != nil || res.ExitCode != 0 {
		out, _ := os.ReadFile(filepath.Join(w.base, "out"))
		log, _ := os.ReadFile(filepath.Join(w.base, "err"))
		t.Fatalf("probe: %v %s %s", err, out, log)
	}
	report := filesystemReport(res)
	for kind, want := range map[string][]string{
		"mapped":           {"sub/mapped", "sub/shared"},
		"mappedWritable":   {"sub/shared"},
		"readOrderUnknown": {"sub/shared"},
		"written":          {"sub/copied", "sub/pipeOut", "sub/rangeOut"},
		"readAfterWrite":   {"sub/copied", "sub/pipeOut", "sub/rangeOut"},
	} {
		if got := recordedNames(report, kind); !slices.Equal(got, want) {
			t.Errorf("%s: got %q, want %q", kind, got, want)
		}
	}
	for _, name := range []string{"sub/mapped", "sub/shared", "sub/copied", "sub/empty"} {
		if slices.Contains(recordedNames(report, "readBeforeWrite"), name) {
			t.Errorf("unexpected early read of %s", name)
		}
	}
	for kind, want := range map[string][]string{
		"readBeforeWrite": {"sub/target", "sub/source", "sub/pipeIn", "sub/rangeIn"},
		"opened":          {"sub/alias", "sub/target", "sub/rooted", "tool"},
		"missing":         {"sub/absent", "sub/config"},
		"rootedLookup":    {"sub/config", "sub/rooted"},
		"uncertainLookup": {"sub"},
		"listed":          {"sub"},
	} {
		got := recordedNames(report, kind)
		for _, path := range want {
			if !slices.Contains(got, path) {
				t.Errorf("missing %s %q in %q", kind, path, got)
			}
		}
		if kind == "listed" && slices.Contains(got, "sub/target") {
			t.Error("failed directory read reported as a listing")
		}
	}
}

// Run inside the action so the test can compare the report with actual
// kernel results. These syscall numbers are shared by Linux ARM64 and AMD64.
func TestFilesystemProbe(t *testing.T) {
	if os.Args[0] != "./probe" {
		t.Skip("worker subprocess")
	}
	probeTransfers(t)
	dir, err := os.Open("sub")
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	if _, err := dir.ReadDir(-1); err != nil {
		t.Fatal(err)
	}
	const pathOnly = 0x200000 // Linux O_PATH
	only, err := syscall.Openat(int(dir.Fd()), "alias", pathOnly|syscall.O_TRUNC, 0)
	if err != nil {
		t.Fatal(err)
	}
	syscall.Close(only)
	alias, _ := syscall.BytePtrFromString("alias")
	var how [3]uint64 // struct open_how with O_RDONLY
	fd, _, errno := syscall.Syscall6(437, dir.Fd(), uintptr(unsafe.Pointer(alias)), uintptr(unsafe.Pointer(&how)), unsafe.Sizeof(how), 0, 0)
	if errno != 0 {
		t.Fatal("openat2: ", errno)
	}
	defer syscall.Close(int(fd))
	if n, err := syscall.Read(int(fd), make([]byte, 4)); err != nil || n != 4 {
		t.Fatalf("read after O_PATH: %d, %v", n, err)
	}
	if _, err := syscall.Getdents(int(fd), make([]byte, 512)); err != syscall.ENOTDIR {
		t.Fatalf("getdents: %v", err)
	}
	rooted, _ := syscall.BytePtrFromString("/rooted")
	how[2] = 0x10 // RESOLVE_IN_ROOT
	resolved, _, errno := syscall.Syscall6(437, dir.Fd(), uintptr(unsafe.Pointer(rooted)), uintptr(unsafe.Pointer(&how)), unsafe.Sizeof(how), 0, 0)
	if errno != 0 {
		t.Fatal("openat2 with RESOLVE_IN_ROOT: ", errno)
	}
	syscall.Close(int(resolved))
	for _, name := range []string{"/config", "../other"} {
		missing, _ := syscall.BytePtrFromString(name)
		if _, _, err := syscall.Syscall6(437, dir.Fd(), uintptr(unsafe.Pointer(missing)), uintptr(unsafe.Pointer(&how)), unsafe.Sizeof(how), 0, 0); err != syscall.ENOENT {
			t.Fatalf("rooted lookup %q: %v", name, err)
		}
	}
	absent, _ := syscall.BytePtrFromString("absent")
	if _, _, errno := syscall.Syscall6(439, dir.Fd(), uintptr(unsafe.Pointer(absent)), 0, 0, 0, 0); errno != syscall.ENOENT {
		t.Fatal("faccessat2: ", errno)
	}
}

func probeTransfers(t *testing.T) {
	open := func(name string) int {
		fd, err := syscall.Open("sub/"+name, syscall.O_RDWR|syscall.O_CREAT, 0600)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { syscall.Close(fd) })
		return fd
	}
	for name, flags := range map[string]int{"mapped": syscall.MAP_PRIVATE, "shared": syscall.MAP_SHARED} {
		fd := open(name)
		data, err := syscall.Mmap(fd, 0, 4, syscall.PROT_READ|syscall.PROT_WRITE, flags)
		if err != nil {
			t.Fatal(err)
		}
		if flags == syscall.MAP_SHARED {
			data[0] = 'x'
		}
		if err := syscall.Munmap(data); err != nil {
			t.Fatal(err)
		}
		if flags == syscall.MAP_SHARED {
			var b [1]byte
			if _, err := syscall.Read(fd, b[:]); err != nil || b[0] != 'x' {
				t.Fatalf("shared read: %q %v", b, err)
			}
		}
	}
	from, to := open("source"), open("copied")
	if n, err := syscall.Sendfile(open("empty"), from, nil, 0); n != 0 || err != nil {
		t.Fatalf("empty copy: %d %v", n, err)
	}
	if n, err := syscall.Sendfile(to, from, nil, 4); n != 4 || err != nil {
		t.Fatalf("sendfile: %d %v", n, err)
	}
	var pipe [2]int
	if err := syscall.Pipe(pipe[:]); err != nil {
		t.Fatal(err)
	}
	defer syscall.Close(pipe[0])
	defer syscall.Close(pipe[1])
	pipeOut := open("pipeOut")
	for _, pair := range [][2]int{{open("pipeIn"), pipe[1]}, {pipe[0], pipeOut}} {
		if n, err := syscall.Splice(pair[0], nil, pair[1], nil, 4, 0); err != nil || n != 4 {
			t.Fatalf("splice: %d %v", n, err)
		}
	}
	rangeOut := open("rangeOut")
	copyRange := uintptr(285)
	if runtime.GOARCH == "amd64" {
		copyRange = 326
	}
	if n, _, errno := syscall.Syscall6(copyRange, uintptr(open("rangeIn")), 0, uintptr(rangeOut), 0, 4, 0); errno != 0 || n != 4 {
		t.Fatalf("copy_file_range: %d %v", n, errno)
	}
	for _, fd := range []int{to, pipeOut, rangeOut} {
		var buf [4]byte
		if _, err := syscall.Pread(fd, buf[:], 0); err != nil || string(buf[:]) != "data" {
			t.Fatalf("copied: %q %v", buf, err)
		}
	}
}

func TestWorkerFiltersOnlyTheCommandAndItsChildren(t *testing.T) {
	w := newWorkerFixture(t)
	filters := func(path string) int {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for line := range strings.Lines(string(data)) {
			if value, ok := strings.CutPrefix(line, "Seccomp_filters:"); ok {
				count, err := strconv.Atoi(strings.TrimSpace(value))
				if err != nil {
					t.Fatal(err)
				}
				return count
			}
		}
		t.Skip("kernel does not expose the number of seccomp filters")
		return 0
	}
	const self = "/proc/self/status"
	before := filters(self)
	res, err := w.run(t.Context(), "cat /proc/self/status; true")
	if err != nil || res.ExitCode != 0 {
		t.Fatalf("run: %v, %v", res, err)
	}
	if child, after := filters(filepath.Join(w.base, "out")), filters(self); child != before+1 || after != before {
		t.Fatalf("filter count before=%d child=%d after=%d", before, child, after)
	}
}

func TestWorkerFilesystemDiagnostics(t *testing.T) {
	t.Run("launch failure", func(t *testing.T) {
		w := newWorkerFixture(t)
		got, err := w.runProgram(t.Context(), "./missing-shell", "exit 125")
		if err == nil || !strings.Contains(err.Error(), "did not confirm") {
			t.Fatalf("expected recorder failure, got %v, %v", got, err)
		}
	})
	for _, tc := range []struct {
		name, command string
		exit          int64
		report        bool
	}{
		{"read", "test -f data", 0, true},
		{"trap", "trap 'exit 11' TRAP; kill -TRAP $$; exit 0", 11, false},
		{"failed", "test -f data; exit 1", 1, false},
		{"command exit 125", "exit 125", 125, false},
		{"signal", "kill -KILL $$", -1, false},
		{"unmapped exit", "exit 137", 137, false},
		{"too large", "i=0; while [ $i -lt 1500 ]; do test ! -f file-with-a-long-name-that-is-missing-from-this-directory-$i; i=$((i+1)); done", 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorkerFixture(t)
			if err := os.WriteFile(filepath.Join(w.root, "data"), nil, 0600); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			got, err := w.run(ctx, tc.command)
			if tc.exit == -1 {
				if err == nil {
					t.Fatalf("signal confused with a normal exit: %v", got)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			reported := filesystemReport(got) != nil
			if got.ExitCode != tc.exit || reported != tc.report {
				log, _ := os.ReadFile(filepath.Join(w.base, "err"))
				t.Errorf("exit=%d report=%t stderr=%s", got.ExitCode, reported, log)
			}
		})
	}
}

func TestWorkerFollowsLinksBeforeRenameParents(t *testing.T) {
	w := newWorkerFixture(t)
	w.checkNames(t, `
		mkdir -p versions/v1
		ln -s versions/v1 alias
		echo data > versions/src
		mv alias/../src alias/../../out
		test -f out
		if mv alias/../../../missing impossible 2>/dev/null; then exit 1; fi
	`, map[string][]string{
		"renamed":           {"versions/src", "out"},
		"resolvedDirectory": {"alias", "versions/v1"},
		"uncertainMutation": {"impossible"},
		"unresolvedParent":  {"."},
	})
}

func (w workerFixture) checkNames(t *testing.T, script string, expected map[string][]string) {
	t.Helper()
	res, err := w.run(t.Context(), script)
	if err != nil || res.ExitCode != 0 {
		t.Fatalf("run: %v %v", res, err)
	}
	report := filesystemReport(res)
	for kind, want := range expected {
		if got := recordedNames(report, kind); !slices.Equal(got, want) {
			t.Errorf("%s: got %q, want %q", kind, got, want)
		}
	}
}

func TestWorkerDiscardsAnUnfinishedLookup(t *testing.T) {
	w := newWorkerFixture(t)
	// A reader waits for a writer that never opens the FIFO. Wait until
	// the child is sleeping in openat before ending it.
	res, err := w.run(t.Context(), `
        mkfifo pipe
        (read value < pipe) &
        reader=$!
        trap 'kill -KILL "$reader" 2>/dev/null || true' EXIT
        i=0
        while [ "$i" -lt 500 ]; do
            if grep -q '^State:.*S (sleeping)' /proc/$reader/status; then
                kill -KILL "$reader"
                wait "$reader" 2>/dev/null || true
                trap - EXIT
                echo done > completed
                exit 0
            fi
            i=$((i+1))
        done
        exit 1
    `)
	if err != nil || res.ExitCode != 0 {
		t.Fatalf("probe: %v %v", res, err)
	}
	if filesystemReport(res) != nil {
		t.Fatal("published report with unfinished open")
	}
}
