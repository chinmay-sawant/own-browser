package policy

import (
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func mustParseURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("parse url %q: %v", raw, err)
	}
	return u
}

func TestOriginCheckDocumentReadsAndFrames(t *testing.T) {
	a := mustParseURL(t, "https://a.test:443/doc1")
	aSame := mustParseURL(t, "https://a.test/doc2")
	b := mustParseURL(t, "https://b.test/doc1")
	aHTTP := mustParseURL(t, "http://a.test/doc1")

	if err := CheckDocumentRead(a, aSame); err != nil {
		t.Fatalf("expected same-origin document read to succeed, got %v", err)
	}
	if err := CheckDocumentRead(a, b); !errors.Is(err, ErrCrossOriginDenied) {
		t.Fatalf("expected ErrCrossOriginDenied for cross-origin read, got %v", err)
	}
	if err := CheckDocumentRead(a, aHTTP); !errors.Is(err, ErrCrossOriginDenied) {
		t.Fatalf("expected ErrCrossOriginDenied for scheme mismatch, got %v", err)
	}

	// Navigation checks
	if err := CheckNavigation(a, b); err != nil {
		t.Fatalf("expected https navigation to succeed, got %v", err)
	}
	if err := CheckNavigation(a, mustParseURL(t, "about:blank")); err != nil {
		t.Fatalf("expected about:blank navigation to succeed, got %v", err)
	}
	for _, bad := range []string{"javascript:alert(1)", "file:///etc/passwd", "data:text/html,hi"} {
		if err := CheckNavigation(a, mustParseURL(t, bad)); !errors.Is(err, ErrDisallowedNavigation) {
			t.Fatalf("expected ErrDisallowedNavigation for %q, got %v", bad, err)
		}
	}

	// Frames disabled by default
	var fp FramePolicy
	if err := fp.AllowFrame(a, aSame); !errors.Is(err, ErrFramesDisabled) {
		t.Fatalf("expected frames disabled by default, got %v", err)
	}
}

