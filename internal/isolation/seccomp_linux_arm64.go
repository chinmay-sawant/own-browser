//go:build linux && arm64

package isolation

import "golang.org/x/sys/unix"

func seccompArchSupported() bool {
	return true
}

func expectedAuditArch() uint32 {
	return unix.AUDIT_ARCH_AARCH64
}

// archBlockedSyscalls returns arm64-specific blocked syscalls.
// Legacy non-*at filesystem syscalls do not exist on Linux arm64.
func archBlockedSyscalls() []uint32 {
	return nil
}
