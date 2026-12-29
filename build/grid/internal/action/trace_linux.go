//go:build frontseat_observation && (amd64 || arm64)

package action

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"unsafe"

	"google.golang.org/protobuf/types/known/structpb"
)

// PTRACE_GET_SYSCALL_INFO distinguishes entry from exit even when a task
// forks or receives a signal. Linux uses the same layout on both targets.
type syscallInfo struct {
	op     uint8
	_      [3]byte
	arch   uint32
	ip, sp uint64
	data   [8]uint64
}

type lookup struct {
	path, kind        string
	destination       string
	linkTarget        string
	truncates         bool
	fd, destinationFD int32
	alreadyWritten    bool
}

// trace runs only in the dedicated recorder process. Keep ptrace operations
// on the OS thread that created the child. The action inherits stdio only.
func trace(root, program string, args []string) (int, *structpb.Struct, error) {
	runtime.LockOSThread()
	child, err := os.StartProcess("/proc/self/exe", append([]string{filterName, program}, args...), &os.ProcAttr{
		Env: os.Environ(), Files: []*os.File{os.Stdin, os.Stdout, os.Stderr},
		Sys: &syscall.SysProcAttr{Ptrace: true},
	})
	if err != nil {
		return 0, nil, err
	}
	defer child.Release()
	var status syscall.WaitStatus
	for {
		if _, err = syscall.Wait4(child.Pid, &status, 0, nil); err != syscall.EINTR {
			break
		}
	}
	if err != nil {
		child.Kill()
		child.Wait()
		return 0, nil, err
	}
	if !status.Stopped() {
		return 0, nil, fmt.Errorf("missing initial trace stop")
	}
	// linux/ptrace.h defines PTRACE_O_EXITKILL on both targets. Go's
	// syscall package omits the name on amd64.
	const seccompEvent = 7
	const traceSeccomp = 1 << seccompEvent
	const exitKill = 1 << 20
	const options = syscall.PTRACE_O_TRACESYSGOOD | syscall.PTRACE_O_TRACEEXEC |
		syscall.PTRACE_O_TRACEFORK | syscall.PTRACE_O_TRACEVFORK | syscall.PTRACE_O_TRACECLONE | exitKill | traceSeccomp
	if err := syscall.PtraceSetOptions(child.Pid, options); err != nil {
		child.Kill()
		child.Wait()
		return 0, nil, err
	}
	if err := syscall.PtraceCont(child.Pid, 0); err != nil {
		return 0, nil, err
	}
	events := &paths{root: root, seen: make(map[string]map[string]bool), remaining: reportLimit}
	pending := map[int]lookup{}
	executed := false
	started := map[int]bool{child.Pid: true}
	for {
		pid, err := syscall.Wait4(-1, &status, syscall.WALL|syscall.WNOTHREAD, nil)
		if err == syscall.EINTR {
			continue
		}
		if err != nil {
			return 0, nil, err
		}
		if status.Exited() || status.Signaled() {
			// The rest of the command can still succeed when one thread
			// dies before we learn how its lookup ended.
			if _, waiting := pending[pid]; waiting {
				events.remaining = 0
				delete(pending, pid)
			}
			delete(started, pid)
			if pid != child.Pid {
				continue
			}
			if status.Signaled() {
				return 0, nil, fmt.Errorf("command ended by %s", status.Signal())
			}
			if !executed {
				return 0, nil, fmt.Errorf("filtered launcher exited before executing the command")
			}
			if status.ExitStatus() != 0 {
				return status.ExitStatus(), nil, nil
			}
			if len(started) != 0 || len(pending) != 0 {
				return 0, nil, nil
			}
			return 0, events.report(), nil
		}
		signal := int(status.StopSignal())
		switch {
		case status.TrapCause() == seccompEvent || signal == int(syscall.SIGTRAP)|0x80:
			var info syscallInfo
			const getSyscallInfo = 0x420e
			_, _, errno := syscall.Syscall6(syscall.SYS_PTRACE, getSyscallInfo, uintptr(pid), unsafe.Sizeof(info), uintptr(unsafe.Pointer(&info)), 0, 0)
			if errno != 0 {
				return 0, nil, errno
			}
			if events.remaining <= 0 || info.arch != nativeAuditArch() {
				events.remaining = 0
				clear(pending)
			} else {
				switch info.op {
				case 3: // PTRACE_SYSCALL_INFO_SECCOMP
					if _, waiting := pending[pid]; waiting {
						events.remaining = 0
						clear(pending)
						break
					}
					// With RESOLVE_IN_ROOT even an absolute openat2 path
					// can resolve beneath a directory descriptor.
					if op := events.enter(pid, &info); op.path != "" || op.destination != "" || (op.kind == "opened" && info.data[0] == openat2) {
						pending[pid] = op
					}
				case 2: // PTRACE_SYSCALL_INFO_EXIT
					if op, ok := pending[pid]; ok {
						delete(pending, pid)
						events.finish(pid, op, int64(info.data[0]))
					} else {
						events.remaining = 0
					}
				default:
					events.remaining = 0
					clear(pending)
				}
			}
			signal = 0
		case status.TrapCause() > 0:
			if status.TrapCause() == syscall.PTRACE_EVENT_EXEC {
				if pid == child.Pid {
					executed = true
				}
				events.add("opened", events.relative(events.procLink(pid, "exe")))
			}
			// Kernel fork and exec events are distinct from user SIGTRAP.
			signal = 0
		case signal == int(syscall.SIGSTOP):
			if started[pid] {
				return 0, nil, fmt.Errorf("job control stops are unsupported during recording")
			}
			// Newly traced children start with a synthetic stop.
			started[pid] = true
			signal = 0
		}
		// Only stop again for calls whose return value we need.
		resume := syscall.PtraceCont
		if _, waiting := pending[pid]; waiting {
			resume = syscall.PtraceSyscall
		}
		if err := resume(pid, signal); err != nil && err != syscall.ESRCH {
			return 0, nil, err
		}
	}
}

