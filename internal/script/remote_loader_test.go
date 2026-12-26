package script

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/chinmay-sawant/own-browser/internal/broker"
	"github.com/chinmay-sawant/own-browser/internal/document"
	"github.com/chinmay-sawant/own-browser/internal/loop"
	"github.com/chinmay-sawant/own-browser/internal/policy"
	"github.com/chinmay-sawant/own-browser/internal/resource"
)

// hostTransport routes non-loopback test hostnames (e.g. app.example.test) to
// real httptest.NewServer instances while letting NewBrokerRouter enforce SSRF
// (which blocks raw 127.0.0.1 URLs), CSP, CORS, and redirects end-to-end.
type hostTransport map[string]*httptest.Server

func (ht hostTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	srv, ok := ht[req.URL.Host]
	if !ok {
		return nil, fmt.Errorf("unexpected host %q", req.URL.Host)
	}
	target, err := url.Parse(srv.URL)
	if err != nil {
		return nil, err
	}
	clone := req.Clone(req.Context())
	clone.URL.Scheme = target.Scheme
	clone.URL.Host = target.Host
	return srv.Client().Transport.RoundTrip(clone)
}

func remoteRuntime(t *testing.T, rawHTML string, pageURL string, transport http.RoundTripper, cspHeader string) (*Runtime, *[]Diagnostic) {
	t.Helper()
	u, err := url.Parse(pageURL)
	if err != nil {
		t.Fatalf("parse url %q: %v", pageURL, err)
	}
	var csp *policy.CSPPolicy
	if cspHeader != "" {
		csp, err = policy.ParseCSP(cspHeader)
		if err != nil {
			t.Fatalf("ParseCSP(%q): %v", cspHeader, err)
		}
	}
	router := resource.NewClientWithTransport(transport).NewBrokerRouter()
	b := broker.New(router)
	sess, err := b.AssignDocument("tab-1", u, csp)
	if err != nil {
		t.Fatalf("AssignDocument: %v", err)
	}
	doc, err := document.Parse(rawHTML)
	if err != nil {
		t.Fatalf("document.Parse: %v", err)
	}
	var diags []Diagnostic
	rt, err := NewRemoteRuntime(doc, loop.New(1, loop.NewFakeClock(time.Unix(0, 0))), nil, NewTrustPolicy(), Options{
		Page: PageOptions{
			URL:     u,
			Router:  router,
			Session: sess,
		},
		OnDiagnostic: func(d Diagnostic) {
			diags = append(diags, d)
		},
	})
	if err != nil {
		t.Fatalf("NewRemoteRuntime: %v", err)
	}
	t.Cleanup(rt.Dispose)
	return rt, &diags
}

func TestNewRemoteRuntimeFailClosed(t *testing.T) {
	u, _ := url.Parse("http://app.example.test/")
	router := resource.NewClientWithTransport(http.DefaultTransport).NewBrokerRouter()
	b := broker.New(router)
	activeSess, err := b.AssignDocument("tab-1", u, nil)
	if err != nil {
		t.Fatalf("AssignDocument: %v", err)
	}
	inactiveSess := *activeSess
	inactiveSess.Active = false

	cases := []struct {
		name string
		opts PageOptions
	}{
		{"nil router", PageOptions{URL: u, Session: activeSess}},
		{"nil session", PageOptions{URL: u, Router: router}},
		{"inactive session", PageOptions{URL: u, Router: router, Session: &inactiveSess}},
		{"nil url", PageOptions{Router: router, Session: activeSess}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tp := NewTrustPolicy()
			_, err := NewRemoteRuntime(document.New(), nil, nil, tp, Options{Page: tc.opts})
			if !errors.Is(err, ErrUntrustedScript) {
				t.Fatalf("got err=%v, want ErrUntrustedScript", err)
			}
			if tp.VMCreations() != 0 {
				t.Fatalf("VMCreations=%d, want 0", tp.VMCreations())
			}
		})
	}
}

