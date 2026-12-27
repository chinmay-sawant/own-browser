package resource

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

type fixture func(*http.Request) (*http.Response, error)

func (f fixture) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func testClient(f fixture) *Client {
	c := NewClient()
	c.http.Transport = f
	return c
}

func target(t *testing.T, raw string) *url.URL {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func reply(req *http.Request, code int, header http.Header, body string) *http.Response {
	return &http.Response{
		StatusCode: code,
		Header:     header,
		Body:       io.NopCloser(strings.NewReader(body)),
		Request:    req,
	}
}

func TestFinalDocument(t *testing.T) {
	var paths []string
	c := testClient(func(req *http.Request) (*http.Response, error) {
		if got := req.Header.Get("User-Agent"); got != userAgent {
			t.Errorf("User-Agent = %q, want %q", got, userAgent)
		}
		paths = append(paths, req.URL.Path)
		switch req.URL.Path {
		case "/start":
			return reply(req, 302, http.Header{"Location": {"/book/page"}}, ""), nil
		case "/book/page":
			return reply(req, 307, http.Header{"Location": {"missing"}}, ""), nil
		default:
			h := http.Header{
				"Content-Type": {"text/html; charset=windows-1252"},
				"Set-Cookie":   {"a=1", "b=2"},
			}
			return reply(req, 404, h, "<h1>Caf\xe9</h1>"), nil
		}
	})
	got, err := c.Load(t.Context(), target(t, "https://a.test/start"))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(paths, []string{"/start", "/book/page", "/book/missing"}) {
		t.Fatalf("request paths %v", paths)
	}
	if got.URL.String() != "https://a.test/book/missing" || got.Status != 404 || got.MIME != "text/html" {
		t.Fatalf("wrong final response: %+v", got)
	}
	if got.Body != "<h1>Café</h1>" || !slices.Equal(got.Header.Values("Set-Cookie"), []string{"a=1", "b=2"}) {
		t.Fatalf("decoded document %q with headers %v", got.Body, got.Header)
	}
}

func TestResponsePolicy(t *testing.T) {
	for _, tc := range []struct {
		name, mime, disposition, body, want string
		wantErr                             error
	}{
		{"UTF-8", "text/html", "", "माझे", "माझे", nil},
		{"UTF-8 BOM wins", "text/html; charset=windows-1252", "", "\xef\xbb\xbfπ", "π", nil},
		{"UTF-16 LE BOM", "text/html", "", "\xff\xfeA\x00", "A", nil},
		{"UTF-16 BE BOM", "text/html", "", "\xfe\xff\x00B", "B", nil},
		{"unsupported charset", "text/html; charset=nosuchencoding", "", "", "", ErrCharset},
		{"binary file", "application/pdf", "", "", "", ErrAttachment},
		{"absent MIME", "", "", "", "", ErrAttachment},
		{"attachment", "text/html", "attachment; filename=page.html", "", "", ErrAttachment},
		{"inline", "text/html", "inline", "kept", "kept", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := testClient(func(req *http.Request) (*http.Response, error) {
				h := http.Header{"Content-Type": {tc.mime}}
				if tc.disposition != "" {
					h.Set("Content-Disposition", tc.disposition)
				}
				return reply(req, 200, h, tc.body), nil
			})
			got, err := c.Load(t.Context(), target(t, "https://a.test"))
			if !errors.Is(err, tc.wantErr) || got.Body != tc.want {
				t.Fatalf("body %q, err %v", got.Body, err)
			}
		})
	}
}

func TestRejectedRedirectHasNoSecondRequest(t *testing.T) {
	for _, location := range []string{
		"http://b.test/downgrade", "file:///secret", "https://name:secret@b.test", "https://127.0.0.1/",
	} {
		t.Run(location, func(t *testing.T) {
			requests := 0
			c := testClient(func(req *http.Request) (*http.Response, error) {
				requests++
				return reply(req, 302, http.Header{"Location": {location}}, ""), nil
			})
			_, err := c.Load(t.Context(), target(t, "https://a.test/start?token=secret"))
			if err == nil || requests != 1 || strings.Contains(err.Error(), "secret") {
				t.Fatalf("requests %d, error %v", requests, err)
			}
		})
	}
}