type paths struct {
	root      string
	seen      map[string]map[string]bool
	changed   map[fileID]string
	links     []any // consecutive target and link names
	renames   []any // consecutive source and destination paths, in completion order
	remaining int
}

type fileID struct{ device, inode uint64 }

func descriptorID(pid int, fd int32) (fileID, bool) {
	var st syscall.Stat_t
	if syscall.Stat(procName(pid, "fd/"+strconv.Itoa(int(fd))), &st) != nil {
		return fileID{}, false
	}
	return fileID{st.Dev, st.Ino}, true
}

// An identity can disprove a path-based ordering, but cannot establish
// one. A rename, alias or inode reuse can all expose a different name.
func (p *paths) mark(pid int, fd int32, name string, mapped bool) {
	if name == "" {
		return
	}
	if !mapped {
		p.add("written", name)
	}
	id, ok := descriptorID(pid, fd)
	if !ok {
		p.remaining = 0
		return
	}
	if p.changed == nil {
		p.changed = map[fileID]string{}
	}
	// Replacing the same path repeatedly can create many identities
	// while the reported names stay constant. Charge each new identity.
	other, seen := p.changed[id]
	if !seen {
		p.remaining -= 16 + len(name)
		if p.remaining <= 0 {
			return
		}
	}
	if mapped || (seen && other != name) {
		p.changed[id] = ""
	} else {
		p.changed[id] = name
	}
}

func (p *paths) add(kind, name string) {
	if name == "" || p.seen[kind][name] {
		return
	}
	p.remaining -= len(name) + 4
	if p.remaining <= 0 {
		return
	}
	if p.seen[kind] == nil {
		p.seen[kind] = map[string]bool{}
	}
	p.seen[kind][name] = true
}

// Keep pairs in completion order even when a name occurs twice.
func (p *paths) pair(pairs *[]any, src, dst string) {
	p.remaining -= len(src) + len(dst) + 8
	if p.remaining > 0 {
		*pairs = append(*pairs, src, dst)
	}
}

