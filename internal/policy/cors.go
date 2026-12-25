package policy

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
)

// CORSMode controls how cross-origin requests are evaluated and filtered.
type CORSMode string

const (
	CORSModeSameOrigin CORSMode = "same-origin"
	CORSModeCORS       CORSMode = "cors"
	CORSModeNoCORS     CORSMode = "no-cors"
)

// CredentialsMode controls whether credentials are sent with a request.
type CredentialsMode string

const (
	CredentialsOmit       CredentialsMode = "omit"
	CredentialsSameOrigin CredentialsMode = "same-origin"
	CredentialsInclude    CredentialsMode = "include"
)

var (
	ErrCORSDenied              = errors.New("policy: cross-origin request denied")
	ErrCORSWildcardCredentials = errors.New("policy: wildcard Access-Control-Allow-Origin is disallowed with credentials")
	ErrCORSMissingCredentials  = errors.New("policy: Access-Control-Allow-Credentials must be true when credentials are included")
	ErrCORSPreflightFailed     = errors.New("policy: CORS preflight check failed")
)

// CORSRequest describes an outgoing fetch or XHR request for CORS evaluation.
type CORSRequest struct {
	Origin      *url.URL
	Target      *url.URL
	Method      string
	Headers     http.Header
	Mode        CORSMode
	Credentials CredentialsMode
}

// CORSResponse describes a raw network response prior to CORS filtering.
type CORSResponse struct {
	StatusCode int
	Headers    http.Header
	Body       []byte
}

// FilteredCORSResponse is the broker-filtered response safe to expose to a renderer.
type FilteredCORSResponse struct {
	Readable   bool
	Opaque     bool
	StatusCode int
	Headers    http.Header
	Body       []byte
}

// NeedsPreflight reports whether a CORS request requires an OPTIONS preflight.
func NeedsPreflight(req CORSRequest) bool {
	if req.Origin == nil || req.Target == nil {
		return false
	}
	if sameOriginURL(req.Origin, req.Target) {
		return false
	}
	if req.Mode == CORSModeNoCORS || req.Mode == CORSModeSameOrigin {
		return false
	}
	method := strings.ToUpper(strings.TrimSpace(req.Method))
	if method == "" {
		method = http.MethodGet
	}
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodPost:
	default:
		return true
	}
	return len(nonSafelistedRequestHeaders(req.Headers)) > 0
}

// BuildPreflightHeaders builds the CORS preflight request headers for req.
func BuildPreflightHeaders(req CORSRequest) (http.Header, error) {
	origin := serializeOriginURL(req.Origin)
	if origin == "" {
		return nil, fmt.Errorf("%w: invalid request origin", ErrCORSPreflightFailed)
	}
	method := strings.ToUpper(strings.TrimSpace(req.Method))
	if method == "" {
		method = http.MethodGet
	}
	h := make(http.Header)
	h.Set("Origin", origin)
	h.Set("Access-Control-Request-Method", method)
	if extra := nonSafelistedRequestHeaders(req.Headers); len(extra) > 0 {
		h.Set("Access-Control-Request-Headers", strings.Join(extra, ", "))
	}
	return h, nil
}

// ValidatePreflight checks a preflight response against req.
func ValidatePreflight(req CORSRequest, statusCode int, headers http.Header) error {
	if statusCode < 200 || statusCode >= 300 {
		return fmt.Errorf("%w: status %d", ErrCORSPreflightFailed, statusCode)
	}
	if err := checkCORSOriginAndCredentials(req, headers); err != nil {
		return err
	}

	method := strings.ToUpper(strings.TrimSpace(req.Method))
	if method == "" {
		method = http.MethodGet
	}
	if method != http.MethodGet && method != http.MethodHead && method != http.MethodPost {
		allowedMethods := splitHeaderTokens(headers.Values("Access-Control-Allow-Methods"))
		if !tokenAllowed(method, allowedMethods, req.Credentials != CredentialsInclude, false) {
			return fmt.Errorf("%w: method %q not allowed", ErrCORSPreflightFailed, method)
		}
	}

	neededHeaders := nonSafelistedRequestHeaders(req.Headers)
	if len(neededHeaders) > 0 {
		allowedHeaders := splitHeaderTokens(headers.Values("Access-Control-Allow-Headers"))
		for _, hdr := range neededHeaders {
			if !tokenAllowed(hdr, allowedHeaders, req.Credentials != CredentialsInclude, true) {
				return fmt.Errorf("%w: header %q not allowed", ErrCORSPreflightFailed, hdr)
			}
		}
	}
	return nil
}