func TestRedirectCount(t *testing.T) {
	for _, n := range []int{maxRedirects, maxRedirects + 1} {
		requests := 0
		c := testClient(func(req *http.Request) (*http.Response, error) {
			requests++
			if requests <= n {
				return reply(req, 302, http.Header{"Location": {"/again"}}, ""), nil
			}
			return reply(req, 200, http.Header{"Content-Type": {"text/html"}}, "ok"), nil
		})
		_, err := c.Load(t.Context(), target(t, "https://a.test"))
		if requests != maxRedirects+1 || (n == maxRedirects && err != nil) || (n > maxRedirects && !errors.Is(err, ErrRedirects)) {
			t.Fatalf("%d redirects: requests %d, error %v", n, requests, err)
		}
	}
}

func TestConnectionErrorIsRedacted(t *testing.T) {
	c := testClient(func(*http.Request) (*http.Response, error) {
		return nil, errors.New("resolution failure secret")
	})
	_, err := c.Load(t.Context(), target(t, "https://a.test/?token=secret"))
	if !errors.Is(err, ErrConnection) || strings.Contains(err.Error(), "secret") {
		t.Fatalf("unsafe connection error %v", err)
	}
}

func TestDocumentDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := testClient(func(req *http.Request) (*http.Response, error) {
			deadline, ok := req.Context().Deadline()
			if !ok || time.Until(deadline) != loadTimeout {
				t.Fatalf("deadline budget = %v", time.Until(deadline))
			}
			time.Sleep(loadTimeout - time.Nanosecond)
			if err := req.Context().Err(); err != nil {
				t.Fatalf("premature timeout: %v", err)
			}
			time.Sleep(time.Nanosecond)
			synctest.Wait()
			if !errors.Is(req.Context().Err(), context.DeadlineExceeded) {
				t.Fatal("request still active at deadline")
			}
			time.Sleep(time.Nanosecond)
			return nil, req.Context().Err()
		})
		_, err := c.Load(t.Context(), target(t, "https://a.test"))
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal(err)
		}
	})
}

func TestDecompressedLimit(t *testing.T) {
	for _, n := range []int{maxBody, maxBody + 1} {
		var body bytes.Buffer
		zip := gzip.NewWriter(&body)
		if _, err := zip.Write(bytes.Repeat([]byte{'x'}, n)); err != nil {
			t.Fatal(err)
		}
		if err := zip.Close(); err != nil {
			t.Fatal(err)
		}
		response := fmt.Sprintf("HTTP/1.1 200 OK\r\nContent-Type: text/html\r\nContent-Encoding: gzip\r\nContent-Length: %d\r\n\r\n", body.Len())
		got, err := loadWire(t, response+body.String())
		if n == maxBody && (err != nil || len(got.Body) != n) {
			t.Fatalf("limit: %d, %v", len(got.Body), err)
		}
		if n > maxBody && !errors.Is(err, ErrBody) {
			t.Fatalf("over limit: %d, %v", len(got.Body), err)
		}
	}
}

func TestExpandedCharsetLimit(t *testing.T) {
	// Each byte of this Latin-1 input becomes two UTF-8 bytes.
	src := strings.Repeat("\xe9", maxBody/2)
	body, err := decode(strings.NewReader(src), "iso-8859-1")
	if err != nil || len(body) != maxBody {
		t.Fatalf("exact converted limit: %d bytes, error %v", len(body), err)
	}
	if _, err := decode(strings.NewReader(src+"x"), "iso-8859-1"); !errors.Is(err, ErrBody) {
		t.Fatalf("expected expanded input rejection, got %v", err)
	}
}

func TestDeniedTargetNeverReachesTransport(t *testing.T) {
	c := testClient(func(*http.Request) (*http.Response, error) {
		t.Fatal("transport reached for invalid initial URL")
		return nil, ErrConnection
	})
	for _, raw := range []string{
		"http://user:secret@a.test", "file:///private.txt", "http://169.254.169.254/", "https://[::1]/",
	} {
		_, err := c.Load(t.Context(), target(t, raw))
		if !errors.Is(err, ErrAddress) && !errors.Is(err, ErrDestination) {
			t.Fatalf("expected rejected URL, got %v", err)
		}
	}
}

func TestDocumentCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	c := testClient(func(req *http.Request) (*http.Response, error) {
		cancel()
		return nil, req.Context().Err()
	})
	if _, err := c.Load(ctx, target(t, "https://a.test")); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled load returned %v", err)
	}
}
