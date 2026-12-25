package resource

import (
	"context"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"

	"github.com/chinmay-sawant/own-browser/internal/navigation"
)

// FixtureRequest uses an explicit local transport. Validate each hop before
// dispatch so even redirects cannot switch to a network origin.
func FixtureRequest(ctx context.Context, transport http.RoundTripper, target *url.URL, method, body string, executable bool) (Response, error) {
	if transport == nil || target == nil || (method != "GET" && method != "POST") {
		return Response{}, ErrDestination
	}
	if len(body) > maxBody {
		return Response{}, ErrAssetTooLarge
	}
	for redirects := 0; redirects <= maxRedirects; redirects++ {
		if !FixtureURL(target) {
			return Response{}, ErrDestination
		}
		if err := ctx.Err(); err != nil {
			return Response{}, err
		}
		req, err := http.NewRequestWithContext(ctx, method, target.String(), strings.NewReader(body))
		if err != nil {
			return Response{}, err
		}
		if method == "POST" {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		resp, err := transport.RoundTrip(req)
		if err != nil {
			return Response{}, err
		}
		if resp == nil || resp.Body == nil {
			return Response{}, ErrConnection
		}
		if resp.Request != nil && !FixtureURL(resp.Request.URL) {
			resp.Body.Close()
			return Response{}, ErrDestination
		}
		status := resp.StatusCode
		if (status == 301 || status == 302 || status == 303 || status == 307 || status == 308) && resp.Header.Get("Location") != "" {
			resp.Body.Close()
			target, err = navigation.Resolve(target, resp.Header.Get("Location"))
			if err != nil {
				return Response{}, err
			}
			if status <= 303 {
				method, body = "GET", ""
			}
			continue
		}
		media, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
		if executable && (status < 200 || status >= 300 || (media != "text/javascript" && media != "application/javascript")) {
			resp.Body.Close()
			if status < 200 || status >= 300 {
				return Response{}, ErrAssetStatus
			}
			return Response{}, ErrAssetMIME
		}
		limit := maxBody
		if executable {
			limit = 2 << 20
		}
		b, err := io.ReadAll(io.LimitReader(resp.Body, int64(limit)+1))
		resp.Body.Close()
		if err != nil {
			return Response{}, err
		}
		if len(b) > limit {
			return Response{}, ErrAssetTooLarge
		}
		return Response{URL: target, Status: status, MIME: media, Body: string(b), Header: resp.Header.Clone()}, nil
	}
	return Response{}, errors.New("too many fixture redirects")
}

func FixtureURL(u *url.URL) bool {
	return u != nil && u.Scheme == "https" && u.Host == "a.test" && u.User == nil
}
