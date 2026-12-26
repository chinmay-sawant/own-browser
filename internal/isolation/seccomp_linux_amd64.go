//go:build linux && amd64

package isolation

import "golang.org/x/sys/unix"

func seccompArchSupported() bool {
	return true
}

func expectedAuditArch() uint32 {
	return unix.AUDIT_ARCH_X86_64
}

// archBlockedSyscalls returns legacy x86_64 filesystem syscalls that do not exist on arm64.
func archBlockedSyscalls() []uint32 {
	return []uint32{
		unix.SYS_OPEN,
		unix.SYS_CREAT,
		unix.SYS_STAT,
		unix.SYS_LSTAT,
		unix.SYS_ACCESS,
		unix.SYS_READLINK,
		unix.SYS_UNLINK,
		unix.SYS_RENAME,
		unix.SYS_MKDIR,
		unix.SYS_RMDIR,
		unix.SYS_CHMOD,
		unix.SYS_CHOWN,
		unix.SYS_LCHOWN,
		unix.SYS_LINK,
		unix.SYS_SYMLINK,
		unix.SYS_MKNOD,
	}
}
