package isolation

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chinmay-sawant/own-browser/internal/broker"
)

type childAuditReport struct {
	NoNewPrivs     bool   `json:"no_new_privs"`
	HasSecretEnv   bool   `json:"has_secret_env"`
	HasPathEnv     bool   `json:"has_path_env"`
	ShellLookupErr string `json:"shell_lookup_err"`
	InheritedBadFD bool   `json:"inherited_bad_fd"`
	OpenFDCount    int    `json:"open_fd_count"`
	LimitApplyErr  string `json:"limit_apply_err"`
}

// TestIsolationChildHelper is the re-exec'd subprocess entrypoint for isolation tests.
// It does nothing when run as a normal unit test unless OWN_BROWSER_CHILD=1.
func TestIsolationChildHelper(t *testing.T) {
	if os.Getenv("OWN_BROWSER_CHILD") != "1" {
		return
	}
	mode := os.Getenv("OWN_BROWSER_TEST_MODE")
	limitErr := ApplyChildLimits()

	switch mode {
	case "audit":
		noNewPrivs, _ := ReadNoNewPrivsStatus()
		_, hasSecret := os.LookupEnv("OWN_BROWSER_FAKE_SECRET")
		_, hasPath := os.LookupEnv("PATH")
		_, shErr := exec.LookPath("sh")
		badFDPath := os.Getenv("OWN_BROWSER_FORBIDDEN_FILE")
		inheritedBadFD := false
		fdCount := 0
		if entries, err := os.ReadDir("/proc/self/fd"); err == nil {
			fdCount = len(entries)
			for _, e := range entries {
				target, err := os.Readlink(filepath.Join("/proc/self/fd", e.Name()))
				if err == nil && badFDPath != "" && target == badFDPath {
					inheritedBadFD = true
				}
			}
		}
		rep := childAuditReport{
			NoNewPrivs:     noNewPrivs,
			HasSecretEnv:   hasSecret,
			HasPathEnv:     hasPath,
			InheritedBadFD: inheritedBadFD,
			OpenFDCount:    fdCount,
		}
		if shErr != nil {
			rep.ShellLookupErr = shErr.Error()
		}
		if limitErr != nil {
			rep.LimitApplyErr = limitErr.Error()
		}
		raw, _ := json.Marshal(rep)
		_ = broker.WriteControl(os.Stdout, raw)
		os.Exit(0)

	case "echo":
		for {
			msg, err := broker.ReadControl(os.Stdin)
			if err != nil {
				os.Exit(0)
			}
			_ = broker.WriteControl(os.Stdout, msg)
		}

	case "cpu_burn":
		// Burn CPU until RLIMIT_CPU or parent watchdog terminates this child.
		var x uint64
		for {
			x = x*1664525 + 1013904223
			if x == 42 {
				break
			}
		}
		os.Exit(0)

	case "hang":
		// Sleep indefinitely until parent watchdog kills this child.
		select {}

	case "crash":
		os.Exit(139)

	default:
		os.Exit(2)
	}
}

func testChildFactory(mode string, extra ...string) CommandFactory {
	return func(ctx context.Context, cfg SandboxConfig) (*exec.Cmd, error) {
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestIsolationChildHelper$")
		// ExtraEnv is appended by configureChildCmd; we pass test mode via cfg.ExtraEnv
		// or set it in cfg before calling. Here we attach via ExtraEnv if not present.
		_ = extra
		return cmd, nil
	}
}

