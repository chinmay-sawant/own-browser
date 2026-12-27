//go:build windows

package isolation

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"runtime/debug"
	"strconv"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	appContainerProfileName        = "own-browser.renderer.sandbox"
	appContainerProfileDisplayName = "own-browser renderer sandbox"
	appContainerProfileDescription = "Zero-capability AppContainer sandbox for own-browser renderer processes"

	// HRESULT_FROM_WIN32(ERROR_ALREADY_EXISTS)
	hresultAlreadyExists uint32 = 0x800700B7

	// TokenIsAppContainer (TOKEN_INFORMATION_CLASS = 29)
	tokenIsAppContainer uint32 = 29

	// PROC_THREAD_ATTRIBUTE_SECURITY_CAPABILITIES
	procThreadAttributeSecurityCapabilities uintptr = 0x00020009

	// PROCESS_CREATION_MITIGATION_POLICY_CHILD_PROCESS_CREATION_RESTRICTED
	processCreationMitigationPolicyChildProcessCreationRestricted uint64 = 1 << 32
)

var (
	modUserenv  = windows.NewLazySystemDLL("userenv.dll")
	modKernel32 = windows.NewLazySystemDLL("kernel32.dll")

	procCreateAppContainerProfile                 = modUserenv.NewProc("CreateAppContainerProfile")
	procDeriveAppContainerSidFromAppContainerName = modUserenv.NewProc("DeriveAppContainerSidFromAppContainerName")
	procCreateJobObjectW                          = modKernel32.NewProc("CreateJobObjectW")
	procInitializeProcThreadAttributeList         = modKernel32.NewProc("InitializeProcThreadAttributeList")
)

// securityCapabilities mirrors the Win32 SECURITY_CAPABILITIES structure.
type securityCapabilities struct {
	AppContainerSid *windows.SID
	Capabilities    *windows.SIDAndAttributes
	CapabilityCount uint32
	Reserved        uint32
}

// ProbeSandbox checks whether Windows AppContainer and Job Object isolation primitives are available.
func ProbeSandbox(cfg SandboxConfig) (SandboxCapabilities, error) {
	caps := SandboxCapabilities{
		OS:   runtime.GOOS,
		Arch: runtime.GOARCH,
	}
	if cfg.ForceUnavailable {
		caps.Available = false
		caps.UnavailableReason = "sandbox explicitly unavailable (simulated host)"
		return caps, ErrSandboxUnavailable
	}

	checks := []struct {
		name string
		proc *windows.LazyProc
	}{
		{"userenv.dll!CreateAppContainerProfile", procCreateAppContainerProfile},
		{"userenv.dll!DeriveAppContainerSidFromAppContainerName", procDeriveAppContainerSidFromAppContainerName},
		{"kernel32.dll!CreateJobObjectW", procCreateJobObjectW},
		{"kernel32.dll!InitializeProcThreadAttributeList", procInitializeProcThreadAttributeList},
	}
	for _, chk := range checks {
		if err := chk.proc.Find(); err != nil {
			caps.Available = false
			caps.UnavailableReason = fmt.Sprintf("%s unavailable: %v", chk.name, err)
			return caps, fmt.Errorf("%w: %s: %v", ErrSandboxUnavailable, chk.name, err)
		}
	}

	caps.Available = true
	caps.RLimits = true
	caps.EnvStripped = true
	caps.FDHygiene = true
	caps.AppContainer = true
	caps.JobObject = true
	caps.FilesystemBlocked = true
	caps.NetworkBlocked = true
	return caps, nil
}

