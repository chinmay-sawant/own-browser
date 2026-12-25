package resource

import (
	"bytes"
	"encoding/base64"
	"errors"
	"strings"
	"testing"
)

func TestDecodeDataURIAllowedTypes(t *testing.T) {
	pngBytes := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 1, 2, 3}
	jpegBytes := []byte{0xff, 0xd8, 0xff, 0xe0, 0x00, 0x10}
	webpBytes := []byte("RIFF\x00\x00\x00\x00WEBP")
	gifBytes := []byte("GIF89a\x01\x00\x01\x00")
	svgRaw := `<svg xmlns="http://www.w3.org/2000/svg" width="16" height="16"><circle cx="8" cy="8" r="6"/></svg>`

	tests := []struct {
		name     string
		uri      string
		wantMIME string
		wantData []byte
	}{
		{
			name:     "base64 png",
			uri:      "data:image/png;base64," + base64.StdEncoding.EncodeToString(pngBytes),
			wantMIME: "image/png",
			wantData: pngBytes,
		},
		{
			name:     "base64 jpeg uppercase with whitespace",
			uri:      "  DATA:IMAGE/JPEG;BASE64, " + base64.StdEncoding.EncodeToString(jpegBytes) + "\n",
			wantMIME: "image/jpeg",
			wantData: jpegBytes,
		},
		{
			name:     "base64 webp unpadded",
			uri:      "data:image/webp;base64," + base64.RawStdEncoding.EncodeToString(webpBytes),
			wantMIME: "image/webp",
			wantData: webpBytes,
		},
		{
			name:     "base64 gif",
			uri:      "data:image/gif;base64," + base64.StdEncoding.EncodeToString(gifBytes),
			wantMIME: "image/gif",
			wantData: gifBytes,
		},
		{
			name:     "percent-encoded svg with charset",
			uri:      "data:image/svg+xml;charset=utf-8,%3Csvg%20width%3D%2216%22%3E%3Crect%20width%3D%2210%22%2F%3E%3C%2Fsvg%3E",
			wantMIME: "image/svg+xml",
			wantData: []byte(`<svg width="16"><rect width="10"></rect></svg>`),
		},
		{
			name:     "bare utf8 shorthand svg",
			uri:      "data:image/svg+xml;utf8,<svg><path d='M0 0L10 10'/></svg>",
			wantMIME: "image/svg+xml",
			wantData: []byte(`<svg><path d="M0 0L10 10"></path></svg>`),
		},
		{
			name:     "base64 svg with charset",
			uri:      "data:image/svg+xml;charset=UTF-8;base64," + base64.StdEncoding.EncodeToString([]byte(svgRaw)),
			wantMIME: "image/svg+xml",
			wantData: []byte(`<svg xmlns="http://www.w3.org/2000/svg" width="16" height="16"><circle cx="8" cy="8" r="6"></circle></svg>`),
		},
		{
			name:     "percent-encoded plus sign preserved",
			uri:      "data:image/svg+xml,<svg><text>a+b</text></svg>",
			wantMIME: "image/svg+xml",
			wantData: []byte(`<svg><text>a+b</text></svg>`),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			mimeType, data, err := DecodeDataURI(tc.uri, 4096)
			if err != nil {
				t.Fatalf("DecodeDataURI(%q) unexpected error: %v", tc.uri, err)
			}
			if mimeType != tc.wantMIME {
				t.Fatalf("mime = %q, want %q", mimeType, tc.wantMIME)
			}
			if !bytes.Equal(data, tc.wantData) {
				t.Fatalf("data = %q, want %q", string(data), string(tc.wantData))
			}
		})
	}
}

