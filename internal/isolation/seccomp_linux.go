//go:build linux

package isolation

import (
	"errors"
	"fmt"
	"runtime"
	"unsafe"

	"golang.org/x/sys/unix"
)

const (
	seccompDataOffsetNr   = 0
	seccompDataOffsetArch = 4
)

// probeSeccompSupport checks whether the running kernel supports seccomp filter mode
// and whether the current CPU architecture has a seccomp syscall policy.
func probeSeccompSupport() (bool, error) {
	if !seccompArchSupported() {
		return false, fmt.Errorf("seccomp policy not implemented for linux/%s", runtime.GOARCH)
	}
	mode, err := unix.PrctlRetInt(unix.PR_GET_SECCOMP, 0, 0, 0, 0)
	if err != nil {
		return false, fmt.Errorf("prctl(PR_GET_SECCOMP): %w", err)
	}
	if mode != unix.SECCOMP_MODE_DISABLED && mode != unix.SECCOMP_MODE_FILTER {
		return false, fmt.Errorf("unexpected seccomp mode: %d", mode)
	}
	return true, nil
}

// probeLandlockSupport checks whether the running kernel has Landlock LSM enabled
// and returns the supported Landlock ABI version.
func probeLandlockSupport() (int, bool) {
	abi, _, errno := unix.Syscall(
		unix.SYS_LANDLOCK_CREATE_RULESET,
		0,
		0,
		unix.LANDLOCK_CREATE_RULESET_VERSION,
	)
	if errno != 0 || abi < 1 {
		return 0, false
	}
	return int(abi), true
}

// landlockRulesetAttrV1 matches struct landlock_ruleset_attr for ABI v1..v3.
type landlockRulesetAttrV1 struct {
	handledAccessFS uint64
}

// landlockRulesetAttrV4 matches struct landlock_ruleset_attr for ABI v4+.
type landlockRulesetAttrV4 struct {
	handledAccessFS  uint64
	handledAccessNet uint64
}

// applyLandlockBestEffort installs a deny-all Landlock filesystem (and TCP on ABI v4+)
// ruleset with zero allowed paths as defense-in-depth when the kernel supports Landlock.
// It is best-effort and does not fail on kernels without Landlock enabled.
func applyLandlockBestEffort() bool {
	abi, ok := probeLandlockSupport()
	if !ok {
		return false
	}

	var accessFS uint64 = unix.LANDLOCK_ACCESS_FS_EXECUTE |
		unix.LANDLOCK_ACCESS_FS_WRITE_FILE |
		unix.LANDLOCK_ACCESS_FS_READ_FILE |
		unix.LANDLOCK_ACCESS_FS_READ_DIR |
		unix.LANDLOCK_ACCESS_FS_REMOVE_DIR |
		unix.LANDLOCK_ACCESS_FS_REMOVE_FILE |
		unix.LANDLOCK_ACCESS_FS_MAKE_CHAR |
		unix.LANDLOCK_ACCESS_FS_MAKE_DIR |
		unix.LANDLOCK_ACCESS_FS_MAKE_REG |
		unix.LANDLOCK_ACCESS_FS_MAKE_SOCK |
		unix.LANDLOCK_ACCESS_FS_MAKE_FIFO |
		unix.LANDLOCK_ACCESS_FS_MAKE_BLOCK |
		unix.LANDLOCK_ACCESS_FS_MAKE_SYM

	if abi >= 2 {
		accessFS |= unix.LANDLOCK_ACCESS_FS_REFER
	}
	if abi >= 3 {
		accessFS |= unix.LANDLOCK_ACCESS_FS_TRUNCATE
	}
	if abi >= 5 {
		accessFS |= unix.LANDLOCK_ACCESS_FS_IOCTL_DEV
	}

	var (
		fd    uintptr
		errno unix.Errno
	)
	if abi >= 4 {
		attr := landlockRulesetAttrV4{
			handledAccessFS:  accessFS,
			handledAccessNet: unix.LANDLOCK_ACCESS_NET_BIND_TCP | unix.LANDLOCK_ACCESS_NET_CONNECT_TCP,
		}
		fd, _, errno = unix.Syscall(
			unix.SYS_LANDLOCK_CREATE_RULESET,
			uintptr(unsafe.Pointer(&attr)),
			unsafe.Sizeof(attr),
			0,
		)
		runtime.KeepAlive(&attr)
	} else {
		attr := landlockRulesetAttrV1{
			handledAccessFS: accessFS,
		}
		fd, _, errno = unix.Syscall(
			unix.SYS_LANDLOCK_CREATE_RULESET,
			uintptr(unsafe.Pointer(&attr)),
			unsafe.Sizeof(attr),
			0,
		)
		runtime.KeepAlive(&attr)
	}
	if errno != 0 {
		return false
	}
	defer unix.Close(int(fd))

	// Restrict self with 0 allowed rules -> all handled filesystem/network operations denied.
	_, _, errno = unix.Syscall(unix.SYS_LANDLOCK_RESTRICT_SELF, fd, 0, 0)
	return errno == 0
}

