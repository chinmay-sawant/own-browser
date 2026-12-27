package shell

import (
	"bytes"
	"context"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chinmay-sawant/own-browser/internal/policy"
	"github.com/chinmay-sawant/own-browser/internal/render"
	"github.com/chinmay-sawant/own-browser/internal/resource"
	"github.com/chinmay-sawant/ownframe"
)

func tinyPNGDataURI(t *testing.T) string {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.RGBA{R: 0x10, G: 0x80, B: 0x40, A: 0xff})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())
}

func TestLoadDocumentParsesCSPAndSecurityIndicator(t *testing.T) {
	client := resource.NewClientWithTransport(siteFunc(func(r *http.Request) (*http.Response, error) {
		hdr := http.Header{
			"Content-Type": {"text/html; charset=utf-8"},
		}
		if r.URL.Scheme == "https" {
			hdr.Add("Content-Security-Policy", "default-src 'self'; img-src 'self' https:")
			hdr.Add("Content-Security-Policy", "form-action 'self'")
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Request:    r,
			Header:     hdr,
			Body:       io.NopCloser(strings.NewReader(`<!doctype html><title>Sec</title><p>Hello</p>`)),
		}, nil
	}))

	// HTTPS document -> IndicatorSecure + parsed CSP.
	httpsURL, _ := url.Parse("https://sec.example.com/page")
	httpsEntry, _, err := loadDocument(t.Context(), client, httpsURL, false)
	if err != nil {
		t.Fatalf("loadDocument(https): %v", err)
	}
	if httpsEntry.Security != policy.IndicatorSecure {
		t.Fatalf("https Security = %q, want %q", httpsEntry.Security, policy.IndicatorSecure)
	}
	if httpsEntry.CSP == nil {
		t.Fatal("https Entry.CSP = nil, want parsed CSPPolicy")
	}
	if !httpsEntry.CSP.AllowFormAction(httpsURL, httpsURL) {
		t.Fatal("expected same-origin form-action to be allowed")
	}
	otherURL, _ := url.Parse("https://evil.example.com/steal")
	if httpsEntry.CSP.AllowFormAction(httpsURL, otherURL) {
		t.Fatal("expected cross-origin form-action to be denied")
	}

	// HTTP document -> IndicatorInsecure.
	httpURL, _ := url.Parse("http://plain.example.com/page")
	httpEntry, _, err := loadDocument(t.Context(), client, httpURL, false)
	if err != nil {
		t.Fatalf("loadDocument(http): %v", err)
	}
	if httpEntry.Security != policy.IndicatorInsecure {
		t.Fatalf("http Security = %q, want %q", httpEntry.Security, policy.IndicatorInsecure)
	}
	if httpEntry.CSP != nil {
		t.Fatalf("http Entry.CSP = %v, want nil when header absent", httpEntry.CSP)
	}

	// Embedded document -> IndicatorSecure.
	embeddedURL, _ := url.Parse(homeURL)
	embeddedEntry, _, err := loadDocument(t.Context(), client, embeddedURL, true)
	if err != nil {
		t.Fatalf("loadDocument(embedded): %v", err)
	}
	if embeddedEntry.Security != policy.IndicatorSecure {
		t.Fatalf("embedded Security = %q, want %q", embeddedEntry.Security, policy.IndicatorSecure)
	}
}

