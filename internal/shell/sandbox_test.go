package shell

import (
	"context"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"testing"
	"time"

	"github.com/chinmay-sawant/own-browser/internal/isolation"
	"github.com/chinmay-sawant/own-browser/internal/renderer"
)

// TestShellRendererHelper is the re-exec'd subprocess entrypoint for shell sandbox tests.
func TestShellRendererHelper(t *testing.T) {
	if os.Getenv("OWN_BROWSER_CHILD") != "1" {
		return
	}
	if err := renderer.Run(os.Stdin, os.Stdout); err != nil {
		os.Exit(2)
	}
	os.Exit(0)
}

func shellRendererFactory(t *testing.T) isolation.CommandFactory {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("resolve test executable: %v", err)
	}
	return func(ctx context.Context, _ isolation.SandboxConfig) (*exec.Cmd, error) {
		return exec.CommandContext(ctx, exe, "-test.run=^TestShellRendererHelper$"), nil
	}
}

func TestShellPerTabSandboxedProcesses(t *testing.T) {
	cfg := defaultTabSandboxConfig()
	if caps, err := isolation.ProbeSandbox(cfg); err != nil || !caps.Available {
		t.Skipf("sandbox unavailable on %s/%s: %v (%s)", runtime.GOOS, runtime.GOARCH, err, caps.UnavailableReason)
	}

	ctx := t.Context()
	h := newBrowserHost(ctx, RunOptions{
		SandboxFactory: shellRendererFactory(t),
	})
	t.Cleanup(h.close)

	// 1. Navigate tab 1 and tab 2; verify two distinct sandboxed child PIDs and Ping on both.
	tab1 := h.ActiveTab()
	u1, _ := url.Parse("https://a.test/start")
	h.open(u1, true, false)

	tab2 := h.OpenNewTab(ctx)
	u2, _ := url.Parse("https://b.test/page")
	h.open(u2, true, false)

	mt1 := h.sandbox.managedTab(tab1.ID)
	mt2 := h.sandbox.managedTab(tab2.ID)
	if mt1 == nil || mt2 == nil {
		t.Fatalf("expected managed tabs for tab1 (%v) and tab2 (%v)", mt1, mt2)
	}

	state1, _, pid1 := h.sandbox.tabState(tab1.ID)
	state2, _, pid2 := h.sandbox.tabState(tab2.ID)
	if state1 != isolation.TabStateRunning || state2 != isolation.TabStateRunning {
		t.Fatalf("expected both tabs running, got tab1=%s tab2=%s", state1, state2)
	}
	if pid1 <= 0 || pid2 <= 0 || pid1 == pid2 {
		t.Fatalf("expected distinct positive PIDs, got pid1=%d pid2=%d", pid1, pid2)
	}

	status1, err := renderer.Ping(mt1)
	if err != nil || !status1.Sandboxed || status1.PID != pid1 {
		t.Fatalf("Ping(tab1) = %+v, err=%v (want PID=%d, Sandboxed=true)", status1, err, pid1)
	}
	status2, err := renderer.Ping(mt2)
	if err != nil || !status2.Sandboxed || status2.PID != pid2 {
		t.Fatalf("Ping(tab2) = %+v, err=%v (want PID=%d, Sandboxed=true)", status2, err, pid2)
	}

	// 2. Close tab 1; verify tab 1 child exits while tab 2 stays running and responds to Ping.
	if !h.CloseTab(ctx, tab1.ID) {
		t.Fatal("CloseTab(tab1) returned false")
	}
	waitCtx1, cancel1 := context.WithTimeout(ctx, 5*time.Second)
	defer cancel1()
	if err := mt1.WaitDone(waitCtx1); err != nil {
		t.Fatalf("tab1 child did not exit after CloseTab: %v", err)
	}
	if state, _, _ := h.sandbox.tabState(tab2.ID); state != isolation.TabStateRunning {
		t.Fatalf("tab2 state = %s after closing tab1, want running", state)
	}
	if status2, err := renderer.Ping(mt2); err != nil || status2.PID != pid2 {
		t.Fatalf("Ping(tab2) after closing tab1 failed: %+v, %v", status2, err)
	}

	// 3. Open sibling tab 3, crash tab 2's child, verify tab 2 transitions to TabStateCrashed
	// without affecting tab 3, and reload tab 2 to spawn a fresh child with new PID & generation.
	tab3 := h.OpenNewTab(ctx)
	u3, _ := url.Parse("https://c.test/sibling")
	h.open(u3, true, false)
	mt3 := h.sandbox.managedTab(tab3.ID)
	if mt3 == nil {
		t.Fatal("expected managed tab for tab3")
	}

	_, _, sess2Before, _ := mt2.Snapshot()
	if sess2Before == nil {
		t.Fatal("expected non-nil session for tab2")
	}

	proc2, err := os.FindProcess(pid2)
	if err != nil {
		t.Fatalf("FindProcess(%d): %v", pid2, err)
	}
	if err := proc2.Kill(); err != nil {
		t.Fatalf("Kill tab2 child (%d): %v", pid2, err)
	}

	waitCtx2, cancel2 := context.WithTimeout(ctx, 5*time.Second)
	defer cancel2()
	if err := mt2.WaitDone(waitCtx2); err != nil {
		t.Fatalf("tab2 child did not exit after Kill: %v", err)
	}

	// Supervisor marks TabStateCrashed right before closing mt.done; poll briefly if needed.
	deadline := time.Now().Add(2 * time.Second)
	for {
		st, _, _ := h.sandbox.tabState(tab2.ID)
		if st == isolation.TabStateCrashed {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("tab2 state = %s, want crashed", st)
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Switch to crashed tab 2 and tick: active tab records crash message without affecting tab 3.
	h.SwitchToTab(ctx, tab2.ID)
	if err := h.onTick(ctx); err != nil {
		t.Fatalf("onTick: %v", err)
	}
	if tab2.message != "Tab process crashed — reload to restart" {
		t.Fatalf("tab2.message = %q, want crash notice", tab2.message)
	}

	if st3, _, _ := h.sandbox.tabState(tab3.ID); st3 != isolation.TabStateRunning {
		t.Fatalf("sibling tab3 state = %s, want running", st3)
	}
	if _, err := renderer.Ping(mt3); err != nil {
		t.Fatalf("Ping(tab3) failed after tab2 crashed: %v", err)
	}

	// Reload tab 2 to restart its sandboxed child process.
	h.open(u2, true, true)
	mt2After := h.sandbox.managedTab(tab2.ID)
	if mt2After == nil {
		t.Fatal("expected new managed tab for tab2 after reload")
	}
	st2After, _, sess2After, pid2After := mt2After.Snapshot()
	if st2After != isolation.TabStateRunning {
		t.Fatalf("tab2 state after reload = %s, want running", st2After)
	}
	if pid2After <= 0 || pid2After == pid2 {
		t.Fatalf("tab2 PID after reload = %d, want fresh PID != %d", pid2After, pid2)
	}
	if sess2After == nil || sess2After.Generation <= sess2Before.Generation {
		t.Fatalf("tab2 generation after reload = %v, want > %d", sess2After, sess2Before.Generation)
	}
	if status2After, err := renderer.Ping(mt2After); err != nil || !status2After.Sandboxed || status2After.PID != pid2After {
		t.Fatalf("Ping(tab2) after reload = %+v, err=%v (want PID=%d, Sandboxed=true)", status2After, err, pid2After)
	}
}