// FilterCORSResponse enforces CORS mode, credentials, and header exposure rules.
func FilterCORSResponse(req CORSRequest, resp CORSResponse) (FilteredCORSResponse, error) {
	if req.Origin == nil || req.Target == nil {
		return FilteredCORSResponse{}, fmt.Errorf("%w: missing origin or target", ErrCORSDenied)
	}

	if sameOriginURL(req.Origin, req.Target) {
		return FilteredCORSResponse{
			Readable:   true,
			Opaque:     false,
			StatusCode: resp.StatusCode,
			Headers:    filterSameOriginHeaders(resp.Headers),
			Body:       cloneBytes(resp.Body),
		}, nil
	}

	switch req.Mode {
	case CORSModeSameOrigin:
		return FilteredCORSResponse{}, fmt.Errorf("%w: mode is same-origin", ErrCORSDenied)
	case CORSModeNoCORS:
		return FilteredCORSResponse{
			Readable:   false,
			Opaque:     true,
			StatusCode: 0,
			Headers:    make(http.Header),
			Body:       nil,
		}, nil
	case CORSModeCORS, "":
		if err := checkCORSOriginAndCredentials(req, resp.Headers); err != nil {
			return FilteredCORSResponse{}, err
		}
		return FilteredCORSResponse{
			Readable:   true,
			Opaque:     false,
			StatusCode: resp.StatusCode,
			Headers:    filterCORSExposedHeaders(resp.Headers, req.Credentials == CredentialsInclude),
			Body:       cloneBytes(resp.Body),
		}, nil
	default:
		return FilteredCORSResponse{}, fmt.Errorf("%w: unknown mode %q", ErrCORSDenied, req.Mode)
	}
}

func checkCORSOriginAndCredentials(req CORSRequest, headers http.Header) error {
	reqOrigin := serializeOriginURL(req.Origin)
	if reqOrigin == "" {
		return fmt.Errorf("%w: opaque request origin", ErrCORSDenied)
	}
	acao := strings.TrimSpace(headers.Get("Access-Control-Allow-Origin"))
	if acao == "" {
		return fmt.Errorf("%w: missing Access-Control-Allow-Origin", ErrCORSDenied)
	}

	if req.Credentials == CredentialsInclude {
		if acao == "*" {
			return ErrCORSWildcardCredentials
		}
		if acao != reqOrigin {
			return fmt.Errorf("%w: origin %q does not match %q", ErrCORSDenied, acao, reqOrigin)
		}
		acac := strings.TrimSpace(headers.Get("Access-Control-Allow-Credentials"))
		if acac != "true" {
			return ErrCORSMissingCredentials
		}
		return nil
	}

	if acao == "*" || acao == reqOrigin {
		return nil
	}
	return fmt.Errorf("%w: origin %q does not match %q", ErrCORSDenied, acao, reqOrigin)
}

func nonSafelistedRequestHeaders(headers http.Header) []string {
	if len(headers) == 0 {
		return nil
	}
	seen := make(map[string]struct{})
	var out []string
	for name, values := range headers {
		lower := strings.ToLower(strings.TrimSpace(name))
		if isCORSSafelistedRequestHeader(lower, values) {
			continue
		}
		if _, ok := seen[lower]; !ok {
			seen[lower] = struct{}{}
			out = append(out, lower)
		}
	}
	sort.Strings(out)
	return out
}

func isCORSSafelistedRequestHeader(lowerName string, values []string) bool {
	switch lowerName {
	case "accept", "accept-language", "content-language":
		return true
	case "content-type":
		if len(values) != 1 {
			return false
		}
		mediaType := strings.ToLower(strings.TrimSpace(strings.Split(values[0], ";")[0]))
		switch mediaType {
		case "application/x-www-form-urlencoded", "multipart/form-data", "text/plain":
			return true
		default:
			return false
		}
	default:
		return false
	}
}

func filterSameOriginHeaders(headers http.Header) http.Header {
	out := make(http.Header)
	for name, values := range headers {
		if isForbiddenResponseHeader(name) {
			continue
		}
		out[name] = append([]string(nil), values...)
	}
	return out
}

func filterCORSExposedHeaders(headers http.Header, includeCredentials bool) http.Header {
	exposed := splitHeaderTokens(headers.Values("Access-Control-Expose-Headers"))
	out := make(http.Header)
	for name, values := range headers {
		if isForbiddenResponseHeader(name) {
			continue
		}
		lower := strings.ToLower(name)
		if isCORSSafelistedResponseHeader(lower) || tokenAllowed(lower, exposed, !includeCredentials, true) {
			out[name] = append([]string(nil), values...)
		}
	}
	return out
}

func isForbiddenResponseHeader(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "set-cookie", "set-cookie2":
		return true
	default:
		return false
	}
}

func isCORSSafelistedResponseHeader(lowerName string) bool {
	switch lowerName {
	case "cache-control", "content-language", "content-length", "content-type", "expires", "last-modified", "pragma":
		return true
	default:
		return false
	}
}

func splitHeaderTokens(values []string) []string {
	var out []string
	for _, v := range values {
		for _, part := range strings.Split(v, ",") {
			if tok := strings.TrimSpace(part); tok != "" {
				out = append(out, tok)
			}
		}
	}
	return out
}

func tokenAllowed(target string, allowed []string, allowWildcard bool, caseInsensitive bool) bool {
	for _, tok := range allowed {
		if tok == "*" && allowWildcard {
			return true
		}
		if caseInsensitive {
			if strings.EqualFold(tok, target) {
				return true
			}
		} else if tok == target {
			return true
		}
	}
	return false
}

func cloneBytes(b []byte) []byte {
	if b == nil {
		return nil
	}
	cp := make([]byte, len(b))
	copy(cp, b)
	return cp
}
