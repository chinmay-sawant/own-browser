//go:build windows

package isolation

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/chinmay-sawant/own-browser/internal/broker"
)

type windowsChildAudit struct {
	InAppContainer bool   `json:"in_app_container"`
	LimitApplyErr  string `json:"limit_apply_err"`
	FileReadErr    string `json:"file_read_err"`
	NetworkErr     string `json:"network_err"`
	SpawnChildErr  string `json:"spawn_child_err"`
	HasSecretEnv   bool   `json:"has_secret_env"`
	HasPathEnv     bool   `json:"has_path_env"`
}

// TestWindowsSandboxChildHelper is the re-exec'd subprocess entrypoint for Windows sandbox tests.
func TestWindowsSandboxChildHelper(t *testing.T) {
	if os.Getenv("OWN_BROWSER_CHILD") != "1" {
		return
	}
	mode := os.Getenv("OWN_BROWSER_WIN_TEST_MODE")
	if mode == "" {
		return
	}

	switch mode {
	case "verify_sandbox":
		limitErr := ApplyChildLimits()
		inAC, _ := isAppContainerProcess()
		_, hasSecret := os.LookupEnv("OWN_BROWSER_WIN_SECRET")
		_, hasPath := os.LookupEnv("PATH")

		rep := windowsChildAudit{
			InAppContainer: inAC,
			HasSecretEnv:   hasSecret,
			HasPathEnv:     hasPath,
		}
		if limitErr != nil {
			rep.LimitApplyErr = limitErr.Error()
		}

		if forbiddenFile := os.Getenv("OWN_BROWSER_FORBIDDEN_USER_FILE"); forbiddenFile != "" {
			if _, err := os.ReadFile(forbiddenFile); err != nil {
				rep.FileReadErr = err.Error()
			}
		}

		conn, netErr := net.DialTimeout("tcp", "1.1.1.1:80", 1500*time.Millisecond)
		if netErr != nil {
			rep.NetworkErr = netErr.Error()
		} else {
			_ = conn.Close()
		}

		subCmd := exec.Command(os.Args[0], "-test.run=^$")
		if err := subCmd.Start(); err != nil {
			rep.SpawnChildErr = err.Error()
		} else {
			_ = subCmd.Process.Kill()
			_ = subCmd.Wait()
		}

		raw, _ := json.Marshal(rep)
		_ = broker.WriteControl(os.Stdout, raw)
		os.Exit(0)

	case "hang":
		select {}
	}
}

func TestProbeSandboxWindows(t *testing.T) {
	caps, err := ProbeSandbox(SandboxConfig{})
	if err != nil {
		t.Fatalf("ProbeSandbox failed: %v", err)
	}
	if !caps.Available || !caps.AppContainer || !caps.JobObject || !caps.FilesystemBlocked || !caps.NetworkBlocked {
		t.Fatalf("expected full Windows sandbox capabilities, got %+v", caps)
	}
	if !caps.RLimits || !caps.EnvStripped || !caps.FDHygiene {
		t.Fatalf("expected RLimits/EnvStripped/FDHygiene true, got %+v", caps)
	}
	if caps.OS != runtime.GOOS || caps.Arch != runtime.GOARCH {
		t.Fatalf("unexpected OS/Arch: %s/%s", caps.OS, caps.Arch)
	}

	unavailCaps, err := ProbeSandbox(SandboxConfig{ForceUnavailable: true})
	if !errors.Is(err, ErrSandboxUnavailable) {
		t.Fatalf("expected ErrSandboxUnavailable, got %v", err)
	}
	if unavailCaps.Available {
		t.Fatalf("expected Available=false when ForceUnavailable is set, got %+v", unavailCaps)
	}
}

func TestIsAppContainerProcessAndFailClosedOutsideSandbox(t *testing.T) {
	inAC, err := isAppContainerProcess()
	if err != nil {
		t.Fatalf("isAppContainerProcess: %v", err)
	}
	if !inAC {
		if err := ApplyChildLimits(); err == nil {
			t.Fatal("expected ApplyChildLimits to fail closed when not running inside an AppContainer")
		}
	}
}

