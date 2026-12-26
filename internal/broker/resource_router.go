package broker

import (
	"context"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"net/url"
	"strings"

	"github.com/chinmay-sawant/own-browser/internal/policy"
)

const MaxRedirects = 10

var (
	ErrTooManyRedirects  = errors.New("broker: redirect limit exceeded")
	ErrMissingLocation   = errors.New("broker: redirect missing Location header")
	ErrInvalidScriptMIME = errors.New("broker: invalid script MIME type")
)

// FetchRequest is a renderer subresource request routed through the browser broker (P09.09).
type FetchRequest struct {
	URL             string                 `json:"url"`
	Method          string                 `json:"method,omitempty"`
	Kind            policy.ResourceKind    `json:"kind"`
	Mode            policy.CORSMode        `json:"mode,omitempty"`
	Credentials     policy.CredentialsMode `json:"credentials,omitempty"`
	Headers         http.Header            `json:"headers,omitempty"`
	Body            []byte                 `json:"body,omitempty"`
	AllowOpaqueBody bool                   `json:"allow_opaque_body,omitempty"`
}

// FetchResponse is the policy-filtered response returned by the broker.
type FetchResponse struct {
	FinalURL          string                   `json:"final_url"`
	StatusCode        int                      `json:"status_code"`
	Headers           http.Header              `json:"headers,omitempty"`
	Body              []byte                   `json:"body,omitempty"`
	Opaque            bool                     `json:"opaque"`
	OpaqueBody        []byte                   `json:"opaque_body,omitempty"`
	RedirectCount     int                      `json:"redirect_count"`
	SecurityIndicator policy.SecurityIndicator `json:"security_indicator"`
}

// RawNetworkResponse is returned by a TransportFunc for a single HTTP hop.
type RawNetworkResponse struct {
	StatusCode int
	Headers    http.Header
	Body       []byte
	TLS        policy.TLSState
}

type reqBodyKey struct{}

// WithRequestBody attaches a binary request body to ctx for TransportFunc implementations.
func WithRequestBody(ctx context.Context, body []byte) context.Context {
	if len(body) == 0 {
		return ctx
	}
	return context.WithValue(ctx, reqBodyKey{}, body)
}

// RequestBodyFromContext extracts the binary request body attached by ResourceRouter.
func RequestBodyFromContext(ctx context.Context) []byte {
	if ctx == nil {
		return nil
	}
	b, _ := ctx.Value(reqBodyKey{}).([]byte)
	return b
}

// TransportFunc executes a single non-redirecting network hop.
type TransportFunc func(ctx context.Context, method string, target *url.URL, headers http.Header) (RawNetworkResponse, error)

// ResourceRouter routes every subresource request through the broker and reapplies
// destination, CSP, mixed-content, TLS, and CORS policies at each redirect hop (P09.09).
type ResourceRouter struct {
	transport TransportFunc
}

// NewResourceRouter constructs a ResourceRouter backed by transport.
func NewResourceRouter(transport TransportFunc) *ResourceRouter {
	return &ResourceRouter{transport: transport}
}