func TestStaticDocumentEnforcesInlineStyleBaseURIAndDataImgCSP(t *testing.T) {
	docURL, _ := url.Parse("https://app.example.com/dir/page.html")
	dataURI := tinyPNGDataURI(t)

	rawHTML := `<!doctype html>
<html>
<head>
  <base href="https://evil.example.com/hijack/">
  <style>body { background: red; }</style>
</head>
<body>
  <p id="styled" style="color: green">Hi</p>
  <img id="pic" src="` + dataURI + `" style="border: 1px solid red">
  <a href="next.html">Next</a>
</body>
</html>`

	// 1. Strict CSP: blocks inline style, blocks cross-origin base-uri, blocks data: img-src.
	strictResp := resource.Response{
		URL:    docURL,
		Status: http.StatusOK,
		Header: http.Header{
			"Content-Security-Policy": {
				"default-src 'self'; style-src 'self'; img-src 'self'; base-uri 'self'",
			},
		},
		Body: rawHTML,
	}
	strictEntry, strictDisc, err := staticDocument(strictResp, false)
	if err != nil {
		t.Fatalf("staticDocument(strict): %v", err)
	}
	if strictEntry.Base.String() != docURL.String() {
		t.Fatalf("strict Entry.Base = %q, want %q (cross-origin <base> must be ignored)", strictEntry.Base, docURL)
	}
	if strings.Contains(strictEntry.HTML, "background: red") {
		t.Fatalf("strict Entry.HTML kept inline <style> block: %s", strictEntry.HTML)
	}
	for _, s := range strictDisc.Stylesheets {
		if s.Inline {
			t.Fatalf("strict Discovery still contains inline stylesheet: %+v", s)
		}
	}
	if strings.Contains(strictEntry.HTML, "color: green") || strings.Contains(strictEntry.HTML, "border: 1px solid red") {
		t.Fatalf("strict Entry.HTML kept inline style attribute: %s", strictEntry.HTML)
	}
	if strings.Contains(strictEntry.HTML, "data:image/png") {
		t.Fatalf("strict Entry.HTML kept data: img src despite img-src 'self': %s", strictEntry.HTML)
	}

	// 2. Permissive CSP: allows 'unsafe-inline' style, allows data: img, allows matching base-uri.
	allowResp := resource.Response{
		URL:    docURL,
		Status: http.StatusOK,
		Header: http.Header{
			"Content-Security-Policy": {
				"style-src 'self' 'unsafe-inline'; img-src 'self' data:; base-uri https://evil.example.com",
			},
		},
		Body: rawHTML,
	}
	allowEntry, _, err := staticDocument(allowResp, false)
	if err != nil {
		t.Fatalf("staticDocument(allow): %v", err)
	}
	if allowEntry.Base.String() != "https://evil.example.com/hijack/" {
		t.Fatalf("allow Entry.Base = %q, want https://evil.example.com/hijack/", allowEntry.Base)
	}
	if !strings.Contains(allowEntry.HTML, "background: red") {
		t.Fatalf("allow Entry.HTML dropped allowed inline <style>: %s", allowEntry.HTML)
	}
	if !strings.Contains(allowEntry.HTML, "color: green") {
		t.Fatalf("allow Entry.HTML dropped allowed style attribute: %s", allowEntry.HTML)
	}
	if !strings.Contains(allowEntry.HTML, "data:image/png;base64,") {
		t.Fatalf("allow Entry.HTML dropped allowed data: img src: %s", allowEntry.HTML)
	}
}

func TestStartHostAssetsBlocksMixedContentAndCSPDisallowedSubresources(t *testing.T) {
	var networkHits atomic.Int32
	client := resource.NewClientWithTransport(siteFunc(func(r *http.Request) (*http.Response, error) {
		networkHits.Add(1)
		return &http.Response{
			StatusCode: http.StatusOK,
			Request:    r,
			Header:     http.Header{"Content-Type": {"text/css"}},
			Body:       io.NopCloser(strings.NewReader("body { color: blue; }")),
		}, nil
	}))

	h := newBrowserHost(t.Context(), RunOptions{DisableSandbox: true})
	t.Cleanup(h.close)
	h.client = client

	docURL, _ := url.Parse("https://app.example.com/index.html")
	rawHTML := `<!doctype html>
<link rel="stylesheet" href="http://insecure.example.com/mixed.css">
<link rel="stylesheet" href="https://blocked.example.com/disallowed.css">
<link rel="stylesheet" href="https://app.example.com/allowed.css">
<p>Hi</p>`

	resp := resource.Response{
		URL:    docURL,
		Status: http.StatusOK,
		Header: http.Header{
			"Content-Security-Policy": {"style-src 'self'"},
		},
		Body: rawHTML,
	}
	entry, disc, err := staticDocument(resp, false)
	if err != nil {
		t.Fatalf("staticDocument: %v", err)
	}

	h.assetGen++
	h.startHostAssets(entry, disc)
	if h.docAssets == nil {
		t.Fatal("expected docAssets to start")
	}

	got := make(map[string]resource.Completion)
	deadline := time.After(5 * time.Second)
	for len(got) < 3 {
		select {
		case comp := <-h.assets:
			got[comp.Key.URL] = comp
		case <-deadline:
			t.Fatalf("timed out waiting for asset completions; got %d/3: %+v", len(got), got)
		}
	}

	if comp := got["http://insecure.example.com/mixed.css"]; comp.Err == nil {
		t.Fatal("expected active mixed content stylesheet to be rejected")
	}
	if comp := got["https://blocked.example.com/disallowed.css"]; comp.Err == nil {
		t.Fatal("expected CSP-disallowed stylesheet to be rejected")
	}
	if comp := got["https://app.example.com/allowed.css"]; comp.Err != nil {
		t.Fatalf("expected same-origin allowed stylesheet to succeed, got err: %v", comp.Err)
	}
	if hits := networkHits.Load(); hits != 1 {
		t.Fatalf("networkHits = %d, want 1 (blocked subresources must not hit transport)", hits)
	}
}

