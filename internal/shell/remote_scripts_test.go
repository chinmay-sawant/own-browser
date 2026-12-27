package shell

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/chinmay-sawant/own-browser/internal/isolation"
	"github.com/chinmay-sawant/own-browser/internal/render"
	"github.com/chinmay-sawant/own-browser/internal/renderer"
	"github.com/chinmay-sawant/own-browser/internal/resource"
	"github.com/chinmay-sawant/ownframe"
)

// TestShellRemoteScriptHelper is the re-exec'd subprocess entrypoint for remote script tests.
func TestShellRemoteScriptHelper(t *testing.T) {
	if os.Getenv("OWN_BROWSER_CHILD") != "1" {
		return
	}
	if err := renderer.Run(os.Stdin, os.Stdout); err != nil {
		os.Exit(2)
	}
	os.Exit(0)
}

func remoteScriptSandboxFactory(t *testing.T) isolation.CommandFactory {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("resolve test executable: %v", err)
	}
	return func(ctx context.Context, _ isolation.SandboxConfig) (*exec.Cmd, error) {
		return exec.CommandContext(ctx, exe, "-test.run=^TestShellRemoteScriptHelper$"), nil
	}
}

type remoteSiteTransport func(*http.Request) (*http.Response, error)

func (f remoteSiteTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func makeHTTPResp(req *http.Request, status int, contentType, body string) *http.Response {
	h := make(http.Header)
	h.Set("Content-Type", contentType)
	return &http.Response{
		StatusCode: status,
		Status:     http.StatusText(status),
		Header:     h,
		Body:       io.NopCloser(bytes.NewBufferString(body)),
		Request:    req,
	}
}

func newRemoteTestHost(t *testing.T, opts RunOptions, tr http.RoundTripper) *browserHost {
	t.Helper()
	ctx := t.Context()
	h := newBrowserHost(ctx, opts)
	t.Cleanup(h.close)

	h.client = resource.NewClientWithTransport(tr)
	if h.profile != nil && h.profile.Cookies != nil {
		h.client.UseCookies(h.profile.Cookies)
	}
	if !opts.DisableSandbox && opts.SandboxFactory != nil {
		h.sandbox = newTabSandbox(opts.SandboxFactory, h.client.NewBrokerRouter(), defaultTabSandboxConfig())
	}

	page, err := render.NewSize(ctx, h.composeHTML("", ""), 960, 640)
	if err != nil {
		t.Fatalf("render.NewSize: %v", err)
	}
	h.page = page
	page.Handle(h.handlers())
	return h
}

func navigateAndWait(t *testing.T, h *browserHost, rawURL string) {
	t.Helper()
	h.submit(rawURL)
	select {
	case res := <-h.results:
		if res.err != nil {
			t.Fatalf("load %s failed: %v", rawURL, res.err)
		}
		h.finish(t.Context(), res)
	case <-time.After(5 * time.Second):
		t.Fatalf("navigation to %s timed out", rawURL)
	}
}

func tickUntil(t *testing.T, h *browserHost, timeout time.Duration, pred func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		if err := h.onTick(t.Context()); err != nil {
			t.Fatalf("onTick: %v", err)
		}
		if pred() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("condition not met within %v (message=%q, content=%q)", timeout, h.message, contentText(t, h))
		}
		time.Sleep(15 * time.Millisecond)
	}
}

