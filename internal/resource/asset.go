package resource

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"

	"golang.org/x/net/html/charset"
)

// Subresource and scheduling sentinel errors.
var (
	ErrAssetTooLarge  = errors.New("asset exceeds byte budget")
	ErrAssetStatus    = errors.New("unexpected subresource HTTP status")
	ErrAssetMIME      = errors.New("unexpected subresource media type")
	ErrImportCycle    = errors.New("cyclic CSS @import")
	ErrImportDepth    = errors.New("CSS @import depth limit exceeded")
	ErrBudgetExceeded = errors.New("document byte budget exceeded")
)

// Kind identifies the category of a fetched resource.
type Kind uint8

const (
	KindDocument Kind = iota
	KindStylesheet
	KindImage
	KindFont
	KindScript
)

func (k Kind) String() string {
	switch k {
	case KindDocument:
		return "document"
	case KindStylesheet:
		return "stylesheet"
	case KindImage:
		return "image"
	case KindFont:
		return "font"
	case KindScript:
		return "script"
	default:
		return "unknown"
	}
}

func (k Kind) acceptHeader() (string, bool) {
	switch k {
	case KindDocument:
		return "text/html", true
	case KindStylesheet:
		return "text/css,*/*;q=0.1", true
	case KindImage:
		return "image/png,image/jpeg,image/gif,image/webp,image/svg+xml,*/*;q=0.1", true
	case KindFont:
		return "font/woff2,font/woff,font/ttf,font/otf,*/*;q=0.1", true
	case KindScript:
		return "*/*", true
	default:
		return "", false
	}
}

// IsJavaScriptMIME reports whether mediaType is a standard WHATWG JavaScript
// MIME type (case-insensitive, trimmed).
func IsJavaScriptMIME(mediaType string) bool {
	switch strings.ToLower(strings.TrimSpace(mediaType)) {
	case "text/javascript",
		"application/javascript",
		"application/x-javascript",
		"text/ecmascript",
		"application/ecmascript",
		"text/javascript1.0",
		"text/javascript1.1",
		"text/javascript1.2",
		"text/javascript1.3",
		"text/javascript1.4",
		"text/javascript1.5",
		"text/jscript",
		"text/livescript",
		"text/x-ecmascript",
		"text/x-javascript",
		"application/x-ecmascript":
		return true
	default:
		return false
	}
}

func (k Kind) allowsMIME(mediaType string) bool {
	switch k {
	case KindDocument:
		return mediaType == "text/html"
	case KindStylesheet:
		return mediaType == "text/css"
	case KindImage:
		switch mediaType {
		case "image/png", "image/jpeg", "image/gif", "image/webp", "image/svg+xml":
			return true
		}
		return false
	case KindFont:
		switch mediaType {
		case "font/woff2", "font/woff", "font/ttf", "font/otf",
			"application/font-woff2", "application/font-woff", "application/octet-stream":
			return true
		}
		return false
	case KindScript:
		return IsJavaScriptMIME(mediaType)
	default:
		return false
	}
}

// AssetResponse holds a validated, bounded resource payload.
type AssetResponse struct {
	URL    *url.URL
	Status int
	Header http.Header
	MIME   string
	Body   []byte
}

// NewClientWithTransport constructs a Client using the provided RoundTripper
// while preserving the standard redirect and URL validation policy.
func NewClientWithTransport(transport http.RoundTripper) *Client {
	return &Client{http: &http.Client{
		CheckRedirect: redirect,
		Transport:     transport,
	}}
}

// ReadAsset reads at most limit bytes from r. It reads one extra byte to
// distinguish an exact fit from truncation and rejects partial reads on error.
func ReadAsset(r io.Reader, limit int64) ([]byte, error) {
	if limit < 0 || limit == math.MaxInt64 {
		return nil, fmt.Errorf("invalid byte limit %d", limit)
	}
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, fmt.Errorf("read asset: %w", err)
	}
	if int64(len(data)) > limit {
		return nil, ErrAssetTooLarge
	}
	return data, nil
}

