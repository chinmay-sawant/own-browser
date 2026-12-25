package resource

import (
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chinmay-sawant/own-browser/internal/policy"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func mustCacheOwner(t *testing.T, profile uint64, raw string) policy.PersistentKey {
	t.Helper()
	o, err := policy.ParseOrigin(raw)
	if err != nil {
		t.Fatal(err)
	}
	pk, err := policy.NewPersistentKey(profile, o)
	if err != nil {
		t.Fatal(err)
	}
	return pk
}

func readRespBody(t *testing.T, resp *http.Response) string {
	t.Helper()
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestHTTPCacheFreshnessAnd304Revalidation(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	cache := NewHTTPCache(func() time.Time { return now })
	owner := mustCacheOwner(t, 1, "https://a.test/")

	var serverHits atomic.Int32
	tr := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		serverHits.Add(1)
		if req.Header.Get("If-None-Match") == `"v1"` {
			return &http.Response{
				StatusCode: http.StatusNotModified,
				Header: http.Header{
					"ETag":          {`"v1"`},
					"Cache-Control": {"max-age=60"},
				},
				Body: io.NopCloser(strings.NewReader("")),
			}, nil
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header: http.Header{
				"Content-Type":  {"text/plain"},
				"ETag":          {`"v1"`},
				"Cache-Control": {"max-age=60"},
			},
			Body: io.NopCloser(strings.NewReader("payload-v1")),
		}, nil
	})

	// 1. Cold miss -> server hit #1.
	req1, _ := http.NewRequest(http.MethodGet, "https://a.test/data", nil)
	resp1, err := cache.Do(t.Context(), owner, tr, req1)
	if err != nil {
		t.Fatal(err)
	}
	if got := readRespBody(t, resp1); got != "payload-v1" {
		t.Fatalf("cold body = %q", got)
	}
	if serverHits.Load() != 1 {
		t.Fatalf("expected 1 server request, got %d", serverHits.Load())
	}

	// 2. Warm hit within max-age -> 0 additional server requests.
	now = now.Add(30 * time.Second)
	req2, _ := http.NewRequest(http.MethodGet, "https://a.test/data", nil)
	resp2, err := cache.Do(t.Context(), owner, tr, req2)
	if err != nil {
		t.Fatal(err)
	}
	if got := readRespBody(t, resp2); got != "payload-v1" {
		t.Fatalf("warm body = %q", got)
	}
	if serverHits.Load() != 1 {
		t.Fatalf("warm hit should not contact server, got %d requests", serverHits.Load())
	}

	// 3. Stale after 61s -> conditional 304 revalidation -> server hit #2, body reused.
	now = now.Add(31 * time.Second)
	req3, _ := http.NewRequest(http.MethodGet, "https://a.test/data", nil)
	resp3, err := cache.Do(t.Context(), owner, tr, req3)
	if err != nil {
		t.Fatal(err)
	}
	if resp3.StatusCode != http.StatusOK || readRespBody(t, resp3) != "payload-v1" {
		t.Fatalf("expected 200 payload-v1 from 304 reuse, got %d", resp3.StatusCode)
	}
	if serverHits.Load() != 2 {
		t.Fatalf("expected 2 server requests after revalidation, got %d", serverHits.Load())
	}

	// 4. Subsequent hit within refreshed max-age -> still 2 server requests.
	now = now.Add(10 * time.Second)
	req4, _ := http.NewRequest(http.MethodGet, "https://a.test/data", nil)
	resp4, err := cache.Do(t.Context(), owner, tr, req4)
	if err != nil {
		t.Fatal(err)
	}
	if got := readRespBody(t, resp4); got != "payload-v1" {
		t.Fatalf("post-304 hit body = %q", got)
	}
	if serverHits.Load() != 2 {
		t.Fatalf("expected 2 server requests after post-304 hit, got %d", serverHits.Load())
	}

	stats := cache.Stats()
	t.Logf("cache stats: hits=%d misses=%d revalidations=%d stores=%d server_requests=%d",
		stats.Hits, stats.Misses, stats.Revalidations, stats.Stores, serverHits.Load())
	if stats.Misses != 1 || stats.Hits != 2 || stats.Revalidations != 1 {
		t.Fatalf("unexpected cache stats: %+v", stats)
	}
}

