//go:build linux

package isolation

import (
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"syscall"
)

const prSetNoNewPrivs = 38

// ProbeSandbox checks whether Linux process isolation primitives are available.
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
	caps.Available = true
	return caps, nil
}

// configureChildCmd configures OS-level isolation attributes on cmd before Start().
func configureChildCmd(cmd *exec.Cmd, cfg SandboxConfig) {
	// Strip environment completely so no parent credentials leak (P09.05).
	env := []string{
		"OWN_BROWSER_CHILD=1",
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
	if _, _, errno := syscall.Syscall6(syscall.SYS_PRCTL, prSetNoNewPrivs, 1, 0, 0, 0, 0); errno != 0 {
		return fmt.Errorf("prctl(PR_SET_NO_NEW_PRIVS): %w", errno)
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
	// Apply Go's soft memory limit unconditionally, and apply RLIMIT_AS when
	// current virtual address space permits (TSan under -race reserves >100TiB virtual space).
	if memStr := os.Getenv("OWN_BROWSER_MEM_LIMIT"); memStr != "" {
		if mem, err := strconv.ParseUint(memStr, 10, 64); err == nil && mem > 0 {
			debug.SetMemoryLimit(int64(mem))
			if !isLargeVirtualReservation() {
				_ = syscall.Setrlimit(syscall.RLIMIT_AS, &syscall.Rlimit{Cur: mem, Max: mem})
			}
		}
	}

	return nil
}

// isLargeVirtualReservation checks /proc/self/status VmSize to detect TSan (-race)
// shadow memory mappings (>1 TiB virtual reservation) where lowering RLIMIT_AS
// below existing shadow mappings would abort the Go runtime itself.
func isLargeVirtualReservation() bool {
	data, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "VmSize:") {
			fields := strings.Fields(line)
			if len(fields) >= 2 {
				kb, err := strconv.ParseUint(fields[1], 10, 64)
				// > 1 TiB in KiB
				if err == nil && kb > (1<<30) {
					return true
				}
			}
		}
	}
	return false
}

// ReadNoNewPrivsStatus returns the current process's NoNewPrivs flag from /proc/self/status.
func ReadNoNewPrivsStatus() (bool, error) {
	data, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return false, err
	}
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "NoNewPrivs:") {
			fields := strings.Fields(line)
			return len(fields) >= 2 && fields[1] == "1", nil
		}
	}
	return false, nil
}
