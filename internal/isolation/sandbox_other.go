//go:build !linux && !windows

package isolation

import (
	"context"
	"os/exec"
	"runtime"
)

// ProbeSandbox fails closed on unsupported operating systems (P09.08, P09.G).
func ProbeSandbox(cfg SandboxConfig) (SandboxCapabilities, error) {
	return SandboxCapabilities{
		OS:                runtime.GOOS,
		Arch:              runtime.GOARCH,
		Available:         false,
		UnavailableReason: "OS sandbox not implemented for " + runtime.GOOS,
	}, ErrSandboxUnavailable
}

func configureChildCmd(cmd *exec.Cmd, cfg SandboxConfig) {
	cmd.Env = append([]string{"OWN_BROWSER_CHILD=1"}, cfg.ExtraEnv...)
	cmd.ExtraFiles = nil
	if cfg.WorkDir != "" {
		cmd.Dir = cfg.WorkDir
	}
}

func startChildProcess(ctx context.Context, cmd *exec.Cmd, cfg SandboxConfig) (childProcess, error) {
	return nil, ErrSandboxUnavailable
}

func killChildProcessGroup(pid int) {}

// ApplyChildLimits fails closed on unsupported operating systems.
func ApplyChildLimits() error {
	return ErrSandboxUnavailable
}

// ReadNoNewPrivsStatus is unsupported on non-Linux hosts.
func ReadNoNewPrivsStatus() (bool, error) {
	return false, ErrSandboxUnavailable
}
