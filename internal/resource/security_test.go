package resource_test

import (
	"crypto/tls"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/chinmay-sawant/own-browser/internal/broker"
	"github.com/chinmay-sawant/own-browser/internal/policy"
	"github.com/chinmay-sawant/own-browser/internal/resource"
	"github.com/chinmay-sawant/own-browser/internal/session"
)

func mustURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("parse url %q: %v", raw, err)
	}
	return u
}

func TestWithCredentialsModes(t *testing.T) {
	jar := session.NewCookieJar()
	var lastCookie string
	var setCookieVal string

	client := resource.NewClientWithTransport(roundTrip(func(r *http.Request) (*http.Response, error) {
		lastCookie = r.Header.Get("Cookie")
		hdr := http.Header{"Content-Type": {"text/css; charset=utf-8"}}
		if setCookieVal != "" {
			hdr.Add("Set-Cookie", setCookieVal)
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     hdr,
			Body:       io.NopCloser(strings.NewReader("body{}")),
			Request:    r,
		}, nil
	}))
	client.UseCookies(jar)

	originA := mustURL(t, "https://a.test/page")
	assetA := mustURL(t, "https://a.test/a.css")
	assetB := mustURL(t, "https://b.test/b.css")

	// Seed cookies on both origins via same-origin requests.
	setCookieVal = "sid=a1; Path=/; Secure; SameSite=None"
	if _, err := client.FetchAsset(resource.WithSite(t.Context(), originA, false), assetA, resource.KindStylesheet, 1024); err != nil {
		t.Fatalf("seed a.test: %v", err)
	}
	setCookieVal = "sid=b1; Path=/; Secure; SameSite=None"
	if _, err := client.FetchAsset(resource.WithSite(t.Context(), assetB, false), assetB, resource.KindStylesheet, 1024); err != nil {
		t.Fatalf("seed b.test: %v", err)
	}

	// 1. CredentialsOmit: does NOT send Cookie and does NOT store Set-Cookie.
	setCookieVal = "omitted=1; Path=/; Secure; SameSite=None"
	ctxOmit := resource.WithCredentials(resource.WithSite(t.Context(), originA, false), policy.CredentialsOmit)
	if _, err := client.FetchAsset(ctxOmit, assetA, resource.KindStylesheet, 1024); err != nil {
		t.Fatalf("omit fetch: %v", err)
	}
	if lastCookie != "" {
		t.Fatalf("CredentialsOmit sent Cookie %q, want empty", lastCookie)
	}

	// Verify omitted=1 was not stored by fetching same-origin with CredentialsSameOrigin.
	setCookieVal = ""
	ctxSame := resource.WithCredentials(resource.WithSite(t.Context(), originA, false), policy.CredentialsSameOrigin)
	if _, err := client.FetchAsset(ctxSame, assetA, resource.KindStylesheet, 1024); err != nil {
		t.Fatalf("same-origin fetch: %v", err)
	}
	if lastCookie != "sid=a1" {
		t.Fatalf("CredentialsSameOrigin on same-origin sent %q, want %q", lastCookie, "sid=a1")
	}

	// 2. CredentialsSameOrigin on cross-origin: does NOT send Cookie and does NOT store Set-Cookie.
	setCookieVal = "cross_blocked=1; Path=/; Secure; SameSite=None"
	if _, err := client.FetchAsset(ctxSame, assetB, resource.KindStylesheet, 1024); err != nil {
		t.Fatalf("same-origin mode cross-origin fetch: %v", err)
	}
	if lastCookie != "" {
		t.Fatalf("CredentialsSameOrigin on cross-origin sent %q, want empty", lastCookie)
	}

	// 3. CredentialsInclude on cross-origin: sends existing SameSite=None cookie and did NOT store cross_blocked=1.
	setCookieVal = "included=1; Path=/; Secure; SameSite=None"
	ctxInclude := resource.WithCredentials(resource.WithSite(t.Context(), originA, false), policy.CredentialsInclude)
	if _, err := client.FetchAsset(ctxInclude, assetB, resource.KindStylesheet, 1024); err != nil {
		t.Fatalf("include cross-origin fetch: %v", err)
	}
	if lastCookie != "sid=b1" {
		t.Fatalf("CredentialsInclude on cross-origin sent %q, want %q", lastCookie, "sid=b1")
	}

	// Verify included=1 WAS stored.
	setCookieVal = ""
	if _, err := client.FetchAsset(ctxInclude, assetB, resource.KindStylesheet, 1024); err != nil {
		t.Fatalf("include cross-origin verify: %v", err)
	}
	if !strings.Contains(lastCookie, "included=1") {
		t.Fatalf("CredentialsInclude did not store Set-Cookie; got %q", lastCookie)
	}
}

