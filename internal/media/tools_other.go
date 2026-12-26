//go:build !windows

package media

import (
	"context"
	"os/exec"
)

func findMediaTool(name string) (string, error) { return exec.LookPath(name) }
func mediaCommand(ctx context.Context, path string, args ...string) *exec.Cmd {
	return exec.CommandContext(ctx, path, args...)
}
