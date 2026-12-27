package isolation

import (
	"errors"
	"fmt"
	"runtime"
	"sync"
	"time"
)

var (
	ErrSandboxUnavailable = errors.New("isolation: OS sandbox unavailable; failing closed in restricted mode")
	ErrRemoteJSDisabled   = errors.New("isolation: remote script execution disabled in restricted mode")
)

// ExecutionMode indicates whether remote script execution is permitted.
type ExecutionMode string

const (
	// ModeRestricted keeps arbitrary remote scripts disabled (fail-closed default).
	ModeRestricted ExecutionMode = "restricted"
	// ModeIsolated allows remote scripts only inside a verified restricted child process.
	ModeIsolated ExecutionMode = "isolated"
)

// SandboxConfig defines OS-level resource limits and isolation settings for a renderer child.
type SandboxConfig struct {
	// CPUSeconds sets RLIMIT_CPU (soft limit; hard limit is soft+1). 0 leaves unchanged.
	CPUSeconds uint64
	// MemoryBytes sets a memory ceiling (RLIMIT_AS / Go memory limit). 0 leaves unchanged.
	MemoryBytes uint64
	// MaxOpenFiles sets RLIMIT_NOFILE. 0 leaves unchanged.
	MaxOpenFiles uint64
	// WatchdogTimeout is the parent-enforced wall-clock budget for a child operation/lifetime.
	WatchdogTimeout time.Duration
	// WorkDir is the disposable working directory for the child process.
	WorkDir string
	// ExtraEnv contains explicit, non-secret environment variables for the child.
	// Parent environment variables are NEVER inherited.
	ExtraEnv []string
	// ForceUnavailable simulates an unsupported host or unavailable sandbox setup (P09.08, P09.21).
	ForceUnavailable bool
}

// SandboxCapabilities reports what the current host OS verified during ProbeSandbox.
type SandboxCapabilities struct {
	OS                string
	Arch              string
	Available         bool
	NoNewPrivs        bool
	RLimits           bool
	EnvStripped       bool
	FDHygiene         bool
	NetworkNamespace  bool
	Seccomp           bool
	Landlock          bool
	AppContainer      bool
	JobObject         bool
	FilesystemBlocked bool
	NetworkBlocked    bool
	UnavailableReason string
}

// ModeController enforces fail-closed execution mode transitions during startup,
// configuration changes, and reloads (P09.08, P09.21).
type ModeController struct {
	mu   sync.RWMutex
	mode ExecutionMode
}

// NewModeController returns a ModeController starting in ModeRestricted.
func NewModeController() *ModeController {
	return &ModeController{mode: ModeRestricted}
}

// Mode returns the current ExecutionMode.
func (mc *ModeController) Mode() ExecutionMode {
	mc.mu.RLock()
	defer mc.mu.RUnlock()
	return mc.mode
}

// Resolve evaluates sandbox availability on startup, config change, or reload.
// If sandbox setup is unavailable, it ALWAYS remains in ModeRestricted and returns
// ErrSandboxUnavailable so the shell never silently falls back to in-process remote JS.
func (mc *ModeController) Resolve(cfg SandboxConfig, remoteScriptsRequested bool) (ExecutionMode, error) {
	mc.mu.Lock()
	defer mc.mu.Unlock()

	if !remoteScriptsRequested {
		mc.mode = ModeRestricted
		return mc.mode, nil
	}
	caps, err := ProbeSandbox(cfg)
	if err != nil || !caps.Available {
		mc.mode = ModeRestricted
		if err != nil {
			return mc.mode, fmt.Errorf("%w: %v", ErrSandboxUnavailable, err)
		}
		return mc.mode, fmt.Errorf("%w: %s/%s: %s", ErrSandboxUnavailable, runtime.GOOS, runtime.GOARCH, caps.UnavailableReason)
	}
	mc.mode = ModeIsolated
	return mc.mode, nil
}