// acquireAppContainerSID creates or derives the zero-capability AppContainer SID.
// The caller must free the returned SID with windows.FreeSid.
func acquireAppContainerSID() (*windows.SID, error) {
	namePtr, err := windows.UTF16PtrFromString(appContainerProfileName)
	if err != nil {
		return nil, fmt.Errorf("encode AppContainer profile name: %w", err)
	}
	displayPtr, err := windows.UTF16PtrFromString(appContainerProfileDisplayName)
	if err != nil {
		return nil, fmt.Errorf("encode AppContainer display name: %w", err)
	}
	descPtr, err := windows.UTF16PtrFromString(appContainerProfileDescription)
	if err != nil {
		return nil, fmt.Errorf("encode AppContainer description: %w", err)
	}

	var sid *windows.SID
	r1, _, _ := procCreateAppContainerProfile.Call(
		uintptr(unsafe.Pointer(namePtr)),
		uintptr(unsafe.Pointer(displayPtr)),
		uintptr(unsafe.Pointer(descPtr)),
		0,
		0,
		uintptr(unsafe.Pointer(&sid)),
	)
	hr := uint32(r1)
	if hr == hresultAlreadyExists {
		r1, _, _ = procDeriveAppContainerSidFromAppContainerName.Call(
			uintptr(unsafe.Pointer(namePtr)),
			uintptr(unsafe.Pointer(&sid)),
		)
		hr = uint32(r1)
		if hr != 0 {
			return nil, fmt.Errorf("DeriveAppContainerSidFromAppContainerName failed: HRESULT 0x%08x", hr)
		}
	} else if hr != 0 {
		return nil, fmt.Errorf("CreateAppContainerProfile failed: HRESULT 0x%08x", hr)
	}
	if sid == nil {
		return nil, errors.New("AppContainer SID is nil")
	}
	return sid, nil
}

// buildChildEnv builds a minimal environment for the sandboxed Windows child.
// Parent secrets and PATH are never inherited; only SYSTEMROOT and LOCALAPPDATA (needed
// by the Windows loader and AppContainer initialization), explicit sandbox limits, and cfg.ExtraEnv are passed.
func buildChildEnv(cfg SandboxConfig) []string {
	env := []string{
		"OWN_BROWSER_CHILD=1",
		fmt.Sprintf("OWN_BROWSER_CPU_LIMIT=%d", cfg.CPUSeconds),
		fmt.Sprintf("OWN_BROWSER_MEM_LIMIT=%d", cfg.MemoryBytes),
		fmt.Sprintf("OWN_BROWSER_NOFILE_LIMIT=%d", cfg.MaxOpenFiles),
	}
	for _, key := range []string{"SYSTEMROOT", "LOCALAPPDATA"} {
		if value := os.Getenv(key); value != "" {
			env = append(env, key+"="+value)
		}
	}
	env = append(env, cfg.ExtraEnv...)
	return env
}

// encodeEnvBlockUTF16 encodes an environment slice into a Windows
// CREATE_UNICODE_ENVIRONMENT double-NUL-terminated UTF-16 block.
func encodeEnvBlockUTF16(env []string) ([]uint16, error) {
	if len(env) == 0 {
		return []uint16{0, 0}, nil
	}
	var block []uint16
	for _, entry := range env {
		u16, err := windows.UTF16FromString(entry)
		if err != nil {
			return nil, fmt.Errorf("encode env entry %q: %w", entry, err)
		}
		block = append(block, u16...)
	}
	block = append(block, 0)
	return block, nil
}

