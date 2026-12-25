package resource_test

import (
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/chinmay-sawant/own-browser/internal/resource"
	"github.com/chinmay-sawant/own-browser/internal/session"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestCookiesCrossRedirectsAndRespectSameSite(t *testing.T) {
	var sent []string
	client := resource.NewClientWithTransport(roundTrip(func(r *http.Request) (*http.Response, error) {
		sent = append(sent, r.Header.Get("Cookie"))
		header := http.Header{"Content-Type": {"text/html; charset=utf-8"}}
		status := 200
		if r.URL.Path == "/login" {
			status = 302
			header.Set("Location", "/home")
			header.Add("Set-Cookie", "lax=1; Path=/")
			header.Add("Set-Cookie", "strict=2; Path=/; SameSite=Strict")
		}
		return &http.Response{StatusCode: status, Header: header, Body: io.NopCloser(strings.NewReader("ok")), Request: r}, nil
	}))
	client.UseCookies(session.NewCookieJar())
	login, _ := url.Parse("https://shop.example.com/login")
	if _, err := client.Load(t.Context(), login); err != nil {
		t.Fatal(err)
	}
	if len(sent) != 2 || sent[1] != "lax=1; strict=2" && sent[1] != "strict=2; lax=1" {
		t.Fatalf("cookies sent after the redirect: %q", sent)
	}
	home, _ := url.Parse("https://shop.example.com/home")
	other, _ := url.Parse("https://elsewhere.test/")
	if _, err := client.Load(resource.WithSite(t.Context(), other, true), home); err != nil {
		t.Fatal(err)
	}
	if got := sent[len(sent)-1]; got != "lax=1" {
		t.Fatalf("cross-site link sent %q, want only the lax cookie", got)
	}
}

func TestCookieDomainLimits(t *testing.T) {
	jar := session.NewCookieJar()
	from, _ := url.Parse("https://a.co.uk/")
	victim, _ := url.Parse("https://b.co.uk/")
	jar.SetFromHeader(from, []string{"x=1; Domain=co.uk", "big=" + strings.Repeat("v", 5000)}, time.Time{})
	if got := jar.CookieHeader(victim, nil, "GET", true, time.Time{}); got != "" {
		t.Fatalf("a shared suffix leaked %q to another site", got)
	}
	if got := jar.CookieHeader(from, nil, "GET", true, time.Time{}); got != "" {
		t.Fatalf("oversized or rejected cookie kept: %d bytes", len(got))
	}
}
