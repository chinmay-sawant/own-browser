//go:build linux && !amd64 && !arm64

package isolation

func seccompArchSupported() bool {
	return false
}

func expectedAuditArch() uint32 {
	return 0
}

func archBlockedSyscalls() []uint32 {
	return nil
}