// createConfiguredJobObject creates a Windows Job Object enforcing process count,
// memory, CPU time, kill-on-close, and UI restrictions.
func createConfiguredJobObject(cfg SandboxConfig) (windows.Handle, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0, fmt.Errorf("CreateJobObject: %w", err)
	}

	var extLimit windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	extLimit.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE | windows.JOB_OBJECT_LIMIT_ACTIVE_PROCESS
	extLimit.BasicLimitInformation.ActiveProcessLimit = 1
	if cfg.MemoryBytes > 0 {
		extLimit.BasicLimitInformation.LimitFlags |= windows.JOB_OBJECT_LIMIT_PROCESS_MEMORY | windows.JOB_OBJECT_LIMIT_JOB_MEMORY
		extLimit.ProcessMemoryLimit = uintptr(cfg.MemoryBytes)
		extLimit.JobMemoryLimit = uintptr(cfg.MemoryBytes)
	}
	if cfg.CPUSeconds > 0 {
		extLimit.BasicLimitInformation.LimitFlags |= windows.JOB_OBJECT_LIMIT_PROCESS_TIME
		// PerProcessUserTimeLimit is measured in 100-nanosecond ticks.
		extLimit.BasicLimitInformation.PerProcessUserTimeLimit = int64(cfg.CPUSeconds) * 10_000_000
	}

	if _, err := windows.SetInformationJobObject(
		job,
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&extLimit)),
		uint32(unsafe.Sizeof(extLimit)),
	); err != nil {
		_ = windows.CloseHandle(job)
		return 0, fmt.Errorf("SetInformationJobObject(ExtendedLimit): %w", err)
	}

	uiLimit := windows.JOBOBJECT_BASIC_UI_RESTRICTIONS{
		UIRestrictionsClass: windows.JOB_OBJECT_UILIMIT_DESKTOP |
			windows.JOB_OBJECT_UILIMIT_DISPLAYSETTINGS |
			windows.JOB_OBJECT_UILIMIT_EXITWINDOWS |
			windows.JOB_OBJECT_UILIMIT_GLOBALATOMS |
			windows.JOB_OBJECT_UILIMIT_HANDLES |
			windows.JOB_OBJECT_UILIMIT_READCLIPBOARD |
			windows.JOB_OBJECT_UILIMIT_SYSTEMPARAMETERS |
			windows.JOB_OBJECT_UILIMIT_WRITECLIPBOARD,
	}
	if _, err := windows.SetInformationJobObject(
		job,
		windows.JobObjectBasicUIRestrictions,
		uintptr(unsafe.Pointer(&uiLimit)),
		uint32(unsafe.Sizeof(uiLimit)),
	); err != nil {
		_ = windows.CloseHandle(job)
		return 0, fmt.Errorf("SetInformationJobObject(BasicUIRestrictions): %w", err)
	}

	return job, nil
}

