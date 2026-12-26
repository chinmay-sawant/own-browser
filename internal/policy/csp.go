package policy

import (
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"strings"
)

const (
	CSPDirectiveDefaultSrc      = "default-src"
	CSPDirectiveScriptSrc       = "script-src"
	CSPDirectiveStyleSrc        = "style-src"
	CSPDirectiveImgSrc          = "img-src"
	CSPDirectiveConnectSrc      = "connect-src"
	CSPDirectiveFontSrc         = "font-src"
	CSPDirectiveFormAction      = "form-action"
	CSPDirectiveBaseURI         = "base-uri"
	CSPDirectiveFrameAncestors  = "frame-ancestors"
	CSPDirectiveUpgradeInsecure = "upgrade-insecure-requests"
)

var (
	ErrCSPBlocked       = errors.New("policy: blocked by Content-Security-Policy")
	ErrCSPUnenforceable = errors.New("policy: Content-Security-Policy cannot be enforced; failing closed")
)

// CSPPolicy represents a parsed Content-Security-Policy header (or an
// intersected set of multiple policies per CSP3).
type CSPPolicy struct {
	Raw               string
	Directives        map[string][]string
	Enforceable       bool
	UnsupportedReason string
	extra             []*CSPPolicy
}

// ParseCSPHeaders parses one or more Content-Security-Policy header values
// (splitting comma-separated policies within each header per CSP3) into a
// single intersected CSPPolicy. Returns nil, nil if no non-empty policies exist.
func ParseCSPHeaders(headers []string) (*CSPPolicy, error) {
	var parsed []*CSPPolicy
	for _, hdr := range headers {
		for _, part := range strings.Split(hdr, ",") {
			trimmed := strings.TrimSpace(part)
			if trimmed == "" {
				continue
			}
			pol, err := ParseCSP(trimmed)
			if err != nil {
				return nil, err
			}
			parsed = append(parsed, pol)
		}
	}
	if len(parsed) == 0 {
		return nil, nil
	}
	first := parsed[0]
	if len(parsed) > 1 {
		first.extra = parsed[1:]
		for _, ep := range first.extra {
			if !ep.Enforceable {
				first.Enforceable = false
				if first.UnsupportedReason == "" {
					first.UnsupportedReason = ep.UnsupportedReason
				}
			}
		}
	}
	return first, nil
}

// ParseCSP parses a Content-Security-Policy header value.
// Unsupported critical directives or source expressions mark Enforceable=false
// so callers fail closed for remote script execution.
func ParseCSP(header string) (*CSPPolicy, error) {
	pol := &CSPPolicy{
		Raw:         header,
		Directives:  make(map[string][]string),
		Enforceable: true,
	}
	trimmed := strings.TrimSpace(header)
	if trimmed == "" {
		return pol, nil
	}

	for _, rawDir := range strings.Split(trimmed, ";") {
		rawDir = strings.TrimSpace(rawDir)
		if rawDir == "" {
			continue
		}
		fields := strings.Fields(rawDir)
		if len(fields) == 0 {
			continue
		}
		name := strings.ToLower(fields[0])
		if _, exists := pol.Directives[name]; exists {
			// Per CSP3 §2.2.1, duplicate directives are ignored (first wins).
			continue
		}
		sources := fields[1:]
		if !isSupportedCSPDirective(name) {
			pol.Enforceable = false
			if pol.UnsupportedReason == "" {
				pol.UnsupportedReason = fmt.Sprintf("unsupported directive %q", name)
			}
			continue
		}
		hasFallback := hasEnforceableCSPFallback(sources)
		for _, src := range sources {
			if isUnsupportedCSPSource(src) && !hasFallback {
				pol.Enforceable = false
				if pol.UnsupportedReason == "" {
					pol.UnsupportedReason = fmt.Sprintf("unsupported source expression %q in %s", src, name)
				}
			}
		}
		pol.Directives[name] = sources
	}
	return pol, nil
}

