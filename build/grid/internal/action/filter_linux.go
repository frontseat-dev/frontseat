//go:build frontseat_observation && (amd64 || arm64)

package action

import (
	"fmt"
	"os"
	"runtime"
	"syscall"
	"unsafe"
)

const (
	filterName = "frontseat-filesystem-filter"
	// Shared Linux syscall numbers on ARM64 and AMD64.
	openat2    = 437
	faccessat2 = 439

	// Only AMD64 has the separate readlink syscall.
	amd64Readlink = 89
)

func nativeAuditArch() uint32 {
	if runtime.GOARCH == "amd64" {
		return 0xc000003e
	}
	return 0xc00000b7
}

// Architecture-specific calls missing from Go's syscall package.
var copyFileRange, execveat, renameat2 = func() (uint32, uint32, uint32) {
	if runtime.GOARCH == "amd64" {
		return 326, 322, 316
	}
	return 285, 281, 276
}()

// Each path index addresses syscallInfo.data (the number is at zero).
// For *at calls the directory descriptor immediately precedes each path.
// A symlink's target is literal text, not another path being looked up.
type mutationCall struct {
	number        uint32
	first, second int
	at            bool
	kind          string
}

var mutations = func() []mutationCall {
	calls := []mutationCall{
		{syscall.SYS_MKDIRAT, 2, 0, true, "mutation"},
		{syscall.SYS_UNLINKAT, 2, 0, true, "remove"},
		{syscall.SYS_SYMLINKAT, 3, 0, true, "symlink"},
		{syscall.SYS_LINKAT, 2, 4, true, "hardlink"},
		{syscall.SYS_RENAMEAT, 2, 4, true, "rename"},
		{renameat2, 2, 4, true, "rename"},
	}
	// syscall omits renameat2 on AMD64 and the non-at calls on ARM64.
	if runtime.GOARCH == "amd64" {
		return append(calls,
			mutationCall{82, 1, 2, false, "rename"},   // rename
			mutationCall{83, 1, 0, false, "mutation"}, // mkdir
			mutationCall{84, 1, 0, false, "rmdir"},    // rmdir
			mutationCall{86, 1, 2, false, "hardlink"}, // link
			mutationCall{87, 1, 0, false, "remove"},   // unlink
			mutationCall{88, 2, 0, false, "symlink"},  // symlink
		)
	}
	return calls
}()

// Linux fstatat and statx numbers differ between the two targets.
var fstatat, statx = func() (uint32, uint32) {
	if runtime.GOARCH == "amd64" {
		return 262, 332
	}
	return 79, 291
}()

const atEmptyPath = 0x1000

var recordedCalls = func() []uint32 {
	calls := []uint32{syscall.SYS_OPENAT, openat2, syscall.SYS_FACCESSAT, faccessat2,
		syscall.SYS_READLINKAT, fstatat, statx, syscall.SYS_GETDENTS64,
		syscall.SYS_CHDIR, syscall.SYS_FCHDIR,
		syscall.SYS_READ, syscall.SYS_PREAD64, syscall.SYS_READV, syscall.SYS_PREADV,
		syscall.SYS_WRITE, syscall.SYS_PWRITE64, syscall.SYS_WRITEV, syscall.SYS_PWRITEV,
		syscall.SYS_FTRUNCATE, syscall.SYS_SENDFILE, syscall.SYS_SPLICE, copyFileRange,
		syscall.SYS_EXECVE, execveat}
	if runtime.GOARCH == "amd64" {
		calls = append(calls, amd64Readlink)
	}
	for _, call := range mutations {
		calls = append(calls, call.number)
	}
	return calls
}()

