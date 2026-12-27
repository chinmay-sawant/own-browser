//go:build linux

package isolation

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

// linuxChildProcess wraps an os/exec.Cmd started in its own process group.
type linuxChildProcess struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout io.ReadCloser
}

func (p *linuxChildProcess) PID() int {
	if p.cmd == nil || p.cmd.Process == nil {
		return 0
	}
	return p.cmd.Process.Pid
}

func (p *linuxChildProcess) Stdin() io.WriteCloser {
	return p.stdin
}

func (p *linuxChildProcess) Stdout() io.ReadCloser {
	return p.stdout
}

func (p *linuxChildProcess) Wait() error {
	return p.cmd.Wait()
}

func (p *linuxChildProcess) Kill() error {
	killChildProcessGroup(p.PID())
	return nil
}

// ProbeSandbox checks whether Linux process isolation primitives (RLIMITs,
// PR_SET_NO_NEW_PRIVS, seccomp-BPF, and optional Landlock) are available.
func ProbeSandbox(cfg SandboxConfig) (SandboxCapabilities, error) {
	caps := SandboxCapabilities{
		OS:          runtime.GOOS,
		Arch:        runtime.GOARCH,
		EnvStripped: true,
		FDHygiene:   true,
	}
	if cfg.ForceUnavailable {
		caps.Available = false
		caps.UnavailableReason = "sandbox explicitly unavailable (simulated host)"
		return caps, ErrSandboxUnavailable
	}

	var cur syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_CPU, &cur); err != nil {
		caps.Available = false
		caps.UnavailableReason = fmt.Sprintf("getrlimit unavailable: %v", err)
		return caps, fmt.Errorf("%w: %v", ErrSandboxUnavailable, err)
	}
	caps.RLimits = true
	caps.NoNewPrivs = true

	seccompOK, err := probeSeccompSupport()
	if err != nil || !seccompOK {
		caps.Available = false
		caps.UnavailableReason = fmt.Sprintf("seccomp unavailable: %v", err)
		return caps, fmt.Errorf("%w: %v", ErrSandboxUnavailable, err)
	}

	_, landlockOK := probeLandlockSupport()

	caps.Seccomp = true
	caps.Landlock = landlockOK
	caps.FilesystemBlocked = true
	caps.NetworkBlocked = true
	caps.Available = true
	return caps, nil
}

// startChildProcess configures OS-level isolation attributes, wires stdin/stdout
// pipes, and starts cmd as a sandboxed Linux child process.
func startChildProcess(ctx context.Context, cmd *exec.Cmd, cfg SandboxConfig) (childProcess, error) {
	_ = ctx
	configureChildCmd(cmd, cfg)

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("stdin pipe: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, fmt.Errorf("stdout pipe: %w", err)
	}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return nil, err
	}
	return &linuxChildProcess{
		cmd:    cmd,
		stdin:  stdin,
		stdout: stdout,
	}, nil
}

// configureChildCmd configures OS-level isolation attributes on cmd before Start().
func configureChildCmd(cmd *exec.Cmd, cfg SandboxConfig) {
	// Strip environment completely so no parent credentials leak (P09.05).
	env := []string{
		"OWN_BROWSER_CHILD=1",
		"GOMAXPROCS=2",
		fmt.Sprintf("OWN_BROWSER_CPU_LIMIT=%d", cfg.CPUSeconds),
		fmt.Sprintf("OWN_BROWSER_MEM_LIMIT=%d", cfg.MemoryBytes),
		fmt.Sprintf("OWN_BROWSER_NOFILE_LIMIT=%d", cfg.MaxOpenFiles),
	}
	env = append(env, cfg.ExtraEnv...)
	cmd.Env = env

	// Never inherit arbitrary file descriptors (P09.05).
	cmd.ExtraFiles = nil
	if cfg.WorkDir != "" {
		cmd.Dir = cfg.WorkDir
	}

	// Put child in its own process group so watchdog termination kills the whole tree.
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setpgid: true,
	}
}

// killChildProcessGroup terminates the child and any descendants.
func killChildProcessGroup(pid int) {
	if pid <= 0 {
		return
	}
	_ = syscall.Kill(-pid, syscall.SIGKILL)
	_ = syscall.Kill(pid, syscall.SIGKILL)
}