// Allow checks whether loading or executing a resource under directive is permitted.
// If inline is true, 'unsafe-inline' is required in the effective directive.
// When multiple policies are present, all policies must allow the resource (intersection).
func (p *CSPPolicy) Allow(directive string, docURL, targetURL *url.URL, inline bool) bool {
	if p == nil {
		return true
	}
	if !p.allowSingle(directive, docURL, targetURL, inline) {
		return false
	}
	for _, ep := range p.extra {
		if !ep.Allow(directive, docURL, targetURL, inline) {
			return false
		}
	}
	return true
}

func (p *CSPPolicy) allowSingle(directive string, docURL, targetURL *url.URL, inline bool) bool {
	dir := strings.ToLower(strings.TrimSpace(directive))
	if !p.Enforceable && dir == CSPDirectiveScriptSrc {
		return false
	}
	sources, ok := p.Directives[dir]
	if !ok {
		sources, ok = p.Directives[CSPDirectiveDefaultSrc]
		if !ok {
			return true
		}
	}
	if len(sources) == 0 {
		return false
	}

	for _, s := range sources {
		if strings.EqualFold(s, "'none'") {
			return false
		}
	}

	if inline {
		for _, s := range sources {
			if strings.EqualFold(s, "'unsafe-inline'") {
				return true
			}
		}
		return false
	}

	return sourcesAllowURL(sources, docURL, targetURL)
}

// AllowInlineScript checks whether an inline <script> element with the given
// nonce attribute and text body is permitted under script-src (falling back to
// default-src). It supports 'unsafe-inline', 'nonce-<value>', and
// 'sha256-'/'sha384-'/'sha512-' hashes.
func (p *CSPPolicy) AllowInlineScript(docURL *url.URL, nonce, body string) bool {
	if p == nil {
		return true
	}
	if !p.allowInlineScriptSingle(docURL, nonce, body) {
		return false
	}
	for _, ep := range p.extra {
		if !ep.AllowInlineScript(docURL, nonce, body) {
			return false
		}
	}
	return true
}

func (p *CSPPolicy) allowInlineScriptSingle(docURL *url.URL, nonce, body string) bool {
	if !p.Enforceable {
		return false
	}
	sources, ok := p.Directives[CSPDirectiveScriptSrc]
	if !ok {
		sources, ok = p.Directives["script-src-elem"]
		if !ok {
			sources, ok = p.Directives[CSPDirectiveDefaultSrc]
			if !ok {
				return true
			}
		}
	}
	if len(sources) == 0 {
		return false
	}
	for _, s := range sources {
		if strings.EqualFold(s, "'none'") {
			return false
		}
	}
	trimmedNonce := strings.TrimSpace(nonce)
	for _, s := range sources {
		if strings.EqualFold(s, "'unsafe-inline'") {
			return true
		}
		if trimmedNonce != "" && matchCSPNonce(s, trimmedNonce) {
			return true
		}
		if matchCSPHash(s, body) {
			return true
		}
	}
	return false
}

func matchCSPNonce(expr, nonce string) bool {
	if len(expr) < 9 || expr[0] != '\'' || expr[len(expr)-1] != '\'' {
		return false
	}
	inner := expr[1 : len(expr)-1]
	if len(inner) <= 6 || !strings.EqualFold(inner[:6], "nonce-") {
		return false
	}
	return inner[6:] == nonce
}

func matchCSPHash(expr, body string) bool {
	if len(expr) < 10 || expr[0] != '\'' || expr[len(expr)-1] != '\'' {
		return false
	}
	inner := expr[1 : len(expr)-1]
	dash := strings.IndexByte(inner, '-')
	if dash <= 0 || dash == len(inner)-1 {
		return false
	}
	alg := strings.ToLower(inner[:dash])
	expected := inner[dash+1:]
	var sum []byte
	switch alg {
	case "sha256":
		h := sha256.Sum256([]byte(body))
		sum = h[:]
	case "sha384":
		h := sha512.Sum384([]byte(body))
		sum = h[:]
	case "sha512":
		h := sha512.Sum512([]byte(body))
		sum = h[:]
	default:
		return false
	}
	return base64.StdEncoding.EncodeToString(sum) == expected
}

