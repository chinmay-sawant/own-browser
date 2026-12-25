package isolation

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os/exec"
	"sync"
	"time"

	"github.com/chinmay-sawant/own-browser/internal/broker"
	"github.com/chinmay-sawant/own-browser/internal/policy"
)

// TabState describes the supervisor's visible lifecycle state for a tab (P09.07).
type TabState string

const (
	TabStateIdle       TabState = "idle"
	TabStateRunning    TabState = "running"
	TabStateCrashed    TabState = "crashed"
	TabStateRestricted TabState = "restricted"
)

// CommandFactory constructs the exec.Cmd for a renderer child process.
type CommandFactory func(ctx context.Context, cfg SandboxConfig) (*exec.Cmd, error)

// ManagedTab represents a tab supervised by Supervisor.
type ManagedTab struct {
	mu          sync.RWMutex
	TabID       string
	State       TabState
	CrashReason string
	Session     *broker.DocumentSession
	PID         int
	LastFrame   *FrameBuffer

	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout io.ReadCloser
	cancel context.CancelFunc
	done   chan struct{}
}

// Snapshot returns a race-free view of the tab's state.
func (mt *ManagedTab) Snapshot() (state TabState, crashReason string, session *broker.DocumentSession, pid int) {
	mt.mu.RLock()
	defer mt.mu.RUnlock()
	var sessCopy *broker.DocumentSession
	if mt.Session != nil {
		cp := *mt.Session
		sessCopy = &cp
	}
	return mt.State, mt.CrashReason, sessCopy, mt.PID
}

// SendControl writes a framed control message to the child's stdin.
func (mt *ManagedTab) SendControl(body []byte) error {
	mt.mu.RLock()
	w := mt.stdin
	st := mt.State
	mt.mu.RUnlock()
	if st != TabStateRunning || w == nil {
		return errors.New("isolation: tab child is not running")
	}
	return broker.WriteControl(w, body)
}

// ReadControl reads a framed control message from the child's stdout.
func (mt *ManagedTab) ReadControl() ([]byte, error) {
	mt.mu.RLock()
	r := mt.stdout
	mt.mu.RUnlock()
	if r == nil {
		return nil, errors.New("isolation: tab child has no stdout pipe")
	}
	return broker.ReadControl(r)
}