func TestCORSModesPreflightAndFiltering(t *testing.T) {
	originA := mustParseURL(t, "https://a.test/app")
	targetB := mustParseURL(t, "https://b.test/api/data")
	targetA := mustParseURL(t, "https://a.test/api/data")

	// 1. Denied cross-origin read (missing ACAO)
	_, err := FilterCORSResponse(CORSRequest{
		Origin: originA,
		Target: targetB,
		Method: http.MethodGet,
		Mode:   CORSModeCORS,
	}, CORSResponse{
		StatusCode: 200,
		Headers:    http.Header{"Content-Type": {"application/json"}},
		Body:       []byte(`{"secret":true}`),
	})
	if !errors.Is(err, ErrCORSDenied) {
		t.Fatalf("expected ErrCORSDenied for missing ACAO, got %v", err)
	}

	// 2. Allowed cross-origin read + response header filtering
	resp, err := FilterCORSResponse(CORSRequest{
		Origin: originA,
		Target: targetB,
		Method: http.MethodGet,
		Mode:   CORSModeCORS,
	}, CORSResponse{
		StatusCode: 200,
		Headers: http.Header{
			"Access-Control-Allow-Origin":   {"https://a.test"},
			"Access-Control-Expose-Headers": {"X-Request-Id"},
			"Content-Type":                  {"application/json"},
			"X-Request-Id":                  {"req-42"},
			"X-Internal-Secret":             {"hidden"},
			"Set-Cookie":                    {"sid=secret"},
		},
		Body: []byte(`{"ok":true}`),
	})
	if err != nil {
		t.Fatalf("expected allowed CORS read, got %v", err)
	}
	if !resp.Readable || resp.Opaque || resp.StatusCode != 200 || string(resp.Body) != `{"ok":true}` {
		t.Fatalf("unexpected filtered CORS response: %+v", resp)
	}
	if resp.Headers.Get("X-Request-Id") != "req-42" {
		t.Fatalf("expected exposed header X-Request-Id, got %v", resp.Headers)
	}
	if resp.Headers.Get("X-Internal-Secret") != "" || resp.Headers.Get("Set-Cookie") != "" {
		t.Fatalf("unexpected unexposed/forbidden headers leaked: %v", resp.Headers)
	}

	// 3. Missing credentials permission when CredentialsInclude
	_, err = FilterCORSResponse(CORSRequest{
		Origin:      originA,
		Target:      targetB,
		Method:      http.MethodGet,
		Mode:        CORSModeCORS,
		Credentials: CredentialsInclude,
	}, CORSResponse{
		StatusCode: 200,
		Headers:    http.Header{"Access-Control-Allow-Origin": {"https://a.test"}},
	})
	if !errors.Is(err, ErrCORSMissingCredentials) {
		t.Fatalf("expected ErrCORSMissingCredentials, got %v", err)
	}

	// 4. Disallowed wildcard credentials
	_, err = FilterCORSResponse(CORSRequest{
		Origin:      originA,
		Target:      targetB,
		Method:      http.MethodGet,
		Mode:        CORSModeCORS,
		Credentials: CredentialsInclude,
	}, CORSResponse{
		StatusCode: 200,
		Headers: http.Header{
			"Access-Control-Allow-Origin":      {"*"},
			"Access-Control-Allow-Credentials": {"true"},
		},
	})
	if !errors.Is(err, ErrCORSWildcardCredentials) {
		t.Fatalf("expected ErrCORSWildcardCredentials, got %v", err)
	}

	// 5. no-cors mode produces opaque response
	opaque, err := FilterCORSResponse(CORSRequest{
		Origin: originA,
		Target: targetB,
		Method: http.MethodGet,
		Mode:   CORSModeNoCORS,
	}, CORSResponse{
		StatusCode: 200,
		Headers:    http.Header{"Content-Type": {"text/plain"}},
		Body:       []byte("secret"),
	})
	if err != nil {
		t.Fatalf("no-cors should return opaque response without error, got %v", err)
	}
	if opaque.Readable || !opaque.Opaque || opaque.StatusCode != 0 || len(opaque.Body) != 0 {
		t.Fatalf("expected opaque response, got %+v", opaque)
	}

	// 6. same-origin mode rejects cross-origin, allows same-origin (and strips Set-Cookie)
	if _, err := FilterCORSResponse(CORSRequest{
		Origin: originA,
		Target: targetB,
		Mode:   CORSModeSameOrigin,
	}, CORSResponse{StatusCode: 200}); !errors.Is(err, ErrCORSDenied) {
		t.Fatalf("expected ErrCORSDenied for same-origin mode cross-origin target, got %v", err)
	}
	sameResp, err := FilterCORSResponse(CORSRequest{
		Origin: originA,
		Target: targetA,
		Mode:   CORSModeSameOrigin,
	}, CORSResponse{
		StatusCode: 200,
		Headers:    http.Header{"Set-Cookie": {"a=1"}, "X-App": {"ok"}},
		Body:       []byte("ok"),
	})
	if err != nil || sameResp.Headers.Get("Set-Cookie") != "" || sameResp.Headers.Get("X-App") != "ok" {
		t.Fatalf("unexpected same-origin response: %+v err=%v", sameResp, err)
	}

	// 7. Preflight detection and validation
	putReq := CORSRequest{
		Origin: originA,
		Target: targetB,
		Method: http.MethodPut,
		Headers: http.Header{
			"X-Custom":     {"1"},
			"Content-Type": {"application/json"},
		},
		Mode:        CORSModeCORS,
		Credentials: CredentialsInclude,
	}
	if !NeedsPreflight(putReq) {
		t.Fatal("expected PUT with custom header to require preflight")
	}
	pfHeaders, err := BuildPreflightHeaders(putReq)
	if err != nil {
		t.Fatalf("BuildPreflightHeaders: %v", err)
	}
	if pfHeaders.Get("Access-Control-Request-Method") != "PUT" {
		t.Fatalf("unexpected ACRM: %q", pfHeaders.Get("Access-Control-Request-Method"))
	}
	if pfHeaders.Get("Access-Control-Request-Headers") != "content-type, x-custom" {
		t.Fatalf("unexpected ACRH: %q", pfHeaders.Get("Access-Control-Request-Headers"))
	}
	if err := ValidatePreflight(putReq, 204, http.Header{
		"Access-Control-Allow-Origin":      {"https://a.test"},
		"Access-Control-Allow-Credentials": {"true"},
		"Access-Control-Allow-Methods":     {"PUT, DELETE"},
		"Access-Control-Allow-Headers":     {"Content-Type, X-Custom"},
	}); err != nil {
		t.Fatalf("expected valid preflight, got %v", err)
	}
	if err := ValidatePreflight(putReq, 204, http.Header{
		"Access-Control-Allow-Origin":      {"*"},
		"Access-Control-Allow-Credentials": {"true"},
		"Access-Control-Allow-Methods":     {"PUT"},
		"Access-Control-Allow-Headers":     {"Content-Type, X-Custom"},
	}); !errors.Is(err, ErrCORSWildcardCredentials) {
		t.Fatalf("expected wildcard credentials rejection in preflight, got %v", err)
	}
}