func (p *paths) report() *structpb.Struct {
	if p.remaining <= 0 || len(p.seen) == 0 {
		return nil
	}
	fields := map[string]any{}
	for kind, set := range p.seen {
		names := make([]string, 0, len(set))
		for name := range set {
			names = append(names, name)
		}
		slices.Sort(names)
		values := make([]any, len(names))
		for i, name := range names {
			values[i] = name
		}
		fields[kind] = values
	}
	if len(p.links) != 0 {
		fields["linked"] = p.links
	}
	if len(p.renames) != 0 {
		fields["renamed"] = p.renames
	}
	report, err := structpb.NewStruct(map[string]any{reportKey: fields})
	if err != nil {
		return nil
	}
	return report
}

func (p *paths) enter(pid int, info *syscallInfo) lookup {
	nr, fd, address := info.data[0], int32(info.data[1]), info.data[2]
	if runtime.GOARCH == "amd64" && nr == amd64Readlink {
		nr, fd, address = syscall.SYS_READLINKAT, -100, info.data[1]
	}
	// With AT_EMPTY_PATH these metadata calls may use a null
	// pathname to query the descriptor itself.
	if address == 0 && ((nr == uint64(fstatat) && info.data[4]&atEmptyPath != 0) ||
		(nr == uint64(statx) && info.data[3]&atEmptyPath != 0)) {
		return lookup{kind: "lookedUp", path: p.relative(p.procPath(pid, fd))}
	}
	switch nr {
	case syscall.SYS_EXECVE, uint64(execveat):
		// A failed exec can affect the result without a separate lookup.
		// The exec event records the image only on success.
		if nr == syscall.SYS_EXECVE {
			fd, address = -100, info.data[1]
		}
		p.add("attemptedExec", p.argument(pid, fd, address))
		return lookup{}
	case syscall.SYS_MMAP:
		kind := "mapped"
		if info.data[3]&syscall.PROT_WRITE != 0 && info.data[4]&syscall.MAP_SHARED != 0 {
			kind = "mappedWritable"
		}
		fd = int32(info.data[5])
		return lookup{path: p.relative(p.procPath(pid, fd)), fd: fd, kind: kind}
	case syscall.SYS_SENDFILE, syscall.SYS_SPLICE, uint64(copyFileRange):
		from, to := fd, int32(info.data[3])
		if nr == syscall.SYS_SENDFILE {
			from, to = int32(info.data[2]), fd
		}
		op := p.read(pid, from)
		op.destination, op.destinationFD = p.relative(p.procPath(pid, to)), to
		return op
	case syscall.SYS_READLINKAT:
		return lookup{path: p.argument(pid, fd, address), kind: "readlink"}
	case syscall.SYS_CHDIR:
		return lookup{path: p.argument(pid, -100, info.data[1]), kind: "lookedUp"}
	case syscall.SYS_CLONE:
		const cloneUntraced = 0x00800000
		if info.data[1]&cloneUntraced != 0 {
			p.remaining = 0
		}
		return lookup{}
	case syscall.SYS_IOCTL:
		if info.data[2] != syscall.TCGETS {
			p.remaining = 0
		}
		return lookup{}
	case syscall.SYS_PRCTL:
		const setVMA = 0x53564d41
		if info.data[1] != syscall.PR_SET_NAME && info.data[1] != setVMA {
			p.remaining = 0
		}
		return lookup{}
	case syscall.SYS_STATFS, syscall.SYS_FSTATFS:
		// Filesystem state inside the root cannot be reconstructed
		// from the staged tree. External paths belong to the platform.
		var name string
		if nr == syscall.SYS_STATFS {
			name = p.argument(pid, -100, info.data[1])
		} else {
			name = p.relative(p.procPath(pid, fd))
		}
		if name != "" {
			p.remaining = 0
		}
		return lookup{}
	case syscall.SYS_UTIMENSAT:
		// Updating timestamps cannot introduce a name. A failed lookup
		// still depends on its absence, even if touch -c exits zero.
		if address != 0 {
			return lookup{kind: "lookedUp", path: p.argument(pid, fd, address)}
		}
		fallthrough
	case syscall.SYS_FCHMOD:
		return lookup{kind: "mutation", path: p.relative(p.procPath(pid, fd))}
	case syscall.SYS_FCHDIR, syscall.SYS_FSTAT, syscall.SYS_LSEEK:
		return lookup{path: p.relative(p.procPath(pid, fd)), kind: "lookedUp"}
	case syscall.SYS_GETDENTS64:
		return lookup{path: p.relative(p.procPath(pid, fd)), kind: "listed"}
	case syscall.SYS_READ, syscall.SYS_PREAD64, syscall.SYS_READV, syscall.SYS_PREADV:
		return p.read(pid, fd)
	case syscall.SYS_WRITE, syscall.SYS_PWRITE64, syscall.SYS_WRITEV, syscall.SYS_PWRITEV:
		return lookup{path: p.relative(p.procPath(pid, fd)), fd: fd, kind: "write"}
	case syscall.SYS_FTRUNCATE:
		return lookup{path: p.relative(p.procPath(pid, fd)), fd: fd, kind: "truncate"}
	}
	// The filter forwards every call not explicitly classified as
	// unrelated. An unknown call must never be decoded as an *at lookup.
	if nr > 1<<32-1 || !slices.Contains(recordedCalls, uint32(nr)) {
		p.remaining = 0
		return lookup{}
	}
	for _, call := range mutations {
		if nr != uint64(call.number) {
			continue
		}
		at := func(i int) string {
			if i == 0 {
				return ""
			}
			base := int32(-100) // AT_FDCWD
			if call.at {
				base = int32(info.data[i-1])
			}
			return p.argument(pid, base, info.data[i])
		}
		op := lookup{kind: call.kind, path: at(call.first), destination: at(call.second)}
		if op.kind == "symlink" {
			// The kernel interprets this literal relative to the link's
			// parent only when a later lookup follows the link.
			op.linkTarget = p.argumentPath(pid, uintptr(info.data[1]))
		}
		const atRemoveDir = 0x200
		if nr == syscall.SYS_UNLINKAT && info.data[3]&atRemoveDir != 0 {
			op.kind = "rmdir"
		}
		if op.kind == "rename" {
			// Exchange and whiteout are not ordinary one-way moves.
			if op.path == "" || op.destination == "" || (nr == uint64(renameat2) && info.data[5]&^uint64(1) != 0) {
				op.kind = "unresolvedRename"
			}
		}
		return op
	}
	op := lookup{kind: "lookedUp"}
	rooted := false
	if nr == syscall.SYS_OPENAT || nr == openat2 {
		op.kind = "opened"
		flags := info.data[3]
		if nr == openat2 {
			// open_how begins with flags, mode and resolve.
			var how [24]byte
			n, err := syscall.PtracePeekData(pid, uintptr(info.data[3]), how[:])
			if info.data[4] < uint64(len(how)) || err != nil || n != len(how) {
				p.add("uncertainLookup", ".")
				return op
			}
			flags = binary.NativeEndian.Uint64(how[:])
			const resolveInRoot = 0x10
			rooted = binary.NativeEndian.Uint64(how[16:])&resolveInRoot != 0
		}
		// Linux ignores O_TRUNC on an O_PATH descriptor.
		const pathOnly = 0x200000
		op.truncates = flags&(pathOnly|syscall.O_TRUNC) == syscall.O_TRUNC
	}
	if rooted {
		op.path = p.rootedArgument(pid, fd, address)
	} else {
		op.path = p.argument(pid, fd, address)
	}
	return op
}

