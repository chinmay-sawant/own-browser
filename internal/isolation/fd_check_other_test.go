//go:build !linux

package isolation

import "os"

func forbiddenFileEnv(f *os.File) []string {
	return nil
}

func checkExtraFDs() (openCount int, inheritedForbidden bool) {
	return 0, false
}