func TestHTTPCacheVaryNoStoreAndAuthPartition(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	cache := NewHTTPCache(func() time.Time { return now })
	owner := mustCacheOwner(t, 1, "https://a.test/")

	var hits atomic.Int32
	tr := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		n := hits.Add(1)
		switch req.URL.Path {
		case "/vary":
			lang := req.Header.Get("Accept-Language")
			return &http.Response{
				StatusCode: http.StatusOK,
				Header: http.Header{
					"Cache-Control": {"max-age=60"},
					"Vary":          {"Accept-Language"},
				},
				Body: io.NopCloser(strings.NewReader("lang=" + lang)),
			}, nil
		case "/nostore":
			return &http.Response{
				StatusCode: http.StatusOK,
				Header: http.Header{
					"Cache-Control": {"no-store"},
				},
				Body: io.NopCloser(strings.NewReader("secret-" + string(rune('0'+n)))),
			}, nil
		case "/auth":
			auth := req.Header.Get("Authorization")
			return &http.Response{
				StatusCode: http.StatusOK,
				Header: http.Header{
					"Cache-Control": {"private, max-age=60"},
				},
				Body: io.NopCloser(strings.NewReader("user=" + auth)),
			}, nil
		default:
			return &http.Response{StatusCode: 404, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(""))}, nil
		}
	})

	// Vary: en-US and fr-FR produce separate cached variants.
	reqEN, _ := http.NewRequest(http.MethodGet, "https://a.test/vary", nil)
	reqEN.Header.Set("Accept-Language", "en-US")
	r1, _ := cache.Do(t.Context(), owner, tr, reqEN)
	if got := readRespBody(t, r1); got != "lang=en-US" {
		t.Fatalf("vary en-US = %q", got)
	}

	reqFR, _ := http.NewRequest(http.MethodGet, "https://a.test/vary", nil)
	reqFR.Header.Set("Accept-Language", "fr-FR")
	r2, _ := cache.Do(t.Context(), owner, tr, reqFR)
	if got := readRespBody(t, r2); got != "lang=fr-FR" {
		t.Fatalf("vary fr-FR = %q", got)
	}

	// Repeat en-US: served from cache (hits stays 2).
	r3, _ := cache.Do(t.Context(), owner, tr, reqEN)
	if got := readRespBody(t, r3); got != "lang=en-US" || hits.Load() != 2 {
		t.Fatalf("vary en-US cache hit failed: body=%q hits=%d", got, hits.Load())
	}

	// no-store: never cached.
	reqNS, _ := http.NewRequest(http.MethodGet, "https://a.test/nostore", nil)
	ns1, _ := cache.Do(t.Context(), owner, tr, reqNS)
	ns2, _ := cache.Do(t.Context(), owner, tr, reqNS)
	b1, b2 := readRespBody(t, ns1), readRespBody(t, ns2)
	if b1 == b2 || hits.Load() != 4 {
		t.Fatalf("no-store response was cached: %q vs %q hits=%d", b1, b2, hits.Load())
	}

	// Separate authenticated representations.
	reqAlice, _ := http.NewRequest(http.MethodGet, "https://a.test/auth", nil)
	reqAlice.Header.Set("Authorization", "Bearer alice")
	reqBob, _ := http.NewRequest(http.MethodGet, "https://a.test/auth", nil)
	reqBob.Header.Set("Authorization", "Bearer bob")

	ra1, _ := cache.Do(t.Context(), owner, tr, reqAlice)
	rb1, _ := cache.Do(t.Context(), owner, tr, reqBob)
	if readRespBody(t, ra1) != "user=Bearer alice" || readRespBody(t, rb1) != "user=Bearer bob" {
		t.Fatal("authenticated responses collided")
	}
	// Repeat Alice: cache hit (hits stays 6).
	ra2, _ := cache.Do(t.Context(), owner, tr, reqAlice)
	if got := readRespBody(t, ra2); got != "user=Bearer alice" || hits.Load() != 6 {
		t.Fatalf("alice cache hit failed: %q hits=%d", got, hits.Load())
	}
}

func TestHTTPCacheOriginPartitionAndScopedClear(t *testing.T) {
	// P08.17: Clear origin A while origin B retains its cache entry.
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	cache := NewHTTPCache(func() time.Time { return now })
	ownerA := mustCacheOwner(t, 1, "https://a.test/")
	ownerB := mustCacheOwner(t, 1, "https://b.test/")

	var hitsA, hitsB atomic.Int32
	tr := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host == "a.test" {
			hitsA.Add(1)
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Cache-Control": {"max-age=60"}},
				Body:       io.NopCloser(strings.NewReader("body-a")),
			}, nil
		}
		hitsB.Add(1)
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Cache-Control": {"max-age=60"}},
			Body:       io.NopCloser(strings.NewReader("body-b")),
		}, nil
	})

	reqA, _ := http.NewRequest(http.MethodGet, "https://a.test/doc", nil)
	reqB, _ := http.NewRequest(http.MethodGet, "https://b.test/doc", nil)

	rA, _ := cache.Do(t.Context(), ownerA, tr, reqA)
	rB, _ := cache.Do(t.Context(), ownerB, tr, reqB)
	_ = readRespBody(t, rA)
	_ = readRespBody(t, rB)
	if hitsA.Load() != 1 || hitsB.Load() != 1 {
		t.Fatalf("expected 1 miss each, got A=%d B=%d", hitsA.Load(), hitsB.Load())
	}

	// Clear only origin A.
	cache.ClearOrigin(ownerA)

	// Origin A must miss (hitsA -> 2); origin B must still hit (hitsB stays 1).
	rA2, _ := cache.Do(t.Context(), ownerA, tr, reqA)
	rB2, _ := cache.Do(t.Context(), ownerB, tr, reqB)
	if readRespBody(t, rA2) != "body-a" || readRespBody(t, rB2) != "body-b" {
		t.Fatal("unexpected bodies after origin clear")
	}
	if hitsA.Load() != 2 || hitsB.Load() != 1 {
		t.Fatalf("after clearing A: expected hitsA=2 hitsB=1, got A=%d B=%d", hitsA.Load(), hitsB.Load())
	}
}