// FetchAsset fetches a bounded resource of the given kind, enforcing HTTP
// status and media-type checks before reading or decoding the body.
func (c *Client) FetchAsset(ctx context.Context, target *url.URL, kind Kind, maxBytes int64) (AssetResponse, error) {
	if maxBytes < 0 || maxBytes == math.MaxInt64 {
		return AssetResponse{}, fmt.Errorf("invalid byte limit %d", maxBytes)
	}
	accept, ok := kind.acceptHeader()
	if !ok {
		return AssetResponse{}, ErrAssetMIME
	}
	u, err := destination(target)
	if err != nil {
		return AssetResponse{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, loadTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return AssetResponse{}, ErrAddress
	}
	ua := userAgent
	if h := strings.ToLower(u.Hostname()); h == "fonts.googleapis.com" || h == "fonts.gstatic.com" {
		ua = fontUserAgent
	}
	req.Header.Set("User-Agent", ua)
	req.Header.Set("Accept", accept)
	if origin := originHeaderFromContext(ctx); origin != "" {
		req.Header.Set("Origin", origin)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return AssetResponse{}, safeError(err)
	}
	defer resp.Body.Close()

	for _, raw := range resp.Header.Values("Content-Disposition") {
		disposition, _, err := mime.ParseMediaType(raw)
		if err != nil || disposition != "inline" {
			return AssetResponse{}, ErrAttachment
		}
	}
	if kind != KindDocument && (resp.StatusCode < 200 || resp.StatusCode >= 300) {
		return AssetResponse{}, ErrAssetStatus
	}
	if len(resp.Header.Values("Content-Type")) != 1 {
		return AssetResponse{}, ErrAssetMIME
	}
	mediaType, params, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if err != nil || !kind.allowsMIME(mediaType) {
		return AssetResponse{}, ErrAssetMIME
	}
	if encoding := resp.Header.Get("Content-Encoding"); encoding != "" && !strings.EqualFold(encoding, "identity") {
		return AssetResponse{}, ErrCompression
	}

	body, err := ReadAsset(resp.Body, maxBytes)
	if err != nil {
		if errors.Is(err, ErrAssetTooLarge) {
			return AssetResponse{}, ErrAssetTooLarge
		}
		return AssetResponse{}, safeError(err)
	}
	if kind == KindStylesheet || kind == KindDocument || kind == KindScript || mediaType == "image/svg+xml" {
		body, err = decodeTextBytes(body, params["charset"], maxBytes)
		if err != nil {
			return AssetResponse{}, err
		}
	}
	if err := ctx.Err(); err != nil {
		return AssetResponse{}, err
	}
	return AssetResponse{
		URL:    resp.Request.URL,
		Status: resp.StatusCode,
		Header: resp.Header.Clone(),
		MIME:   mediaType,
		Body:   body,
	}, nil
}

func decodeTextBytes(b []byte, label string, limit int64) ([]byte, error) {
	switch {
	case bytes.HasPrefix(b, []byte("\xef\xbb\xbf")):
		b, label = b[3:], "utf-8"
	case bytes.HasPrefix(b, []byte("\xfe\xff")):
		b, label = b[2:], "utf-16be"
	case bytes.HasPrefix(b, []byte("\xff\xfe")):
		b, label = b[2:], "utf-16le"
	}
	if label != "" {
		encoding, name := charset.Lookup(label)
		if encoding == nil || name == "replacement" {
			return nil, ErrCharset
		}
		if name != "utf-8" {
			var err error
			b, err = ReadAsset(encoding.NewDecoder().Reader(bytes.NewReader(b)), limit)
			if err != nil {
				if errors.Is(err, ErrAssetTooLarge) {
					return nil, ErrAssetTooLarge
				}
				return nil, ErrCharset
			}
		}
	}
	if !utf8.Valid(b) {
		return nil, ErrCharset
	}
	return b, nil
}
