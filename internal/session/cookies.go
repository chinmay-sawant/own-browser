package session

import (
	"errors"
	"net/http"
	"net/netip"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/chinmay-sawant/own-browser/internal/policy"
	"golang.org/x/net/publicsuffix"
)

// Limits on what one site, and all sites together, may keep.
const (
	maxCookieBytes      = 4096
	maxCookiesPerDomain = 50
	maxCookies          = 3000
)

// ErrCookieRejected is returned when a cookie violates scoping or security rules.
var ErrCookieRejected = errors.New("cookie rejected by policy")

// StoredCookie represents a cookie in the jar (and in durable snapshots for persistent cookies).
type StoredCookie struct {
	Name           string        `json:"name"`
	Value          string        `json:"value"`
	Domain         string        `json:"domain"`
	HostOnly       bool          `json:"host_only"`
	Path           string        `json:"path"`
	Expires        time.Time     `json:"expires"`
	Persistent     bool          `json:"persistent"`
	Secure         bool          `json:"secure"`
	HttpOnly       bool          `json:"http_only"`
	SameSite       http.SameSite `json:"same_site"`
	CreationTime   time.Time     `json:"creation_time"`
	LastAccessTime time.Time     `json:"last_access_time"`
}

type cookieKey struct {
	domain string
	path   string
	name   string
}

// CookieJar implements RFC 6265-style cookie scoping with separate server-header
// visibility and document.cookie visibility (HttpOnly never exposed to scripts).
type CookieJar struct {
	mu      sync.Mutex
	cookies map[cookieKey]StoredCookie
}

func NewCookieJar() *CookieJar {
	return &CookieJar{
		cookies: make(map[cookieKey]StoredCookie),
	}
}