func sourcesAllowURL(sources []string, docURL, targetURL *url.URL) bool {
	if len(sources) == 0 || targetURL == nil {
		return false
	}
	for _, s := range sources {
		if strings.EqualFold(s, "'none'") {
			return false
		}
	}
	for _, s := range sources {
		if matchCSPSource(s, docURL, targetURL) {
			return true
		}
	}
	return false
}

// AllowFormAction checks whether submitting a form to actionURL is permitted.
// Per CSP3, form-action does not fall back to default-src.
func (p *CSPPolicy) AllowFormAction(docURL, actionURL *url.URL) bool {
	return p.allowNoFallback(CSPDirectiveFormAction, docURL, actionURL)
}

// AllowBaseURI checks whether a <base> URL is permitted.
// Per CSP3, base-uri does not fall back to default-src.
func (p *CSPPolicy) AllowBaseURI(docURL, baseURL *url.URL) bool {
	return p.allowNoFallback(CSPDirectiveBaseURI, docURL, baseURL)
}

func (p *CSPPolicy) allowNoFallback(directive string, docURL, targetURL *url.URL) bool {
	if p == nil {
		return true
	}
	if !p.Enforceable {
		return false
	}
	if sources, ok := p.Directives[directive]; ok {
		if !sourcesAllowURL(sources, docURL, targetURL) {
			return false
		}
	}
	for _, ep := range p.extra {
		if !ep.allowNoFallback(directive, docURL, targetURL) {
			return false
		}
	}
	return true
}

// UpgradeInsecureRequests reports whether any policy in the set specifies
// the upgrade-insecure-requests directive.
func (p *CSPPolicy) UpgradeInsecureRequests() bool {
	if p == nil {
		return false
	}
	if _, ok := p.Directives[CSPDirectiveUpgradeInsecure]; ok {
		return true
	}
	for _, ep := range p.extra {
		if ep.UpgradeInsecureRequests() {
			return true
		}
	}
	return false
}

// UpgradeURL upgrades an http:// URL to https:// (clearing an explicit :80 port)
// when upgrade-insecure-requests is active; otherwise it returns u unchanged.
func (p *CSPPolicy) UpgradeURL(u *url.URL) *url.URL {
	if p == nil || !p.UpgradeInsecureRequests() || u == nil || !strings.EqualFold(u.Scheme, "http") {
		return u
	}
	cp := *u
	cp.Scheme = "https"
	if cp.Port() == "80" {
		host := cp.Hostname()
		if strings.Contains(host, ":") {
			cp.Host = "[" + host + "]"
		} else {
			cp.Host = host
		}
	}
	return &cp
}

// AllowRemoteScript enforces CSP for remote script execution and fails closed
// whenever a required policy cannot be enforced.
func AllowRemoteScript(pol *CSPPolicy, docURL, scriptURL *url.URL) error {
	if pol == nil {
		return nil
	}
	if err := RequireEnforceableCSP(pol); err != nil {
		return err
	}
	if !pol.Allow(CSPDirectiveScriptSrc, docURL, scriptURL, false) {
		return fmt.Errorf("%w: script-src denies %s", ErrCSPBlocked, scriptURL)
	}
	return nil
}

// RequireEnforceableCSP returns an error if a non-nil policy (or any intersected policy) cannot be enforced.
func RequireEnforceableCSP(pol *CSPPolicy) error {
	if pol == nil {
		return nil
	}
	if !pol.Enforceable {
		return fmt.Errorf("%w: %s", ErrCSPUnenforceable, pol.UnsupportedReason)
	}
	for _, ep := range pol.extra {
		if err := RequireEnforceableCSP(ep); err != nil {
			return err
		}
	}
	return nil
}

func isSupportedCSPDirective(name string) bool {
	switch name {
	case CSPDirectiveDefaultSrc,
		CSPDirectiveScriptSrc,
		CSPDirectiveStyleSrc,
		CSPDirectiveImgSrc,
		CSPDirectiveConnectSrc,
		CSPDirectiveFontSrc,
		CSPDirectiveFormAction,
		CSPDirectiveBaseURI,
		CSPDirectiveFrameAncestors,
		CSPDirectiveUpgradeInsecure,
		"object-src",
		"media-src",
		"frame-src",
		"child-src",
		"worker-src",
		"manifest-src",
		"report-uri",
		"report-to",
		"require-trusted-types-for",
		"trusted-types",
		"block-all-mixed-content",
		"script-src-elem",
		"script-src-attr",
		"style-src-elem",
		"style-src-attr",
		"navigate-to",
		"prefetch-src",
		"fenced-frame-src",
		"plugin-types",
		"disown-opener":
		return true
	default:
		return false
	}
}