func TestPolicyFetcherMixedContentCSPAndCORS(t *testing.T) {
	jar := session.NewCookieJar()
	var lastOrigin string
	var lastCookie string
	var lastURL string

	client := resource.NewClientWithTransport(roundTrip(func(r *http.Request) (*http.Response, error) {
		lastOrigin = r.Header.Get("Origin")
		lastCookie = r.Header.Get("Cookie")
		lastURL = r.URL.String()

		switch r.URL.String() {
		case "http://a.test/photo.png":
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"image/png"}},
				Body:       io.NopCloser(strings.NewReader("PNG")),
				Request:    r,
			}, nil
		case "https://a.test/upgraded.css":
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"text/css"}},
				Body:       io.NopCloser(strings.NewReader("h1{color:red}")),
				Request:    r,
			}, nil
		case "https://a.test/redir-bad-csp.css":
			return &http.Response{
				StatusCode: http.StatusFound,
				Header:     http.Header{"Location": {"https://evil.test/bad.css"}},
				Body:       io.NopCloser(strings.NewReader("")),
				Request:    r,
			}, nil
		case "https://evil.test/bad.css":
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"text/css"}},
				Body:       io.NopCloser(strings.NewReader("body{display:none}")),
				Request:    r,
			}, nil
		case "https://cdn.example.test/font-ok.woff2":
			return &http.Response{
				StatusCode: http.StatusOK,
				Header: http.Header{
					"Content-Type":                {"font/woff2"},
					"Access-Control-Allow-Origin": {"https://a.test"},
				},
				Body:    io.NopCloser(strings.NewReader("WOFF2")),
				Request: r,
			}, nil
		case "https://cdn.example.test/font-no-cors.woff2":
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"font/woff2"}},
				Body:       io.NopCloser(strings.NewReader("WOFF2")),
				Request:    r,
			}, nil
		case "https://a.test/redir-font-no-cors.woff2":
			return &http.Response{
				StatusCode: http.StatusFound,
				Header:     http.Header{"Location": {"https://cdn.example.test/font-no-cors.woff2"}},
				Body:       io.NopCloser(strings.NewReader("")),
				Request:    r,
			}, nil
		default:
			return &http.Response{
				StatusCode: http.StatusNotFound,
				Header:     http.Header{"Content-Type": {"text/plain"}},
				Body:       io.NopCloser(strings.NewReader("not found")),
				Request:    r,
			}, nil
		}
	}))
	client.UseCookies(jar)
	jar.SetFromHeader(mustURL(t, "https://cdn.example.test/"), []string{"cdn=secret; Path=/; Secure; SameSite=None"}, time.Now())

	docURL := mustURL(t, "https://a.test/page")
	csp, err := policy.ParseCSP("default-src 'self'; style-src 'self'; img-src 'self' http://a.test; font-src 'self' https://cdn.example.test")
	if err != nil {
		t.Fatalf("ParseCSP: %v", err)
	}
	fetcher := resource.PolicyFetcher(resource.SiteFetcher(client, docURL), docURL, csp)

	// 1. Blocks HTTP stylesheet and HTTP font on HTTPS page as active mixed content.
	if _, err := fetcher.FetchAsset(t.Context(), mustURL(t, "http://a.test/style.css"), resource.KindStylesheet, 1024); !errors.Is(err, resource.ErrBlockedMixedContent) {
		t.Fatalf("expected ErrBlockedMixedContent for HTTP stylesheet, got %v", err)
	}
	if _, err := fetcher.FetchAsset(t.Context(), mustURL(t, "http://a.test/font.woff2"), resource.KindFont, 1024); !errors.Is(err, resource.ErrBlockedMixedContent) {
		t.Fatalf("expected ErrBlockedMixedContent for HTTP font, got %v", err)
	}

	// 2. Allows passive mixed content (HTTP image) when CSP permits it.
	imgResp, err := fetcher.FetchAsset(t.Context(), mustURL(t, "http://a.test/photo.png"), resource.KindImage, 1024)
	if err != nil || string(imgResp.Body) != "PNG" {
		t.Fatalf("expected HTTP image allowed, got resp=%+v err=%v", imgResp, err)
	}

	// 3. Upgrades HTTP stylesheet to HTTPS when upgrade-insecure-requests is set.
	upgradeCSP, err := policy.ParseCSP("default-src 'self'; upgrade-insecure-requests")
	if err != nil {
		t.Fatalf("ParseCSP upgrade: %v", err)
	}
	upgradeFetcher := resource.PolicyFetcher(resource.SiteFetcher(client, docURL), docURL, upgradeCSP)
	cssResp, err := upgradeFetcher.FetchAsset(t.Context(), mustURL(t, "http://a.test:80/upgraded.css"), resource.KindStylesheet, 1024)
	if err != nil || string(cssResp.Body) != "h1{color:red}" || lastURL != "https://a.test/upgraded.css" {
		t.Fatalf("expected upgraded stylesheet to succeed, got resp=%+v lastURL=%q err=%v", cssResp, lastURL, err)
	}

	// 4. Blocks CSP-disallowed style/img/font pre-fetch.
	if _, err := fetcher.FetchAsset(t.Context(), mustURL(t, "https://evil.test/x.css"), resource.KindStylesheet, 1024); !errors.Is(err, resource.ErrBlockedCSP) {
		t.Fatalf("expected ErrBlockedCSP for disallowed stylesheet, got %v", err)
	}
	if _, err := fetcher.FetchAsset(t.Context(), mustURL(t, "https://evil.test/x.png"), resource.KindImage, 1024); !errors.Is(err, resource.ErrBlockedCSP) {
		t.Fatalf("expected ErrBlockedCSP for disallowed image, got %v", err)
	}
	if _, err := fetcher.FetchAsset(t.Context(), mustURL(t, "https://evil.test/x.woff2"), resource.KindFont, 1024); !errors.Is(err, resource.ErrBlockedCSP) {
		t.Fatalf("expected ErrBlockedCSP for disallowed font, got %v", err)
	}

	// 5. Blocks CSP-disallowed stylesheet after HTTP redirect.
	if _, err := fetcher.FetchAsset(t.Context(), mustURL(t, "https://a.test/redir-bad-csp.css"), resource.KindStylesheet, 1024); !errors.Is(err, resource.ErrBlockedCSP) {
		t.Fatalf("expected ErrBlockedCSP after redirect to evil.test, got %v", err)
	}

	// 6. Cross-origin font with valid ACAO succeeds, sends Origin header, and omits cross-origin cookies.
	lastOrigin, lastCookie = "", "not-cleared"
	fontResp, err := fetcher.FetchAsset(t.Context(), mustURL(t, "https://cdn.example.test/font-ok.woff2"), resource.KindFont, 1024)
	if err != nil || string(fontResp.Body) != "WOFF2" {
		t.Fatalf("expected cross-origin font with ACAO to succeed, got resp=%+v err=%v", fontResp, err)
	}
	if lastOrigin != "https://a.test" {
		t.Fatalf("expected Origin header https://a.test on cross-origin font, got %q", lastOrigin)
	}
	if lastCookie != "" {
		t.Fatalf("expected no Cookie header on anonymous cross-origin font, got %q", lastCookie)
	}

	// 7. Cross-origin font without ACAO is blocked by CORS (both direct and after redirect).
	if _, err := fetcher.FetchAsset(t.Context(), mustURL(t, "https://cdn.example.test/font-no-cors.woff2"), resource.KindFont, 1024); !errors.Is(err, resource.ErrBlockedCORS) {
		t.Fatalf("expected ErrBlockedCORS for cross-origin font missing ACAO, got %v", err)
	}
	if _, err := fetcher.FetchAsset(t.Context(), mustURL(t, "https://a.test/redir-font-no-cors.woff2"), resource.KindFont, 1024); !errors.Is(err, resource.ErrBlockedCORS) {
		t.Fatalf("expected ErrBlockedCORS for redirected cross-origin font missing ACAO, got %v", err)
	}
}