func TestFrameBufferValidation(t *testing.T) {
	valid := FrameBuffer{
		TabID:      "tab-1",
		Generation: 2,
		Width:      4,
		Height:     3,
		Stride:     16,
		Format:     "RGBA8",
		Pixels:     make([]byte, 48),
	}
	if err := ValidateFrameBuffer(valid, "tab-1", 2); err != nil {
		t.Fatalf("expected valid frame, got %v", err)
	}

	// Stale generation
	stale := valid
	stale.Generation = 1
	if err := ValidateFrameBuffer(stale, "tab-1", 2); !errors.Is(err, ErrStaleFrame) {
		t.Fatalf("expected ErrStaleFrame, got %v", err)
	}

	// Oversized dimensions
	huge := valid
	huge.Width = MaxFrameWidth + 1
	if err := ValidateFrameBuffer(huge, "tab-1", 2); !errors.Is(err, ErrFrameTooLarge) {
		t.Fatalf("expected ErrFrameTooLarge, got %v", err)
	}

	// Stride too small
	badStride := valid
	badStride.Stride = 8
	if err := ValidateFrameBuffer(badStride, "tab-1", 2); !errors.Is(err, ErrInvalidFrame) {
		t.Fatalf("expected ErrInvalidFrame for short stride, got %v", err)
	}

	// Length mismatch
	shortPixels := valid
	shortPixels.Pixels = make([]byte, 10)
	if err := ValidateFrameBuffer(shortPixels, "tab-1", 2); !errors.Is(err, ErrFrameLengthMismatch) {
		t.Fatalf("expected ErrFrameLengthMismatch, got %v", err)
	}

	// Unsupported pixel format
	badFmt := valid
	badFmt.Format = "RGB24"
	if err := ValidateFrameBuffer(badFmt, "tab-1", 2); !errors.Is(err, ErrInvalidFrame) {
		t.Fatalf("expected ErrInvalidFrame for bad format, got %v", err)
	}
}

func TestChildEnvironmentFDHygieneAndNoNewPrivs(t *testing.T) {
	t.Setenv("OWN_BROWSER_FAKE_SECRET", "super-secret-parent-token")

	// Open a disposable file in the parent to confirm the child does NOT inherit it.
	disposableDir := t.TempDir()
	secretPath := filepath.Join(disposableDir, "parent-only.secret")
	f, err := os.Create(secretPath)
	if err != nil {
		t.Fatalf("create disposable file: %v", err)
	}
	defer f.Close()

	b := broker.New(nil)
	sup := NewSupervisor(b, testChildFactory("audit"))
	defer sup.CloseTab("tab-audit")

	origin, _ := url.Parse("https://a.test/")
	mt, err := sup.LaunchTab(context.Background(), "tab-audit", origin, nil, SandboxConfig{
		CPUSeconds:      5,
		MaxOpenFiles:    64,
		WatchdogTimeout: 5 * time.Second,
		WorkDir:         t.TempDir(),
		ExtraEnv: []string{
			"OWN_BROWSER_TEST_MODE=audit",
			"OWN_BROWSER_FORBIDDEN_FILE=" + secretPath,
		},
	})
	if err != nil {
		t.Fatalf("LaunchTab: %v", err)
	}

	raw, err := mt.ReadControl()
	if err != nil {
		t.Fatalf("ReadControl audit report: %v", err)
	}
	var rep childAuditReport
	if err := json.Unmarshal(raw, &rep); err != nil {
		t.Fatalf("unmarshal audit report: %v", err)
	}

	if rep.LimitApplyErr != "" {
		t.Fatalf("ApplyChildLimits failed in child: %s", rep.LimitApplyErr)
	}
	if !rep.NoNewPrivs {
		t.Fatal("expected PR_SET_NO_NEW_PRIVS to be active in child")
	}
	if rep.HasSecretEnv {
		t.Fatal("parent secret env var leaked into child")
	}
	if rep.HasPathEnv {
		t.Fatal("parent PATH leaked into child")
	}
	if rep.ShellLookupErr == "" {
		t.Fatal("expected exec.LookPath(\"sh\") to fail in stripped child environment")
	}
	if rep.InheritedBadFD {
		t.Fatal("parent's disposable file descriptor leaked into child")
	}
}

