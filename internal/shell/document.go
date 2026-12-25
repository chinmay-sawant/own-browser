package shell

import (
	"context"
	"errors"
	"net/url"
	"strings"

	browser "github.com/chinmay-sawant/own-browser"
	"github.com/chinmay-sawant/own-browser/internal/navigation"
	"github.com/chinmay-sawant/own-browser/internal/resource"
	"golang.org/x/net/html"
)

const homeURL = "https://a.test/start"

type loader interface {
	Load(context.Context, *url.URL) (resource.Response, error)
}

// Only toolbar submissions and already embedded pages can select the demo.
// A remote link or redirect never acquires access to the fixture loader.
func demoURL(u *url.URL) bool { return u.Scheme == "https" && u.Host == "a.test" }

func loadDocument(ctx context.Context, client loader, target *url.URL, embedded bool) (navigation.Entry, resource.Discovery, error) {
	var resp resource.Response
	var fixture browser.ScriptFixture
	if embedded {
		if !demoURL(target) {
			return navigation.Entry{}, resource.Discovery{}, errors.New("unknown offline address")
		}
		u := *target
		if u.Path == "/start" || u.Path == "/" || u.Path == "" {
			u.Path = "/book/index.html"
			u.RawPath = ""
		}
		body, bundled, err := browser.LoadChapter(u.Path)
		fixture = bundled
		if err != nil {
			return navigation.Entry{}, resource.Discovery{}, errors.New("offline page not found")
		}
		resp = resource.Response{URL: &u, Status: 200, Body: body}
	} else {
		var err error
		resp, err = client.Load(ctx, target)
		if err != nil {
			return navigation.Entry{}, resource.Discovery{}, err
		}
	}
	if err := ctx.Err(); err != nil {
		return navigation.Entry{}, resource.Discovery{}, err
	}
	entry, disc, err := staticDocument(resp, embedded)
	entry.Fixture = fixture
	return entry, disc, err
}

// Prepare a read-only document. The shell only handles link rectangles and
// never dispatches page commands, file pickers or arbitrary host callbacks.
func staticDocument(resp resource.Response, embedded bool) (navigation.Entry, resource.Discovery, error) {
	disc := resource.DiscoverHTML(resp.Body, resp.URL)
	doc, err := html.Parse(strings.NewReader(resp.Body))
	if err != nil {
		return navigation.Entry{}, resource.Discovery{}, errors.New("cannot parse HTML")
	}
	entry := navigation.Entry{URL: resp.URL, Status: resp.Status, Embedded: embedded}
	stripActive(doc, &entry)
	if entry.Base == nil {
		entry.Base = entry.URL
	}
	if entry.Title == "" && entry.URL != nil {
		entry.Title = entry.URL.Host
	}
	var out strings.Builder
	if err := html.Render(&out, doc); err != nil {
		return navigation.Entry{}, resource.Discovery{}, errors.New("cannot prepare HTML")
	}
	entry.BaseHTML = out.String()
	initialCSS := resource.NewStylesheetSlots(disc.Stylesheets).Assemble()
	initialCSS = resource.RewriteCSS(initialCSS, entry.Base, nil)
	entry.HTML = injectCSS(entry.BaseHTML, initialCSS)
	return entry, disc, nil
}

func injectCSS(baseHTML, css string) string {
	if strings.TrimSpace(css) == "" {
		return baseHTML
	}
	styleTag := "<style>" + sanitizeStyleText(css) + "</style>"
	if idx := strings.Index(baseHTML, "</head>"); idx >= 0 {
		return baseHTML[:idx] + styleTag + baseHTML[idx:]
	}
	return styleTag + baseHTML
}

func sanitizeStyleText(css string) string {
	lower := strings.ToLower(css)
	if !strings.Contains(lower, "</style") {
		return css
	}
	var b strings.Builder
	b.Grow(len(css) + 8)
	pos := 0
	for {
		idx := strings.Index(lower[pos:], "</style")
		if idx < 0 {
			b.WriteString(css[pos:])
			return b.String()
		}
		b.WriteString(css[pos : pos+idx])
		b.WriteString(`<` + `\/`)
		pos += idx + 2
	}
}

