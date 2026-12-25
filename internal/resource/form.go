package resource

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"strings"
)

type formKey struct{}

type formPost struct {
	body   string
	origin *url.URL
}

// WithForm makes the page load a form POST with an encoded body. origin is the
// page that holds the form.
func WithForm(ctx context.Context, body string, origin *url.URL) context.Context {
	return context.WithValue(ctx, formKey{}, formPost{body: body, origin: origin})
}

func pageRequest(ctx context.Context, u *url.URL) (*http.Request, error) {
	method := http.MethodGet
	var body io.Reader
	form, posting := ctx.Value(formKey{}).(formPost)
	if posting {
		method, body = http.MethodPost, strings.NewReader(form.body)
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), body)
	if err != nil || !posting {
		return req, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if form.origin != nil {
		req.Header.Set("Origin", form.origin.Scheme+"://"+form.origin.Host)
	}
	return req, nil
}