// RESOLVE_IN_ROOT treats even absolute paths as relative to dirfd.
// Parent components clamp at that root, unlike ordinary path traversal.
func (p *paths) rootedArgument(pid int, fd int32, address uint64) string {
	base := p.relative(p.procPath(pid, fd))
	name := p.argumentPath(pid, uintptr(address))
	if base == "" || name == "" {
		p.add("uncertainLookup", ".")
		return ""
	}
	for part := range strings.SplitSeq(name, "/") {
		if part == ".." {
			p.add("uncertainLookup", base)
			return ""
		}
	}
	at := filepath.Join(base, name)
	p.add("rootedLookup", at)
	return at
}

func (p *paths) argument(pid int, fd int32, address uint64) string {
	name := p.argumentPath(pid, uintptr(address))
	if !filepath.IsAbs(name) {
		base := p.procPath(pid, fd)
		if base == "" {
			return ""
		}
		if name == "" {
			return p.relative(base)
		}
		// Do not clean away a parent before following links.
		name = base + "/" + name
	}
	parent := strings.Index(name, "/../")
	if parent < 0 {
		if !strings.HasSuffix(name, "/..") {
			return p.relative(filepath.Clean(name))
		}
		parent = len(name) - len("/..")
	}
	// Only the prefix preceding the first parent is safe to clean.
	prefix := p.relative(filepath.Clean(name[:parent]))
	if prefix == "" {
		return ""
	}
	resolved := p.resolveParents(prefix + name[parent:])
	if resolved == "" {
		// There may be no in-root operand left to trigger an exit stop.
		p.add("unresolvedParent", ".")
	}
	return resolved
}

