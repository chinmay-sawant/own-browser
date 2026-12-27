package policy

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

var (
	ErrCrossOriginDenied       = errors.New("policy: cross-origin document access denied")
	ErrFramesDisabled          = errors.New("policy: frames are disabled until parent/child origin isolation is verified")
	ErrDisallowedNavigation    = errors.New("policy: disallowed navigation scheme")
	ErrActiveMixedContent      = errors.New("policy: active mixed content blocked")
	ErrInvalidTLS              = errors.New("policy: invalid TLS certificate chain")
	ErrDownloadUnconfirmed     = errors.New("policy: download requires explicit trusted confirmation")
	ErrDownloadAutoLaunch      = errors.New("policy: automatic launch of downloaded files is forbidden")
	ErrDownloadPathEscape      = errors.New("policy: download path escapes selected directory")
	ErrDownloadFileExists      = errors.New("policy: implicit overwrite of existing file is forbidden")
	ErrDownloadInvalidTarget   = errors.New("policy: invalid download destination")
	ErrSyntheticUserActivation = errors.New("policy: synthetic events cannot grant user activation")
)

// sameOriginURL compares two URLs by scheme, host, and effective port.
// Unexported to avoid any symbol collision with origin.go.
func sameOriginURL(a, b *url.URL) bool {
	if a == nil || b == nil {
		return false
	}
	sa := strings.ToLower(a.Scheme)
	sb := strings.ToLower(b.Scheme)
	if sa != sb {
		return false
	}
	if sa != "http" && sa != "https" {
		return false
	}
	ha := strings.ToLower(a.Hostname())
	hb := strings.ToLower(b.Hostname())
	if ha == "" || ha != hb {
		return false
	}
	return effectivePort(a) == effectivePort(b)
}

func serializeOriginURL(u *url.URL) string {
	if u == nil {
		return ""
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return ""
	}
	port := u.Port()
	if port == "" || port == defaultPortForScheme(scheme) {
		return scheme + "://" + host
	}
	return scheme + "://" + host + ":" + port
}

func effectivePort(u *url.URL) string {
	if u == nil {
		return ""
	}
	if p := u.Port(); p != "" {
		return p
	}
	return defaultPortForScheme(strings.ToLower(u.Scheme))
}

func defaultPortForScheme(scheme string) string {
	switch scheme {
	case "http":
		return "80"
	case "https":
		return "443"
	default:
		return ""
	}
}

// CheckDocumentRead enforces same-origin document reads (P09.10).
func CheckDocumentRead(requesterURL, targetURL *url.URL) error {
	if !sameOriginURL(requesterURL, targetURL) {
		return fmt.Errorf("%w: %s cannot read %s", ErrCrossOriginDenied, serializeOriginURL(requesterURL), serializeOriginURL(targetURL))
	}
	return nil
}

// CheckNavigation validates allowed top-level navigation targets (P09.10).
func CheckNavigation(fromURL, toURL *url.URL) error {
	if toURL == nil {
		return fmt.Errorf("%w: nil target URL", ErrDisallowedNavigation)
	}
	scheme := strings.ToLower(toURL.Scheme)
	switch scheme {
	case "http", "https":
		if toURL.Hostname() == "" {
			return fmt.Errorf("%w: missing host", ErrDisallowedNavigation)
		}
		return nil
	case "about":
		if strings.EqualFold(toURL.Opaque, "blank") {
			return nil
		}
		return fmt.Errorf("%w: unsupported about:%s", ErrDisallowedNavigation, toURL.Opaque)
	default:
		return fmt.Errorf("%w: scheme %q", ErrDisallowedNavigation, scheme)
	}
}

// FramePolicy controls whether subframes/iframes are permitted (P09.10).
// The zero value keeps frames disabled.
type FramePolicy struct {
	FramesEnabled bool
}

// AllowFrame returns an error unless frames are explicitly enabled.
func (fp FramePolicy) AllowFrame(parentURL, childURL *url.URL) error {
	if !fp.FramesEnabled {
		return ErrFramesDisabled
	}
	if err := CheckNavigation(parentURL, childURL); err != nil {
		return err
	}
	return nil
}

// ResourceKind identifies the destination class of a subresource request.
type ResourceKind string

const (
	ResourceDocument ResourceKind = "document"
	ResourceScript   ResourceKind = "script"
	ResourceStyle    ResourceKind = "style"
	ResourceFont     ResourceKind = "font"
	ResourceFetch    ResourceKind = "fetch"
	ResourceXHR      ResourceKind = "xhr"
	ResourceImage    ResourceKind = "image"
)

// IsActiveContent reports whether kind is treated as active mixed content (P09.13).
func IsActiveContent(kind ResourceKind) bool {
	switch kind {
	case ResourceScript, ResourceStyle, ResourceFont, ResourceFetch, ResourceXHR:
		return true
	default:
		return false
	}
}

