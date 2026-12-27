package resource

import (
	"bytes"
	"errors"
	"io"
	"math"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
)

func TestReadAssetBoundary(t *testing.T) {
	// P03.14: limit 4 with bodies of 0, 4, and 5 bytes.
	for _, tc := range []struct {
		name    string
		body    string
		wantErr error
	}{
		{"empty", "", nil},
		{"exact", "abcd", nil},
		{"over", "abcde", ErrAssetTooLarge},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ReadAsset(strings.NewReader(tc.body), 4)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("err = %v, want %v", err, tc.wantErr)
				}
				if got != nil {
					t.Fatalf("expected nil bytes on overflow, got %q", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected err: %v", err)
			}
			if string(got) != tc.body {
				t.Fatalf("got %q, want %q", got, tc.body)
			}
		})
	}
}

func TestReadAssetInvalidLimit(t *testing.T) {
	for _, limit := range []int64{-1, -100, math.MaxInt64} {
		if _, err := ReadAsset(strings.NewReader("ok"), limit); err == nil {
			t.Fatalf("expected error for limit %d", limit)
		}
	}
}

type partialErrReader struct {
	data []byte
	err  error
	done bool
}

func (r *partialErrReader) Read(p []byte) (int, error) {
	if r.done {
		return 0, r.err
	}
	r.done = true
	n := copy(p, r.data)
	return n, r.err
}

func TestReadAssetRejectsPartialError(t *testing.T) {
	// P03.15: reader returns both partial bytes and an error.
	sentinel := errors.New("truncated stream")
	got, err := ReadAsset(&partialErrReader{data: []byte("PNG-partial"), err: sentinel}, 1024)
	if !errors.Is(err, sentinel) {
		t.Fatalf("err = %v, want %v", err, sentinel)
	}
	if got != nil {
		t.Fatalf("expected nil data on partial read error, got %q", got)
	}
}

type trackingBody struct {
	io.Reader
	closed atomic.Bool
}

func (b *trackingBody) Close() error {
	b.closed.Store(true)
	return nil
}

func TestFetchAssetPolicyAndBodyClose(t *testing.T) {
	// P03.06: status and MIME checks before decode, always closing body.
	tests := []struct {
		name        string
		kind        Kind
		status      int
		contentType []string
		disposition string
		encoding    string
		body        string
		maxBytes    int64
		wantErr     error
		wantBody    string
	}{
		{
			name:        "stylesheet ok utf8",
			kind:        KindStylesheet,
			status:      200,
			contentType: []string{"text/css; charset=utf-8"},
			body:        "#label { color: #175cd3; }",
			maxBytes:    1024,
			wantBody:    "#label { color: #175cd3; }",
		},
		{
			name:        "stylesheet charset transcode",
			kind:        KindStylesheet,
			status:      200,
			contentType: []string{"text/css; charset=windows-1252"},
			body:        "/* Caf\xe9 */",
			maxBytes:    1024,
			wantBody:    "/* Café */",
		},
		{
			name:        "stylesheet 404 rejected",
			kind:        KindStylesheet,
			status:      404,
			contentType: []string{"text/css"},
			body:        "body{}",
			maxBytes:    1024,
			wantErr:     ErrAssetStatus,
		},
		{
			name:        "stylesheet wrong mime",
			kind:        KindStylesheet,
			status:      200,
			contentType: []string{"text/html"},
			body:        "<h1>oops</h1>",
			maxBytes:    1024,
			wantErr:     ErrAssetMIME,
		},
		{
			name:        "stylesheet duplicate content-type",
			kind:        KindStylesheet,
			status:      200,
			contentType: []string{"text/css", "text/css"},
			body:        "body{}",
			maxBytes:    1024,
			wantErr:     ErrAssetMIME,
		},
		{
			name:        "image png ok",
			kind:        KindImage,
			status:      200,
			contentType: []string{"image/png"},
			body:        "\x89PNG\r\n\x1a\n",
			maxBytes:    1024,
			wantBody:    "\x89PNG\r\n\x1a\n",
		},
		{
			name:        "image webp ok",
			kind:        KindImage,
			status:      200,
			contentType: []string{"image/webp"},
			body:        "RIFF",
			maxBytes:    1024,
			wantBody:    "RIFF",
		},
		{
			name:        "image svg ok",
			kind:        KindImage,
			status:      200,
			contentType: []string{"image/svg+xml; charset=utf-8"},
			body:        `<svg xmlns="http://www.w3.org/2000/svg" width="16" height="16"><circle cx="8" cy="8" r="6"/></svg>`,
			maxBytes:    1024,
			wantBody:    `<svg xmlns="http://www.w3.org/2000/svg" width="16" height="16"><circle cx="8" cy="8" r="6"/></svg>`,
		},
		{
			name:        "image html rejected",
			kind:        KindImage,
			status:      200,
			contentType: []string{"text/html"},
			body:        "<h1>Not an image</h1>",
			maxBytes:    1024,
			wantErr:     ErrAssetMIME,
		},
		{
			name:        "font woff2 ok",
			kind:        KindFont,
			status:      200,
			contentType: []string{"font/woff2"},
			body:        "wOF2",
			maxBytes:    1024,
			wantBody:    "wOF2",
		},
		{
			name:        "font octet-stream ok",
			kind:        KindFont,
			status:      200,
			contentType: []string{"application/octet-stream"},
			body:        "OTTO",
			maxBytes:    1024,
			wantBody:    "OTTO",
		},
		{
			name:        "font html rejected",
			kind:        KindFont,
			status:      200,
			contentType: []string{"text/html"},
			body:        "<html>error</html>",
			maxBytes:    1024,
			wantErr:     ErrAssetMIME,
		},
		{
			name:        "asset exceeds byte budget",
			kind:        KindImage,
			status:      200,
			contentType: []string{"image/png"},
			body:        "12345",
			maxBytes:    4,
			wantErr:     ErrAssetTooLarge,
		},
		{
			name:        "attachment rejected",
			kind:        KindImage,
			status:      200,
			contentType: []string{"image/png"},
			disposition: "attachment; filename=tile.png",
			body:        "1234",
			maxBytes:    1024,
			wantErr:     ErrAttachment,
		},
		{
			name:        "unsupported encoding rejected",
			kind:        KindStylesheet,
			status:      200,
			contentType: []string{"text/css"},
			encoding:    "br",
			body:        "1234",
			maxBytes:    1024,
			wantErr:     ErrCompression,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tb := &trackingBody{Reader: strings.NewReader(tc.body)}
			var gotAccept string
			c := NewClientWithTransport(fixture(func(req *http.Request) (*http.Response, error) {
				gotAccept = req.Header.Get("Accept")
				h := http.Header{"Content-Type": tc.contentType}
				if tc.disposition != "" {
					h.Set("Content-Disposition", tc.disposition)
				}
				if tc.encoding != "" {
					h.Set("Content-Encoding", tc.encoding)
				}
				return &http.Response{
					StatusCode: tc.status,
					Header:     h,
					Body:       tb,
					Request:    req,
				}, nil
			}))

			got, err := c.FetchAsset(t.Context(), target(t, "https://a.test/asset"), tc.kind, tc.maxBytes)
			if !tb.closed.Load() {
				t.Fatal("response body was not closed")
			}
			if gotAccept == "" {
				t.Fatal("missing Accept header")
			}
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("err = %v, want %v", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected err: %v", err)
			}
			if !bytes.Equal(got.Body, []byte(tc.wantBody)) {
				t.Fatalf("body = %q, want %q", got.Body, tc.wantBody)
			}
		})
	}
}
