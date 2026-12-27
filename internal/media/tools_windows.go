package media

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
)

// A portable Windows build can ship the decoder in its own bin directory.
func findMediaTool(name string) (string, error) {
	if exe, err := os.Executable(); err == nil {
		if path, err := exec.LookPath(filepath.Join(filepath.Dir(exe), "bin", name+".exe")); err == nil {
			return path, nil
		}
	}
	return exec.LookPath(name)
}

func mediaCommand(ctx context.Context, path string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	return cmd
}