// Calls that cannot introduce a new input path. All other calls
// reach the recorder, including numbers unknown to this build.
var untracedCalls = func() []uint32 {
	calls := []uint32{
		syscall.SYS_FADVISE64, syscall.SYS_CAPGET,
		424, 434, // pidfd_send_signal, pidfd_open
		syscall.SYS_EXIT, syscall.SYS_EXIT_GROUP, syscall.SYS_BRK, syscall.SYS_MPROTECT,
		syscall.SYS_MUNMAP, syscall.SYS_MREMAP, syscall.SYS_MADVISE, syscall.SYS_MSYNC,
		syscall.SYS_RT_SIGACTION, syscall.SYS_RT_SIGPROCMASK, syscall.SYS_RT_SIGRETURN,
		syscall.SYS_RT_SIGPENDING, syscall.SYS_RT_SIGSUSPEND, syscall.SYS_RT_SIGTIMEDWAIT,
		syscall.SYS_SIGALTSTACK, syscall.SYS_FUTEX, syscall.SYS_SET_TID_ADDRESS,
		syscall.SYS_SET_ROBUST_LIST, syscall.SYS_GETPID, syscall.SYS_GETPPID, syscall.SYS_GETTID,
		syscall.SYS_GETUID, syscall.SYS_GETEUID, syscall.SYS_GETGID, syscall.SYS_GETEGID,
		syscall.SYS_GETGROUPS, syscall.SYS_GETPGID, syscall.SYS_GETRLIMIT, syscall.SYS_GETRUSAGE,
		syscall.SYS_SCHED_GETAFFINITY, syscall.SYS_SCHED_YIELD, syscall.SYS_PRLIMIT64,
		syscall.SYS_CLOCK_GETTIME, syscall.SYS_CLOCK_GETRES, syscall.SYS_CLOCK_NANOSLEEP,
		syscall.SYS_NANOSLEEP, syscall.SYS_GETTIMEOFDAY, syscall.SYS_TIMES,
		syscall.SYS_WAIT4, syscall.SYS_WAITID, syscall.SYS_TGKILL, syscall.SYS_KILL,
		syscall.SYS_CLOSE, syscall.SYS_DUP, syscall.SYS_DUP3, syscall.SYS_FCNTL,
		syscall.SYS_PIPE2, syscall.SYS_UMASK, syscall.SYS_FSYNC, syscall.SYS_FDATASYNC,
		syscall.SYS_EPOLL_CREATE1, syscall.SYS_EPOLL_CTL, syscall.SYS_EPOLL_PWAIT,
		syscall.SYS_EVENTFD2, syscall.SYS_PPOLL, syscall.SYS_PSELECT6,
		syscall.SYS_UNAME, syscall.SYS_SYSINFO, syscall.SYS_GETCWD,
	}
	// getrandom and rseq
	if runtime.GOARCH == "amd64" {
		return append(calls, 318, 334)
	}
	return append(calls, 278, 293)
}()

// Install the filter on the thread that will exec the action. Its children
// inherit it. Neither the runner nor the recorder changes its own privileges.
func init() {
	if os.Args[0] != filterName {
		return
	}
	if len(os.Args) < 3 {
		os.Exit(125)
	}
	runtime.LockOSThread()
	err := installFilter()
	if err == nil {
		err = syscall.Exec(os.Args[1], os.Args[2:], os.Environ())
	}
	fmt.Fprintln(os.Stderr, "frontseat launcher:", err)
	os.Exit(125)
}

// This selects ptrace stops for diagnostics. It grants no permissions.
// The first word of Linux seccomp_data is the syscall number.
func installFilter() error {
	const (
		noNewPrivileges = 38
		filterMode      = 2
		traceCall       = 0x7ff00000
		allowCall       = 0x7fff0000
	)
	// Check the ABI before interpreting syscall numbers. A foreign
	// ABI must reach the tracer even if its number happens to match.
	rules := []syscall.SockFilter{
		{Code: syscall.BPF_LD | syscall.BPF_W | syscall.BPF_ABS, K: 4},
		{Code: syscall.BPF_JMP | syscall.BPF_JEQ | syscall.BPF_K, K: nativeAuditArch(), Jt: 1},
		{Code: syscall.BPF_RET | syscall.BPF_K, K: traceCall},
		{Code: syscall.BPF_LD | syscall.BPF_W | syscall.BPF_ABS},
	}
	for _, nr := range untracedCalls {
		rules = append(rules,
			syscall.SockFilter{Code: syscall.BPF_JMP | syscall.BPF_JEQ | syscall.BPF_K, K: nr, Jf: 1},
			syscall.SockFilter{Code: syscall.BPF_RET | syscall.BPF_K, K: allowCall})
	}
	// Anonymous mappings are common and have no file to observe. On
	// both targets the low word of seccomp_data.args[3] holds mmap flags.
	const flagsOffset = 16 + 3*8
	rules = append(rules,
		syscall.SockFilter{Code: syscall.BPF_JMP | syscall.BPF_JEQ | syscall.BPF_K, K: syscall.SYS_MMAP, Jf: 2},
		syscall.SockFilter{Code: syscall.BPF_LD | syscall.BPF_W | syscall.BPF_ABS, K: flagsOffset},
		syscall.SockFilter{Code: syscall.BPF_JMP | syscall.BPF_JSET | syscall.BPF_K, K: syscall.MAP_ANON, Jt: 1},
		syscall.SockFilter{Code: syscall.BPF_RET | syscall.BPF_K, K: traceCall},
		syscall.SockFilter{Code: syscall.BPF_RET | syscall.BPF_K, K: allowCall})
	prog := syscall.SockFprog{Len: uint16(len(rules)), Filter: &rules[0]}
	if _, _, e := syscall.Syscall6(syscall.SYS_PRCTL, noNewPrivileges, 1, 0, 0, 0, 0); e != 0 {
		return e
	}
	_, _, e := syscall.Syscall6(syscall.SYS_PRCTL, syscall.PR_SET_SECCOMP, filterMode, uintptr(unsafe.Pointer(&prog)), 0, 0, 0)
	runtime.KeepAlive(rules)
	if e != 0 {
		return e
	}
	return nil
}