// Fetch executes req on behalf of sess, revalidating all policies at every redirect hop.
func (rr *ResourceRouter) Fetch(ctx context.Context, sess *DocumentSession, req FetchRequest) (FetchResponse, error) {
	if sess == nil || !sess.Active {
		return FetchResponse{}, ErrStaleSession
	}
	if rr.transport == nil {
		return FetchResponse{}, errors.New("broker: nil transport")
	}

	currentURL, err := ValidateURL(req.URL)
	if err != nil {
		return FetchResponse{}, err
	}
	method := strings.ToUpper(strings.TrimSpace(req.Method))
	if method == "" {
		method = http.MethodGet
	}
	mode := req.Mode
	if mode == "" {
		mode = defaultCORSModeForKind(req.Kind)
	}
	creds := req.Credentials
	if creds == "" {
		creds = policy.CredentialsSameOrigin
	}

	var hops []*url.URL
	var tlsStates []policy.TLSState

	for hop := 0; hop <= MaxRedirects; hop++ {
		if err := ctx.Err(); err != nil {
			return FetchResponse{}, err
		}

		// 1. Reapply destination policy on every hop (upgrade-insecure-requests + mixed content + CSP).
		if sess.CSP != nil {
			currentURL = sess.CSP.UpgradeURL(currentURL)
		}
		if err := policy.CheckMixedContent(sess.OriginURL, currentURL, req.Kind); err != nil {
			return FetchResponse{}, err
		}
		if err := checkCSPForKind(sess.CSP, sess.OriginURL, currentURL, req.Kind); err != nil {
			return FetchResponse{}, err
		}

		corsReq := policy.CORSRequest{
			Origin:      sess.OriginURL,
			Target:      currentURL,
			Method:      method,
			Headers:     req.Headers,
			Mode:        mode,
			Credentials: creds,
		}

		// 2. Run CORS preflight if required for this hop.
		if policy.NeedsPreflight(corsReq) {
			pfHdrs, err := policy.BuildPreflightHeaders(corsReq)
			if err != nil {
				return FetchResponse{}, err
			}
			pfResp, err := rr.transport(ctx, http.MethodOptions, currentURL, pfHdrs)
			if err != nil {
				return FetchResponse{}, err
			}
			if err := policy.ValidatePreflight(corsReq, pfResp.StatusCode, pfResp.Headers); err != nil {
				return FetchResponse{}, err
			}
		}

		// 3. Execute single hop, ensuring Origin is set on cross-origin CORS requests.
		hopHeaders := cloneHeaders(req.Headers)
		if mode == policy.CORSModeCORS && sess.OriginURL != nil && !sameOrigin(sess.OriginURL, currentURL) {
			if hopHeaders.Get("Origin") == "" {
				originVal := sess.OriginKey
				if originVal == "" {
					originVal = canonicalOriginKey(sess.OriginURL)
				}
				hopHeaders.Set("Origin", originVal)
			}
		}
		hopCtx := WithRequestBody(ctx, req.Body)
		rawResp, err := rr.transport(hopCtx, method, currentURL, hopHeaders)
		if err != nil {
			return FetchResponse{}, err
		}

		hops = append(hops, currentURL)
		tlsStates = append(tlsStates, rawResp.TLS)

		// 4. Verify TLS on this hop before following redirects or reading body.
		ind, secErr := policy.EvaluateNavigationSecurity(hops, tlsStates)
		if secErr != nil {
			return FetchResponse{}, secErr
		}

		// 5. Handle redirect hops with full revalidation on the next iteration.
		if isRedirectStatus(rawResp.StatusCode) {
			if hop == MaxRedirects {
				return FetchResponse{}, ErrTooManyRedirects
			}
			loc := strings.TrimSpace(rawResp.Headers.Get("Location"))
			if loc == "" {
				return FetchResponse{}, ErrMissingLocation
			}
			nextRef, err := url.Parse(loc)
			if err != nil {
				return FetchResponse{}, fmt.Errorf("%w: invalid redirect location: %v", ErrInvalidURL, err)
			}
			nextURL := currentURL.ResolveReference(nextRef)
			if _, err := ValidateURL(nextURL.String()); err != nil {
				return FetchResponse{}, err
			}
			if rawResp.StatusCode == http.StatusSeeOther && method != http.MethodGet && method != http.MethodHead {
				method = http.MethodGet
			}
			currentURL = nextURL
			continue
		}

		// 6. Apply CORS response filtering.
		filtered, err := policy.FilterCORSResponse(corsReq, policy.CORSResponse{
			StatusCode: rawResp.StatusCode,
			Headers:    rawResp.Headers,
			Body:       rawResp.Body,
		})
		if err != nil {
			return FetchResponse{}, err
		}

		// 7. Validate JavaScript MIME type for script responses.
		if req.Kind == policy.ResourceScript {
			if err := validateScriptMIME(rawResp.Headers, mode); err != nil {
				return FetchResponse{}, err
			}
		}

		var (
			statusCode = filtered.StatusCode
			respHdrs   = filtered.Headers
			respBody   = filtered.Body
			opaqueBody []byte
		)
		if filtered.Opaque {
			statusCode = 0
			respHdrs = nil
			respBody = nil
			if req.AllowOpaqueBody && req.Kind == policy.ResourceScript {
				opaqueBody = rawResp.Body
			}
		}

		return FetchResponse{
			FinalURL:          currentURL.String(),
			StatusCode:        statusCode,
			Headers:           respHdrs,
			Body:              respBody,
			Opaque:            filtered.Opaque,
			OpaqueBody:        opaqueBody,
			RedirectCount:     hop,
			SecurityIndicator: ind,
		}, nil
	}

	return FetchResponse{}, ErrTooManyRedirects
}