// WaitDone blocks until the supervised child exits or ctx is canceled.
func (mt *ManagedTab) WaitDone(ctx context.Context) error {
	mt.mu.RLock()
	ch := mt.done
	mt.mu.RUnlock()
	if ch == nil {
		return nil
	}
	select {
	case <-ch:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Supervisor manages restricted renderer child processes, watchdog budgets,
// crashed-tab recovery, and frame validation (P09.04-P09.08, P09.20-P09.21).
type Supervisor struct {
	mu         sync.RWMutex
	broker     *broker.Broker
	factory    CommandFactory
	controller *ModeController
	tabs       map[string]*ManagedTab
}

// NewSupervisor creates a Supervisor bound to b and factory.
func NewSupervisor(b *broker.Broker, factory CommandFactory) *Supervisor {
	return &Supervisor{
		broker:     b,
		factory:    factory,
		controller: NewModeController(),
		tabs:       make(map[string]*ManagedTab),
	}
}

// Mode returns the supervisor's current execution mode.
func (s *Supervisor) Mode() ExecutionMode {
	return s.controller.Mode()
}

// LaunchTab starts a restricted child process for tabID and binds it to a fresh
// browser-assigned DocumentSession. If sandbox setup is unavailable, it fails closed
// in TabStateRestricted without launching or falling back to in-process remote JS.
func (s *Supervisor) LaunchTab(ctx context.Context, tabID string, originURL *url.URL, csp *policy.CSPPolicy, cfg SandboxConfig) (*ManagedTab, error) {
	mode, err := s.controller.Resolve(cfg, true)
	if err != nil || mode != ModeIsolated {
		s.broker.RevokeTab(tabID)
		mt := &ManagedTab{
			TabID:       tabID,
			State:       TabStateRestricted,
			CrashReason: "sandbox unavailable",
		}
		s.mu.Lock()
		s.tabs[tabID] = mt
		s.mu.Unlock()
		return mt, ErrSandboxUnavailable
	}

	if s.factory == nil {
		return nil, errors.New("isolation: nil CommandFactory")
	}

	// Terminate any previous child for this tab before spawning a new generation.
	s.CloseTab(tabID)

	sess, err := s.broker.AssignDocument(tabID, originURL, csp)
	if err != nil {
		return nil, err
	}

	childCtx, cancel := context.WithCancel(ctx)
	cmd, err := s.factory(childCtx, cfg)
	if err != nil {
		cancel()
		s.broker.RevokeTab(tabID)
		return nil, fmt.Errorf("isolation: build child command: %w", err)
	}
	configureChildCmd(cmd, cfg)

	stdin, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		s.broker.RevokeTab(tabID)
		return nil, fmt.Errorf("isolation: stdin pipe: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		s.broker.RevokeTab(tabID)
		return nil, fmt.Errorf("isolation: stdout pipe: %w", err)
	}

	if err := cmd.Start(); err != nil {
		cancel()
		s.broker.RevokeTab(tabID)
		return nil, fmt.Errorf("isolation: start child: %w", err)
	}

	mt := &ManagedTab{
		TabID:   tabID,
		State:   TabStateRunning,
		Session: sess,
		PID:     cmd.Process.Pid,
		cmd:     cmd,
		stdin:   stdin,
		stdout:  stdout,
		cancel:  cancel,
		done:    make(chan struct{}),
	}

	s.mu.Lock()
	s.tabs[tabID] = mt
	s.mu.Unlock()

	go s.watchChild(mt, cfg.WatchdogTimeout)
	return mt, nil
}

// RetryTab spawns a fresh child and generation for a crashed or reloading tab (P09.07, P09.21).
func (s *Supervisor) RetryTab(ctx context.Context, tabID string, originURL *url.URL, csp *policy.CSPPolicy, cfg SandboxConfig) (*ManagedTab, error) {
	return s.LaunchTab(ctx, tabID, originURL, csp, cfg)
}

// AcceptFrame validates an untrusted child's paint/pixel buffer before accepting it (P09.04).
func (s *Supervisor) AcceptFrame(tabID string, fb FrameBuffer) error {
	s.mu.RLock()
	mt, ok := s.tabs[tabID]
	s.mu.RUnlock()
	if !ok {
		return ErrStaleFrame
	}

	mt.mu.Lock()
	defer mt.mu.Unlock()
	if mt.State != TabStateRunning || mt.Session == nil {
		return ErrStaleFrame
	}
	if err := ValidateFrameBuffer(fb, tabID, mt.Session.Generation); err != nil {
		return err
	}
	cp := fb
	mt.LastFrame = &cp
	return nil
}

// CloseTab terminates the child process for tabID and revokes its broker session.
func (s *Supervisor) CloseTab(tabID string) {
	s.mu.Lock()
	mt, ok := s.tabs[tabID]
	delete(s.tabs, tabID)
	s.mu.Unlock()

	s.broker.RevokeTab(tabID)
	if !ok || mt == nil {
		return
	}

	mt.mu.Lock()
	pid := mt.PID
	cancel := mt.cancel
	stdin := mt.stdin
	done := mt.done
	mt.mu.Unlock()

	if stdin != nil {
		_ = stdin.Close()
	}
	if cancel != nil {
		cancel()
	}
	if pid > 0 {
		killChildProcessGroup(pid)
	}
	if done != nil {
		select {
		case <-done:
		case <-time.After(2 * time.Second):
		}
	}
}

func (s *Supervisor) watchChild(mt *ManagedTab, timeout time.Duration) {
	defer close(mt.done)

	waitCh := make(chan error, 1)
	go func() {
		waitCh <- mt.cmd.Wait()
	}()

	var timer *time.Timer
	var timerCh <-chan time.Time
	if timeout > 0 {
		timer = time.NewTimer(timeout)
		timerCh = timer.C
		defer timer.Stop()
	}

	var exitErr error
	timedOut := false

	select {
	case exitErr = <-waitCh:
	case <-timerCh:
		timedOut = true
		killChildProcessGroup(mt.PID)
		exitErr = <-waitCh
	}

	// Revoke the departed child's session ONLY if it is still the active session for this tab.
	s.mu.RLock()
	current := s.tabs[mt.TabID]
	s.mu.RUnlock()
	if current == mt {
		s.broker.RevokeTab(mt.TabID)
	}

	mt.mu.Lock()
	mt.State = TabStateCrashed
	switch {
	case timedOut:
		mt.CrashReason = fmt.Sprintf("watchdog budget exceeded (%s)", timeout)
	case exitErr != nil:
		mt.CrashReason = fmt.Sprintf("child exited: %v", exitErr)
	default:
		mt.CrashReason = "child exited unexpectedly"
	}
	mt.mu.Unlock()
}