func TestShellRemoteScriptsExecuteEndToEnd(t *testing.T) {
	cfg := defaultTabSandboxConfig()
	if caps, err := isolation.ProbeSandbox(cfg); err != nil || !caps.Available {
		t.Skipf("sandbox unavailable on %s/%s: %v (%s)", runtime.GOOS, runtime.GOARCH, err, caps.UnavailableReason)
	}

	const pageHTML = `<!doctype html>
<html>
<head><meta charset="utf-8"><title>Remote App</title></head>
<body>
  <div id="inline-out">pending</div>
  <div id="ext-out">pending</div>
  <div id="timer-out">pending</div>
  <div id="mod-out">pending</div>
  <div id="fetch-out">pending</div>
  <div id="click-out">0</div>
  <button id="inc-btn" type="button">Increment</button>
  <script>
    localStorage.setItem("greeting", "hello-remote");
    document.getElementById("inline-out").textContent = "inline-ok";
  </script>
  <script src="/ext.js"></script>
  <script type="module" src="/mod.js"></script>
</body>
</html>`

	const extJS = `
document.getElementById("ext-out").textContent = "ext-ok";
let clicks = 0;
document.getElementById("inc-btn").addEventListener("click", function () {
  clicks += 1;
  document.getElementById("click-out").textContent = String(clicks);
});
setTimeout(function () {
  document.getElementById("timer-out").textContent = "timer-ok";
}, 20);
`

	const depJS = `export const label = "module-ok";`

	const modJS = `
import { label } from "/dep.js";
const stored = localStorage.getItem("greeting");
document.getElementById("mod-out").textContent = label + ":" + stored;
fetch("/api/data")
  .then(r => r.text())
  .then(txt => {
    document.getElementById("fetch-out").textContent = "fetch:" + txt;
  });
`

	tr := remoteSiteTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host != "app.test" {
			return makeHTTPResp(req, 404, "text/plain", "wrong host"), nil
		}
		switch req.URL.Path {
		case "/":
			return makeHTTPResp(req, 200, "text/html; charset=utf-8", pageHTML), nil
		case "/ext.js":
			return makeHTTPResp(req, 200, "application/javascript; charset=utf-8", extJS), nil
		case "/dep.js":
			return makeHTTPResp(req, 200, "application/javascript; charset=utf-8", depJS), nil
		case "/mod.js":
			return makeHTTPResp(req, 200, "application/javascript; charset=utf-8", modJS), nil
		case "/api/data":
			return makeHTTPResp(req, 200, "text/plain; charset=utf-8", "payload-42"), nil
		default:
			return makeHTTPResp(req, 404, "text/plain", "not found"), nil
		}
	})

	h := newRemoteTestHost(t, RunOptions{
		SandboxFactory: remoteScriptSandboxFactory(t),
	}, tr)

	navigateAndWait(t, h, "http://app.test/")

	if h.live == nil {
		t.Fatalf("expected live remote script runtime, got nil (message=%q)", h.message)
	}

	// Verify the Stop JS button is rendered in browser chrome.
	stopBox, ok := h.page.BoxByID("ob-stop-js")
	if !ok {
		t.Fatal("expected ob-stop-js button in chrome when remote scripts are active")
	}
	if stopBox.Action != "nav-stop-js" {
		t.Fatalf("ob-stop-js action = %q, want nav-stop-js", stopBox.Action)
	}

	// Wait for external script, ES module + import, timer, localStorage, and fetch to settle.
	tickUntil(t, h, 5*time.Second, func() bool {
		txt := contentText(t, h)
		return strings.Contains(txt, "inline-ok") &&
			strings.Contains(txt, "ext-ok") &&
			strings.Contains(txt, "timer-ok") &&
			strings.Contains(txt, "module-ok:hello-remote") &&
			strings.Contains(txt, "fetch:payload-42")
	})

	// Click the page's button to verify DOM addEventListener click dispatch works.
	btnBox, ok := h.page.BoxByID("inc-btn")
	if !ok {
		t.Fatal("expected #inc-btn box on remote page")
	}
	if err := h.onClick(t.Context(), btnBox); err != nil {
		t.Fatalf("onClick(#inc-btn): %v", err)
	}
	if got := contentText(t, h); !strings.Contains(got, "1") {
		t.Fatalf("expected click handler to update #click-out to 1, got content %q", got)
	}
}

func TestShellRemoteScriptsFailClosedWithoutSandbox(t *testing.T) {
	const pageHTML = `<!doctype html>
<html>
<head><meta charset="utf-8"><title>Blocked Script</title></head>
<body>
  <div id="status">static-only</div>
  <script>document.getElementById("status").textContent = "executed";</script>
</body>
</html>`

	tr := remoteSiteTransport(func(req *http.Request) (*http.Response, error) {
		return makeHTTPResp(req, 200, "text/html; charset=utf-8", pageHTML), nil
	})

	t.Run("DisableSandbox", func(t *testing.T) {
		h := newRemoteTestHost(t, RunOptions{
			DisableSandbox: true,
		}, tr)
		navigateAndWait(t, h, "http://app.test/")

		if h.live != nil {
			t.Fatal("expected fail-closed h.live == nil when sandbox is disabled")
		}
		if h.trust.VMCreations() != 0 {
			t.Fatalf("expected 0 VM creations when sandbox is disabled, got %d", h.trust.VMCreations())
		}
		if txt := contentText(t, h); !strings.Contains(txt, "static-only") || strings.Contains(txt, "executed") {
			t.Fatalf("unexpected page content: %q", txt)
		}
		if _, ok := h.page.BoxByID("ob-stop-js"); ok {
			t.Fatal("did not expect ob-stop-js button when scripts are not running")
		}
	})

	t.Run("DisableRemoteScripts", func(t *testing.T) {
		cfg := defaultTabSandboxConfig()
		if caps, err := isolation.ProbeSandbox(cfg); err != nil || !caps.Available {
			t.Skipf("sandbox unavailable on %s/%s: %v (%s)", runtime.GOOS, runtime.GOARCH, err, caps.UnavailableReason)
		}
		h := newRemoteTestHost(t, RunOptions{
			SandboxFactory:       remoteScriptSandboxFactory(t),
			DisableRemoteScripts: true,
		}, tr)
		navigateAndWait(t, h, "http://app.test/")

		if h.live != nil {
			t.Fatal("expected h.live == nil when DisableRemoteScripts is true")
		}
		if h.trust.VMCreations() != 0 {
			t.Fatalf("expected 0 VM creations when DisableRemoteScripts is true, got %d", h.trust.VMCreations())
		}
	})
}