func defaultCORSModeForKind(kind policy.ResourceKind) policy.CORSMode {
	switch kind {
	case policy.ResourceScript, policy.ResourceFont, policy.ResourceFetch, policy.ResourceXHR:
		return policy.CORSModeCORS
	case policy.ResourceStyle, policy.ResourceImage:
		return policy.CORSModeNoCORS
	default:
		return policy.CORSModeSameOrigin
	}
}

func checkCSPForKind(csp *policy.CSPPolicy, docURL, targetURL *url.URL, kind policy.ResourceKind) error {
	if csp == nil {
		return nil
	}
	if kind == policy.ResourceScript {
		return policy.AllowRemoteScript(csp, docURL, targetURL)
	}
	if err := policy.RequireEnforceableCSP(csp); err != nil {
		return err
	}
	var directive string
	switch kind {
	case policy.ResourceStyle:
		directive = policy.CSPDirectiveStyleSrc
	case policy.ResourceFont:
		directive = policy.CSPDirectiveFontSrc
	case policy.ResourceImage:
		directive = policy.CSPDirectiveImgSrc
	case policy.ResourceFetch, policy.ResourceXHR:
		directive = policy.CSPDirectiveConnectSrc
	default:
		directive = policy.CSPDirectiveDefaultSrc
	}
	if !csp.Allow(directive, docURL, targetURL, false) {
		return fmt.Errorf("%w: %s denies %s", policy.ErrCSPBlocked, directive, targetURL)
	}
	return nil
}

func isRedirectStatus(code int) bool {
	switch code {
	case http.StatusMovedPermanently,
		http.StatusFound,
		http.StatusSeeOther,
		http.StatusTemporaryRedirect,
		http.StatusPermanentRedirect:
		return true
	default:
		return false
	}
}

func cloneHeaders(h http.Header) http.Header {
	if h == nil {
		return make(http.Header)
	}
	return h.Clone()
}

func sameOrigin(a, b *url.URL) bool {
	if a == nil || b == nil {
		return false
	}
	oa, errA := policy.OriginFromURL(a)
	ob, errB := policy.OriginFromURL(b)
	return errA == nil && errB == nil && oa == ob
}

func validateScriptMIME(headers http.Header, mode policy.CORSMode) error {
	rawCT := strings.TrimSpace(headers.Get("Content-Type"))
	if rawCT == "" {
		nosniff := strings.EqualFold(strings.TrimSpace(headers.Get("X-Content-Type-Options")), "nosniff")
		if nosniff || mode == policy.CORSModeCORS {
			return fmt.Errorf("%w: missing Content-Type", ErrInvalidScriptMIME)
		}
		return nil
	}
	mediaType, _, err := mime.ParseMediaType(rawCT)
	if err != nil {
		return fmt.Errorf("%w: malformed Content-Type %q", ErrInvalidScriptMIME, rawCT)
	}
	if !isJavaScriptMIME(mediaType) {
		return fmt.Errorf("%w: %q", ErrInvalidScriptMIME, mediaType)
	}
	return nil
}

func isJavaScriptMIME(mediaType string) bool {
	switch strings.ToLower(strings.TrimSpace(mediaType)) {
	case "text/javascript",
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
		"application/x-ecmascript":
		return true
	default:
		return false
	}
}
