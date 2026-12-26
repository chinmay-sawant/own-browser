package resource

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"

	"github.com/chinmay-sawant/own-browser/internal/broker"
	"github.com/chinmay-sawant/own-browser/internal/policy"
)

// maxScriptBody caps individual JS script responses at 8 MiB (matching maxBody)
// so large real-world player/SPA bundles (e.g. 3-5 MiB) can load while keeping
// per-script memory bounded.
const maxScriptBody = 8 << 20

// Subresource security policy sentinel errors.
var (
	ErrBlockedMixedContent = errors.New("blocked mixed content")
	ErrBlockedCSP          = errors.New("blocked by Content-Security-Policy")
	ErrBlockedCORS         = errors.New("blocked by CORS")
)

type originHeaderKey struct{}

// WithOriginHeader attaches an Origin header value to the request context so
// FetchAsset sends it on outgoing HTTP requests (e.g., CORS font fetches).
func WithOriginHeader(ctx context.Context, origin string) context.Context {
	return context.WithValue(ctx, originHeaderKey{}, origin)
}

func originHeaderFromContext(ctx context.Context) string {
	origin, _ := ctx.Value(originHeaderKey{}).(string)
	return origin
}

// PolicyFetcher wraps an AssetFetcher to enforce CSP (including
// upgrade-insecure-requests), active mixed content, and CORS (for cross-origin
// fonts) both before the fetch and after any HTTP redirects.
func PolicyFetcher(fetcher AssetFetcher, docURL *url.URL, csp *policy.CSPPolicy) AssetFetcher {
	return policyFetcher{
		fetcher: fetcher,
		docURL:  docURL,
		csp:     csp,
	}
}

type policyFetcher struct {
	fetcher AssetFetcher
	docURL  *url.URL
	csp     *policy.CSPPolicy
}

func (f policyFetcher) FetchAsset(ctx context.Context, target *url.URL, kind Kind, maxBytes int64) (AssetResponse, error) {
	if f.csp != nil {
		target = f.csp.UpgradeURL(target)
	}

	pKind, directive := policyKindAndDirective(kind)

	if err := policy.CheckMixedContent(f.docURL, target, pKind); err != nil {
		return AssetResponse{}, fmt.Errorf("%w: %v", ErrBlockedMixedContent, err)
	}
	if f.csp != nil && !f.csp.Allow(directive, f.docURL, target, false) {
		return AssetResponse{}, fmt.Errorf("%w: %s denies %s", ErrBlockedCSP, directive, target)
	}

	if kind == KindFont {
		if docOrig, cross := isCrossOriginHTTP(f.docURL, target); cross {
			ctx = WithOriginHeader(ctx, docOrig.String())
			ctx = WithCredentials(ctx, policy.CredentialsSameOrigin)
		}
	}

	resp, err := f.fetcher.FetchAsset(ctx, target, kind, maxBytes)
	if err != nil {
		return resp, err
	}

	finalURL := resp.URL
	if finalURL == nil {
		finalURL = target
	}

	if err := policy.CheckMixedContent(f.docURL, finalURL, pKind); err != nil {
		return AssetResponse{}, fmt.Errorf("%w: %v", ErrBlockedMixedContent, err)
	}
	if f.csp != nil && !f.csp.Allow(directive, f.docURL, finalURL, false) {
		return AssetResponse{}, fmt.Errorf("%w: %s denies %s", ErrBlockedCSP, directive, finalURL)
	}

	if kind == KindFont {
		if _, cross := isCrossOriginHTTP(f.docURL, finalURL); cross {
			if _, err := policy.FilterCORSResponse(policy.CORSRequest{
				Origin:      f.docURL,
				Target:      finalURL,
				Method:      http.MethodGet,
				Mode:        policy.CORSModeCORS,
				Credentials: policy.CredentialsSameOrigin,
			}, policy.CORSResponse{
				StatusCode: resp.Status,
				Headers:    resp.Header,
				Body:       resp.Body,
			}); err != nil {
				return AssetResponse{}, fmt.Errorf("%w: %v", ErrBlockedCORS, err)
			}
		}
	}

	return resp, nil
}

