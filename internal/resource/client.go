// Package resource loads bounded, public HTTP(S) documents for the static reader.
package resource

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/chinmay-sawant/own-browser/internal/navigation"
	"golang.org/x/net/html"
	"golang.org/x/net/html/charset"
)

const (
	maxRedirects  = 10
	maxHeader     = 64 << 10
	maxBody       = 8 << 20 // OwnFrame's source limit, also enforced after UTF-8 conversion.
	loadTimeout   = 30 * time.Second
	userAgent     = "OwnBrowser/0.1 (+https://github.com/chinmay-sawant/own-browser)"
	fontUserAgent = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36 OwnBrowser/0.1 (+https://github.com/chinmay-sawant/own-browser)"
)

// Errors may be shown directly in the shell. Never format a transport error
// here, since it can contain the full request URL or a redirect's credentials.
var (
	ErrAddress      = errors.New("invalid HTTP or HTTPS address")
	ErrConnection   = errors.New("could not load the document")
	ErrTLS          = errors.New("server certificate verification failed")
	ErrDestination  = errors.New("private or reserved destination blocked")
	ErrDowngrade    = errors.New("insecure redirect from HTTPS blocked")
	ErrRedirects    = errors.New("too many redirects")
	ErrAttachment   = errors.New("this is a file, not a page")
	ErrMIME         = errors.New("expected an HTML document")
	ErrFormDownload = errors.New("downloads from form submissions are not supported")
	ErrCharset      = errors.New("unsupported or invalid text encoding")
	ErrBody         = errors.New("document exceeds 8 MiB")
	ErrCompression  = errors.New("unsupported document compression")
)

type Response struct {
	URL    *url.URL
	Status int
	Header http.Header
	MIME   string
	Body   string
}

type Client struct {
	http *http.Client
}

// NewClient uses direct connections so DNS and peer checks refer to the
// destination itself. TLS verification uses the original hostname.
func NewClient() *Client {
	dialer := &net.Dialer{}
	policy := publicDialer{lookup: net.DefaultResolver.LookupNetIP, dial: dialer.DialContext}
	return &Client{http: &http.Client{
		CheckRedirect: redirect,
		Transport: &http.Transport{
			DialContext:            policy.connect,
			ForceAttemptHTTP2:      true,
			MaxResponseHeaderBytes: maxHeader,
			IdleConnTimeout:        30 * time.Second,
			TLSHandshakeTimeout:    10 * time.Second,
		},
	}}
}

func destination(u *url.URL) (*url.URL, error) {
	if u == nil {
		return nil, ErrAddress
	}
	checked, err := navigation.Parse(u.String())
	if err != nil {
		return nil, ErrAddress
	}
	if ip, err := netip.ParseAddr(checked.Hostname()); err == nil && !public(ip) {
		return nil, ErrDestination
	}
	return checked, nil
}

func redirect(req *http.Request, via []*http.Request) error {
	if len(via) > maxRedirects {
		return ErrRedirects
	}
	u, err := destination(req.URL)
	if err != nil {
		return err
	}
	if via[len(via)-1].URL.Scheme == "https" && u.Scheme == "http" {
		return ErrDowngrade
	}
	// A redirect that repeats a form's body must stay with the same site.
	if req.Method == http.MethodPost && u.Host != via[0].URL.Host {
		return ErrDestination
	}
	req.URL = u
	req.Header.Del("Referer")
	return nil
}

// Load follows bounded redirects and accepts HTML regardless of HTTP status.
// Inline images and plain text come back wrapped in a page, and other files
// as a *Download error.
// The document body is always UTF-8, even when the response used another charset.
func (c *Client) Load(ctx context.Context, target *url.URL) (Response, error) {
	u, err := destination(target)
	if err != nil {
		return Response{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, loadTimeout)
	defer cancel()
	req, err := pageRequest(ctx, u)
	if err != nil {
		return Response{}, ErrAddress
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml;q=0.9,*/*;q=0.8")
	resp, err := c.http.Do(req)
	if err != nil {
		return Response{}, safeError(err)
	}
	defer resp.Body.Close()
	attachment := false
	for _, raw := range resp.Header.Values("Content-Disposition") {
		disposition, _, err := mime.ParseMediaType(raw)
		attachment = attachment || err != nil || disposition != "inline"
	}
	mediaType, params, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if err != nil || len(resp.Header.Values("Content-Type")) != 1 {
		mediaType = ""
	}
	page := mediaType == "text/html" && !attachment
	if !page && resp.StatusCode >= 400 {
		return Response{}, httpStatusError(resp.StatusCode)
	}
	if encoding := resp.Header.Get("Content-Encoding"); encoding != "" && !strings.EqualFold(encoding, "identity") {
		return Response{}, ErrCompression
	}
	var body string
	shown := false
	if page {
		if body, err = decode(resp.Body, params["charset"]); err != nil {
			return Response{}, err
		}
	} else if !attachment {
		body, shown = show(resp, mediaType, params["charset"])
	}
	if !page && !shown {
		if req.Method != http.MethodGet {
			return Response{}, ErrFormDownload
		}
		return Response{}, &Download{URL: resp.Request.URL, Name: fileName(resp), Size: resp.ContentLength}
	}
	if shown {
		mediaType = "text/html"
	}
	if err := ctx.Err(); err != nil {
		return Response{}, err
	}
	return Response{
		URL:    resp.Request.URL,
		Status: resp.StatusCode,
		Header: resp.Header.Clone(),
		MIME:   mediaType,
		Body:   body,
	}, nil
}

func httpStatusError(code int) error {
	if text := http.StatusText(code); text != "" {
		return errors.New("HTTP " + strconv.Itoa(code) + " " + text)
	}
	return errors.New("HTTP " + strconv.Itoa(code))
}

func safeError(err error) error {
	for _, known := range []error{
		context.Canceled, context.DeadlineExceeded, ErrAddress, ErrDestination, ErrDowngrade, ErrRedirects,
	} {
		if errors.Is(err, known) {
			return known
		}
	}
	var invalidCert *tls.CertificateVerificationError
	if errors.As(err, &invalidCert) {
		return ErrTLS
	}
	return ErrConnection
}

func readLimited(r io.Reader) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, maxBody+1))
	if err != nil {
		return nil, safeError(err)
	}
	if len(b) > maxBody {
		return nil, ErrBody
	}
	return b, nil
}

// metaCharset returns the encoding a document declares in its first 1024 bytes.
func metaCharset(b []byte) string {
	tokens := html.NewTokenizer(bytes.NewReader(b[:min(len(b), 1024)]))
	for {
		switch tokens.Next() {
		case html.ErrorToken:
			return ""
		case html.StartTagToken, html.SelfClosingTagToken:
			token := tokens.Token()
			if token.Data != "meta" {
				continue
			}
			attrs := map[string]string{}
			for _, a := range token.Attr {
				attrs[a.Key] = a.Val
			}
			label := attrs["charset"]
			if label == "" && strings.EqualFold(attrs["http-equiv"], "content-type") {
				_, params, _ := mime.ParseMediaType(attrs["content"])
				label = params["charset"]
			}
			if label == "" {
				continue
			}
			// Bytes that could be read as ASCII cannot be UTF-16.
			if strings.HasPrefix(strings.ToLower(label), "utf-16") {
				return "utf-8"
			}
			return label
		}
	}
}

// The transport decompresses gzip before this step. A BOM takes precedence
// over the HTTP charset, which takes precedence over a <meta> declaration.
// Without any of them, require UTF-8.
func decode(r io.Reader, label string) (string, error) {
	b, err := readLimited(r)
	if err != nil {
		return "", err
	}
	switch {
	case bytes.HasPrefix(b, []byte("\xef\xbb\xbf")):
		b, label = b[3:], "utf-8"
	case bytes.HasPrefix(b, []byte("\xfe\xff")):
		b, label = b[2:], "utf-16be"
	case bytes.HasPrefix(b, []byte("\xff\xfe")):
		b, label = b[2:], "utf-16le"
	}
	if label == "" {
		label = metaCharset(b)
	}
	if label != "" {
		encoding, name := charset.Lookup(label)
		if encoding == nil || name == "replacement" {
			return "", ErrCharset
		}
		if name != "utf-8" {
			b, err = readLimited(encoding.NewDecoder().Reader(bytes.NewReader(b)))
			if err != nil {
				return "", err
			}
		}
	}
	if !utf8.Valid(b) {
		return "", ErrCharset
	}
	return string(b), nil
}