func TestRemoteClassicScriptsOrderBaseNomodule(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		switch r.URL.Path {
		case "/assets/sync.js":
			fmt.Fprint(w, `document.getElementById("out").textContent += "sync,"; console.log("sync", !!document.getElementById("after"));`)
		case "/assets/defer.js":
			fmt.Fprint(w, `document.getElementById("out").textContent += "defer,"; console.log("defer", !!document.getElementById("after"));`)
		case "/assets/async.js":
			fmt.Fprint(w, `console.log("async");`)
		case "/assets/nomodule.js":
			fmt.Fprint(w, `console.log("nomodule-should-not-run");`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	rawHTML := `<!doctype html>
<html>
<head>
  <base href="/assets/">
</head>
<body>
  <div id="out"></div>
  <script type="text/javascript; charset=utf-8" src="sync.js"></script>
  <div id="after"></div>
  <script>document.getElementById("out").textContent += "inline,"; console.log("inline");</script>
  <script defer src="defer.js"></script>
  <script async src="async.js"></script>
  <script nomodule src="nomodule.js"></script>
  <script nomodule>console.log("inline-nomodule-should-not-run");</script>
</body>
</html>`

	rt, diags := remoteRuntime(t, rawHTML, "http://app.example.test/page.html", hostTransport{"app.example.test": srv}, "")
	rt.StartDocument(t.Context(), ExtractScripts(rt.Document()))
	settle(t, rt)

	if len(*diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", *diags)
	}
	entries := rt.Console().Entries()
	joined := strings.Join(entries, "\n")
	if strings.Contains(joined, "nomodule") {
		t.Fatalf("nomodule script executed: %v", entries)
	}
	for _, want := range []string{"sync false", "inline", "defer true", "async"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("console missing %q; got %v", want, entries)
		}
	}
	outEl := rt.Document().GetElementByID("out")
	if outEl == nil {
		t.Fatal("missing #out element")
	}
	if got := outEl.TextContent(); got != "sync,inline,defer," {
		t.Fatalf("#out textContent = %q, want %q", got, "sync,inline,defer,")
	}
}

func TestRemoteESModulesImportMapAndImportMeta(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/javascript")
		switch r.URL.Path {
		case "/js/main.js":
			fmt.Fprint(w, `
import { greet } from "greeter";
import { suffix } from "utils/fmt.js";
console.log(greet("world") + suffix);
console.log("meta:" + import.meta.url);
document.getElementById("msg").textContent = greet("module");
`)
		case "/vendor/greeter.js":
			fmt.Fprint(w, `export function greet(name) { return "hello " + name; }`)
		case "/vendor/utils/fmt.js":
			fmt.Fprint(w, `export const suffix = "!";`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	rawHTML := `<!doctype html>
<html>
<head>
  <script type="importmap">
  {
    "imports": {
      "greeter": "/vendor/greeter.js",
      "utils/": "/vendor/utils/"
    }
  }
  </script>
</head>
<body>
  <div id="msg"></div>
  <script type="module" src="/js/main.js"></script>
</body>
</html>`

	rt, diags := remoteRuntime(t, rawHTML, "http://app.example.test/index.html", hostTransport{"app.example.test": srv}, "")
	rt.StartDocument(t.Context(), ExtractScripts(rt.Document()))
	settle(t, rt)

	if len(*diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", *diags)
	}
	checkLog(t, rt, "hello world!", "meta:http://app.example.test/js/main.js")
	if got := rt.Document().GetElementByID("msg").TextContent(); got != "hello module" {
		t.Fatalf("#msg = %q, want %q", got, "hello module")
	}
}

func TestRemoteCrossOriginESModuleCORS(t *testing.T) {
	pageSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	defer pageSrv.Close()

	cdnSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/javascript")
		switch r.URL.Path {
		case "/blocked.js":
			// No Access-Control-Allow-Origin header.
			fmt.Fprint(w, `console.log("blocked-mod-ran");`)
		case "/allowed.js":
			w.Header().Set("Access-Control-Allow-Origin", "http://app.example.test")
			fmt.Fprint(w, `console.log("allowed-mod-ran");`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer cdnSrv.Close()

	rawHTML := `<!doctype html>
<html><body>
  <script type="module" src="http://cdn.example.test/blocked.js"></script>
  <script type="module" src="http://cdn.example.test/allowed.js"></script>
</body></html>`

	ht := hostTransport{
		"app.example.test": pageSrv,
		"cdn.example.test": cdnSrv,
	}
	rt, diags := remoteRuntime(t, rawHTML, "http://app.example.test/", ht, "")
	rt.StartDocument(t.Context(), ExtractScripts(rt.Document()))
	settle(t, rt)

	checkLog(t, rt, "allowed-mod-ran")
	if len(*diags) != 1 {
		t.Fatalf("expected 1 diagnostic for CORS-blocked module, got %+v", *diags)
	}
}

func TestRemoteCrossOriginClassicScriptNoCORSAndCORS(t *testing.T) {
	pageSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	defer pageSrv.Close()

	cdnSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/javascript")
		switch r.URL.Path {
		case "/nocors.js":
			// No ACAO header: allowed for classic <script> without crossorigin.
			fmt.Fprint(w, `console.log("nocors-ran");`)
		case "/cors-denied.js":
			// No ACAO header: blocked for classic <script crossorigin="anonymous">.
			fmt.Fprint(w, `console.log("cors-denied-ran");`)
		case "/cors-allowed.js":
			w.Header().Set("Access-Control-Allow-Origin", "*")
			fmt.Fprint(w, `console.log("cors-allowed-ran");`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer cdnSrv.Close()

	rawHTML := `<!doctype html>
<html><body>
  <script src="http://cdn.example.test/nocors.js"></script>
  <script crossorigin="anonymous" src="http://cdn.example.test/cors-denied.js"></script>
  <script crossorigin="anonymous" src="http://cdn.example.test/cors-allowed.js"></script>
</body></html>`

	ht := hostTransport{
		"app.example.test": pageSrv,
		"cdn.example.test": cdnSrv,
	}
	rt, diags := remoteRuntime(t, rawHTML, "http://app.example.test/", ht, "")
	rt.StartDocument(t.Context(), ExtractScripts(rt.Document()))
	settle(t, rt)

	checkLog(t, rt, "nocors-ran", "cors-allowed-ran")
	if len(*diags) != 1 {
		t.Fatalf("expected 1 diagnostic for crossorigin=anonymous without ACAO, got %+v", *diags)
	}
}

func TestRemoteCSPScriptSrcBlocksInlineAndCrossOriginAndRedirect(t *testing.T) {
	evilSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/javascript")
		w.Header().Set("Access-Control-Allow-Origin", "*")
		fmt.Fprint(w, `console.log("evil-ran");`)
	}))
	defer evilSrv.Close()

	pageSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok.js":
			w.Header().Set("Content-Type", "application/javascript")
			fmt.Fprint(w, `console.log("self-ok");`)
		case "/redir.js":
			http.Redirect(w, r, "http://evil.example.test/evil.js", http.StatusFound)
		default:
			http.NotFound(w, r)
		}
	}))
	defer pageSrv.Close()

	rawHTML := `<!doctype html>
<html><body>
  <script>console.log("inline-blocked");</script>
  <script type="module">console.log("inline-mod-blocked");</script>
  <script src="http://evil.example.test/evil.js"></script>
  <script src="/redir.js"></script>
  <script src="/ok.js"></script>
</body></html>`

	ht := hostTransport{
		"app.example.test":  pageSrv,
		"evil.example.test": evilSrv,
	}
	rt, diags := remoteRuntime(t, rawHTML, "http://app.example.test/", ht, "script-src 'self'")
	rt.StartDocument(t.Context(), ExtractScripts(rt.Document()))
	settle(t, rt)

	checkLog(t, rt, "self-ok")
	if len(*diags) < 4 {
		t.Fatalf("expected >=4 CSP diagnostics (inline classic, inline module, cross-origin, redirect), got %d: %+v", len(*diags), *diags)
	}
}