// startChildProcess launches cmd inside a zero-capability AppContainer with an
// explicit handle list, child-process mitigation policy, and Job Object limits.
func startChildProcess(ctx context.Context, cmd *exec.Cmd, cfg SandboxConfig) (childProcess, error) {
	if cmd == nil {
		return nil, errors.New("isolation: nil exec.Cmd")
	}

	sid, err := acquireAppContainerSID()
	if err != nil {
		return nil, fmt.Errorf("isolation: AppContainer SID: %w", err)
	}
	defer func() {
		_ = windows.FreeSid(sid)
	}()

	var childStdinRead, parentStdinWrite windows.Handle
	if err := windows.CreatePipe(&childStdinRead, &parentStdinWrite, nil, 0); err != nil {
		return nil, fmt.Errorf("isolation: create stdin pipe: %w", err)
	}
	var parentStdoutRead, childStdoutWrite windows.Handle
	if err := windows.CreatePipe(&parentStdoutRead, &childStdoutWrite, nil, 0); err != nil {
		_ = windows.CloseHandle(childStdinRead)
		_ = windows.CloseHandle(parentStdinWrite)
		return nil, fmt.Errorf("isolation: create stdout pipe: %w", err)
	}

	cleanupPipes := func() {
		if childStdinRead != 0 {
			_ = windows.CloseHandle(childStdinRead)
			childStdinRead = 0
		}
		if parentStdinWrite != 0 {
			_ = windows.CloseHandle(parentStdinWrite)
			parentStdinWrite = 0
		}
		if parentStdoutRead != 0 {
			_ = windows.CloseHandle(parentStdoutRead)
			parentStdoutRead = 0
		}
		if childStdoutWrite != 0 {
			_ = windows.CloseHandle(childStdoutWrite)
			childStdoutWrite = 0
		}
	}

	// Only child-side pipe endpoints may be inherited.
	if err := windows.SetHandleInformation(childStdinRead, windows.HANDLE_FLAG_INHERIT, windows.HANDLE_FLAG_INHERIT); err != nil {
		cleanupPipes()
		return nil, fmt.Errorf("isolation: set inherit on child stdin: %w", err)
	}
	if err := windows.SetHandleInformation(childStdoutWrite, windows.HANDLE_FLAG_INHERIT, windows.HANDLE_FLAG_INHERIT); err != nil {
		cleanupPipes()
		return nil, fmt.Errorf("isolation: set inherit on child stdout: %w", err)
	}
	if err := windows.SetHandleInformation(parentStdinWrite, windows.HANDLE_FLAG_INHERIT, 0); err != nil {
		cleanupPipes()
		return nil, fmt.Errorf("isolation: clear inherit on parent stdin: %w", err)
	}
	if err := windows.SetHandleInformation(parentStdoutRead, windows.HANDLE_FLAG_INHERIT, 0); err != nil {
		cleanupPipes()
		return nil, fmt.Errorf("isolation: clear inherit on parent stdout: %w", err)
	}

	attrList, err := windows.NewProcThreadAttributeList(3)
	if err != nil {
		cleanupPipes()
		return nil, fmt.Errorf("isolation: InitializeProcThreadAttributeList: %w", err)
	}
	defer attrList.Delete()

	secCaps := securityCapabilities{
		AppContainerSid: sid,
		Capabilities:    nil,
		CapabilityCount: 0,
	}
	if err := attrList.Update(procThreadAttributeSecurityCapabilities, unsafe.Pointer(&secCaps), unsafe.Sizeof(secCaps)); err != nil {
		cleanupPipes()
		return nil, fmt.Errorf("isolation: set PROC_THREAD_ATTRIBUTE_SECURITY_CAPABILITIES: %w", err)
	}

	inheritHandles := [2]windows.Handle{childStdinRead, childStdoutWrite}
	if err := attrList.Update(windows.PROC_THREAD_ATTRIBUTE_HANDLE_LIST, unsafe.Pointer(&inheritHandles[0]), unsafe.Sizeof(inheritHandles)); err != nil {
		cleanupPipes()
		return nil, fmt.Errorf("isolation: set PROC_THREAD_ATTRIBUTE_HANDLE_LIST: %w", err)
	}

	mitigationPolicy := processCreationMitigationPolicyChildProcessCreationRestricted
	if err := attrList.Update(windows.PROC_THREAD_ATTRIBUTE_MITIGATION_POLICY, unsafe.Pointer(&mitigationPolicy), unsafe.Sizeof(mitigationPolicy)); err != nil {
		cleanupPipes()
		return nil, fmt.Errorf("isolation: set PROC_THREAD_ATTRIBUTE_MITIGATION_POLICY: %w", err)
	}

	envBlock, err := encodeEnvBlockUTF16(buildChildEnv(cfg))
	if err != nil {
		cleanupPipes()
		return nil, fmt.Errorf("isolation: build child env: %w", err)
	}

	appName := cmd.Path
	if appName == "" && len(cmd.Args) > 0 {
		appName = cmd.Args[0]
	}
	if appName == "" {
		cleanupPipes()
		return nil, errors.New("isolation: empty child executable path")
	}
	args := cmd.Args
	if len(args) == 0 {
		args = []string{appName}
	}

	appNamePtr, err := windows.UTF16PtrFromString(appName)
	if err != nil {
		cleanupPipes()
		return nil, fmt.Errorf("isolation: encode app path: %w", err)
	}
	cmdLinePtr, err := windows.UTF16PtrFromString(windows.ComposeCommandLine(args))
	if err != nil {
		cleanupPipes()
		return nil, fmt.Errorf("isolation: encode command line: %w", err)
	}

	var dirPtr *uint16
	workDir := cfg.WorkDir
	if workDir == "" {
		workDir = cmd.Dir
	}
	if workDir != "" {
		dirPtr, err = windows.UTF16PtrFromString(workDir)
		if err != nil {
			cleanupPipes()
			return nil, fmt.Errorf("isolation: encode work dir: %w", err)
		}
	}

	var si windows.StartupInfoEx
	si.Cb = uint32(unsafe.Sizeof(si))
	si.Flags = windows.STARTF_USESTDHANDLES
	si.StdInput = childStdinRead
	si.StdOutput = childStdoutWrite
	si.ProcThreadAttributeList = attrList.List()

	var pi windows.ProcessInformation
	creationFlags := uint32(windows.CREATE_SUSPENDED |
		windows.EXTENDED_STARTUPINFO_PRESENT |
		windows.CREATE_UNICODE_ENVIRONMENT |
		windows.CREATE_NO_WINDOW)

	err = windows.CreateProcess(
		appNamePtr,
		cmdLinePtr,
		nil,
		nil,
		true,
		creationFlags,
		&envBlock[0],
		dirPtr,
		&si.StartupInfo,
		&pi,
	)
	runtime.KeepAlive(secCaps)
	runtime.KeepAlive(inheritHandles)
	runtime.KeepAlive(mitigationPolicy)
	runtime.KeepAlive(attrList)
	runtime.KeepAlive(envBlock)
	runtime.KeepAlive(sid)
	if err != nil {
		cleanupPipes()
		return nil, fmt.Errorf("isolation: CreateProcessW(AppContainer): %w", err)
	}

	job, err := createConfiguredJobObject(cfg)
	if err != nil {
		_ = windows.TerminateProcess(pi.Process, 1)
		_ = windows.CloseHandle(pi.Thread)
		_ = windows.CloseHandle(pi.Process)
		cleanupPipes()
		return nil, fmt.Errorf("isolation: %w", err)
	}

	// Assign to Job Object BEFORE resuming the primary thread (fail closed).
	if err := windows.AssignProcessToJobObject(job, pi.Process); err != nil {
		_ = windows.TerminateProcess(pi.Process, 1)
		_ = windows.CloseHandle(job)
		_ = windows.CloseHandle(pi.Thread)
		_ = windows.CloseHandle(pi.Process)
		cleanupPipes()
		return nil, fmt.Errorf("isolation: AssignProcessToJobObject: %w", err)
	}

	// Close child-side pipe handles in the parent now that the child owns its copies.
	_ = windows.CloseHandle(childStdinRead)
	childStdinRead = 0
	_ = windows.CloseHandle(childStdoutWrite)
	childStdoutWrite = 0

	if _, err := windows.ResumeThread(pi.Thread); err != nil {
		_ = windows.TerminateJobObject(job, 1)
		_ = windows.TerminateProcess(pi.Process, 1)
		_ = windows.CloseHandle(job)
		_ = windows.CloseHandle(pi.Thread)
		_ = windows.CloseHandle(pi.Process)
		cleanupPipes()
		return nil, fmt.Errorf("isolation: ResumeThread: %w", err)
	}
	_ = windows.CloseHandle(pi.Thread)

	stdinFile := os.NewFile(uintptr(parentStdinWrite), "child-stdin")
	stdoutFile := os.NewFile(uintptr(parentStdoutRead), "child-stdout")

	proc := &windowsChildProcess{
		pid:    int(pi.ProcessId),
		proc:   pi.Process,
		job:    job,
		stdin:  stdinFile,
		stdout: stdoutFile,
		done:   make(chan struct{}),
	}

	if ctx != nil {
		go func() {
			select {
			case <-ctx.Done():
				_ = proc.Kill()
			case <-proc.done:
			}
		}()
	}

	return proc, nil
}