func TestSubmitFormBlockedByCSPFormAction(t *testing.T) {
	var submitted atomic.Int32
	h := newBrowserHost(t.Context(), RunOptions{DisableSandbox: true})
	t.Cleanup(h.close)
	h.client = resource.NewClientWithTransport(siteFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == "evil.example.com" {
			submitted.Add(1)
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Request:    r,
			Header: http.Header{
				"Content-Type":            {"text/html; charset=utf-8"},
				"Content-Security-Policy": {"form-action 'self'"},
			},
			Body: io.NopCloser(strings.NewReader(`<form action="https://evil.example.com/exfil" method="post"><input name="q" value="secret"><button>Send</button></form>`)),
		}, nil
	}))

	page, err := ownframe.NewWithOptions(ownframe.Config{
		HTML:        h.composeHTML("", ""),
		StaticHTML:  true,
		Width:       800,
		Height:      600,
		RetainState: true,
		Theme:       render.DefaultTheme,
	})
	if err != nil {
		t.Fatalf("ownframe.NewWithOptions: %v", err)
	}
	h.page = page

	h.submit("https://app.example.com/form")
	select {
	case res := <-h.results:
		h.finish(context.Background(), res)
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for initial form page load")
	}

	cur, ok := h.history.Current()
	if !ok || len(cur.Forms) != 1 {
		t.Fatalf("expected 1 form on committed page, got ok=%v forms=%d", ok, len(cur.Forms))
	}

	h.submitForm(t.Context(), cur.Forms[0], defaultSubmitter(cur.Forms[0]))

	if h.message != "Form submission blocked by Content-Security-Policy" {
		t.Fatalf("h.message = %q, want %q", h.message, "Form submission blocked by Content-Security-Policy")
	}
	if h.history.Pending() {
		t.Fatal("expected blocked form submission not to start a pending navigation")
	}
	if submitted.Load() != 0 {
		t.Fatalf("evil endpoint received %d requests, want 0", submitted.Load())
	}
}

func TestBrowserHostCheckPermissionDefaultDeny(t *testing.T) {
	h := newBrowserHost(t.Context(), RunOptions{DisableSandbox: true})
	t.Cleanup(h.close)

	origin, _ := url.Parse("https://app.example.com/page")
	perms := []policy.Permission{
		policy.PermissionClipboard,
		policy.PermissionCamera,
		policy.PermissionMicrophone,
		policy.PermissionGeolocation,
		policy.PermissionFileAccess,
		policy.PermissionNotifications,
	}
	for _, perm := range perms {
		if dec := h.CheckPermission(origin, perm); dec != policy.PermissionDenied {
			t.Fatalf("CheckPermission(%s, %s) = %v, want PermissionDenied", origin, perm, dec)
		}
	}
}

func TestTabSandboxOriginNormalizationAndRouterWiring(t *testing.T) {
	cases := []struct {
		a, b string
		want bool
	}{
		{"https://example.test/a", "https://EXAMPLE.TEST:443/b", true},
		{"http://example.test:80/a", "http://example.test/b", true},
		{"https://example.test:8443/a", "https://example.test/b", false},
		{"http://example.test/a", "https://example.test/a", false},
		{"about:blank", "about:blank", false},
	}
	for _, tc := range cases {
		ua, _ := url.Parse(tc.a)
		ub, _ := url.Parse(tc.b)
		if got := sameSandboxOrigin(ua, ub); got != tc.want {
			t.Errorf("sameSandboxOrigin(%q, %q) = %v, want %v", tc.a, tc.b, got, tc.want)
		}
	}

	client := resource.NewClientWithTransport(siteFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Request:    r,
			Header:     http.Header{"Content-Type": {"text/plain"}},
			Body:       io.NopCloser(strings.NewReader("ok")),
		}, nil
	}))
	router := client.NewBrokerRouter()
	if router == nil {
		t.Fatal("Client.NewBrokerRouter() returned nil")
	}

	sb := newTabSandbox(shellRendererFactory(t), router, defaultTabSandboxConfig())
	if sb.broker == nil {
		t.Fatal("tabSandbox.broker is nil")
	}
	origin, _ := url.Parse("https://app.example.com/")
	sess, err := sb.broker.AssignDocument("tab-1", origin, nil)
	if err != nil {
		t.Fatalf("AssignDocument: %v", err)
	}
	if sess == nil || !sess.Active {
		t.Fatalf("expected active session, got %+v", sess)
	}
}
