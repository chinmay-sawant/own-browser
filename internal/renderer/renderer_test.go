package renderer

import (
	"context"
	"encoding/json"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"testing"
	"time"

	"github.com/chinmay-sawant/own-browser/internal/broker"
	"github.com/chinmay-sawant/own-browser/internal/isolation"
)

// TestRendererChildHelper is the re-exec'd subprocess entrypoint for renderer tests.
func TestRendererChildHelper(t *testing.T) {
	if os.Getenv("OWN_BROWSER_CHILD") != "1" {
		return
	}
	if err := Run(os.Stdin, os.Stdout); err != nil {
		os.Exit(2)
	}
	os.Exit(0)
}

func helperCommandFactory(t *testing.T) isolation.CommandFactory {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("resolve test executable: %v", err)
	}
	return func(ctx context.Context, _ isolation.SandboxConfig) (*exec.Cmd, error) {
		return exec.CommandContext(ctx, exe, "-test.run=^TestRendererChildHelper$"), nil
	}
}

func TestRendererPingUnknownAndShutdown(t *testing.T) {
	cfg := isolation.SandboxConfig{
		MemoryBytes:     512 << 20,
		MaxOpenFiles:    64,
		WatchdogTimeout: 10 * time.Second,
	}
	if caps, err := isolation.ProbeSandbox(cfg); err != nil || !caps.Available {
		t.Skipf("sandbox unavailable on %s/%s: %v (%s)", runtime.GOOS, runtime.GOARCH, err, caps.UnavailableReason)
	}

	b := broker.New(nil)
	sup := isolation.NewSupervisor(b, helperCommandFactory(t))
	defer sup.CloseTab("tab-1")

	origin, _ := url.Parse("https://example.test/")
	mt, err := sup.LaunchTab(t.Context(), "tab-1", origin, nil, cfg)
	if err != nil {
		t.Fatalf("LaunchTab: %v", err)
	}

	status, err := Ping(mt)
	if err != nil {
		t.Fatalf("Ping: %v", err)
	}
	if status.PID != mt.PID || status.PID <= 0 {
		t.Fatalf("Ping PID = %d, want %d", status.PID, mt.PID)
	}
	if status.OS != runtime.GOOS || status.Arch != runtime.GOARCH {
		t.Fatalf("Ping platform = %s/%s, want %s/%s", status.OS, status.Arch, runtime.GOOS, runtime.GOARCH)
	}
	if !status.Sandboxed {
		t.Fatalf("Ping Sandboxed = false, want true")
	}

	// Unknown op should return OK=false with "unknown op".
	unknownReq, _ := json.Marshal(Request{ID: "unk-1", Op: "does_not_exist"})
	if err := mt.SendControl(unknownReq); err != nil {
		t.Fatalf("SendControl(unknown): %v", err)
	}
	rawResp, err := mt.ReadControl()
	if err != nil {
		t.Fatalf("ReadControl(unknown): %v", err)
	}
	var resp Response
	if err := json.Unmarshal(rawResp, &resp); err != nil {
		t.Fatalf("unmarshal unknown resp: %v", err)
	}
	if resp.ID != "unk-1" || resp.OK || resp.Error != "unknown op" {
		t.Fatalf("unexpected unknown op response: %+v", resp)
	}

	// Shutdown should return OK=true and exit cleanly.
	shutReq, _ := json.Marshal(Request{ID: "shut-1", Op: "shutdown"})
	if err := mt.SendControl(shutReq); err != nil {
		t.Fatalf("SendControl(shutdown): %v", err)
	}
	rawShut, err := mt.ReadControl()
	if err != nil {
		t.Fatalf("ReadControl(shutdown): %v", err)
	}
	var shutResp Response
	if err := json.Unmarshal(rawShut, &shutResp); err != nil {
		t.Fatalf("unmarshal shutdown resp: %v", err)
	}
	if shutResp.ID != "shut-1" || !shutResp.OK {
		t.Fatalf("unexpected shutdown response: %+v", shutResp)
	}

	waitCtx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := mt.WaitDone(waitCtx); err != nil {
		t.Fatalf("child did not exit after shutdown: %v", err)
	}
}
