package resource

import (
	"context"
	"html"
	"io"
	"mime"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	maxDownload     = 2 << 30
	downloadTimeout = 15 * time.Minute
	maxFileName     = 180
)

// Download is returned by Load for a response the browser does not display.
// Nothing has been saved: the caller asks the user, then calls Client.Save.
type Download struct {
	URL  *url.URL
	Name string
	Size int64 // -1 when the server did not say
}

func (d *Download) Error() string { return ErrAttachment.Error() }

func (d *Download) Unwrap() error { return ErrAttachment }

// Save requests d again and writes the body to w.
func (c *Client) Save(ctx context.Context, d *Download, w io.Writer) error {
	u, err := destination(d.URL)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, downloadTimeout)
	defer cancel()
	req, err := pageRequest(ctx, u)
	if err != nil {
		return ErrAddress
	}
	req.Header.Set("User-Agent", userAgent)
	resp, err := c.http.Do(req)
	if err != nil {
		return safeError(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return httpStatusError(resp.StatusCode)
	}
	n, err := io.Copy(w, io.LimitReader(resp.Body, maxDownload+1))
	if err != nil {
		return safeError(err)
	}
	if n > maxDownload {
		return ErrBody
	}
	return nil
}

// show turns a response that is not HTML into a page: images and plain text
// sent inline. It reports false for everything else, which is a download.
func show(resp *http.Response, mediaType, label string) (string, bool) {
	switch mediaType {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		return `<title>` + html.EscapeString(fileName(resp)) + `</title><img src="` +
			html.EscapeString(resp.Request.URL.String()) + `">`, true
	case "text/plain", "application/json":
		text, err := decode(resp.Body, label)
		if err != nil {
			return "", false
		}
		return `<title>` + html.EscapeString(fileName(resp)) + `</title><pre style="white-space:pre-wrap">` +
			html.EscapeString(text) + `</pre>`, true
	}
	return "", false
}

// fileName picks a name that is safe to create in a folder: no directories,
// hidden files, control characters, or direction overrides.
func fileName(resp *http.Response) string {
	name := path.Base(resp.Request.URL.Path)
	if _, params, err := mime.ParseMediaType(resp.Header.Get("Content-Disposition")); err == nil && params["filename"] != "" {
		name = path.Base(strings.ReplaceAll(params["filename"], `\`, "/"))
	}
	name = strings.Map(func(r rune) rune {
		switch {
		case strings.ContainsRune(`/\:<>"|?*`, r): // Windows refuses these
			return '_'
		case unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == utf8.RuneError:
			return -1
		}
		return r
	}, name)
	name = strings.TrimLeft(strings.TrimSpace(name), ".")
	for len(name) > maxFileName {
		_, size := utf8.DecodeRuneInString(name)
		name = name[size:] // drop from the front to keep the extension
	}
	// Windows drops trailing dots and spaces, and opens a device for names
	// such as CON or COM1 whatever the extension.
	name = strings.TrimRight(strings.TrimLeft(name, "."), ". ")
	if name == "" || name == "_" {
		return "download"
	}
	stem, _, _ := strings.Cut(name, ".")
	switch stem = strings.ToUpper(strings.TrimSpace(stem)); {
	case stem == "CON", stem == "PRN", stem == "AUX", stem == "NUL",
		len(stem) == 4 && (strings.HasPrefix(stem, "COM") || strings.HasPrefix(stem, "LPT")) && stem[3] >= '0' && stem[3] <= '9':
		return "_" + name
	}
	return name
}
