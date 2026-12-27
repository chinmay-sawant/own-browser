package isolation

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"os/exec"
	"strings"
	"testing"

	"github.com/chinmay-sawant/own-browser/internal/broker"
	"github.com/chinmay-sawant/own-browser/internal/policy"
)

func TestMultiOSFailClosedPolicyMatrix(t *testing.T) {
	// P09.08 / P09.21 / P09.G: macOS (darwin) and Windows targets do not yet have
	// native OS sandboxes implemented. Verify that ModeController and Supervisor
	// fail closed into ModeRestricted across startup, config changes, and reloads
	// whenever OS sandbox availability is absent.
	targets := []struct {
		goos   string
		goarch string
		reason string
	}{
		{goos: "darwin", goarch: "arm64", reason: "OS sandbox not implemented for darwin"},
		{goos: "darwin", goarch: "amd64", reason: "OS sandbox not implemented for darwin"},
		{goos: "windows", goarch: "amd64", reason: "OS sandbox not implemented for windows"},
		{goos: "windows", goarch: "arm64", reason: "OS sandbox not implemented for windows"},
	}

	for _, tc := range targets {
		t.Run(tc.goos+"_"+tc.goarch, func(t *testing.T) {
			cfg := SandboxConfig{ForceUnavailable: true}

			// 1. ProbeSandbox must report unavailable and return ErrSandboxUnavailable.
			caps, err := ProbeSandbox(cfg)
			if !errors.Is(err, ErrSandboxUnavailable) {
				t.Fatalf("%s/%s: expected ErrSandboxUnavailable, got %v", tc.goos, tc.goarch, err)
			}
			if caps.Available {
				t.Fatalf("%s/%s: expected SandboxCapabilities.Available == false", tc.goos, tc.goarch)
			}

			// 2. ModeController starts restricted, stays restricted when remote JS is not
			// requested, and fails closed when remote JS IS requested without a sandbox.
			mc := NewModeController()
			if mc.Mode() != ModeRestricted {
				t.Fatalf("expected initial ModeRestricted, got %s", mc.Mode())
			}
			if mode, err := mc.Resolve(cfg, false); err != nil || mode != ModeRestricted {
				t.Fatalf("restricted without remote JS: got mode=%s err=%v", mode, err)
			}
			if mode, err := mc.Resolve(cfg, true); !errors.Is(err, ErrSandboxUnavailable) || mode != ModeRestricted {
				t.Fatalf("expected fail-closed ModeRestricted when remote JS requested on %s/%s, got mode=%s err=%v", tc.goos, tc.goarch, mode, err)
			}
			if mc.Mode() != ModeRestricted {
				t.Fatalf("ModeController leaked out of ModeRestricted: %s", mc.Mode())
			}

			// 3. Supervisor LaunchTab and RetryTab must both fail closed into TabStateRestricted
			// and never spawn an unsandboxed child process.
			spawned := false
			b := broker.New(nil)
			sup := NewSupervisor(b, func(ctx context.Context, cfg SandboxConfig) (*exec.Cmd, error) {
				spawned = true
				return nil, errors.New("should not be called when sandbox is unavailable")
			})
			origin, err := url.Parse("https://remote.example/")
			if err != nil {
				t.Fatal(err)
			}
			mt, err := sup.LaunchTab(context.Background(), "tab-"+tc.goos, origin, nil, cfg)
			if !errors.Is(err, ErrSandboxUnavailable) {
				t.Fatalf("LaunchTab(%s/%s): expected ErrSandboxUnavailable, got %v", tc.goos, tc.goarch, err)
			}
			if st, _, _, _ := mt.Snapshot(); st != TabStateRestricted || sup.Mode() != ModeRestricted {
				t.Fatalf("LaunchTab(%s/%s): expected TabStateRestricted & ModeRestricted, got tab=%s mode=%s", tc.goos, tc.goarch, st, sup.Mode())
			}
			retried, err := sup.RetryTab(context.Background(), "tab-"+tc.goos, origin, nil, cfg)
			if !errors.Is(err, ErrSandboxUnavailable) {
				t.Fatalf("RetryTab(%s/%s): expected ErrSandboxUnavailable, got %v", tc.goos, tc.goarch, err)
			}
			if st, _, _, _ := retried.Snapshot(); st != TabStateRestricted || sup.Mode() != ModeRestricted {
				t.Fatalf("RetryTab(%s/%s): expected TabStateRestricted & ModeRestricted, got tab=%s mode=%s", tc.goos, tc.goarch, st, sup.Mode())
			}
			if spawned {
				t.Fatalf("%s/%s: command factory was invoked despite unavailable sandbox", tc.goos, tc.goarch)
			}
		})
	}
}

func TestMultiOSDefaultPermissionsAndSecretScrubbing(t *testing.T) {
	// Verify that permission defaults (P09.14) and secret scrubbing (P09.16)
	// remain strictly enforced in restricted mode across all platforms.
	origin, err := url.Parse("https://untrusted.example/")
	if err != nil {
		t.Fatal(err)
	}

	pp := policy.NewPermissionPolicy()
	allPerms := []policy.Permission{
		policy.PermissionClipboard,
		policy.PermissionCamera,
		policy.PermissionMicrophone,
		policy.PermissionGeolocation,
		policy.PermissionFileAccess,
		policy.PermissionNotifications,
	}
	for _, perm := range allPerms {
		if got := pp.Check(origin, perm); got != policy.PermissionDenied {
			t.Fatalf("permission %q defaulted to %v, want PermissionDenied", perm, got)
		}
	}

	// Synthetic DOM events must never grant user activation.
	var ua policy.UserActivationState
	if err := ua.RecordEvent(policy.EventActivation{IsTrusted: false, EventType: "click"}); !errors.Is(err, policy.ErrSyntheticUserActivation) {
		t.Fatalf("expected ErrSyntheticUserActivation, got %v", err)
	}
	if ua.Active {
		t.Fatal("synthetic event unexpectedly activated UserActivationState")
	}

	// Secret scrubbing must redact bearer tokens, cookies, API keys, and URL userinfo.
	rawCrash := strings.Join([]string{
		"Authorization: Bearer eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9",
		"Cookie: session=super-secret-cookie-value",
		"url=https://alice:hunter2@api.example.com/v1?api_key=sk-live1234567890",
	}, "\n")
	scrubbed := policy.ScrubExport("crash", rawCrash)
	for _, leaked := range []string{"eyJhbGciOi", "super-secret-cookie-value", "alice:hunter2", "sk-live1234567890"} {
		if strings.Contains(scrubbed, leaked) {
			t.Fatalf("secret %q leaked into scrubbed crash export:\n%s", leaked, scrubbed)
		}
	}

	hdrs := make(http.Header)
	hdrs.Set("Authorization", "Bearer top-secret-token-value")
	hdrs.Set("Cookie", "sid=xyz987654")
	hdrs.Set("X-API-Key", "ghp_1234567890abcdef")
	hdrs.Set("Content-Type", "application/json")
	cleanHdrs := policy.ScrubHeaders(hdrs)
	for _, k := range []string{"Authorization", "Cookie", "X-API-Key"} {
		if got := cleanHdrs.Get(k); got != "[REDACTED]" {
			t.Fatalf("header %s = %q, want [REDACTED]", k, got)
		}
	}
	if got := cleanHdrs.Get("Content-Type"); got != "application/json" {
		t.Fatalf("non-sensitive header Content-Type altered to %q", got)
	}
}