type windowsChildProcess struct {
	pid    int
	stdin  *os.File
	stdout *os.File

	mu        sync.Mutex
	proc      windows.Handle
	job       windows.Handle
	waiting   bool
	closeOnce sync.Once
	done      chan struct{}
}

func (p *windowsChildProcess) PID() int {
	return p.pid
}

func (p *windowsChildProcess) Stdin() io.WriteCloser {
	return p.stdin
}

func (p *windowsChildProcess) Stdout() io.ReadCloser {
	return p.stdout
}

func (p *windowsChildProcess) closeHandles() {
	p.closeOnce.Do(func() {
		p.mu.Lock()
		job := p.job
		proc := p.proc
		p.job = 0
		p.proc = 0
		p.mu.Unlock()

		if job != 0 {
			_ = windows.CloseHandle(job)
		}
		if proc != 0 {
			_ = windows.CloseHandle(proc)
		}
		close(p.done)
	})
}

func (p *windowsChildProcess) Wait() error {
	p.mu.Lock()
	h := p.proc
	if h == 0 {
		p.mu.Unlock()
		return errors.New("isolation: process handle already closed")
	}
	p.waiting = true
	p.mu.Unlock()

	event, waitErr := windows.WaitForSingleObject(h, windows.INFINITE)
	var exitCode uint32
	var codeErr error
	if waitErr == nil && event == windows.WAIT_OBJECT_0 {
		codeErr = windows.GetExitCodeProcess(h, &exitCode)
	}

	p.mu.Lock()
	p.waiting = false
	p.mu.Unlock()

	p.closeHandles()

	if waitErr != nil {
		return fmt.Errorf("WaitForSingleObject: %w", waitErr)
	}
	if event != windows.WAIT_OBJECT_0 {
		return fmt.Errorf("WaitForSingleObject returned unexpected status %d", event)
	}
	if codeErr != nil {
		return fmt.Errorf("GetExitCodeProcess: %w", codeErr)
	}
	if exitCode != 0 {
		return fmt.Errorf("child process exited with code %d", exitCode)
	}
	return nil
}

