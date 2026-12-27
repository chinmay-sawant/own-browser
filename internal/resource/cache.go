package resource

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/chinmay-sawant/own-browser/internal/policy"
)

// CacheStats records observable HTTP cache hits, misses, revalidations, and stores.
type CacheStats struct {
	Hits          int64
	Misses        int64
	Revalidations int64
	Stores        int64
}

type cacheKey struct {
	owner     policy.PersistentKey
	method    string
	url       string
	authScope string
}

type cacheEntry struct {
	status      int
	header      http.Header
	body        []byte
	storedAt    time.Time
	freshUntil  time.Time
	mustReval   bool
	etag        string
	lastMod     string
	varyHeaders []string
	varyValues  map[string]string
}

// HTTPCache is an in-memory HTTP cache partitioned by (profile, origin) and
// authentication scope. It supports freshness (Cache-Control max-age / Expires),
// Vary negotiation, ETag / Last-Modified 304 revalidation, no-store, and
// origin-scoped clearing.
type HTTPCache struct {
	mu      sync.Mutex
	entries map[cacheKey][]*cacheEntry
	now     func() time.Time
	stats   CacheStats
}

// NewHTTPCache constructs a partitioned HTTP cache. If clock is nil, time.Now is used.
func NewHTTPCache(clock func() time.Time) *HTTPCache {
	if clock == nil {
		clock = time.Now
	}
	return &HTTPCache{
		entries: make(map[cacheKey][]*cacheEntry),
		now:     clock,
	}
}

// Stats returns a snapshot of cache hit, miss, revalidation, and store counts.
func (c *HTTPCache) Stats() CacheStats {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.stats
}

// ClearOrigin evicts every cached representation belonging to owner without
// affecting any other origin or profile.
func (c *HTTPCache) ClearOrigin(owner policy.PersistentKey) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for k := range c.entries {
		if k.owner == owner {
			delete(c.entries, k)
		}
	}
}

// ClearAll evicts every cached representation across all partitions.
func (c *HTTPCache) ClearAll() {
	c.mu.Lock()
	defer c.mu.Unlock()
	clear(c.entries)
}

// Do executes req through transport using the partition identified by owner.
// Only GET and HEAD requests are eligible for cache reuse.
func (c *HTTPCache) Do(ctx context.Context, owner policy.PersistentKey, transport http.RoundTripper, req *http.Request) (*http.Response, error) {
	if req == nil || transport == nil {
		return nil, ErrDestination
	}
	if ctx != nil {
		req = req.Clone(ctx)
	} else {
		req = req.Clone(req.Context())
	}

	reqCC := parseCacheControl(req.Header.Values("Cache-Control"))
	cacheableMethod := req.Method == http.MethodGet || req.Method == http.MethodHead
	if !cacheableMethod || owner.IsZero() || reqCC["no-store"] != "" {
		return transport.RoundTrip(req)
	}

	key := cacheKey{
		owner:     owner,
		method:    req.Method,
		url:       req.URL.String(),
		authScope: computeAuthScope(req),
	}

	now := c.now()
	var candidate *cacheEntry
	c.mu.Lock()
	if variants := c.entries[key]; len(variants) > 0 {
		candidate = matchVariant(variants, req.Header)
	}
	if candidate != nil && reqCC["no-cache"] == "" && !candidate.mustReval && now.Before(candidate.freshUntil) {
		c.stats.Hits++
		resp := buildCachedResponse(req, candidate)
		c.mu.Unlock()
		return resp, nil
	}
	if candidate == nil {
		c.stats.Misses++
	}
	c.mu.Unlock()

	// Stale or no-cache candidate with validator: issue conditional request.
	outReq := req.Clone(req.Context())
	if candidate != nil {
		if candidate.etag != "" {
			outReq.Header.Set("If-None-Match", candidate.etag)
		}
		if candidate.lastMod != "" {
			outReq.Header.Set("If-Modified-Since", candidate.lastMod)
		}
	}

	resp, err := transport.RoundTrip(outReq)
	if err != nil {
		return nil, err
	}

	// Normalize response headers so non-canonical map literals from test transports work cleanly.
	canonicalRespHeader := make(http.Header, len(resp.Header))
	for k, vals := range resp.Header {
		ck := http.CanonicalHeaderKey(k)
		canonicalRespHeader[ck] = append(canonicalRespHeader[ck], vals...)
	}
	resp.Header = canonicalRespHeader

	// 304 Not Modified: refresh stored representation and return cached body.
	if resp.StatusCode == http.StatusNotModified && candidate != nil {
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()

		merged := candidate.header.Clone()
		for k, vals := range resp.Header {
			merged[k] = append([]string(nil), vals...)
		}
		refreshed := c.now()
		respCC := parseCacheControl(merged.Values("Cache-Control"))
		freshUntil, mustReval := computeFreshness(refreshed, merged, respCC)

		c.mu.Lock()
		candidate.header = merged
		candidate.storedAt = refreshed
		candidate.freshUntil = freshUntil
		candidate.mustReval = mustReval
		if etag := merged.Get("ETag"); etag != "" {
			candidate.etag = etag
		}
		if lm := merged.Get("Last-Modified"); lm != "" {
			candidate.lastMod = lm
		}
		c.stats.Revalidations++
		out := buildCachedResponse(req, candidate)
		c.mu.Unlock()
		return out, nil
	}

	// Read body so we can both return it and (if cacheable) store it.
	bodyBytes, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	_ = resp.Body.Close()
	if err != nil {
		return nil, err
	}
	if len(bodyBytes) > maxBody {
		return nil, ErrBody
	}
	resp.Body = io.NopCloser(bytes.NewReader(bodyBytes))

	if shouldStore(resp, req) {
		storedAt := c.now()
		respCC := parseCacheControl(resp.Header.Values("Cache-Control"))
		freshUntil, mustReval := computeFreshness(storedAt, resp.Header, respCC)
		varyHeaders, varyValues := extractVary(resp.Header, req.Header)
		entry := &cacheEntry{
			status:      resp.StatusCode,
			header:      resp.Header.Clone(),
			body:        append([]byte(nil), bodyBytes...),
			storedAt:    storedAt,
			freshUntil:  freshUntil,
			mustReval:   mustReval,
			etag:        resp.Header.Get("ETag"),
			lastMod:     resp.Header.Get("Last-Modified"),
			varyHeaders: varyHeaders,
			varyValues:  varyValues,
		}
		c.mu.Lock()
		c.storeLocked(key, entry)
		c.stats.Stores++
		c.mu.Unlock()
	}

	return resp, nil
}