func TestBuildChildEnvAndUTF16Encoding(t *testing.T) {
	t.Setenv("OWN_BROWSER_WIN_SECRET", "super-secret-value")
	t.Setenv("LOCALAPPDATA", `C:\Users\test\AppData\Local`)
	t.Setenv("SYSTEMROOT", `C:\Windows`)

	cfg := SandboxConfig{
		CPUSeconds:   7,
		MemoryBytes:  128 << 20,
		MaxOpenFiles: 32,
		ExtraEnv:     []string{"CUSTOM_KEY=custom_val"},
	}

	env := buildChildEnv(cfg)
	envMap := make(map[string]string, len(env))
	for _, kv := range env {
		k, v, ok := strings.Cut(kv, "=")
		if !ok {
			t.Fatalf("invalid env entry %q", kv)
		}
		envMap[k] = v
	}

	if envMap["OWN_BROWSER_CHILD"] != "1" {
		t.Fatalf("missing OWN_BROWSER_CHILD=1: %v", env)
	}
	if envMap["OWN_BROWSER_CPU_LIMIT"] != "7" {
		t.Fatalf("unexpected OWN_BROWSER_CPU_LIMIT=%q", envMap["OWN_BROWSER_CPU_LIMIT"])
	}
	if envMap["SYSTEMROOT"] != `C:\Windows` {
		t.Fatalf("expected SYSTEMROOT to be forwarded, got %q", envMap["SYSTEMROOT"])
	}
	if envMap["LOCALAPPDATA"] != `C:\Users\test\AppData\Local` {
		t.Fatal("missing AppContainer LOCALAPPDATA")
	}
	if envMap["CUSTOM_KEY"] != "custom_val" {
		t.Fatalf("expected ExtraEnv CUSTOM_KEY=custom_val, got %q", envMap["CUSTOM_KEY"])
	}
	if _, leaked := envMap["OWN_BROWSER_WIN_SECRET"]; leaked {
		t.Fatal("parent secret env var leaked into child env")
	}
	if _, hasPath := envMap["PATH"]; hasPath {
		t.Fatal("parent PATH leaked into child env")
	}

	block, err := encodeEnvBlockUTF16(env)
	if err != nil {
		t.Fatalf("encodeEnvBlockUTF16: %v", err)
	}
	if len(block) < 2 || block[len(block)-1] != 0 || block[len(block)-2] != 0 {
		t.Fatalf("expected double-NUL-terminated UTF-16 block, got tail %v", block[max(0, len(block)-4):])
	}

	// Decode back and verify exact round-trip.
	var decoded []string
	start := 0
	for i, ch := range block {
		if ch == 0 {
			if i == start {
				break
			}
			decoded = append(decoded, string(utf16.Decode(block[start:i])))
			start = i + 1
		}
	}
	if len(decoded) != len(env) {
		t.Fatalf("decoded %d entries, want %d", len(decoded), len(env))
	}
	for i := range env {
		if decoded[i] != env[i] {
			t.Fatalf("entry %d = %q, want %q", i, decoded[i], env[i])
		}
	}

	if _, err := encodeEnvBlockUTF16([]string{"BAD=val\x00ue"}); err == nil {
		t.Fatal("expected error for env entry containing NUL byte")
	}
}

func TestWindowsAppContainerChildIsolationAndJobTermination(t *testing.T) {
	t.Setenv("OWN_BROWSER_WIN_SECRET", "parent-only-secret")

	// Create a user-owned file that an AppContainer process must not be able to read.
	userFile := filepath.Join(t.TempDir(), "user-secret.txt")
	if err := os.WriteFile(userFile, []byte("private-user-data"), 0o600); err != nil {
		t.Fatalf("write user file: %v", err)
	}

	cmd := exec.Command(os.Args[0], "-test.run=^TestWindowsSandboxChildHelper$")
	cfg := SandboxConfig{
		CPUSeconds:  5,
		MemoryBytes: 256 << 20,
		ExtraEnv: []string{
			"OWN_BROWSER_WIN_TEST_MODE=verify_sandbox",
			"OWN_BROWSER_FORBIDDEN_USER_FILE=" + userFile,
		},
	}

	proc, err := startChildProcess(context.Background(), cmd, cfg)
	if err != nil {
		t.Fatalf("startChildProcess: %v", err)
	}
	defer func() {
		_ = proc.Kill()
	}()

	raw, err := broker.ReadControl(proc.Stdout())
	if err != nil {
		t.Fatalf("ReadControl from AppContainer child: %v", err)
	}
	if err := proc.Wait(); err != nil {
		t.Fatalf("Wait on AppContainer child: %v", err)
	}

	var rep windowsChildAudit
	if err := json.Unmarshal(raw, &rep); err != nil {
		t.Fatalf("unmarshal audit report: %v", err)
	}

	if rep.LimitApplyErr != "" {
		t.Fatalf("ApplyChildLimits failed in child: %s", rep.LimitApplyErr)
	}
	if !rep.InAppContainer {
		t.Fatal("expected child process to run inside an AppContainer")
	}
	if rep.HasSecretEnv {
		t.Fatal("parent secret env var leaked into AppContainer child")
	}
	if rep.HasPathEnv {
		t.Fatal("parent PATH leaked into AppContainer child")
	}
	if rep.FileReadErr == "" {
		t.Fatal("expected AppContainer kernel isolation to deny reading user file")
	}
	if rep.NetworkErr == "" {
		t.Fatal("expected zero-capability AppContainer to block outbound network access")
	}
	if rep.SpawnChildErr == "" {
		t.Fatal("expected child-process mitigation policy to block spawning child processes")
	}

	// Verify Job Object termination stops a hung child cleanly.
	hangCmd := exec.Command(os.Args[0], "-test.run=^TestWindowsSandboxChildHelper$")
	hangProc, err := startChildProcess(context.Background(), hangCmd, SandboxConfig{
		CPUSeconds: 5,
		ExtraEnv:   []string{"OWN_BROWSER_WIN_TEST_MODE=hang"},
	})
	if err != nil {
		t.Fatalf("startChildProcess(hang): %v", err)
	}

	waitDone := make(chan error, 1)
	go func() {
		waitDone <- hangProc.Wait()
	}()

	if err := hangProc.Kill(); err != nil {
		t.Fatalf("Kill hung child: %v", err)
	}
	select {
	case waitErr := <-waitDone:
		if waitErr == nil {
			t.Fatal("expected non-nil exit error after Job Object termination")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for Job Object to terminate hung child")
	}
}
