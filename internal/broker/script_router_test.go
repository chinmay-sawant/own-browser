package broker

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"testing"

	"github.com/chinmay-sawant/own-browser/internal/policy"
)

func TestResourceRouterScriptLoadingPolicies(t *testing.T) {
	var seenOrigin string
	var seenURLs []string

	router := NewResourceRouter(func(ctx context.Context, method string, target *url.URL, headers http.Header) (RawNetworkResponse, error) {
		seenURLs = append(seenURLs, target.String())
		seenOrigin = headers.Get("Origin")

		switch target.String() {
		case "https://a.test/upgraded.js":
			return RawNetworkResponse{
				StatusCode: http.StatusOK,
				Headers:    http.Header{"Content-Type": {"text/javascript; charset=utf-8"}},
				Body:       []byte("console.log('upgraded');"),
				TLS:        policy.TLSState{Valid: true},
			}, nil
		case "https://cdn.example.test/module-ok.mjs":
			return RawNetworkResponse{
				StatusCode: http.StatusOK,
				Headers: http.Header{
					"Content-Type":                {"application/javascript"},
					"Access-Control-Allow-Origin": {"https://a.test"},
				},
				Body: []byte("export const ok = true;"),
				TLS:  policy.TLSState{Valid: true},
			}, nil
		case "https://cdn.example.test/module-no-acao.mjs":
			return RawNetworkResponse{
				StatusCode: http.StatusOK,
				Headers:    http.Header{"Content-Type": {"text/javascript"}},
				Body:       []byte("export const secret = 1;"),
				TLS:        policy.TLSState{Valid: true},
			}, nil
		case "https://cdn.example.test/classic.js":
			return RawNetworkResponse{
				StatusCode: http.StatusOK,
				Headers:    http.Header{"Content-Type": {"text/javascript"}},
				Body:       []byte("window.classicLoaded = true;"),
				TLS:        policy.TLSState{Valid: true},
			}, nil
		case "https://cdn.example.test/classic-no-ct.js":
			return RawNetworkResponse{
				StatusCode: http.StatusOK,
				Headers:    http.Header{},
				Body:       []byte("window.noCT = true;"),
				TLS:        policy.TLSState{Valid: true},
			}, nil
		case "https://cdn.example.test/classic-nosniff-no-ct.js":
			return RawNetworkResponse{
				StatusCode: http.StatusOK,
				Headers:    http.Header{"X-Content-Type-Options": {"nosniff"}},
				Body:       []byte("window.blocked = true;"),
				TLS:        policy.TLSState{Valid: true},
			}, nil
		case "https://cdn.example.test/module-no-ct.mjs":
			return RawNetworkResponse{
				StatusCode: http.StatusOK,
				Headers: http.Header{
					"Access-Control-Allow-Origin": {"https://a.test"},
				},
				Body: []byte("export default 1;"),
				TLS:  policy.TLSState{Valid: true},
			}, nil
		case "https://a.test/not-a-script.html":
			return RawNetworkResponse{
				StatusCode: http.StatusOK,
				Headers:    http.Header{"Content-Type": {"text/html; charset=utf-8"}},
				Body:       []byte("<html>not js</html>"),
				TLS:        policy.TLSState{Valid: true},
			}, nil
		case "https://cdn.example.test/pixel.png":
			return RawNetworkResponse{
				StatusCode: http.StatusOK,
				Headers:    http.Header{"Content-Type": {"image/png"}},
				Body:       []byte("PNGDATA"),
				TLS:        policy.TLSState{Valid: true},
			}, nil
		case "https://a.test/redir-to-http.js":
			return RawNetworkResponse{
				StatusCode: http.StatusFound,
				Headers:    http.Header{"Location": {"http://a.test/insecure.js"}},
				TLS:        policy.TLSState{Valid: true},
			}, nil
		case "https://a.test/redir-to-evil.js":
			return RawNetworkResponse{
				StatusCode: http.StatusFound,
				Headers:    http.Header{"Location": {"https://evil.test/bad.js"}},
				TLS:        policy.TLSState{Valid: true},
			}, nil
		default:
			return RawNetworkResponse{
				StatusCode: http.StatusNotFound,
				Headers:    http.Header{"Content-Type": {"text/plain"}},
				TLS:        policy.TLSState{Valid: true},
			}, nil
		}
	})

	b := New(router)
	originA, _ := url.Parse("https://a.test/")

	// 1. Upgrades http:// -> https:// when upgrade-insecure-requests is set.
	upgradeCSP, err := policy.ParseCSP("default-src 'self'; script-src 'self'; upgrade-insecure-requests")
	if err != nil {
		t.Fatalf("ParseCSP upgrade: %v", err)
	}
	upgradeSess, err := b.AssignDocument("tab-upgrade", originA, upgradeCSP)
	if err != nil {
		t.Fatalf("AssignDocument upgrade: %v", err)
	}
	upResp, err := router.Fetch(context.Background(), upgradeSess, FetchRequest{
		URL:  "http://a.test:80/upgraded.js",
		Kind: policy.ResourceScript,
	})
	if err != nil {
		t.Fatalf("expected upgraded script to succeed, got %v", err)
	}
	if upResp.FinalURL != "https://a.test/upgraded.js" || string(upResp.Body) != "console.log('upgraded');" {
		t.Fatalf("unexpected upgraded response: %+v", upResp)
	}

	// Main session without upgrade-insecure-requests so mixed-content blocking is tested.
	csp, err := policy.ParseCSP("default-src 'self'; script-src 'self' https://cdn.example.test; img-src 'self' https://cdn.example.test")
	if err != nil {
		t.Fatalf("ParseCSP: %v", err)
	}
	sess, err := b.AssignDocument("tab-main", originA, csp)
	if err != nil {
		t.Fatalf("AssignDocument main: %v", err)
	}

	// 2. Sends Origin header on cross-origin CORSModeCORS script/module requests and enforces ACAO.
	seenOrigin = ""
	modResp, err := router.Fetch(context.Background(), sess, FetchRequest{
		URL:  "https://cdn.example.test/module-ok.mjs",
		Kind: policy.ResourceScript,
		Mode: policy.CORSModeCORS,
	})
	if err != nil {
		t.Fatalf("expected cross-origin CORS script with ACAO to succeed, got %v", err)
	}
	if seenOrigin != "https://a.test" {
		t.Fatalf("expected Origin header https://a.test, got %q", seenOrigin)
	}
	if string(modResp.Body) != "export const ok = true;" || modResp.Opaque {
		t.Fatalf("unexpected CORS module response: %+v", modResp)
	}

	// Cross-origin CORS script without ACAO is rejected by CORS.
	if _, err := router.Fetch(context.Background(), sess, FetchRequest{
		URL:  "https://cdn.example.test/module-no-acao.mjs",
		Kind: policy.ResourceScript,
		Mode: policy.CORSModeCORS,
	}); !errors.Is(err, policy.ErrCORSDenied) {
		t.Fatalf("expected ErrCORSDenied for missing ACAO, got %v", err)
	}

	// 3. Rejects non-JS MIME types (text/html) on policy.ResourceScript.
	if _, err := router.Fetch(context.Background(), sess, FetchRequest{
		URL:  "https://a.test/not-a-script.html",
		Kind: policy.ResourceScript,
	}); !errors.Is(err, ErrInvalidScriptMIME) {
		t.Fatalf("expected ErrInvalidScriptMIME for text/html, got %v", err)
	}

	// Rejects empty Content-Type when X-Content-Type-Options: nosniff is set.
	if _, err := router.Fetch(context.Background(), sess, FetchRequest{
		URL:             "https://cdn.example.test/classic-nosniff-no-ct.js",
		Kind:            policy.ResourceScript,
		Mode:            policy.CORSModeNoCORS,
		AllowOpaqueBody: true,
	}); !errors.Is(err, ErrInvalidScriptMIME) {
		t.Fatalf("expected ErrInvalidScriptMIME for nosniff with empty Content-Type, got %v", err)
	}

	// Rejects empty Content-Type for CORSModeCORS (ES module).
	if _, err := router.Fetch(context.Background(), sess, FetchRequest{
		URL:  "https://cdn.example.test/module-no-ct.mjs",
		Kind: policy.ResourceScript,
		Mode: policy.CORSModeCORS,
	}); !errors.Is(err, ErrInvalidScriptMIME) {
		t.Fatalf("expected ErrInvalidScriptMIME for CORS module with empty Content-Type, got %v", err)
	}

	// 4. Classic cross-origin no-cors script with AllowOpaqueBody: true vs false.
	opaqueAllowed, err := router.Fetch(context.Background(), sess, FetchRequest{
		URL:             "https://cdn.example.test/classic.js",
		Kind:            policy.ResourceScript,
		Mode:            policy.CORSModeNoCORS,
		AllowOpaqueBody: true,
	})
	if err != nil {
		t.Fatalf("expected no-cors script with AllowOpaqueBody=true to succeed, got %v", err)
	}
	if !opaqueAllowed.Opaque || opaqueAllowed.Body != nil || opaqueAllowed.StatusCode != 0 || opaqueAllowed.Headers != nil {
		t.Fatalf("expected opaque response with hidden Body/Status/Headers, got %+v", opaqueAllowed)
	}
	if string(opaqueAllowed.OpaqueBody) != "window.classicLoaded = true;" {
		t.Fatalf("expected OpaqueBody to contain script bytes, got %q", string(opaqueAllowed.OpaqueBody))
	}

	// Classic no-cors script without Content-Type and without nosniff is allowed.
	opaqueNoCT, err := router.Fetch(context.Background(), sess, FetchRequest{
		URL:             "https://cdn.example.test/classic-no-ct.js",
		Kind:            policy.ResourceScript,
		Mode:            policy.CORSModeNoCORS,
		AllowOpaqueBody: true,
	})
	if err != nil || string(opaqueNoCT.OpaqueBody) != "window.noCT = true;" {
		t.Fatalf("expected classic no-cors script without CT/nosniff to succeed, got resp=%+v err=%v", opaqueNoCT, err)
	}

	// AllowOpaqueBody: false returns OpaqueBody: nil.
	opaqueDenied, err := router.Fetch(context.Background(), sess, FetchRequest{
		URL:             "https://cdn.example.test/classic.js",
		Kind:            policy.ResourceScript,
		Mode:            policy.CORSModeNoCORS,
		AllowOpaqueBody: false,
	})
	if err != nil {
		t.Fatalf("expected no-cors script with AllowOpaqueBody=false to succeed, got %v", err)
	}
	if !opaqueDenied.Opaque || opaqueDenied.Body != nil || opaqueDenied.OpaqueBody != nil {
		t.Fatalf("expected Opaque=true, Body=nil, OpaqueBody=nil, got %+v", opaqueDenied)
	}

	// AllowOpaqueBody: true on non-script resource keeps OpaqueBody: nil.
	imgOpaque, err := router.Fetch(context.Background(), sess, FetchRequest{
		URL:             "https://cdn.example.test/pixel.png",
		Kind:            policy.ResourceImage,
		Mode:            policy.CORSModeNoCORS,
		AllowOpaqueBody: true,
	})
	if err != nil {
		t.Fatalf("expected no-cors image to succeed, got %v", err)
	}
	if !imgOpaque.Opaque || imgOpaque.Body != nil || imgOpaque.OpaqueBody != nil {
		t.Fatalf("expected non-script no-cors to keep OpaqueBody=nil, got %+v", imgOpaque)
	}

	// 5. Re-validates CSP and mixed content across HTTP redirects.
	seenURLs = nil
	if _, err := router.Fetch(context.Background(), sess, FetchRequest{
		URL:  "https://a.test/redir-to-http.js",
		Kind: policy.ResourceScript,
	}); !errors.Is(err, policy.ErrActiveMixedContent) {
		t.Fatalf("expected ErrActiveMixedContent on script redirect to http, got %v", err)
	}
	if _, err := router.Fetch(context.Background(), sess, FetchRequest{
		URL:  "https://a.test/redir-to-evil.js",
		Kind: policy.ResourceScript,
	}); !errors.Is(err, policy.ErrCSPBlocked) {
		t.Fatalf("expected ErrCSPBlocked on script redirect to evil.test, got %v", err)
	}
	for _, u := range seenURLs {
		if u == "http://a.test/insecure.js" || u == "https://evil.test/bad.js" {
			t.Fatalf("router should not have fetched blocked redirect target %q", u)
		}
	}
}