func TestCSPDirectivesAndFailClosed(t *testing.T) {
	doc := mustParseURL(t, "https://a.test/page")
	sameScript := mustParseURL(t, "https://a.test/app.js")
	cdnScript := mustParseURL(t, "https://cdn.example.test/lib.js")
	evilScript := mustParseURL(t, "https://evil.test/x.js")
	imgData := mustParseURL(t, "data:image/png;base64,AA==")

	pol, err := ParseCSP("default-src 'none'; script-src 'self' https://cdn.example.test; style-src 'self' 'unsafe-inline'; img-src 'self' data:; connect-src 'self'")
	if err != nil {
		t.Fatalf("ParseCSP: %v", err)
	}
	if !pol.Enforceable {
		t.Fatalf("expected enforceable CSP, got reason: %s", pol.UnsupportedReason)
	}
	if err := AllowRemoteScript(pol, doc, sameScript); err != nil {
		t.Fatalf("expected same-origin script allowed, got %v", err)
	}
	if err := AllowRemoteScript(pol, doc, cdnScript); err != nil {
		t.Fatalf("expected cdn script allowed, got %v", err)
	}
	if err := AllowRemoteScript(pol, doc, evilScript); !errors.Is(err, ErrCSPBlocked) {
		t.Fatalf("expected evil script blocked, got %v", err)
	}
	if pol.Allow(CSPDirectiveScriptSrc, doc, nil, true) {
		t.Fatal("expected inline script blocked without 'unsafe-inline'")
	}
	if !pol.Allow(CSPDirectiveStyleSrc, doc, nil, true) {
		t.Fatal("expected inline style allowed with 'unsafe-inline'")
	}
	if !pol.Allow(CSPDirectiveImgSrc, doc, imgData, false) {
		t.Fatal("expected data: image allowed by img-src")
	}
	if pol.Allow(CSPDirectiveFontSrc, doc, sameScript, false) {
		t.Fatal("expected font-src to fall back to default-src 'none'")
	}

	// Unenforceable policy (e.g., unsupported directive or nonce/strict-dynamic) MUST fail closed!
	unenforceable, err := ParseCSP("script-src 'strict-dynamic' 'nonce-abc123'")
	if err != nil {
		t.Fatalf("ParseCSP unenforceable: %v", err)
	}
	if unenforceable.Enforceable {
		t.Fatal("expected strict-dynamic/nonce policy to be marked unenforceable")
	}
	if err := AllowRemoteScript(unenforceable, doc, sameScript); !errors.Is(err, ErrCSPUnenforceable) {
		t.Fatalf("expected fail-closed ErrCSPUnenforceable, got %v", err)
	}
	if err := RequireEnforceableCSP(unenforceable); !errors.Is(err, ErrCSPUnenforceable) {
		t.Fatalf("expected RequireEnforceableCSP to fail closed, got %v", err)
	}
}