func TestDecodeDataURIRejections(t *testing.T) {
	tests := []struct {
		name     string
		uri      string
		maxBytes int
		wantErr  error
	}{
		{
			name:     "disallowed text/html",
			uri:      "data:text/html,<script>alert(1)</script>",
			maxBytes: 1024,
			wantErr:  ErrAssetMIME,
		},
		{
			name:     "disallowed application/javascript",
			uri:      "data:application/javascript;base64,YWxlcnQoMSk=",
			maxBytes: 1024,
			wantErr:  ErrAssetMIME,
		},
		{
			name:     "empty metadata defaults to text/plain",
			uri:      "data:,hello",
			maxBytes: 1024,
			wantErr:  ErrAssetMIME,
		},
		{
			name:     "missing data scheme",
			uri:      "https://example.com/a.png",
			maxBytes: 1024,
			wantErr:  ErrInvalidDataURI,
		},
		{
			name:     "missing comma",
			uri:      "data:image/png;base64",
			maxBytes: 1024,
			wantErr:  ErrInvalidDataURI,
		},
		{
			name:     "malformed mime type",
			uri:      "data:image;base64,AAAA",
			maxBytes: 1024,
			wantErr:  ErrInvalidDataURI,
		},
		{
			name:     "invalid base64",
			uri:      "data:image/png;base64,!!!not-base64!!!",
			maxBytes: 1024,
			wantErr:  ErrInvalidDataURI,
		},
		{
			name:     "invalid percent encoding",
			uri:      "data:image/svg+xml,%ZZ<svg/>",
			maxBytes: 1024,
			wantErr:  ErrInvalidDataURI,
		},
		{
			name:     "truncated percent encoding",
			uri:      "data:image/svg+xml,<svg/>%2",
			maxBytes: 1024,
			wantErr:  ErrInvalidDataURI,
		},
		{
			name:     "unsupported charset",
			uri:      "data:image/svg+xml;charset=no-such-charset,<svg/>",
			maxBytes: 1024,
			wantErr:  ErrCharset,
		},
		{
			name:     "base64 exceeds maxBytes",
			uri:      "data:image/png;base64," + base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x42}, 32)),
			maxBytes: 16,
			wantErr:  ErrAssetTooLarge,
		},
		{
			name:     "percent-encoded exceeds maxBytes",
			uri:      "data:image/svg+xml,<svg><rect width='100' height='100'/></svg>",
			maxBytes: 10,
			wantErr:  ErrAssetTooLarge,
		},
		{
			name:     "negative maxBytes",
			uri:      "data:image/png;base64,AAAA",
			maxBytes: -1,
			wantErr:  ErrInvalidDataURI,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := DecodeDataURI(tc.uri, tc.maxBytes)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("err = %v, want %v", err, tc.wantErr)
			}
		})
	}
}

func TestSanitizeSVG(t *testing.T) {
	dirty := []byte(`<!DOCTYPE svg [<!ENTITY xxe "evil">]>
<?xml-stylesheet type="text/xsl" href="evil.xsl"?>
<svg xmlns="http://www.w3.org/2000/svg" xmlns:xlink="http://www.w3.org/1999/xlink" onload="alert(1)" viewBox="0 0 24 24">
  <script>alert("xss")</script>
  <foreignObject width="100" height="100">
    <body xmlns="http://www.w3.org/1999/xhtml"><script>bad()</script></body>
  </foreignObject>
  <a xlink:href="javascript:alert(2)" onclick="steal()">
    <rect x="1" y="2" width="10" height="10" onmouseover="x()" fill="#336699"/>
  </a>
  <use xlink:href="#safe-icon"/>
</svg>`)

	clean, err := SanitizeSVG(dirty)
	if err != nil {
		t.Fatalf("SanitizeSVG error: %v", err)
	}
	got := string(clean)

	for _, forbidden := range []string{"<script", "alert(", "foreignObject", "onload", "onclick", "onmouseover", "javascript:", "DOCTYPE", "ENTITY", "xml-stylesheet"} {
		if strings.Contains(strings.ToLower(got), strings.ToLower(forbidden)) {
			t.Fatalf("sanitized SVG still contains %q:\n%s", forbidden, got)
		}
	}
	for _, required := range []string{`viewBox="0 0 24 24"`, `fill="#336699"`, `xlink:href="#safe-icon"`, `xmlns="http://www.w3.org/2000/svg"`} {
		if !strings.Contains(got, required) {
			t.Fatalf("sanitized SVG missing %q:\n%s", required, got)
		}
	}
}

func TestSanitizeSVGRejectsMalformed(t *testing.T) {
	if _, err := SanitizeSVG([]byte("")); err == nil {
		t.Fatal("expected error for empty SVG")
	}
	if _, err := SanitizeSVG([]byte("<svg><unclosed></svg>")); err == nil {
		t.Fatal("expected error for malformed XML")
	}
}

func TestDecodeDataURISanitizesInlineSVG(t *testing.T) {
	uri := `data:image/svg+xml,<svg onload="alert(1)"><script>evil()</script><circle r="5"/></svg>`
	mimeType, data, err := DecodeDataURI(uri, 4096)
	if err != nil {
		t.Fatalf("DecodeDataURI error: %v", err)
	}
	if mimeType != "image/svg+xml" {
		t.Fatalf("mime = %q, want image/svg+xml", mimeType)
	}
	got := string(data)
	if strings.Contains(got, "script") || strings.Contains(got, "onload") {
		t.Fatalf("inline SVG was not sanitized: %s", got)
	}
	if !strings.Contains(got, `<circle r="5">`) {
		t.Fatalf("safe SVG element was lost: %s", got)
	}
}