// CheckMixedContent blocks active mixed content loaded by an HTTPS document (P09.13).
func CheckMixedContent(docURL, resourceURL *url.URL, kind ResourceKind) error {
	if docURL == nil || resourceURL == nil {
		return nil
	}
	if strings.EqualFold(docURL.Scheme, "https") && strings.EqualFold(resourceURL.Scheme, "http") && IsActiveContent(kind) {
		return fmt.Errorf("%w: %s resource %s blocked on https document", ErrActiveMixedContent, kind, resourceURL)
	}
	return nil
}

// TLSState describes the TLS verification status for a navigation hop.
type TLSState struct {
	Valid           bool
	Err             error
	UntrustedReason string
}

// SecurityIndicator is the trusted browser chrome security indicator state.
type SecurityIndicator string

const (
	IndicatorSecure   SecurityIndicator = "secure"
	IndicatorInsecure SecurityIndicator = "insecure"
	IndicatorError    SecurityIndicator = "error"
)

// EvaluateNavigationSecurity evaluates a redirect chain and TLS states (P09.13).
// Invalid TLS chains fail with an error for trusted UI display, and a redirect
// from HTTPS to HTTP never retains an obsolete secure indicator.
func EvaluateNavigationSecurity(hops []*url.URL, tlsStates []TLSState) (SecurityIndicator, error) {
	if len(hops) == 0 {
		return IndicatorError, fmt.Errorf("%w: empty navigation chain", ErrDisallowedNavigation)
	}
	for i, hop := range hops {
		if hop == nil {
			return IndicatorError, fmt.Errorf("%w: nil hop %d", ErrDisallowedNavigation, i)
		}
		if strings.EqualFold(hop.Scheme, "https") {
			if i >= len(tlsStates) || !tlsStates[i].Valid || tlsStates[i].Err != nil {
				reason := "unverified certificate chain"
				if i < len(tlsStates) {
					if tlsStates[i].Err != nil {
						reason = tlsStates[i].Err.Error()
					} else if tlsStates[i].UntrustedReason != "" {
						reason = tlsStates[i].UntrustedReason
					}
				}
				return IndicatorError, fmt.Errorf("%w: %s", ErrInvalidTLS, reason)
			}
		}
	}

	final := hops[len(hops)-1]
	if strings.EqualFold(final.Scheme, "https") {
		return IndicatorSecure, nil
	}
	return IndicatorInsecure, nil
}

// Permission enumerates sensitive browser capabilities (P09.14).
type Permission string

const (
	PermissionClipboard     Permission = "clipboard"
	PermissionCamera        Permission = "camera"
	PermissionMicrophone    Permission = "microphone"
	PermissionGeolocation   Permission = "geolocation"
	PermissionFileAccess    Permission = "file-access"
	PermissionNotifications Permission = "notifications"
)

// PermissionDecision is the outcome of a permission check.
// Zero value is PermissionDenied (default-deny).
type PermissionDecision int

const (
	PermissionDenied PermissionDecision = iota
	PermissionGranted
)

// PermissionPolicy stores explicit per-origin permission overrides.
// All permissions default to denied.
type PermissionPolicy struct {
	grants map[string]map[Permission]PermissionDecision
}

// NewPermissionPolicy returns a default-deny permission policy.
func NewPermissionPolicy() *PermissionPolicy {
	return &PermissionPolicy{
		grants: make(map[string]map[Permission]PermissionDecision),
	}
}

// Check returns PermissionDenied unless an explicit grant exists for originURL and perm.
func (pp *PermissionPolicy) Check(originURL *url.URL, perm Permission) PermissionDecision {
	if pp == nil || originURL == nil {
		return PermissionDenied
	}
	key := serializeOriginURL(originURL)
	if key == "" {
		return PermissionDenied
	}
	if perms, ok := pp.grants[key]; ok {
		if dec, ok := perms[perm]; ok {
			return dec
		}
	}
	return PermissionDenied
}

// EventActivation represents an input event evaluated for user activation (P09.14).
type EventActivation struct {
	IsTrusted bool
	EventType string
	Timestamp time.Time
}

// UserActivationState tracks whether a document holds valid trusted user activation.
type UserActivationState struct {
	Active      bool
	LastTrusted time.Time
}

// RecordEvent updates user activation state. Synthetic events (IsTrusted == false)
// cannot grant user activation.
func (u *UserActivationState) RecordEvent(ev EventActivation) error {
	if !ev.IsTrusted {
		return ErrSyntheticUserActivation
	}
	switch strings.ToLower(strings.TrimSpace(ev.EventType)) {
	case "click", "keydown", "pointerdown", "mousedown", "submit":
		u.Active = true
		if ev.Timestamp.IsZero() {
			u.LastTrusted = time.Now()
		} else {
			u.LastTrusted = ev.Timestamp
		}
		return nil
	default:
		return nil
	}
}