func TestParseCSPHeadersIntersectionAndDirectives(t *testing.T) {
	doc := mustParseURL(t, "https://a.test/page")
	sameImg := mustParseURL(t, "https://a.test/logo.png")
	cdnImg := mustParseURL(t, "https://cdn.example.test/pic.png")
	otherImg := mustParseURL(t, "https://other.test/pic.png")

	// Empty / whitespace headers return nil, nil
	if pol, err := ParseCSPHeaders([]string{"", " ,  "}); err != nil || pol != nil {
		t.Fatalf("expected nil policy for empty headers, got pol=%v err=%v", pol, err)
	}

	// Multiple headers + comma-separated policies intersect
	pol, err := ParseCSPHeaders([]string{
		"default-src 'self' https://cdn.example.test https://other.test, img-src 'self' https://cdn.example.test",
		"img-src https://cdn.example.test; object-src 'none'; media-src 'self'; frame-src 'none'; child-src 'none'; worker-src 'none'; manifest-src 'self'; frame-ancestors 'none'; report-uri /csp; report-to default",
	})
	if err != nil {
		t.Fatalf("ParseCSPHeaders: %v", err)
	}
	if pol == nil || !pol.Enforceable {
		t.Fatalf("expected enforceable intersected policy, got %+v", pol)
	}
	if !pol.Allow(CSPDirectiveImgSrc, doc, cdnImg, false) {
		t.Fatal("expected cdnImg allowed by intersection of all policies")
	}
	if pol.Allow(CSPDirectiveImgSrc, doc, sameImg, false) {
		t.Fatal("expected sameImg denied because second header only allows cdn.example.test")
	}
	if pol.Allow(CSPDirectiveImgSrc, doc, otherImg, false) {
		t.Fatal("expected otherImg denied by intersection")
	}

	// Unenforceable secondary policy fails closed for the entire set
	badSet, err := ParseCSPHeaders([]string{
		"default-src 'self'",
		"script-src 'nonce-xyz'",
	})
	if err != nil {
		t.Fatalf("ParseCSPHeaders badSet: %v", err)
	}
	if badSet.Enforceable {
		t.Fatal("expected combined policy to be unenforceable when any policy is unenforceable")
	}
	if err := RequireEnforceableCSP(badSet); !errors.Is(err, ErrCSPUnenforceable) {
		t.Fatalf("expected ErrCSPUnenforceable, got %v", err)
	}
	if err := AllowRemoteScript(badSet, doc, mustParseURL(t, "https://a.test/app.js")); !errors.Is(err, ErrCSPUnenforceable) {
		t.Fatalf("expected ErrCSPUnenforceable for remote script, got %v", err)
	}
	if badSet.Allow(CSPDirectiveScriptSrc, doc, mustParseURL(t, "https://a.test/app.js"), false) {
		t.Fatal("expected Allow(script-src) to fail closed on unenforceable policy set")
	}
	if !badSet.Allow(CSPDirectiveImgSrc, doc, sameImg, false) {
		t.Fatal("expected img-src to remain usable when only script-src has unsupported nonce expression")
	}
}

