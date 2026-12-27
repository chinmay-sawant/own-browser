//go:build linux

package isolation

import (
	"os"
	"strconv"

	"golang.org/x/sys/unix"
)

func forbiddenFileEnv(f *os.File) []string {
	var st unix.Stat_t
	if err := unix.Fstat(int(f.Fd()), &st); err != nil {
		return nil
	}
	return []string{
		"OWN_BROWSER_FORBIDDEN_DEV=" + strconv.FormatUint(uint64(st.Dev), 10),
		"OWN_BROWSER_FORBIDDEN_INO=" + strconv.FormatUint(st.Ino, 10),
	}
}

// checkExtraFDs probes file descriptors 3..64 using fcntl(F_GETFD) so it works
// even after seccomp blocks /proc filesystem access, and checks whether the
// parent's disposable file (identified by device + inode) was inherited.
func checkExtraFDs() (openCount int, inheritedForbidden bool) {
	dev, devErr := strconv.ParseUint(os.Getenv("OWN_BROWSER_FORBIDDEN_DEV"), 10, 64)
	ino, inoErr := strconv.ParseUint(os.Getenv("OWN_BROWSER_FORBIDDEN_INO"), 10, 64)
	hasForbidden := devErr == nil && inoErr == nil

	for fd := 3; fd <= 64; fd++ {
		if _, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0); err == nil {
			openCount++
			if hasForbidden {
				var st unix.Stat_t
				if err := unix.Fstat(fd, &st); err == nil && uint64(st.Dev) == dev && st.Ino == ino {
					inheritedForbidden = true
				}
			}
		}
	}
	return openCount, inheritedForbidden
}