func TestChildCPUBudgetAndWatchdogIsolation(t *testing.T) {
	b := broker.New(nil)
	sup := NewSupervisor(b, testChildFactory(""))
	defer sup.CloseTab("tab-healthy")
	defer sup.CloseTab("tab-runaway")
	defer sup.CloseTab("tab-hung")

	originA, _ := url.Parse("https://a.test/")
	originB, _ := url.Parse("https://b.test/")

	// Start a healthy sibling tab first.
	healthy, err := sup.LaunchTab(context.Background(), "tab-healthy", originA, nil, SandboxConfig{
		CPUSeconds:      10,
		WatchdogTimeout: 10 * time.Second,
		ExtraEnv:        []string{"OWN_BROWSER_TEST_MODE=echo"},
	})
	if err != nil {
		t.Fatalf("launch healthy tab: %v", err)
	}

	// Start a CPU-runaway tab with a tight 1s RLIMIT_CPU and 4s watchdog.
	runaway, err := sup.LaunchTab(context.Background(), "tab-runaway", originB, nil, SandboxConfig{
		CPUSeconds:      1,
		WatchdogTimeout: 4 * time.Second,
		ExtraEnv:        []string{"OWN_BROWSER_TEST_MODE=cpu_burn"},
	})
	if err != nil {
		t.Fatalf("launch runaway tab: %v", err)
	}

	// Start a hung tab with a tight 250ms parent watchdog.
	hung, err := sup.LaunchTab(context.Background(), "tab-hung", originB, nil, SandboxConfig{
		CPUSeconds:      5,
		WatchdogTimeout: 250 * time.Millisecond,
		ExtraEnv:        []string{"OWN_BROWSER_TEST_MODE=hang"},
	})
	if err != nil {
		t.Fatalf("launch hung tab: %v", err)
	}

	waitCtx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	if err := runaway.WaitDone(waitCtx); err != nil {
		t.Fatalf("runaway child did not terminate within budget: %v", err)
	}
	if err := hung.WaitDone(waitCtx); err != nil {
		t.Fatalf("hung child did not terminate via watchdog: %v", err)
	}

	runawayState, _, _, _ := runaway.Snapshot()
	if runawayState != TabStateCrashed {
		t.Fatalf("expected runaway tab in TabStateCrashed, got %s", runawayState)
	}
	hungState, hungReason, _, _ := hung.Snapshot()
	if hungState != TabStateCrashed || !strings.Contains(hungReason, "watchdog") {
		t.Fatalf("expected hung tab in TabStateCrashed with watchdog reason, got state=%s reason=%q", hungState, hungReason)
	}

	// Verify healthy sibling tab is completely unaffected and still responsive!
	if err := healthy.SendControl([]byte("ping-still-alive")); err != nil {
		t.Fatalf("healthy tab SendControl failed: %v", err)
	}
	reply, err := healthy.ReadControl()
	if err != nil || string(reply) != "ping-still-alive" {
		t.Fatalf("healthy tab did not echo ping: reply=%q err=%v", reply, err)
	}
}

func TestCrashRecoveryAndStaleTokenRejection(t *testing.T) {
	b := broker.New(nil)
	sup := NewSupervisor(b, testChildFactory(""))
	defer sup.CloseTab("tab-1")

	sameURL, _ := url.Parse("https://a.test/app")

	// 1. Launch generation 1 which crashes immediately.
	tab1, err := sup.LaunchTab(context.Background(), "tab-1", sameURL, nil, SandboxConfig{
		CPUSeconds:      5,
		WatchdogTimeout: 5 * time.Second,
		ExtraEnv:        []string{"OWN_BROWSER_TEST_MODE=crash"},
	})
	if err != nil {
		t.Fatalf("LaunchTab gen 1: %v", err)
	}
	_, _, oldSess, _ := tab1.Snapshot()

	waitCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := tab1.WaitDone(waitCtx); err != nil {
		t.Fatalf("WaitDone crashed child: %v", err)
	}
	state, _, _, _ := tab1.Snapshot()
	if state != TabStateCrashed {
		t.Fatalf("expected TabStateCrashed after child exit, got %s", state)
	}

	// 2. Retry tab with the exact same URL -> fresh child and generation 2.
	tab2, err := sup.RetryTab(context.Background(), "tab-1", sameURL, nil, SandboxConfig{
		CPUSeconds:      5,
		WatchdogTimeout: 5 * time.Second,
		ExtraEnv:        []string{"OWN_BROWSER_TEST_MODE=echo"},
	})
	if err != nil {
		t.Fatalf("RetryTab gen 2: %v", err)
	}
	state2, _, newSess, _ := tab2.Snapshot()
	if state2 != TabStateRunning || newSess.Generation != oldSess.Generation+1 || newSess.SessionToken == oldSess.SessionToken {
		t.Fatalf("unexpected replacement tab state=%s oldGen=%d newGen=%d", state2, oldSess.Generation, newSess.Generation)
	}

	// 3. Submit old child's session token through broker -> rejected with ZERO privileged ops (P09.20).
	if _, err := b.HandleEnvelope(context.Background(), "tab-1", broker.Envelope{
		Version:      broker.ProtocolVersion,
		TabID:        oldSess.TabID,
		DocumentID:   oldSess.DocumentID,
		Generation:   oldSess.Generation,
		SessionToken: oldSess.SessionToken,
		Op:           broker.OpStorageWrite,
		Payload:      json.RawMessage(`{"key":"k","value":"stale"}`),
	}); !errors.Is(err, broker.ErrStaleSession) {
		t.Fatalf("expected ErrStaleSession for departed child token, got %v", err)
	}
	if got := b.PrivilegedOpCount(); got != 0 {
		t.Fatalf("expected 0 privileged operations for stale token, got %d", got)
	}

	// 4. Stale frame from old generation is rejected; new generation frame is accepted.
	if err := sup.AcceptFrame("tab-1", FrameBuffer{
		TabID:      "tab-1",
		Generation: oldSess.Generation,
		Width:      2,
		Height:     2,
		Stride:     8,
		Format:     "RGBA8",
		Pixels:     make([]byte, 16),
	}); !errors.Is(err, ErrStaleFrame) {
		t.Fatalf("expected ErrStaleFrame for old generation, got %v", err)
	}
	if err := sup.AcceptFrame("tab-1", FrameBuffer{
		TabID:      "tab-1",
		Generation: newSess.Generation,
		Width:      2,
		Height:     2,
		Stride:     8,
		Format:     "RGBA8",
		Pixels:     make([]byte, 16),
	}); err != nil {
		t.Fatalf("expected valid frame for new generation to succeed, got %v", err)
	}
}