func stripActive(parent *html.Node, entry *navigation.Entry) {
	for n := parent.FirstChild; n != nil; {
		next := n.NextSibling
		if n.Type == html.ElementNode {
			switch n.Data {
			case "title":
				if entry.Title == "" && n.Namespace == "" && n.FirstChild != nil {
					entry.Title = strings.Join(strings.Fields(n.FirstChild.Data), " ")
				}
			case "base":
				if entry.Base == nil && n.Namespace == "" {
					for _, a := range n.Attr {
						if a.Key == "href" {
							entry.Base, _ = navigation.Resolve(entry.URL, a.Val)
							break
						}
					}
				}
				fallthrough
			case "script", "iframe", "frame", "frameset", "object", "embed", "applet", "input", "link", "style", "meta", "template":
				parent.RemoveChild(n)
				n = next
				continue
			case "img":
				base := entry.Base
				if base == nil {
					base = entry.URL
				}
				kept := n.Attr[:0]
				for _, a := range n.Attr {
					switch a.Key {
					case "id", "class", "alt", "width", "height":
						kept = append(kept, a)
					case "style":
						a.Val = sanitizeInlineStyle(a.Val)
						kept = append(kept, a)
					case "src":
						if base == nil {
							continue
						}
						resolved, err := navigation.Resolve(base, strings.TrimSpace(a.Val))
						if err != nil || (resolved.Scheme != "http" && resolved.Scheme != "https") {
							continue
						}
						a.Val = resolved.String()
						kept = append(kept, a)
					}
				}
				n.Attr = kept
				stripActive(n, entry)
				n = next
				continue
			}
			kept := n.Attr[:0]
			for _, a := range n.Attr {
				if strings.HasPrefix(a.Key, "on") || strings.HasPrefix(a.Key, "data-") {
					continue
				}
				switch a.Key {
				case "href":
					if n.Data != "a" {
						continue
					}
					ref, err := url.Parse(strings.TrimSpace(a.Val))
					if err != nil || (ref.IsAbs() && ref.Scheme != "http" && ref.Scheme != "https") {
						continue
					}
				case "style":
					a.Val = sanitizeInlineStyle(a.Val)
				case "src", "srcset", "srcdoc", "action", "formaction", "download", "ping":
					continue
				}
				kept = append(kept, a)
			}
			n.Attr = kept
			stripActive(n, entry)
		}
		n = next
	}
}

// sanitizeInlineStyle neutralizes inline declarations (even with !important)
// that force OwnFrame out of its vector display-list path into the 64MP software
// bitmap fallback, while preserving all other inline styles.
func sanitizeInlineStyle(raw string) string {
	lower := strings.ToLower(raw)
	if !strings.Contains(lower, "background-attachment") && !strings.Contains(lower, "mask") {
		return raw
	}
	var out strings.Builder
	out.Grow(len(raw))
	start := 0
	depth := 0
	var quote byte
	flushDecl := func(decl string) {
		trimmed := strings.TrimSpace(decl)
		if trimmed == "" {
			return
		}
		colon := strings.IndexByte(trimmed, ':')
		if colon < 0 {
			if out.Len() > 0 {
				out.WriteString("; ")
			}
			out.WriteString(trimmed)
			return
		}
		prop := strings.ToLower(strings.TrimSpace(trimmed[:colon]))
		switch prop {
		case "mask", "mask-image", "-webkit-mask", "-webkit-mask-image":
			return
		case "background-attachment":
			if out.Len() > 0 {
				out.WriteString("; ")
			}
			out.WriteString("background-attachment: scroll")
			return
		}
		if out.Len() > 0 {
			out.WriteString("; ")
		}
		out.WriteString(trimmed)
	}
	for i := 0; i < len(raw); i++ {
		ch := raw[i]
		if quote != 0 {
			if ch == '\\' && i+1 < len(raw) {
				i++
				continue
			}
			if ch == quote {
				quote = 0
			}
			continue
		}
		switch ch {
		case '"', '\'':
			quote = ch
		case '(':
			depth++
		case ')':
			if depth > 0 {
				depth--
			}
		case ';':
			if depth == 0 {
				flushDecl(raw[start:i])
				start = i + 1
			}
		}
	}
	flushDecl(raw[start:])
	return out.String()
}