func (c *HTTPCache) storeLocked(key cacheKey, entry *cacheEntry) {
	variants := c.entries[key]
	for i, existing := range variants {
		if sameVarySignature(existing, entry) {
			variants[i] = entry
			c.entries[key] = variants
			return
		}
	}
	c.entries[key] = append(variants, entry)
}

func buildCachedResponse(req *http.Request, entry *cacheEntry) *http.Response {
	return &http.Response{
		StatusCode: entry.status,
		Status:     strconv.Itoa(entry.status) + " " + http.StatusText(entry.status),
		Proto:      "HTTP/1.1",
		ProtoMajor: 1,
		ProtoMinor: 1,
		Header:     entry.header.Clone(),
		Body:       io.NopCloser(bytes.NewReader(entry.body)),
		Request:    req,
	}
}

func shouldStore(resp *http.Response, req *http.Request) bool {
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNonAuthoritativeInfo &&
		resp.StatusCode != http.StatusMovedPermanently && resp.StatusCode != http.StatusNotFound &&
		resp.StatusCode != http.StatusGone {
		return false
	}
	respCC := parseCacheControl(resp.Header.Values("Cache-Control"))
	if _, noStore := respCC["no-store"]; noStore {
		return false
	}
	for _, v := range resp.Header.Values("Vary") {
		for _, field := range strings.Split(v, ",") {
			if strings.TrimSpace(field) == "*" {
				return false
			}
		}
	}
	// Authenticated responses require explicit caching permission or validator
	// (RFC 9111 private/public/max-age/must-revalidate).
	if req.Header.Get("Authorization") != "" {
		_, hasMaxAge := respCC["max-age"]
		_, hasPrivate := respCC["private"]
		_, hasPublic := respCC["public"]
		_, hasReval := respCC["must-revalidate"]
		if !hasMaxAge && !hasPrivate && !hasPublic && !hasReval && resp.Header.Get("ETag") == "" {
			return false
		}
	}
	return true
}

func computeAuthScope(req *http.Request) string {
	auth := req.Header.Get("Authorization")
	cookie := req.Header.Get("Cookie")
	if auth == "" && cookie == "" {
		return "anon"
	}
	sum := sha256.Sum256([]byte("auth=" + auth + "\x00cookie=" + cookie))
	return hex.EncodeToString(sum[:16])
}

func parseCacheControl(values []string) map[string]string {
	out := make(map[string]string)
	for _, raw := range values {
		for _, part := range strings.Split(raw, ",") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			k, v, ok := strings.Cut(part, "=")
			k = strings.ToLower(strings.TrimSpace(k))
			if ok {
				out[k] = strings.Trim(strings.TrimSpace(v), `"`)
			} else {
				out[k] = "1"
			}
		}
	}
	return out
}

func computeFreshness(now time.Time, header http.Header, cc map[string]string) (time.Time, bool) {
	if _, noCache := cc["no-cache"]; noCache {
		return now, true
	}
	if maxAgeStr, ok := cc["max-age"]; ok {
		if secs, err := strconv.Atoi(maxAgeStr); err == nil {
			if secs <= 0 {
				return now, true
			}
			return now.Add(time.Duration(secs) * time.Second), false
		}
	}
	if expStr := header.Get("Expires"); expStr != "" {
		if exp, err := http.ParseTime(expStr); err == nil {
			return exp, false
		}
	}
	return now, false
}

func extractVary(respHeader, reqHeader http.Header) ([]string, map[string]string) {
	var fields []string
	seen := make(map[string]bool)
	for _, raw := range respHeader.Values("Vary") {
		for _, f := range strings.Split(raw, ",") {
			name := http.CanonicalHeaderKey(strings.TrimSpace(f))
			if name == "" || name == "*" || seen[name] {
				continue
			}
			seen[name] = true
			fields = append(fields, name)
		}
	}
	if len(fields) == 0 {
		return nil, nil
	}
	vals := make(map[string]string, len(fields))
	for _, f := range fields {
		vals[f] = strings.TrimSpace(reqHeader.Get(f))
	}
	return fields, vals
}

func matchVariant(variants []*cacheEntry, reqHeader http.Header) *cacheEntry {
	for _, e := range variants {
		matched := true
		for _, f := range e.varyHeaders {
			if strings.TrimSpace(reqHeader.Get(f)) != e.varyValues[f] {
				matched = false
				break
			}
		}
		if matched {
			return e
		}
	}
	return nil
}

func sameVarySignature(a, b *cacheEntry) bool {
	if len(a.varyHeaders) != len(b.varyHeaders) {
		return false
	}
	for _, f := range a.varyHeaders {
		if a.varyValues[f] != b.varyValues[f] {
			return false
		}
	}
	return true
}