// Linux follows links before climbing to a parent. Resolve the prefix
// before each run of ".." inside the action root, never the final leaf
// (rename moves a symlink itself). Retain both the prefix and its target.
func (p *paths) resolveParents(rel string) string {
	root, err := os.OpenRoot(p.root)
	if err != nil {
		return ""
	}
	defer root.Close()
	at := "."
	resolved := true
	for part := range strings.SplitSeq(rel, "/") {
		switch part {
		case "", ".":
			continue
		case "..":
			if !resolved {
				const pathOnly = 0x200000 // Linux O_PATH
				dir, err := root.OpenFile(at, pathOnly|syscall.O_DIRECTORY, 0)
				if err != nil {
					return ""
				}
				target := p.relative(p.procPath(os.Getpid(), int32(dir.Fd())))
				dir.Close()
				if target == "" {
					return ""
				}
				p.add("resolvedDirectory", at)
				p.add("resolvedDirectory", target)
				at, resolved = target, true
			}
			if at == "." {
				return ""
			}
			at = filepath.Dir(at)
		default:
			at = filepath.Join(at, part)
			resolved = false
		}
	}
	return at
}

func (p *paths) read(pid int, fd int32) lookup {
	name := p.relative(p.procPath(pid, fd))
	return lookup{kind: "read", path: name, fd: fd, alreadyWritten: p.seen["written"][name]}
}

func (p *paths) readKind(pid int, op lookup) string {
	if len(p.changed) == 0 {
		return "readBeforeWrite"
	}
	id, ok := descriptorID(pid, op.fd)
	prior, changed := p.changed[id]
	if !ok || (changed && prior != op.path) || changed != op.alreadyWritten || p.seen["written"][op.path] != op.alreadyWritten {
		return "readOrderUnknown"
	}
	if changed {
		return "readAfterWrite"
	}
	return "readBeforeWrite"
}