// commonBlockedSyscalls returns the network, filesystem, exec, and sandbox-escape
// syscalls common to Linux amd64 and arm64.
func commonBlockedSyscalls() []uint32 {
	return []uint32{
		// Network syscalls
		unix.SYS_SOCKET,
		unix.SYS_SOCKETPAIR,
		unix.SYS_CONNECT,
		unix.SYS_BIND,
		unix.SYS_LISTEN,
		unix.SYS_ACCEPT,
		unix.SYS_ACCEPT4,
		unix.SYS_SENDTO,
		unix.SYS_RECVFROM,
		unix.SYS_SENDMSG,
		unix.SYS_RECVMSG,
		unix.SYS_SETSOCKOPT,
		unix.SYS_GETSOCKOPT,
		unix.SYS_SHUTDOWN,
		unix.SYS_SENDMMSG,
		unix.SYS_RECVMMSG,

		// Filesystem, exec, and escape syscalls
		unix.SYS_OPENAT,
		unix.SYS_OPENAT2,
		unix.SYS_NEWFSTATAT,
		unix.SYS_STATX,
		unix.SYS_FACCESSAT,
		unix.SYS_FACCESSAT2,
		unix.SYS_READLINKAT,
		unix.SYS_UNLINKAT,
		unix.SYS_RENAMEAT,
		unix.SYS_RENAMEAT2,
		unix.SYS_MKDIRAT,
		unix.SYS_FCHMODAT,
		unix.SYS_FCHOWNAT,
		unix.SYS_LINKAT,
		unix.SYS_SYMLINKAT,
		unix.SYS_TRUNCATE,
		unix.SYS_CHDIR,
		unix.SYS_FCHDIR,
		unix.SYS_CHROOT,
		unix.SYS_MOUNT,
		unix.SYS_UMOUNT2,
		unix.SYS_PIVOT_ROOT,
		unix.SYS_MKNODAT,
		unix.SYS_EXECVE,
		unix.SYS_EXECVEAT,
		unix.SYS_PTRACE,
		unix.SYS_PROCESS_VM_READV,
		unix.SYS_PROCESS_VM_WRITEV,
		unix.SYS_IO_URING_SETUP,
		unix.SYS_BPF,
		unix.SYS_USERFAULTFD,
		unix.SYS_KEYCTL,
		unix.SYS_ADD_KEY,
		unix.SYS_REQUEST_KEY,
		unix.SYS_MEMFD_CREATE,
	}
}

// buildSeccompFilter constructs a classic BPF filter that verifies the syscall
// architecture, denies all blocked network/filesystem/exec/escape syscalls with
// EPERM, and allows all other syscalls (so Go runtime & inherited IPC pipes work).
func buildSeccompFilter() ([]unix.SockFilter, error) {
	if !seccompArchSupported() {
		return nil, fmt.Errorf("%w: seccomp not supported on linux/%s", ErrSandboxUnavailable, runtime.GOARCH)
	}

	auditArch := expectedAuditArch()
	blocked := append(commonBlockedSyscalls(), archBlockedSyscalls()...)
	if len(blocked) > 254 {
		return nil, errors.New("seccomp filter exceeds single-byte BPF jump table limit")
	}

	// Layout:
	// [0] LD arch
	// [1] JEQ auditArch -> jt=1 (skip kill), jf=0
	// [2] RET SECCOMP_RET_KILL_PROCESS
	// [3] LD nr
	// [4 .. 4+N-1] JEQ blocked[i] -> jt=(N-i) (jump to RET EPERM), jf=0
	// [4+N] RET SECCOMP_RET_ALLOW
	// [4+N+1] RET SECCOMP_RET_ERRNO | EPERM
	filter := make([]unix.SockFilter, 0, len(blocked)+6)
	filter = append(filter,
		unix.SockFilter{Code: unix.BPF_LD | unix.BPF_W | unix.BPF_ABS, K: seccompDataOffsetArch},
		unix.SockFilter{Code: unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K, Jt: 1, Jf: 0, K: auditArch},
		unix.SockFilter{Code: unix.BPF_RET | unix.BPF_K, K: unix.SECCOMP_RET_KILL_PROCESS},
		unix.SockFilter{Code: unix.BPF_LD | unix.BPF_W | unix.BPF_ABS, K: seccompDataOffsetNr},
	)

	n := len(blocked)
	for i, sysno := range blocked {
		filter = append(filter, unix.SockFilter{
			Code: unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K,
			Jt:   uint8(n - i),
			Jf:   0,
			K:    sysno,
		})
	}

	filter = append(filter,
		unix.SockFilter{Code: unix.BPF_RET | unix.BPF_K, K: unix.SECCOMP_RET_ALLOW},
		unix.SockFilter{Code: unix.BPF_RET | unix.BPF_K, K: unix.SECCOMP_RET_ERRNO | uint32(unix.EPERM)},
	)
	return filter, nil
}

// installSeccompFilter installs the seccomp-BPF filter across all OS threads of
// the current process using SECCOMP_FILTER_FLAG_TSYNC.
// PR_SET_NO_NEW_PRIVS must already be enabled before calling this function.
func installSeccompFilter() error {
	filter, err := buildSeccompFilter()
	if err != nil {
		return err
	}

	prog := unix.SockFprog{
		Len:    uint16(len(filter)),
		Filter: &filter[0],
	}

	r1, _, errno := unix.Syscall(
		unix.SYS_SECCOMP,
		unix.SECCOMP_SET_MODE_FILTER,
		unix.SECCOMP_FILTER_FLAG_TSYNC,
		uintptr(unsafe.Pointer(&prog)),
	)
	runtime.KeepAlive(filter)
	runtime.KeepAlive(&prog)

	if errno != 0 {
		return fmt.Errorf("seccomp(SECCOMP_SET_MODE_FILTER, TSYNC): %w", errno)
	}
	if r1 != 0 {
		return fmt.Errorf("seccomp(SECCOMP_SET_MODE_FILTER, TSYNC): failed to sync thread %d", r1)
	}
	return nil
}