func (p *windowsChildProcess) Kill() error {
	p.mu.Lock()
	job := p.job
	proc := p.proc
	if job != 0 {
		_ = windows.TerminateJobObject(job, 1)
	}
	if proc != 0 {
		_ = windows.TerminateProcess(proc, 1)
	}
	shouldClose := !p.waiting
	p.mu.Unlock()

	if shouldClose {
		p.closeHandles()
	}
	return nil
}

// isAppContainerProcess queries the current process token for TokenIsAppContainer.
func isAppContainerProcess() (bool, error) {
	var tok windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_QUERY, &tok); err != nil {
		return false, fmt.Errorf("OpenProcessToken: %w", err)
	}
	defer tok.Close()

	var isAC uint32
	var returnedLen uint32
	if err := windows.GetTokenInformation(
		tok,
		tokenIsAppContainer,
		(*byte)(unsafe.Pointer(&isAC)),
		uint32(unsafe.Sizeof(isAC)),
		&returnedLen,
	); err != nil {
		return false, fmt.Errorf("GetTokenInformation(TokenIsAppContainer): %w", err)
	}
	return isAC != 0, nil
}

// ApplyChildLimits verifies that the child process is executing inside a Windows
// AppContainer (failing closed otherwise) and applies Go's soft memory ceiling.
func ApplyChildLimits() error {
	inAppContainer, err := isAppContainerProcess()
	if err != nil {
		return fmt.Errorf("isolation: verify AppContainer token: %w", err)
	}
	if !inAppContainer {
		return errors.New("isolation: child process is not running inside an AppContainer; failing closed")
	}

	if memStr := os.Getenv("OWN_BROWSER_MEM_LIMIT"); memStr != "" {
		if mem, err := strconv.ParseUint(memStr, 10, 64); err == nil && mem > 0 {
			debug.SetMemoryLimit(int64(mem))
		}
	}
	return nil
}

// ReadNoNewPrivsStatus reports whether the current process is isolated in a Windows AppContainer.
func ReadNoNewPrivsStatus() (bool, error) {
	return isAppContainerProcess()
}