func TestShellRemoteStopScriptsButton(t *testing.T) {
	cfg := defaultTabSandboxConfig()
	if caps, err := isolation.ProbeSandbox(cfg); err != nil || !caps.Available {
		t.Skipf("sandbox unavailable on %s/%s: %v (%s)", runtime.GOOS, runtime.GOARCH, err, caps.UnavailableReason)
	}

	const timerHTML = `<!doctype html>
<html>
<head><meta charset="utf-8"><title>Timer Page</title></head>
<body>
  <div id="count">ticks:0</div>
  <script>
    let n = 0;
    setInterval(function () {
      n += 1;
      document.getElementById("count").textContent = "ticks:" + n;
    }, 15);
  </script>
</body>
</html>`

	const staticHTML = `<!doctype html>
<html>
<head><meta charset="utf-8"><title>Next Page</title></head>
<body><p>still-responsive</p></body>
</html>`

	tr := remoteSiteTransport(func(req *http.Request) (*http.Response, error) {
		switch req.URL.Path {
		case "/timer":
			return makeHTTPResp(req, 200, "text/html; charset=utf-8", timerHTML), nil
		case "/next":
			return makeHTTPResp(req, 200, "text/html; charset=utf-8", staticHTML), nil
		default:
			return makeHTTPResp(req, 404, "text/plain", "not found"), nil
		}
	})

	h := newRemoteTestHost(t, RunOptions{
		SandboxFactory: remoteScriptSandboxFactory(t),
	}, tr)

	navigateAndWait(t, h, "http://app.test/timer")
	if h.live == nil {
		t.Fatalf("expected live runtime on /timer, got nil (message=%q)", h.message)
	}
	rt := h.live.runtime

	// Let the interval tick at least once.
	tickUntil(t, h, 3*time.Second, func() bool {
		txt := contentText(t, h)
		return strings.Contains(txt, "ticks:") && !strings.Contains(txt, "ticks:0")
	})

	stopBox, ok := h.page.BoxByID("ob-stop-js")
	if !ok || stopBox.Action != "nav-stop-js" {
		t.Fatalf("expected nav-stop-js button before stopping, got ok=%v action=%q", ok, stopBox.Action)
	}

	// Click the Stop JS button in chrome.
	if err := h.onClick(t.Context(), ownframe.Box{ID: stopBox.ID, Action: "nav-stop-js"}); err != nil {
		t.Fatalf("onClick(nav-stop-js): %v", err)
	}

	if h.live != nil {
		t.Fatal("expected h.live == nil after clicking nav-stop-js")
	}
	if !rt.Disposed() {
		t.Fatal("expected script runtime to be disposed after clicking nav-stop-js")
	}
	if h.message != "Scripts stopped" {
		t.Fatalf("h.message = %q, want %q", h.message, "Scripts stopped")
	}
	if _, ok := h.page.BoxByID("ob-stop-js"); ok {
		t.Fatal("expected ob-stop-js button to be hidden after stopping scripts")
	}

	// Content remains visible and counter does not advance on further ticks.
	frozen := contentText(t, h)
	if !strings.Contains(frozen, "ticks:") {
		t.Fatalf("expected page content to remain visible after Stop JS, got %q", frozen)
	}
	time.Sleep(50 * time.Millisecond)
	if err := h.onTick(t.Context()); err != nil {
		t.Fatalf("onTick after stop: %v", err)
	}
	if after := contentText(t, h); after != frozen {
		t.Fatalf("expected DOM to stay frozen after Stop JS: before=%q after=%q", frozen, after)
	}

	// Browser remains responsive and can navigate to another page.
	navigateAndWait(t, h, "http://app.test/next")
	if txt := contentText(t, h); !strings.Contains(txt, "still-responsive") {
		t.Fatalf("expected navigation after Stop JS to succeed, got %q", txt)
	}
}