func TestRealWorldCSPHeaders(t *testing.T) {
	// 1. YouTube: dual CSP headers with require-trusted-types-for + strict-dynamic/nonce with https:/http:/'unsafe-inline' fallback
	ytDoc := mustParseURL(t, "https://www.youtube.com/")
	ytScript := mustParseURL(t, "https://www.youtube.com/s/desktop/10f48ce7/jsbin/spf.vflset/spf.js")
	ytPol, err := ParseCSPHeaders([]string{
		"require-trusted-types-for 'script'",
		"base-uri 'self';object-src 'none';script-src 'nonce--ETJcvQ-IRNCm-ddQBe6ew' 'unsafe-inline' 'strict-dynamic' https: http: 'unsafe-eval';report-uri https://csp.withgoogle.com/csp/youtube_main/strict",
	})
	if err != nil {
		t.Fatalf("ParseCSPHeaders(youtube): %v", err)
	}
	if !ytPol.Enforceable {
		t.Fatalf("expected YouTube CSP to be enforceable, got reason: %s", ytPol.UnsupportedReason)
	}
	if err := AllowRemoteScript(ytPol, ytDoc, ytScript); err != nil {
		t.Fatalf("expected YouTube script allowed, got %v", err)
	}
	if !ytPol.AllowInlineScript(ytDoc, "-ETJcvQ-IRNCm-ddQBe6ew", "var ytInitialData = {};") {
		t.Fatal("expected YouTube inline script allowed")
	}

	// 2. Go Docs: sha256 inline hashes alongside host allowlist
	goDoc := mustParseURL(t, "https://go.dev/doc/effective_go")
	goScript := mustParseURL(t, "https://go.dev/js/site.js")
	evilScript := mustParseURL(t, "https://evil.test/x.js")
	goPol, err := ParseCSPHeaders([]string{
		"connect-src 'self' www.google-analytics.com ; default-src 'self' ; font-src 'self' fonts.googleapis.com fonts.gstatic.com data: ; frame-ancestors 'self' ; frame-src 'self' www.youtube.com ; img-src 'self' data: * ; object-src 'none' ; script-src 'self' 'sha256-47DEQpj8HBSa+/TImW+5JCeuQeRkm5NMpJWZG3hSuFU=' www.google.com www.googletagmanager.com ; style-src 'self' 'unsafe-inline' fonts.googleapis.com ;",
	})
	if err != nil {
		t.Fatalf("ParseCSPHeaders(go.dev): %v", err)
	}
	if !goPol.Enforceable {
		t.Fatalf("expected go.dev CSP to be enforceable, got reason: %s", goPol.UnsupportedReason)
	}
	if err := AllowRemoteScript(goPol, goDoc, goScript); err != nil {
		t.Fatalf("expected go.dev same-origin script allowed, got %v", err)
	}
	if err := AllowRemoteScript(goPol, goDoc, evilScript); !errors.Is(err, ErrCSPBlocked) {
		t.Fatalf("expected evil.test script blocked on go.dev, got %v", err)
	}
	// Empty string has SHA-256 47DEQpj8HBSa+/TImW+5JCeuQeRkm5NMpJWZG3hSuFU=
	if !goPol.AllowInlineScript(goDoc, "", "") {
		t.Fatal("expected inline script matching sha256 hash to be allowed")
	}
	if goPol.AllowInlineScript(goDoc, "", "alert(1)") {
		t.Fatal("expected unhashed inline script to be blocked without 'unsafe-inline'")
	}

	// 3. Wikipedia: 'unsafe-eval', blob:, host allowlist, report-uri, report-to
	wikiDoc := mustParseURL(t, "https://en.wikipedia.org/wiki/Portable_Network_Graphics")
	wikiScript := mustParseURL(t, "https://en.wikipedia.org/w/load.php?modules=startup")
	wikiPol, err := ParseCSPHeaders([]string{
		"script-src 'unsafe-eval' blob: 'self' *.wikimedia.org *.wikipedia.org 'unsafe-inline'; default-src 'self' data: blob: upload.wikimedia.org; style-src 'self' data: blob: 'unsafe-inline'; object-src 'none'; report-uri /w/api.php?action=cspreport&format=json; report-to csp-report-to-endpoint",
	})
	if err != nil {
		t.Fatalf("ParseCSPHeaders(wikipedia): %v", err)
	}
	if !wikiPol.Enforceable {
		t.Fatalf("expected Wikipedia CSP to be enforceable, got reason: %s", wikiPol.UnsupportedReason)
	}
	if err := AllowRemoteScript(wikiPol, wikiDoc, wikiScript); err != nil {
		t.Fatalf("expected Wikipedia script allowed, got %v", err)
	}
	if err := AllowRemoteScript(wikiPol, wikiDoc, evilScript); !errors.Is(err, ErrCSPBlocked) {
		t.Fatalf("expected evil.test script blocked on Wikipedia, got %v", err)
	}
}