func (p *paths) finish(pid int, op lookup, result int64) {
	switch op.kind {
	case "readlink":
		// Linux returns EINVAL when the named file is not a link.
		if result >= 0 || result == -int64(syscall.EINVAL) {
			p.add("lookedUp", op.path)
			return
		}
	case "hardlink", "symlink", "mutation", "remove", "rmdir", "rename", "unresolvedRename":
		if op.kind == "unresolvedRename" {
			p.add("uncertainMutation", op.path)
			p.add("uncertainMutation", op.destination)
			return
		}
		if op.kind == "hardlink" && result == 0 {
			// A hard link may name a symlink. Its relative target is
			// preserved only when both names share a directory.
			if op.path == "" || op.destination == "" || filepath.Dir(op.path) != filepath.Dir(op.destination) {
				p.add("uncertainMutation", op.path)
				p.add("uncertainMutation", op.destination)
			} else {
				p.pair(&p.links, op.path, op.destination)
				p.add("lookedUp", op.path)
			}
		}
		if op.kind == "symlink" && result == 0 {
			target := op.linkTarget
			if target == "" || filepath.IsAbs(target) || filepath.Clean(target) != target || !filepath.IsLocal(target) || target == "." {
				p.add("uncertainMutation", op.path)
			} else {
				p.pair(&p.links, filepath.Join(filepath.Dir(op.path), target), op.path)
			}
		}
		if op.kind == "rename" && result == 0 && op.path != op.destination {
			p.pair(&p.renames, op.path, op.destination)
		}
		// Existence can decide a command's output without a separate stat.
		// Other failures need not identify which component was responsible.
		kind := "attemptedMutation"
		// Removing a directory also observes whether it was empty.
		if (op.kind == "rmdir" && (result == 0 || result == -int64(syscall.ENOTEMPTY))) ||
			(op.kind == "remove" && result == -int64(syscall.EISDIR)) {
			kind = "directoryMutation"
		} else if result == -int64(syscall.ENOENT) && op.path != "" && op.destination != "" {
			// Keep both operands. ENOENT alone cannot say which was missing.
			kind = "missingMutation"
		} else if result != 0 && result != -int64(syscall.EEXIST) {
			kind = "uncertainMutation"
		}
		p.add(kind, op.path)
		p.add(kind, op.destination)
		return
	case "mapped", "mappedWritable":
		if result >= 0 {
			p.add("mapped", op.path)
			if op.kind == "mappedWritable" {
				p.add(op.kind, op.path)
				p.mark(pid, op.fd, op.path, true)
			}
		}
		return
	case "read":
		if result > 0 {
			if op.path != "" {
				p.add(p.readKind(pid, op), op.path)
			}
			p.mark(pid, op.destinationFD, op.destination, false)
		}
		return
	case "write", "truncate":
		if result > 0 || (op.kind == "truncate" && result == 0) {
			p.mark(pid, op.fd, op.path, false)
		}
		return
	}
	if result < 0 {
		// A failed lookup can choose a different branch just as a read
		// can. Never turn an arbitrary failure into evidence of absence.
		switch syscall.Errno(-result) {
		case syscall.ENOENT:
			if op.kind != "listed" {
				p.add("missing", op.path)
			}
		case syscall.ENOTDIR:
			p.add("notDirectory", op.path)
		case syscall.EEXIST, syscall.EISDIR:
			p.add("lookedUp", op.path)
		default:
			p.add("uncertainLookup", op.path)
		}
		return
	}
	p.add(op.kind, op.path)
	if op.kind == "opened" {
		// Preserve the requested name and the file the kernel opened
		// through any links. Only report names beneath the input root.
		resolved := p.relative(p.procPath(pid, int32(result)))
		p.add("opened", resolved)
		if op.truncates {
			p.mark(pid, int32(result), resolved, false)
		}
	}
}

func (p *paths) relative(name string) string {
	if name == p.root {
		return "."
	}
	rel, ok := strings.CutPrefix(name, p.root+"/")
	if !ok || !filepath.IsLocal(rel) {
		return ""
	}
	return filepath.Clean(rel)
}

func (p *paths) procPath(pid int, fd int32) string {
	suffix := "cwd"
	if fd != -100 {
		suffix = "fd/" + strconv.Itoa(int(fd))
	}
	return p.procLink(pid, suffix)
}

func procName(pid int, suffix string) string {
	return "/proc/" + strconv.Itoa(pid) + "/" + suffix
}

func (p *paths) procLink(pid int, suffix string) string {
	name, err := os.Readlink(procName(pid, suffix))
	if err != nil {
		// A lost descriptor or cwd cannot be classified as outside the root.
		p.remaining = 0
	}
	return name
}

// A valid empty string can name a file descriptor (AT_EMPTY_PATH).
// A failed copy or missing terminator leaves a gap in the entire trace.
func (p *paths) argumentPath(pid int, address uintptr) string {
	var buf [syscall.PathMax]byte
	for off := 0; off < len(buf); {
		n, err := syscall.PtracePeekData(pid, address+uintptr(off), buf[off:off+32])
		if i := bytes.IndexByte(buf[off:off+n], 0); i >= 0 {
			return string(buf[:off+i])
		}
		if err != nil || n == 0 {
			break
		}
		off += n
	}
	p.remaining = 0
	return ""
}