// DownloadRequest describes an opt-in file download request (P09.15).
type DownloadRequest struct {
	SourceURL        *url.URL
	ConfirmedByUser  bool
	SelectedDir      string
	SelectedFilename string
	AutoLaunch       bool
}

// ValidateDownload enforces trusted confirmation, user-selected destination,
// no directory escape, no implicit overwrite, and no automatic launch (P09.15).
func ValidateDownload(req DownloadRequest) (string, error) {
	if !req.ConfirmedByUser {
		return "", ErrDownloadUnconfirmed
	}
	if req.AutoLaunch {
		return "", ErrDownloadAutoLaunch
	}
	if strings.TrimSpace(req.SelectedDir) == "" || !filepath.IsAbs(req.SelectedDir) {
		return "", fmt.Errorf("%w: selected directory must be an absolute path", ErrDownloadInvalidTarget)
	}
	name := req.SelectedFilename
	if strings.TrimSpace(name) == "" || strings.ContainsRune(name, '\x00') {
		return "", fmt.Errorf("%w: empty or invalid filename", ErrDownloadInvalidTarget)
	}
	if strings.ContainsAny(name, `/\`) || name == "." || name == ".." || strings.Contains(name, "..") {
		return "", fmt.Errorf("%w: filename %q contains path traversal", ErrDownloadPathEscape, name)
	}

	cleanDir := filepath.Clean(req.SelectedDir)
	dest := filepath.Clean(filepath.Join(cleanDir, name))

	rel, err := filepath.Rel(cleanDir, dest)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", fmt.Errorf("%w: %q escapes %q", ErrDownloadPathEscape, dest, cleanDir)
	}

	if _, err := os.Lstat(dest); err == nil {
		return "", fmt.Errorf("%w: %s", ErrDownloadFileExists, dest)
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("%w: stat destination: %v", ErrDownloadInvalidTarget, err)
	}

	return dest, nil
}

// Secret scrubbing patterns (P09.16).
var (
	reAuthHeader  = regexp.MustCompile(`(?im)^((?:Proxy-)?Authorization|Cookie|Set-Cookie|X-API-Key|X-Auth-Token)\s*:\s*.*$`)
	reBearerToken = regexp.MustCompile(`(?i)\b(Bearer|Basic)\s+[A-Za-z0-9._~+/=-]{6,}`)
	reURLUserInfo = regexp.MustCompile(`(https?://)([^/\s@]+)@`)
	reQuerySecret = regexp.MustCompile(`(?i)([?&](?:token|access_token|refresh_token|api_key|apikey|password|passwd|secret|session|session_id|auth)=)([^&#\s"']+)`)
	reJSONSecret  = regexp.MustCompile(`(?i)("(?:password|passwd|secret|token|access_token|api_key|apikey|authorization|cookie|session_token)"\s*:\s*)"([^"]*)"`)
	rePrefixedKey = regexp.MustCompile(`\b(?:sk-[A-Za-z0-9_-]{8,}|ghp_[A-Za-z0-9]{10,}|AKIA[0-9A-Z]{16})\b`)
	sensitiveHdrs = map[string]struct{}{
		"authorization":       {},
		"proxy-authorization": {},
		"cookie":              {},
		"set-cookie":          {},
		"x-api-key":           {},
		"x-auth-token":        {},
	}
)

// ScrubSecrets redacts credentials, tokens, cookies, and API keys from
// console exports, crash reports, and network logs (P09.16).
func ScrubSecrets(input string) string {
	s := input
	s = reAuthHeader.ReplaceAllString(s, "$1: [REDACTED]")
	s = reBearerToken.ReplaceAllString(s, "$1 [REDACTED]")
	s = reURLUserInfo.ReplaceAllString(s, "$1[REDACTED]@")
	s = reQuerySecret.ReplaceAllString(s, "$1[REDACTED]")
	s = reJSONSecret.ReplaceAllString(s, `$1"[REDACTED]"`)
	s = rePrefixedKey.ReplaceAllString(s, "[REDACTED]")
	return s
}

// ScrubHeaders returns a cloned http.Header with sensitive credential headers redacted.
func ScrubHeaders(h http.Header) http.Header {
	out := make(http.Header, len(h))
	for k, vals := range h {
		if _, sensitive := sensitiveHdrs[strings.ToLower(strings.TrimSpace(k))]; sensitive {
			out[k] = []string{"[REDACTED]"}
			continue
		}
		cp := make([]string, len(vals))
		for i, v := range vals {
			cp[i] = ScrubSecrets(v)
		}
		out[k] = cp
	}
	return out
}

// ScrubExport redacts secrets from named export artifacts (console, crash, network).
func ScrubExport(exportKind, payload string) string {
	return ScrubSecrets(payload)
}