func TestCSPFormActionBaseURIAndUpgradeInsecureRequests(t *testing.T) {
	doc := mustParseURL(t, "https://a.test/form")
	sameTarget := mustParseURL(t, "https://a.test/submit")
	otherTarget := mustParseURL(t, "https://b.test/submit")

	// form-action and base-uri do NOT fall back to default-src
	defaultNone, err := ParseCSP("default-src 'none'")
	if err != nil {
		t.Fatalf("ParseCSP: %v", err)
	}
	if !defaultNone.AllowFormAction(doc, otherTarget) {
		t.Fatal("form-action must not fall back to default-src")
	}
	if !defaultNone.AllowBaseURI(doc, otherTarget) {
		t.Fatal("base-uri must not fall back to default-src")
	}

	// Explicit form-action and base-uri with intersection
	pol, err := ParseCSPHeaders([]string{
		"form-action 'self' https://b.test; base-uri 'self'",
		"form-action 'self'; upgrade-insecure-requests",
	})
	if err != nil {
		t.Fatalf("ParseCSPHeaders: %v", err)
	}
	if !pol.AllowFormAction(doc, sameTarget) {
		t.Fatal("expected same-origin form-action allowed")
	}
	if pol.AllowFormAction(doc, otherTarget) {
		t.Fatal("expected cross-origin form-action blocked by second policy")
	}
	if !pol.AllowBaseURI(doc, sameTarget) {
		t.Fatal("expected same-origin base-uri allowed")
	}
	if pol.AllowBaseURI(doc, otherTarget) {
		t.Fatal("expected cross-origin base-uri blocked")
	}

	// Unenforceable policy fails closed on AllowFormAction and AllowBaseURI
	badPol, _ := ParseCSP("script-src 'strict-dynamic'")
	if badPol.AllowFormAction(doc, sameTarget) || badPol.AllowBaseURI(doc, sameTarget) {
		t.Fatal("expected unenforceable policy to fail closed on form-action and base-uri")
	}

	// UpgradeInsecureRequests and UpgradeURL
	if !pol.UpgradeInsecureRequests() {
		t.Fatal("expected UpgradeInsecureRequests() to be true when set in extra policy")
	}
	if defaultNone.UpgradeInsecureRequests() {
		t.Fatal("expected UpgradeInsecureRequests() to be false when absent")
	}

	upgraded := pol.UpgradeURL(mustParseURL(t, "http://a.test:80/style.css?v=1"))
	if upgraded.String() != "https://a.test/style.css?v=1" {
		t.Fatalf("expected upgraded URL without :80, got %q", upgraded.String())
	}
	upgradedPort := pol.UpgradeURL(mustParseURL(t, "http://a.test:8080/style.css"))
	if upgradedPort.String() != "https://a.test:8080/style.css" {
		t.Fatalf("expected non-80 port preserved, got %q", upgradedPort.String())
	}
	httpsURL := mustParseURL(t, "https://a.test/ok.css")
	if got := pol.UpgradeURL(httpsURL); got != httpsURL {
		t.Fatalf("expected https URL returned unchanged, got %v", got)
	}
	httpURL := mustParseURL(t, "http://a.test/plain.css")
	if got := defaultNone.UpgradeURL(httpURL); got != httpURL {
		t.Fatalf("expected http URL unchanged when directive absent, got %v", got)
	}
}

