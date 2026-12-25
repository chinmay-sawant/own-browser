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

func loadDocument(ctx context.Context, client loader, target *url.URL, embedded bool) (navigation.Entry, error) {
	var resp resource.Response
	if embedded {
		if !demoURL(target) {
			return navigation.Entry{}, errors.New("unknown offline address")
		}
		u := *target
		if u.Path == "/start" || u.Path == "/" || u.Path == "" {
			u.Path = "/book/index.html"
			u.RawPath = ""
		}
		body, err := browser.Chapter(u.Path)
		if err != nil {
			return navigation.Entry{}, errors.New("offline page not found")
		}
		resp = resource.Response{URL: &u, Status: 200, Body: body}
	} else {
		var err error
		resp, err = client.Load(ctx, target)
		if err != nil {
			return navigation.Entry{}, err
		}
	}
	if err := ctx.Err(); err != nil {
		return navigation.Entry{}, err
	}
	return staticDocument(resp, embedded)
}

// Prepare a read-only document. The shell only handles link rectangles and
// never dispatches page commands, file pickers or arbitrary host callbacks.
func staticDocument(resp resource.Response, embedded bool) (navigation.Entry, error) {
	doc, err := html.Parse(strings.NewReader(resp.Body))
	if err != nil {
		return navigation.Entry{}, errors.New("cannot parse HTML")
	}
	entry := navigation.Entry{URL: resp.URL, Status: resp.Status, Embedded: embedded}
	stripActive(doc, &entry)
	if entry.Base == nil {
		entry.Base = entry.URL
	}
	if entry.Title == "" {
		entry.Title = entry.URL.Host
	}
	var out strings.Builder
	if err := html.Render(&out, doc); err != nil {
		return navigation.Entry{}, errors.New("cannot prepare HTML")
	}
	entry.HTML = out.String()
	return entry, nil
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
			case "script", "iframe", "frame", "frameset", "object", "embed", "applet", "input", "link", "meta", "template":
				parent.RemoveChild(n)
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