func TestFailClosedWhenSandboxUnavailable(t *testing.T) {
	b := broker.New(nil)
	sup := NewSupervisor(b, testChildFactory(""))
	defer sup.CloseTab("tab-1")

	origin, _ := url.Parse("https://a.test/")

	// 1. Unavailable isolation during startup -> stays in ModeRestricted, never falls back.
	mt, err := sup.LaunchTab(context.Background(), "tab-1", origin, nil, SandboxConfig{
		ForceUnavailable: true,
	})
	if !errors.Is(err, ErrSandboxUnavailable) {
		t.Fatalf("expected ErrSandboxUnavailable at startup, got %v", err)
	}
	st, _, _, _ := mt.Snapshot()
	if st != TabStateRestricted || sup.Mode() != ModeRestricted {
		t.Fatalf("expected TabStateRestricted & ModeRestricted, got tab=%s mode=%s", st, sup.Mode())
	}

	// 2. Configuration change requesting remote scripts while sandbox unavailable stays restricted (P09.08).
	mc := NewModeController()
	if mode, err := mc.Resolve(SandboxConfig{ForceUnavailable: true}, true); !errors.Is(err, ErrSandboxUnavailable) || mode != ModeRestricted {
		t.Fatalf("expected fail-closed ModeRestricted after config change, got mode=%s err=%v", mode, err)
	}

	// 3. Available at startup, then unavailable during reload -> fails closed on reload (P09.21).
	if _, err := sup.LaunchTab(context.Background(), "tab-1", origin, nil, SandboxConfig{
		CPUSeconds:      5,
		WatchdogTimeout: 5 * time.Second,
		ExtraEnv:        []string{"OWN_BROWSER_TEST_MODE=echo"},
	}); err != nil {
		t.Fatalf("expected initial isolated launch to succeed, got %v", err)
	}
	if sup.Mode() != ModeIsolated {
		t.Fatalf("expected ModeIsolated, got %s", sup.Mode())
	}

	reloaded, err := sup.RetryTab(context.Background(), "tab-1", origin, nil, SandboxConfig{
		ForceUnavailable: true,
	})
	if !errors.Is(err, ErrSandboxUnavailable) {
		t.Fatalf("expected ErrSandboxUnavailable on reload, got %v", err)
	}
	st2, _, _, _ := reloaded.Snapshot()
	if st2 != TabStateRestricted || sup.Mode() != ModeRestricted {
		t.Fatalf("expected fail-closed ModeRestricted on reload, got tab=%s mode=%s", st2, sup.Mode())
	}
}
