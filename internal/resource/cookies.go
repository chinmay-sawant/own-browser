package resource

import (
	"context"
	"net/http"
	"net/url"
	"time"
)

// CookieStore keeps the cookies sent with page and asset requests.
type CookieStore interface {
	CookieHeader(requestURL, siteURL *url.URL, method string, isTopLevelNav bool, now time.Time) string
	SetFromHeader(requestURL *url.URL, headers []string, now time.Time)
}

type siteKey struct{}

type requestSite struct {
	url      *url.URL
	topLevel bool
}

// WithSite records which page makes a request, for the SameSite cookie rules.
// A nil site means the user asked for the address, which counts as same-site.
func WithSite(ctx context.Context, site *url.URL, topLevel bool) context.Context {
	return context.WithValue(ctx, siteKey{}, requestSite{url: site, topLevel: topLevel})
}

// SiteFetcher marks every asset request as made by site.
func SiteFetcher(fetcher AssetFetcher, site *url.URL) AssetFetcher {
	return siteFetcher{fetcher: fetcher, site: site}
}

type siteFetcher struct {
	fetcher AssetFetcher
	site    *url.URL
}

func (f siteFetcher) FetchAsset(ctx context.Context, target *url.URL, kind Kind, maxBytes int64) (AssetResponse, error) {
	return f.fetcher.FetchAsset(WithSite(ctx, f.site, false), target, kind, maxBytes)
}

// UseCookies sends and stores cookies on every request, redirects included.
// Call it once, before the first request.
func (c *Client) UseCookies(store CookieStore) {
	c.http.Transport = cookieTransport{next: c.http.Transport, store: store}
}

type cookieTransport struct {
	next  http.RoundTripper
	store CookieStore
}

func (t cookieTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	site, ok := req.Context().Value(siteKey{}).(requestSite)
	if !ok {
		site.topLevel = true
	}
	// A RoundTripper must leave the caller's request as it was.
	req = req.Clone(req.Context())
	req.Header.Del("Cookie")
	if header := t.store.CookieHeader(req.URL, site.url, req.Method, site.topLevel, time.Now()); header != "" {
		req.Header.Set("Cookie", header)
	}
	resp, err := t.next.RoundTrip(req)
	if err == nil {
		t.store.SetFromHeader(req.URL, resp.Header.Values("Set-Cookie"), time.Now())
	}
	return resp, err
}