func TestMixedContentAndTLSSecurityIndicator(t *testing.T) {
	httpsDoc := mustParseURL(t, "https://a.test/page")
	httpScript := mustParseURL(t, "http://a.test/app.js")
	httpStyle := mustParseURL(t, "http://a.test/app.css")
	httpFont := mustParseURL(t, "http://a.test/font.woff2")
	httpFetch := mustParseURL(t, "http://a.test/api")
	httpsScript := mustParseURL(t, "https://a.test/app.js")

	for _, tc := range []struct {
		u    *url.URL
		kind ResourceKind
	}{
		{httpScript, ResourceScript},
		{httpStyle, ResourceStyle},
		{httpFont, ResourceFont},
		{httpFetch, ResourceFetch},
		{httpFetch, ResourceXHR},
	} {
		if err := CheckMixedContent(httpsDoc, tc.u, tc.kind); !errors.Is(err, ErrActiveMixedContent) {
			t.Fatalf("expected active mixed content block for %s, got %v", tc.kind, err)
		}
	}
	if err := CheckMixedContent(httpsDoc, httpsScript, ResourceScript); err != nil {
		t.Fatalf("expected https script allowed on https doc, got %v", err)
	}

	// Invalid TLS chain fails with trusted error indicator
	ind, err := EvaluateNavigationSecurity(
		[]*url.URL{httpsDoc},
		[]TLSState{{Valid: false, UntrustedReason: "x509: certificate signed by unknown authority"}},
	)
	if ind != IndicatorError || !errors.Is(err, ErrInvalidTLS) {
		t.Fatalf("expected IndicatorError + ErrInvalidTLS, got ind=%s err=%v", ind, err)
	}

	// Redirect from HTTPS to HTTP cannot retain obsolete secure indicator
	ind, err = EvaluateNavigationSecurity(
		[]*url.URL{httpsDoc, mustParseURL(t, "http://a.test/downgraded")},
		[]TLSState{{Valid: true}, {Valid: false}},
	)
	if err != nil {
		t.Fatalf("unexpected error on https->http redirect: %v", err)
	}
	if ind != IndicatorInsecure {
		t.Fatalf("expected IndicatorInsecure after https->http redirect, got %s", ind)
	}

	// Valid HTTPS chain produces IndicatorSecure
	ind, err = EvaluateNavigationSecurity(
		[]*url.URL{httpsDoc},
		[]TLSState{{Valid: true}},
	)
	if err != nil || ind != IndicatorSecure {
		t.Fatalf("expected IndicatorSecure, got ind=%s err=%v", ind, err)
	}
}

func TestPermissionsDefaultDeniedAndUserActivation(t *testing.T) {
	pp := NewPermissionPolicy()
	origin := mustParseURL(t, "https://a.test/")

	allPerms := []Permission{
		PermissionClipboard,
		PermissionCamera,
		PermissionMicrophone,
		PermissionGeolocation,
		PermissionFileAccess,
		PermissionNotifications,
	}
	for _, perm := range allPerms {
		if got := pp.Check(origin, perm); got != PermissionDenied {
			t.Fatalf("permission %s must default to denied, got %v", perm, got)
		}
	}

	// Synthetic event cannot grant user activation
	var act UserActivationState
	if err := act.RecordEvent(EventActivation{
		IsTrusted: false,
		EventType: "click",
		Timestamp: time.Now(),
	}); !errors.Is(err, ErrSyntheticUserActivation) {
		t.Fatalf("expected ErrSyntheticUserActivation, got %v", err)
	}
	if act.Active {
		t.Fatal("synthetic event must not activate user activation state")
	}

	// Trusted click grants user activation
	if err := act.RecordEvent(EventActivation{
		IsTrusted: true,
		EventType: "click",
		Timestamp: time.Now(),
	}); err != nil {
		t.Fatalf("expected trusted click to succeed, got %v", err)
	}
	if !act.Active {
		t.Fatal("trusted click should activate user activation state")
	}
}