func TestRemoteFetchEnforcesCORSAndConnectSrcCSP(t *testing.T) {
	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/no-cors":
			fmt.Fprint(w, `{"ok":false}`)
		case "/with-cors":
			w.Header().Set("Access-Control-Allow-Origin", "*")
			fmt.Fprint(w, `{"ok":true}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer apiSrv.Close()

	deniedSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Access-Control-Allow-Origin", "*")
		fmt.Fprint(w, `{"denied":true}`)
	}))
	defer deniedSrv.Close()

	pageSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/app.js":
			w.Header().Set("Content-Type", "application/javascript")
			fmt.Fprint(w, `(async () => {
  const s = await fetch("/same");
  console.log("same", s.status, await s.text());
  const ok = await fetch("http://api.example.test/with-cors");
  console.log("cors-ok", ok.status, (await ok.json()).ok);
  try {
    await fetch("http://api.example.test/no-cors");
    console.log("cors-block-unexpected");
  } catch (e) {
    console.log("cors-blocked");
  }
  try {
    await fetch("http://denied.example.test/secret");
    console.log("csp-block-unexpected");
  } catch (e) {
    console.log("csp-blocked");
  }
})();`)
		case "/same":
			w.Header().Set("Content-Type", "text/plain")
			fmt.Fprint(w, "local-data")
		default:
			http.NotFound(w, r)
		}
	}))
	defer pageSrv.Close()

	ht := hostTransport{
		"app.example.test":    pageSrv,
		"api.example.test":    apiSrv,
		"denied.example.test": deniedSrv,
	}
	csp := "script-src 'self'; connect-src 'self' http://api.example.test"
	rawHTML := `<!doctype html><html><body><script src="/app.js"></script></body></html>`
	rt, diags := remoteRuntime(t, rawHTML, "http://app.example.test/", ht, csp)
	rt.StartDocument(t.Context(), ExtractScripts(rt.Document()))
	settle(t, rt)

	if len(*diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", *diags)
	}
	checkLog(t, rt, "same 200 local-data", "cors-ok 200 true", "cors-blocked", "csp-blocked")
}