func TestClientNewBrokerRouterEnforcesPoliciesAcrossRedirects(t *testing.T) {
	var requested []string
	client := resource.NewClientWithTransport(roundTrip(func(r *http.Request) (*http.Response, error) {
		requested = append(requested, r.URL.String())
		tlsState := &tls.ConnectionState{}
		if r.URL.Scheme != "https" {
			tlsState = nil
		}
		switch r.URL.String() {
		case "https://a.test/redir-http.css":
			return &http.Response{
				StatusCode: http.StatusFound,
				Header:     http.Header{"Location": {"http://a.test/insecure.css"}},
				Body:       io.NopCloser(strings.NewReader("")),
				TLS:        tlsState,
				Request:    r,
			}, nil
		case "https://a.test/redir-evil.css":
			return &http.Response{
				StatusCode: http.StatusFound,
				Header:     http.Header{"Location": {"https://evil.test/blocked.css"}},
				Body:       io.NopCloser(strings.NewReader("")),
				TLS:        tlsState,
				Request:    r,
			}, nil
		case "https://a.test/redir-cdn-ok.woff2":
			return &http.Response{
				StatusCode: http.StatusMovedPermanently,
				Header:     http.Header{"Location": {"https://cdn.example.test/ok.woff2"}},
				Body:       io.NopCloser(strings.NewReader("")),
				TLS:        tlsState,
				Request:    r,
			}, nil
		case "https://cdn.example.test/ok.woff2":
			return &http.Response{
				StatusCode: http.StatusOK,
				Header: http.Header{
					"Content-Type":                {"font/woff2"},
					"Access-Control-Allow-Origin": {"https://a.test"},
				},
				Body:    io.NopCloser(strings.NewReader("WOFF2-OK")),
				TLS:     tlsState,
				Request: r,
			}, nil
		case "https://a.test/redir-cdn-nocors":
			return &http.Response{
				StatusCode: http.StatusTemporaryRedirect,
				Header:     http.Header{"Location": {"https://cdn.example.test/private"}},
				Body:       io.NopCloser(strings.NewReader("")),
				TLS:        tlsState,
				Request:    r,
			}, nil
		case "https://cdn.example.test/private":
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"secret":true}`)),
				TLS:        tlsState,
				Request:    r,
			}, nil
		case "https://a.test/redir-private-ip":
			return &http.Response{
				StatusCode: http.StatusFound,
				Header:     http.Header{"Location": {"https://127.0.0.1/secret"}},
				Body:       io.NopCloser(strings.NewReader("")),
				TLS:        tlsState,
				Request:    r,
			}, nil
		default:
			return &http.Response{
				StatusCode: http.StatusNotFound,
				Header:     http.Header{"Content-Type": {"text/plain"}},
				Body:       io.NopCloser(strings.NewReader("not found")),
				TLS:        tlsState,
				Request:    r,
			}, nil
		}
	}))

	router := client.NewBrokerRouter()
	b := broker.New(router)
	originA := mustURL(t, "https://a.test/")
	csp, err := policy.ParseCSP("default-src 'self'; style-src 'self'; font-src 'self' https://cdn.example.test; connect-src 'self' https://cdn.example.test https://127.0.0.1")
	if err != nil {
		t.Fatalf("ParseCSP: %v", err)
	}
	sess, err := b.AssignDocument("tab-1", originA, csp)
	if err != nil {
		t.Fatalf("AssignDocument: %v", err)
	}

	// 1. Redirect from HTTPS stylesheet to HTTP is blocked as active mixed content before touching HTTP.
	if _, err := router.Fetch(t.Context(), sess, broker.FetchRequest{
		URL:  "https://a.test/redir-http.css",
		Kind: policy.ResourceStyle,
	}); !errors.Is(err, policy.ErrActiveMixedContent) {
		t.Fatalf("expected ErrActiveMixedContent, got %v", err)
	}

	// 2. Redirect to CSP-disallowed origin is blocked before fetching evil.test.
	if _, err := router.Fetch(t.Context(), sess, broker.FetchRequest{
		URL:  "https://a.test/redir-evil.css",
		Kind: policy.ResourceStyle,
	}); !errors.Is(err, policy.ErrCSPBlocked) {
		t.Fatalf("expected ErrCSPBlocked, got %v", err)
	}
	for _, u := range requested {
		if strings.Contains(u, "evil.test") || strings.Contains(u, "insecure.css") {
			t.Fatalf("single-hop router should never have requested blocked redirect target %q", u)
		}
	}

	// 3. Allowed cross-origin font redirect with ACAO succeeds and reports IndicatorSecure.
	resp, err := router.Fetch(t.Context(), sess, broker.FetchRequest{
		URL:  "https://a.test/redir-cdn-ok.woff2",
		Kind: policy.ResourceFont,
	})
	if err != nil {
		t.Fatalf("expected allowed font redirect to succeed, got %v", err)
	}
	if resp.RedirectCount != 1 || string(resp.Body) != "WOFF2-OK" || resp.SecurityIndicator != policy.IndicatorSecure {
		t.Fatalf("unexpected font response: %+v", resp)
	}

	// 4. Redirect to cross-origin API without ACAO is blocked by CORS.
	if _, err := router.Fetch(t.Context(), sess, broker.FetchRequest{
		URL:  "https://a.test/redir-cdn-nocors",
		Kind: policy.ResourceFetch,
	}); !errors.Is(err, policy.ErrCORSDenied) {
		t.Fatalf("expected ErrCORSDenied on redirect without ACAO, got %v", err)
	}

	// 5. Redirect to private/loopback IP is blocked by destination SSRF validation.
	if _, err := router.Fetch(t.Context(), sess, broker.FetchRequest{
		URL:  "https://a.test/redir-private-ip",
		Kind: policy.ResourceFetch,
	}); !errors.Is(err, resource.ErrDestination) {
		t.Fatalf("expected resource.ErrDestination on redirect to 127.0.0.1, got %v", err)
	}
}

func TestIsJavaScriptMIME(t *testing.T) {
	valid := []string{
		"text/javascript",
		"application/javascript",
		"application/x-javascript",
		"text/ecmascript",
		"application/ecmascript",
		"text/javascript1.0",
		"text/javascript1.1",
		"text/javascript1.2",
		"text/javascript1.3",
		"text/javascript1.4",
		"text/javascript1.5",
		"text/jscript",
		"text/livescript",
		"text/x-ecmascript",
		"text/x-javascript",
		"application/x-ecmascript",
		"  TEXT/JAVASCRIPT  ",
		"Application/JavaScript",
	}
	for _, mt := range valid {
		if !resource.IsJavaScriptMIME(mt) {
			t.Errorf("IsJavaScriptMIME(%q) = false, want true", mt)
		}
	}

	invalid := []string{
		"",
		"text/html",
		"application/json",
		"text/plain",
		"text/css",
		"image/png",
		"application/octet-stream",
		"text/javascript2.0",
	}
	for _, mt := range invalid {
		if resource.IsJavaScriptMIME(mt) {
			t.Errorf("IsJavaScriptMIME(%q) = true, want false", mt)
		}
	}
}

func TestKindScriptAndBrokerScriptBodyCap(t *testing.T) {
	if got := resource.KindScript.String(); got != "script" {
		t.Fatalf("KindScript.String() = %q, want %q", got, "script")
	}

	bigJS := strings.Repeat("a", (2<<20)+1)
	okJS := "console.log('ok');"
	bigJSON := strings.Repeat("b", (2<<20)+1024)

	client := resource.NewClientWithTransport(roundTrip(func(r *http.Request) (*http.Response, error) {
		tlsState := &tls.ConnectionState{}
		switch r.URL.String() {
		case "https://a.test/app.js":
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"text/javascript; charset=utf-8"}},
				Body:       io.NopCloser(strings.NewReader("\xef\xbb\xbf" + okJS)),
				TLS:        tlsState,
				Request:    r,
			}, nil
		case "https://a.test/bad.js":
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"text/html"}},
				Body:       io.NopCloser(strings.NewReader("<html></html>")),
				TLS:        tlsState,
				Request:    r,
			}, nil
		case "https://a.test/huge.js":
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"application/javascript"}},
				Body:       io.NopCloser(strings.NewReader(bigJS)),
				TLS:        tlsState,
				Request:    r,
			}, nil
		case "https://a.test/data.json":
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"application/json"}},
				Body:       io.NopCloser(strings.NewReader(bigJSON)),
				TLS:        tlsState,
				Request:    r,
			}, nil
		default:
			return &http.Response{
				StatusCode: http.StatusNotFound,
				Header:     http.Header{"Content-Type": {"text/plain"}},
				Body:       io.NopCloser(strings.NewReader("not found")),
				TLS:        tlsState,
				Request:    r,
			}, nil
		}
	}))

	// FetchAsset with KindScript strips UTF-8 BOM and validates JS MIME.
	assetResp, err := client.FetchAsset(t.Context(), mustURL(t, "https://a.test/app.js"), resource.KindScript, 1024)
	if err != nil || string(assetResp.Body) != okJS {
		t.Fatalf("FetchAsset KindScript: got resp=%+v err=%v", assetResp, err)
	}
	if _, err := client.FetchAsset(t.Context(), mustURL(t, "https://a.test/bad.js"), resource.KindScript, 1024); !errors.Is(err, resource.ErrAssetMIME) {
		t.Fatalf("FetchAsset KindScript non-JS MIME: got %v, want ErrAssetMIME", err)
	}

	// NewBrokerRouter enforces 2 MiB body cap for JS responses while keeping 8 MiB maxBody for non-JS.
	router := client.NewBrokerRouter()
	b := broker.New(router)
	originA := mustURL(t, "https://a.test/")
	csp, err := policy.ParseCSP("default-src 'self'; script-src 'self'; connect-src 'self'")
	if err != nil {
		t.Fatalf("ParseCSP: %v", err)
	}
	sess, err := b.AssignDocument("tab-cap", originA, csp)
	if err != nil {
		t.Fatalf("AssignDocument: %v", err)
	}

	if _, err := router.Fetch(t.Context(), sess, broker.FetchRequest{
		URL:  "https://a.test/huge.js",
		Kind: policy.ResourceScript,
	}); !errors.Is(err, resource.ErrAssetTooLarge) {
		t.Fatalf("expected ErrAssetTooLarge for >2MiB JS script, got %v", err)
	}

	jsonResp, err := router.Fetch(t.Context(), sess, broker.FetchRequest{
		URL:  "https://a.test/data.json",
		Kind: policy.ResourceFetch,
	})
	if err != nil || len(jsonResp.Body) != len(bigJSON) {
		t.Fatalf("expected >2MiB non-JS JSON to fit within 8MiB maxBody, got len=%d err=%v", len(jsonResp.Body), err)
	}
}
