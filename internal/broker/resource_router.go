package broker

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/chinmay-sawant/own-browser/internal/policy"
)

const MaxRedirects = 10

var (
	ErrTooManyRedirects = errors.New("broker: redirect limit exceeded")
	ErrMissingLocation  = errors.New("broker: redirect missing Location header")
)

// FetchRequest is a renderer subresource request routed through the browser broker (P09.09).
type FetchRequest struct {
	URL         string                 `json:"url"`
	Method      string                 `json:"method,omitempty"`
	Kind        policy.ResourceKind    `json:"kind"`
	Mode        policy.CORSMode        `json:"mode,omitempty"`
	Credentials policy.CredentialsMode `json:"credentials,omitempty"`
	Headers     http.Header            `json:"headers,omitempty"`
}

// FetchResponse is the policy-filtered response returned by the broker.
type FetchResponse struct {
	FinalURL          string                   `json:"final_url"`
	StatusCode        int                      `json:"status_code"`
	Headers           http.Header              `json:"headers,omitempty"`
	Body              []byte                   `json:"body,omitempty"`
	Opaque            bool                     `json:"opaque"`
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

		// 1. Reapply destination policy on every hop (mixed content + CSP).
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

		// 3. Execute single hop.
		rawResp, err := rr.transport(ctx, method, currentURL, req.Headers)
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

		return FetchResponse{
			FinalURL:          currentURL.String(),
			StatusCode:        filtered.StatusCode,
			Headers:           filtered.Headers,
			Body:              filtered.Body,
			Opaque:            filtered.Opaque,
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