// ApplyChildLimits applies OS-level restrictions inside the child process
// immediately at startup before touching untrusted content (P09.05, P09.06).
func ApplyChildLimits() error {
	// 1. Prevent privilege escalation via setuid/file capabilities.
	// Required before installing Landlock or seccomp-BPF as an unprivileged process.
	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		return fmt.Errorf("prctl(PR_SET_NO_NEW_PRIVS): %w", err)
	}

	// 2. Disable core dumps so child memory cannot spill to disk.
	_ = syscall.Setrlimit(syscall.RLIMIT_CORE, &syscall.Rlimit{Cur: 0, Max: 0})

	// 3. Enforce CPU limit (RLIMIT_CPU) if requested.
	if cpuStr := os.Getenv("OWN_BROWSER_CPU_LIMIT"); cpuStr != "" {
		if secs, err := strconv.ParseUint(cpuStr, 10, 64); err == nil && secs > 0 {
			hard := secs + 1
			if err := syscall.Setrlimit(syscall.RLIMIT_CPU, &syscall.Rlimit{Cur: secs, Max: hard}); err != nil {
				return fmt.Errorf("setrlimit(RLIMIT_CPU=%d): %w", secs, err)
			}
		}
	}

	// 4. Enforce open file descriptor limit (RLIMIT_NOFILE) if requested.
	if nofileStr := os.Getenv("OWN_BROWSER_NOFILE_LIMIT"); nofileStr != "" {
		if nf, err := strconv.ParseUint(nofileStr, 10, 64); err == nil && nf > 0 {
			var cur syscall.Rlimit
			if err := syscall.Getrlimit(syscall.RLIMIT_NOFILE, &cur); err == nil {
				if nf > cur.Max {
					nf = cur.Max
				}
				if err := syscall.Setrlimit(syscall.RLIMIT_NOFILE, &syscall.Rlimit{Cur: nf, Max: nf}); err != nil {
					return fmt.Errorf("setrlimit(RLIMIT_NOFILE=%d): %w", nf, err)
				}
			}
		}
	}

	// 5. Enforce memory limit if requested.
	// Read /proc/self/status BEFORE installing Landlock/seccomp so TSan (-race)
	// shadow memory reservations (>1 TiB) can be detected cleanly.
	if memStr := os.Getenv("OWN_BROWSER_MEM_LIMIT"); memStr != "" {
		if mem, err := strconv.ParseUint(memStr, 10, 64); err == nil && mem > 0 {
			debug.SetMemoryLimit(int64(mem))
			// The budget is what the child may add to what it already maps.
			// The runtime and linked libraries reserve more than the budget
			// at startup, so a lower cap makes the next allocation fatal.
			if mapped := mappedBytes(); mapped > 0 && mapped < 1<<40 {
				limit := mapped + mem
				_ = syscall.Setrlimit(syscall.RLIMIT_AS, &syscall.Rlimit{Cur: limit, Max: limit})
			}
		}
	}

	// 6. Install Landlock LSM deny-all ruleset as best-effort defense-in-depth.
	_ = applyLandlockBestEffort()

	// 7. Install mandatory seccomp-BPF filter across all OS threads (TSYNC).
	// Fail closed if seccomp cannot be installed.
	if err := installSeccompFilter(); err != nil {
		return fmt.Errorf("install seccomp filter: %w", err)
	}

	return nil
}

// mappedBytes reads the current virtual size from /proc/self/status, or 0.
// TSan (-race) builds map more than 1 TiB, where no cap is set.
func mappedBytes() uint64 {
	data, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "VmSize:") {
			fields := strings.Fields(line)
			if len(fields) >= 2 {
				if kb, err := strconv.ParseUint(fields[1], 10, 64); err == nil {
					return kb << 10
				}
			}
		}
	}
	return 0
}

// ReadNoNewPrivsStatus returns the current process's NoNewPrivs flag via prctl
// (works even after seccomp blocks /proc filesystem reads).
func ReadNoNewPrivsStatus() (bool, error) {
	val, err := unix.PrctlRetInt(unix.PR_GET_NO_NEW_PRIVS, 0, 0, 0, 0)
	if err != nil {
		return false, err
	}
	return val == 1, nil
}