func policyKindAndDirective(kind Kind) (policy.ResourceKind, string) {
	switch kind {
	case KindStylesheet:
		return policy.ResourceStyle, policy.CSPDirectiveStyleSrc
	case KindFont:
		return policy.ResourceFont, policy.CSPDirectiveFontSrc
	case KindImage:
		return policy.ResourceImage, policy.CSPDirectiveImgSrc
	case KindScript:
		return policy.ResourceScript, policy.CSPDirectiveScriptSrc
	case KindDocument:
		return policy.ResourceDocument, policy.CSPDirectiveDefaultSrc
	default:
		return policy.ResourceDocument, policy.CSPDirectiveDefaultSrc
	}
}

func isCrossOriginHTTP(docURL, targetURL *url.URL) (policy.Origin, bool) {
	if docURL == nil || targetURL == nil {
		return policy.Origin{}, false
	}
	docOrig, err1 := policy.OriginFromURL(docURL)
	targetOrig, err2 := policy.OriginFromURL(targetURL)
	if err1 != nil || err2 != nil {
		return policy.Origin{}, false
	}
	return docOrig, docOrig != targetOrig
}

// NewBrokerRouter builds a broker.ResourceRouter backed directly by c.http.Transport
// (single-hop, without automatic redirect following) so the broker re-evaluates
// mixed content, CSP, TLS, and CORS on every redirect hop.
func (c *Client) NewBrokerRouter() *broker.ResourceRouter {
	return broker.NewResourceRouter(func(ctx context.Context, method string, target *url.URL, headers http.Header) (broker.RawNetworkResponse, error) {
		u, err := destination(target)
		if err != nil {
			return broker.RawNetworkResponse{}, err
		}

		ctx, cancel := context.WithTimeout(ctx, loadTimeout)
		defer cancel()

		if _, hasSite := ctx.Value(siteKey{}).(requestSite); !hasSite {
			var siteURL *url.URL
			if rawOrigin := strings.TrimSpace(headers.Get("Origin")); rawOrigin != "" {
				if parsed, err := url.Parse(rawOrigin); err == nil {
					siteURL = parsed
				}
			}
			ctx = WithSite(ctx, siteURL, false)
		}
		if _, hasCreds := ctx.Value(credentialsKey{}).(policy.CredentialsMode); !hasCreds {
			ctx = WithCredentials(ctx, policy.CredentialsSameOrigin)
		}

		var bodyReader io.Reader
		if reqBody := broker.RequestBodyFromContext(ctx); len(reqBody) > 0 {
			bodyReader = bytes.NewReader(reqBody)
		}
		req, err := http.NewRequestWithContext(ctx, method, u.String(), bodyReader)
		if err != nil {
			return broker.RawNetworkResponse{}, ErrAddress
		}
		for k, vals := range headers {
			req.Header[k] = append([]string(nil), vals...)
		}
		req.Header.Set("User-Agent", userAgent)

		var rt http.RoundTripper
		if c != nil && c.http != nil {
			rt = c.http.Transport
		}
		if rt == nil {
			rt = http.DefaultTransport
		}

		resp, err := rt.RoundTrip(req)
		if err != nil {
			return broker.RawNetworkResponse{}, safeError(err)
		}
		defer resp.Body.Close()

		var body []byte
		if isJavaScriptResponse(resp.Header) {
			body, err = ReadAsset(resp.Body, maxScriptBody)
			if err != nil && !errors.Is(err, ErrAssetTooLarge) {
				err = safeError(err)
			}
		} else {
			body, err = readLimited(resp.Body)
		}
		if err != nil {
			return broker.RawNetworkResponse{}, err
		}

		var tlsState policy.TLSState
		if strings.EqualFold(u.Scheme, "https") {
			tlsState = policy.TLSState{Valid: resp.TLS != nil}
		}

		return broker.RawNetworkResponse{
			StatusCode: resp.StatusCode,
			Headers:    resp.Header.Clone(),
			Body:       body,
			TLS:        tlsState,
		}, nil
	})
}

func isJavaScriptResponse(headers http.Header) bool {
	rawCT := strings.TrimSpace(headers.Get("Content-Type"))
	if rawCT == "" {
		return false
	}
	mediaType, _, err := mime.ParseMediaType(rawCT)
	if err != nil {
		return false
	}
	return IsJavaScriptMIME(mediaType)
}