func isUnsupportedCSPSource(src string) bool {
	lower := strings.ToLower(src)
	if strings.HasPrefix(lower, "'nonce-") ||
		lower == "'strict-dynamic'" {
		return true
	}
	return false
}

// hasEnforceableCSPFallback reports whether sources includes at least one
// standard CSP1/CSP2 source expression (e.g., 'self', 'unsafe-inline', *,
// scheme-source, or host-source) that can be enforced when 'strict-dynamic'
// or 'nonce-' is paired with backwards-compatible fallbacks per CSP3 §6.7.1.1.
func hasEnforceableCSPFallback(sources []string) bool {
	for _, src := range sources {
		lower := strings.ToLower(strings.TrimSpace(src))
		if lower == "" || isUnsupportedCSPSource(lower) {
			continue
		}
		if strings.HasPrefix(lower, "'") {
			switch lower {
			case "'self'", "'unsafe-inline'", "'none'":
				return true
			default:
				// Hashes, 'unsafe-eval', 'wasm-unsafe-eval', 'report-sample', etc.
				continue
			}
		}
		// Wildcard, scheme-source, or host/origin-source.
		return true
	}
	return false
}

func matchCSPSource(expr string, docURL, targetURL *url.URL) bool {
	lower := strings.ToLower(strings.TrimSpace(expr))
	switch lower {
	case "'none'", "'unsafe-inline'", "'unsafe-eval'", "'wasm-unsafe-eval'", "'strict-dynamic'", "'unsafe-hashes'", "'report-sample'":
		return false
	case "'self'":
		return sameOriginURL(docURL, targetURL)
	case "*":
		scheme := strings.ToLower(targetURL.Scheme)
		return scheme == "http" || scheme == "https"
	}
	if strings.HasPrefix(lower, "'nonce-") ||
		strings.HasPrefix(lower, "'sha256-") ||
		strings.HasPrefix(lower, "'sha384-") ||
		strings.HasPrefix(lower, "'sha512-") {
		return false
	}

	// Scheme-source: e.g., "https:", "data:"
	if strings.HasSuffix(lower, ":") && !strings.Contains(lower, "/") {
		return strings.EqualFold(targetURL.Scheme+":", lower)
	}

	// Origin or host-source
	if strings.Contains(lower, "://") {
		parsed, err := url.Parse(lower)
		if err != nil || parsed.Host == "" {
			return false
		}
		if !strings.EqualFold(parsed.Scheme, targetURL.Scheme) {
			return false
		}
		if !matchCSPHost(parsed.Hostname(), targetURL.Hostname()) {
			return false
		}
		if parsed.Port() != "" && parsed.Port() != effectivePort(targetURL) {
			return false
		}
		if parsed.Path != "" && parsed.Path != "/" {
			if strings.HasSuffix(parsed.Path, "/") {
				return strings.HasPrefix(targetURL.Path, parsed.Path)
			}
			return targetURL.Path == parsed.Path
		}
		return true
	}

	// Bare host or wildcard host without scheme (e.g., "cdn.example.test", "*.example.test")
	if docURL != nil && !strings.EqualFold(docURL.Scheme, targetURL.Scheme) {
		// Allow upgrade from http to https, deny downgrade.
		if !(strings.EqualFold(docURL.Scheme, "http") && strings.EqualFold(targetURL.Scheme, "https")) {
			return false
		}
	}
	return matchCSPHost(lower, targetURL.Hostname())
}

func matchCSPHost(pattern, host string) bool {
	pattern = strings.ToLower(pattern)
	host = strings.ToLower(host)
	if strings.HasPrefix(pattern, "*.") {
		suffix := pattern[1:] // ".example.test"
		return len(host) > len(suffix) && strings.HasSuffix(host, suffix)
	}
	return pattern == host
}