// SetFromHeader parses and stores Set-Cookie response headers for requestURL.
func (j *CookieJar) SetFromHeader(requestURL *url.URL, headers []string, now time.Time) {
	if requestURL == nil || len(headers) == 0 {
		return
	}
	if now.IsZero() {
		now = time.Now()
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	for _, raw := range headers {
		_ = j.storeLocked(requestURL, raw, false, now)
	}
}

// SetFromScript parses and stores a document.cookie assignment for documentURL.
// Scripts cannot set HttpOnly cookies or overwrite an existing HttpOnly cookie.
func (j *CookieJar) SetFromScript(documentURL *url.URL, raw string, now time.Time) error {
	if documentURL == nil {
		return ErrCookieRejected
	}
	if now.IsZero() {
		now = time.Now()
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.storeLocked(documentURL, raw, true, now)
}

func (j *CookieJar) storeLocked(reqURL *url.URL, raw string, fromScript bool, now time.Time) error {
	if reqURL.Scheme != "http" && reqURL.Scheme != "https" {
		return ErrCookieRejected
	}
	reqHost := strings.ToLower(reqURL.Hostname())
	if reqHost == "" {
		return ErrCookieRejected
	}
	parts := strings.Split(raw, ";")
	if len(parts) == 0 {
		return ErrCookieRejected
	}
	nv := strings.TrimSpace(parts[0])
	eq := strings.IndexByte(nv, '=')
	if eq <= 0 {
		return ErrCookieRejected
	}
	name := strings.TrimSpace(nv[:eq])
	value := strings.TrimSpace(nv[eq+1:])
	if name == "" || strings.ContainsAny(name, " \t\r\n;,") {
		return ErrCookieRejected
	}
	if len(name)+len(value) > maxCookieBytes {
		return ErrCookieRejected
	}

	c := StoredCookie{
		Name:           name,
		Value:          value,
		Domain:         reqHost,
		HostOnly:       true,
		Path:           defaultCookiePath(reqURL.Path),
		SameSite:       http.SameSiteLaxMode, // modern default
		CreationTime:   now,
		LastAccessTime: now,
	}

	hasMaxAge := false
	expired := false

	for _, attr := range parts[1:] {
		attr = strings.TrimSpace(attr)
		if attr == "" {
			continue
		}
		k, v, hasVal := strings.Cut(attr, "=")
		k = strings.ToLower(strings.TrimSpace(k))
		v = strings.TrimSpace(v)
		switch k {
		case "domain":
			if !hasVal || v == "" {
				continue
			}
			dom := strings.ToLower(strings.TrimPrefix(v, "."))
			if !validCookieDomain(reqHost, dom) {
				return ErrCookieRejected
			}
			// A shared suffix such as co.uk may only name the host itself, and
			// then the cookie stays on that host.
			if isPublicSuffix(dom) {
				if dom != reqHost {
					return ErrCookieRejected
				}
				continue
			}
			c.Domain = dom
			c.HostOnly = false
		case "path":
			if hasVal && strings.HasPrefix(v, "/") {
				c.Path = v
			}
		case "secure":
			c.Secure = true
		case "httponly":
			if fromScript {
				return ErrCookieRejected
			}
			c.HttpOnly = true
		case "max-age":
			if !hasVal {
				continue
			}
			secs, err := strconv.Atoi(v)
			if err != nil {
				continue
			}
			hasMaxAge = true
			if secs <= 0 {
				expired = true
				c.Persistent = false
			} else {
				c.Persistent = true
				c.Expires = now.Add(time.Duration(secs) * time.Second)
			}
		case "expires":
			if hasMaxAge || !hasVal {
				continue
			}
			if exp, err := parseCookieTime(v); err == nil {
				c.Persistent = true
				c.Expires = exp
				if !exp.After(now) {
					expired = true
				}
			}
		case "samesite":
			switch strings.ToLower(v) {
			case "strict":
				c.SameSite = http.SameSiteStrictMode
			case "lax":
				c.SameSite = http.SameSiteLaxMode
			case "none":
				c.SameSite = http.SameSiteNoneMode
			}
		}
	}

	// Secure cookies cannot be set from a non-HTTPS context.
	if c.Secure && reqURL.Scheme != "https" {
		return ErrCookieRejected
	}
	// SameSite=None requires Secure.
	if c.SameSite == http.SameSiteNoneMode && !c.Secure {
		return ErrCookieRejected
	}

	key := cookieKey{domain: c.Domain, path: c.Path, name: c.Name}
	if existing, ok := j.cookies[key]; ok {
		if fromScript && existing.HttpOnly {
			// RFC 6265: non-HTTP API must not overwrite or delete an HttpOnly cookie.
			return ErrCookieRejected
		}
		c.CreationTime = existing.CreationTime
	}
	if expired {
		delete(j.cookies, key)
		return nil
	}
	j.cookies[key] = c
	j.evictLocked(c.Domain)
	return nil
}

// evictLocked drops the least recently used cookies beyond the limits.
func (j *CookieJar) evictLocked(domain string) {
	inDomain := 0
	for k := range j.cookies {
		if k.domain == domain {
			inDomain++
		}
	}
	for inDomain > maxCookiesPerDomain || len(j.cookies) > maxCookies {
		var oldest cookieKey
		var when time.Time
		for k, c := range j.cookies {
			if inDomain > maxCookiesPerDomain && k.domain != domain {
				continue
			}
			if when.IsZero() || c.LastAccessTime.Before(when) {
				oldest, when = k, c.LastAccessTime
			}
		}
		delete(j.cookies, oldest)
		if oldest.domain == domain {
			inDomain--
		}
	}
}

func isPublicSuffix(domain string) bool {
	suffix, _ := publicsuffix.PublicSuffix(domain)
	return suffix == domain
}

// CookiesForRequest returns cookies visible on an HTTP request (including HttpOnly).
// siteURL is the top-level site initiating the request (used for SameSite checks);
// if nil, the request is treated as same-site.
func (j *CookieJar) CookiesForRequest(requestURL, siteURL *url.URL, method string, isTopLevelNav bool, now time.Time) []*http.Cookie {
	if requestURL == nil || (requestURL.Scheme != "http" && requestURL.Scheme != "https") {
		return nil
	}
	if now.IsZero() {
		now = time.Now()
	}
	reqHost := strings.ToLower(requestURL.Hostname())
	reqPath := requestURL.Path
	if reqPath == "" {
		reqPath = "/"
	}
	isHTTPS := requestURL.Scheme == "https"
	sameSite := siteURL == nil || isSameSite(siteURL, requestURL)
	safeMethod := strings.EqualFold(method, http.MethodGet) || strings.EqualFold(method, http.MethodHead)

	j.mu.Lock()
	defer j.mu.Unlock()

	var matched []StoredCookie
	for k, c := range j.cookies {
		if c.Persistent && !c.Expires.After(now) {
			delete(j.cookies, k)
			continue
		}
		if c.Secure && !isHTTPS {
			continue
		}
		if !domainMatches(reqHost, c.Domain, c.HostOnly) {
			continue
		}
		if !pathMatches(reqPath, c.Path) {
			continue
		}
		switch c.SameSite {
		case http.SameSiteStrictMode:
			if !sameSite {
				continue
			}
		case http.SameSiteLaxMode, http.SameSiteDefaultMode:
			if !sameSite && !(isTopLevelNav && safeMethod) {
				continue
			}
		case http.SameSiteNoneMode:
			if !c.Secure {
				continue
			}
		}
		c.LastAccessTime = now
		j.cookies[k] = c
		matched = append(matched, c)
	}

	sortMatchedCookies(matched)
	out := make([]*http.Cookie, len(matched))
	for i, c := range matched {
		out[i] = &http.Cookie{
			Name:     c.Name,
			Value:    c.Value,
			Domain:   c.Domain,
			Path:     c.Path,
			Expires:  c.Expires,
			Secure:   c.Secure,
			HttpOnly: c.HttpOnly,
			SameSite: c.SameSite,
		}
	}
	return out
}

// CookieHeader formats the Cookie request header for server-side visibility.
func (j *CookieJar) CookieHeader(requestURL, siteURL *url.URL, method string, isTopLevelNav bool, now time.Time) string {
	list := j.CookiesForRequest(requestURL, siteURL, method, isTopLevelNav, now)
	if len(list) == 0 {
		return ""
	}
	var b strings.Builder
	for i, c := range list {
		if i > 0 {
			b.WriteString("; ")
		}
		b.WriteString(c.Name)
		b.WriteByte('=')
		b.WriteString(c.Value)
	}
	return b.String()
}

// DocumentCookie returns the document.cookie string visible to scripts for documentURL.
// HttpOnly cookies are NEVER included.
func (j *CookieJar) DocumentCookie(documentURL *url.URL, now time.Time) string {
	if documentURL == nil || (documentURL.Scheme != "http" && documentURL.Scheme != "https") {
		return ""
	}
	if now.IsZero() {
		now = time.Now()
	}
	reqHost := strings.ToLower(documentURL.Hostname())
	reqPath := documentURL.Path
	if reqPath == "" {
		reqPath = "/"
	}
	isHTTPS := documentURL.Scheme == "https"

	j.mu.Lock()
	defer j.mu.Unlock()

	var matched []StoredCookie
	for k, c := range j.cookies {
		if c.Persistent && !c.Expires.After(now) {
			delete(j.cookies, k)
			continue
		}
		if c.HttpOnly {
			continue
		}
		if c.Secure && !isHTTPS {
			continue
		}
		if !domainMatches(reqHost, c.Domain, c.HostOnly) {
			continue
		}
		if !pathMatches(reqPath, c.Path) {
			continue
		}
		matched = append(matched, c)
	}
	sortMatchedCookies(matched)
	var b strings.Builder
	for i, c := range matched {
		if i > 0 {
			b.WriteString("; ")
		}
		b.WriteString(c.Name)
		b.WriteByte('=')
		b.WriteString(c.Value)
	}
	return b.String()
}

// ClearOrigin removes all cookies matching origin's host (respecting Secure for HTTP origins).
func (j *CookieJar) ClearOrigin(origin policy.Origin) {
	if origin.IsZero() {
		return
	}
	host := origin.Host()
	j.mu.Lock()
	defer j.mu.Unlock()
	for k, c := range j.cookies {
		if c.Domain == host || (!c.HostOnly && domainMatches(host, c.Domain, false)) {
			delete(j.cookies, k)
		}
	}
}

// ClearSession removes all non-persistent session cookies (e.g., on browser restart).
func (j *CookieJar) ClearSession() {
	j.mu.Lock()
	defer j.mu.Unlock()
	for k, c := range j.cookies {
		if !c.Persistent {
			delete(j.cookies, k)
		}
	}
}

// ClearAll removes every cookie from the jar.
func (j *CookieJar) ClearAll() {
	j.mu.Lock()
	defer j.mu.Unlock()
	clear(j.cookies)
}

// PersistentSnapshot returns all non-expired persistent cookies for disk storage.
func (j *CookieJar) PersistentSnapshot(now time.Time) []StoredCookie {
	if now.IsZero() {
		now = time.Now()
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	var out []StoredCookie
	for k, c := range j.cookies {
		if !c.Persistent {
			continue
		}
		if !c.Expires.After(now) {
			delete(j.cookies, k)
			continue
		}
		out = append(out, c)
	}
	sortMatchedCookies(out)
	return out
}

// LoadSnapshot restores persistent non-expired cookies into the jar.
func (j *CookieJar) LoadSnapshot(cookies []StoredCookie, now time.Time) {
	if now.IsZero() {
		now = time.Now()
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	for _, c := range cookies {
		if !c.Persistent || !c.Expires.After(now) {
			continue
		}
		key := cookieKey{domain: c.Domain, path: c.Path, name: c.Name}
		j.cookies[key] = c
	}
}

func sortMatchedCookies(list []StoredCookie) {
	sort.Slice(list, func(i, k int) bool {
		if len(list[i].Path) != len(list[k].Path) {
			return len(list[i].Path) > len(list[k].Path)
		}
		if !list[i].CreationTime.Equal(list[k].CreationTime) {
			return list[i].CreationTime.Before(list[k].CreationTime)
		}
		return list[i].Name < list[k].Name
	})
}

func defaultCookiePath(reqPath string) string {
	if reqPath == "" || !strings.HasPrefix(reqPath, "/") {
		return "/"
	}
	if reqPath == "/" {
		return "/"
	}
	idx := strings.LastIndexByte(reqPath, '/')
	if idx <= 0 {
		return "/"
	}
	return reqPath[:idx]
}

func validCookieDomain(reqHost, dom string) bool {
	if dom == "" {
		return false
	}
	if reqHost == dom {
		return true
	}
	// IP addresses cannot use domain-wide suffix cookies.
	if _, err := netip.ParseAddr(reqHost); err == nil {
		return false
	}
	// Reject bare single-label TLDs (like "test" or "com") when setting domain cookies.
	if !strings.Contains(dom, ".") {
		return false
	}
	return strings.HasSuffix(reqHost, "."+dom)
}

func domainMatches(reqHost, cookieDomain string, hostOnly bool) bool {
	if hostOnly {
		return reqHost == cookieDomain
	}
	return reqHost == cookieDomain || strings.HasSuffix(reqHost, "."+cookieDomain)
}

func pathMatches(reqPath, cookiePath string) bool {
	if reqPath == cookiePath {
		return true
	}
	if strings.HasPrefix(reqPath, cookiePath) {
		if strings.HasSuffix(cookiePath, "/") {
			return true
		}
		if len(reqPath) > len(cookiePath) && reqPath[len(cookiePath)] == '/' {
			return true
		}
	}
	return false
}

func isSameSite(a, b *url.URL) bool {
	if a == nil || b == nil {
		return false
	}
	if !strings.EqualFold(a.Scheme, b.Scheme) {
		return false
	}
	return registrableSite(strings.ToLower(a.Hostname())) == registrableSite(strings.ToLower(b.Hostname()))
}

func registrableSite(host string) string {
	if _, err := netip.ParseAddr(host); err == nil {
		return host
	}
	if site, err := publicsuffix.EffectiveTLDPlusOne(host); err == nil {
		return site
	}
	return host
}

func parseCookieTime(raw string) (time.Time, error) {
	layouts := []string{
		http.TimeFormat,
		time.RFC1123,
		time.RFC1123Z,
		time.RFC850,
		time.ANSIC,
		"Mon, 02-Jan-2006 15:04:05 MST",
		"Mon, 2-Jan-2006 15:04:05 MST",
	}
	for _, layout := range layouts {
		if t, err := time.Parse(layout, raw); err == nil {
			return t, nil
		}
	}
	return time.Time{}, errors.New("invalid cookie date")
}
