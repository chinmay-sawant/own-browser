//go:build !windows

package shell

import (
	"os"
	"path/filepath"
)

// defaultDownloadDir is empty when there is no home directory to save into.
func defaultDownloadDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, "Downloads")
}