func TestDownloadValidation(t *testing.T) {
	dir := t.TempDir()
	existing := filepath.Join(dir, "existing.txt")
	if err := os.WriteFile(existing, []byte("keep"), 0o600); err != nil {
		t.Fatalf("write existing file: %v", err)
	}
	src := mustParseURL(t, "https://a.test/report.pdf")

	// Unconfirmed download blocked
	if _, err := ValidateDownload(DownloadRequest{
		SourceURL:        src,
		ConfirmedByUser:  false,
		SelectedDir:      dir,
		SelectedFilename: "report.pdf",
	}); !errors.Is(err, ErrDownloadUnconfirmed) {
		t.Fatalf("expected ErrDownloadUnconfirmed, got %v", err)
	}

	// Auto-launch blocked
	if _, err := ValidateDownload(DownloadRequest{
		SourceURL:        src,
		ConfirmedByUser:  true,
		SelectedDir:      dir,
		SelectedFilename: "report.pdf",
		AutoLaunch:       true,
	}); !errors.Is(err, ErrDownloadAutoLaunch) {
		t.Fatalf("expected ErrDownloadAutoLaunch, got %v", err)
	}

	// Directory traversal / escape blocked
	for _, badName := range []string{"../escape.txt", "sub/file.txt", `sub\file.txt`, "..", "."} {
		if _, err := ValidateDownload(DownloadRequest{
			SourceURL:        src,
			ConfirmedByUser:  true,
			SelectedDir:      dir,
			SelectedFilename: badName,
		}); !errors.Is(err, ErrDownloadPathEscape) {
			t.Fatalf("expected ErrDownloadPathEscape for %q, got %v", badName, err)
		}
	}

	// Implicit overwrite blocked
	if _, err := ValidateDownload(DownloadRequest{
		SourceURL:        src,
		ConfirmedByUser:  true,
		SelectedDir:      dir,
		SelectedFilename: "existing.txt",
	}); !errors.Is(err, ErrDownloadFileExists) {
		t.Fatalf("expected ErrDownloadFileExists, got %v", err)
	}

	// Valid opt-in download succeeds
	dest, err := ValidateDownload(DownloadRequest{
		SourceURL:        src,
		ConfirmedByUser:  true,
		SelectedDir:      dir,
		SelectedFilename: "report.pdf",
	})
	if err != nil {
		t.Fatalf("expected valid download, got %v", err)
	}
	if dest != filepath.Join(dir, "report.pdf") {
		t.Fatalf("unexpected destination: %q", dest)
	}
}

func TestScrubSecretsInExports(t *testing.T) {
	fakeSecrets := []string{
		"SUPER_SECRET_BEARER_TOKEN_998877",
		"fake_cookie_val_xyz123",
		"my_top_secret_pw_42",
		"sk-live-secretkey1234567890",
		"ghp_fakegithubtoken1234567890",
		"query_secret_token_abc",
	}

	sampleExport := strings.Join([]string{
		"GET https://admin:my_top_secret_pw_42@a.test/api?access_token=query_secret_token_abc HTTP/1.1",
		"Authorization: Bearer SUPER_SECRET_BEARER_TOKEN_998877",
		"Cookie: session=fake_cookie_val_xyz123",
		`{"password": "my_top_secret_pw_42", "api_key": "sk-live-secretkey1234567890"}`,
		"crash stack token=ghp_fakegithubtoken1234567890",
	}, "\n")

	for _, kind := range []string{"console", "crash", "network"} {
		scrubbed := ScrubExport(kind, sampleExport)
		for _, secret := range fakeSecrets {
			if strings.Contains(scrubbed, secret) {
				t.Fatalf("%s export leaked secret %q:\n%s", kind, secret, scrubbed)
			}
		}
		if !strings.Contains(scrubbed, "[REDACTED]") {
			t.Fatalf("%s export missing redaction marker:\n%s", kind, scrubbed)
		}
	}

	hdrs := ScrubHeaders(http.Header{
		"Authorization": {"Bearer SUPER_SECRET_BEARER_TOKEN_998877"},
		"Cookie":        {"session=fake_cookie_val_xyz123"},
		"X-Trace-Id":    {"trace-1"},
	})
	if hdrs.Get("Authorization") != "[REDACTED]" || hdrs.Get("Cookie") != "[REDACTED]" {
		t.Fatalf("sensitive headers not scrubbed: %v", hdrs)
	}
	if hdrs.Get("X-Trace-Id") != "trace-1" {
		t.Fatalf("non-sensitive header unexpectedly modified: %v", hdrs)
	}
}
