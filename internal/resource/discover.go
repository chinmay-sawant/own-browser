package resource

import (
	"io"
	"net/url"
	"strconv"
	"strings"

	"github.com/chinmay-sawant/own-browser/internal/navigation"
	"golang.org/x/net/html"
)

// Discovery holds subresources discovered in document order from an HTML source.
type Discovery struct {
	BaseURL     *url.URL
	Stylesheets []StyleSlotSpec
	Images      []ImageRef
	Scripts     []ScriptMeta
}

// StyleSlotSpec describes either an external stylesheet link or an inline style block.
type StyleSlotSpec struct {
	Order  int
	Inline bool
	Href   string
	URL    *url.URL
	CSS    string
}

// ImageRef describes an <img> element reference and its declared dimensions.
type ImageRef struct {
	Src    string
	URL    *url.URL
	Width  int
	Height int
}

// ScriptMeta describes a <script> element's attributes and resolved URL.
type ScriptMeta struct {
	Src    string
	URL    *url.URL
	Defer  bool
	Async  bool
	Type   string
	Inline bool
}

// DiscoverHTML tokenizes HTML and extracts stylesheets, images, scripts, and
// the first valid <base href> outside <template>, comments, and raw text elements.
func DiscoverHTML(source string, docURL *url.URL) Discovery {
	d := Discovery{BaseURL: docURL}
	z := html.NewTokenizer(strings.NewReader(source))

	var (
		hasBase       bool
		templateDepth int
		inStyle       bool
		styleBuf      strings.Builder
	)

	for {
		tt := z.Next()
		switch tt {
		case html.ErrorToken:
			if inStyle {
				d.Stylesheets = append(d.Stylesheets, StyleSlotSpec{
					Order:  len(d.Stylesheets),
					Inline: true,
					CSS:    styleBuf.String(),
				})
				inStyle = false
			}
			if z.Err() == io.EOF {
				return d
			}
			return d

		case html.TextToken:
			if inStyle && templateDepth == 0 {
				styleBuf.Write(z.Text())
			}

		case html.StartTagToken, html.SelfClosingTagToken:
			rawName, hasAttr := z.TagName()
			name := string(rawName)

			if name == "template" {
				if tt == html.StartTagToken {
					templateDepth++
				}
				continue
			}
			if templateDepth > 0 {
				continue
			}

			switch name {
			case "base":
				if hasBase || !hasAttr {
					continue
				}
				attrs := readAttrs(z)
				if href, ok := attrs["href"]; ok {
					hasBase = true
					if d.BaseURL != nil {
						if resolved, err := navigation.Resolve(d.BaseURL, strings.TrimSpace(href)); err == nil {
							d.BaseURL = resolved
						}
					}
				}

			case "link":
				if !hasAttr {
					continue
				}
				attrs := readAttrs(z)
				if !hasRelToken(attrs["rel"], "stylesheet") {
					continue
				}
				href := strings.TrimSpace(attrs["href"])
				if href == "" {
					continue
				}
				d.Stylesheets = append(d.Stylesheets, StyleSlotSpec{
					Order: len(d.Stylesheets),
					Href:  href,
					URL:   resolveOptional(d.BaseURL, href),
				})

			case "style":
				if tt == html.StartTagToken {
					inStyle = true
					styleBuf.Reset()
				}

			case "img":
				if !hasAttr {
					continue
				}
				attrs := readAttrs(z)
				src := strings.TrimSpace(attrs["src"])
				if src == "" {
					continue
				}
				d.Images = append(d.Images, ImageRef{
					Src:    src,
					URL:    resolveOptional(d.BaseURL, src),
					Width:  parsePositiveInt(attrs["width"]),
					Height: parsePositiveInt(attrs["height"]),
				})

			case "script":
				attrs := map[string]string(nil)
				if hasAttr {
					attrs = readAttrs(z)
				}
				rawSrc, hasSrc := attrs["src"]
				src := strings.TrimSpace(rawSrc)
				inline := !hasSrc || src == ""
				_, hasDefer := attrs["defer"]
				_, hasAsync := attrs["async"]
				var resolved *url.URL
				if !inline {
					resolved = resolveOptional(d.BaseURL, src)
				}
				d.Scripts = append(d.Scripts, ScriptMeta{
					Src:    src,
					URL:    resolved,
					Defer:  hasDefer,
					Async:  hasAsync,
					Type:   strings.TrimSpace(attrs["type"]),
					Inline: inline,
				})
			}

		case html.EndTagToken:
			rawName, _ := z.TagName()
			name := string(rawName)
			if name == "template" {
				if templateDepth > 0 {
					templateDepth--
				}
				continue
			}
			if name == "style" && inStyle && templateDepth == 0 {
				d.Stylesheets = append(d.Stylesheets, StyleSlotSpec{
					Order:  len(d.Stylesheets),
					Inline: true,
					CSS:    styleBuf.String(),
				})
				inStyle = false
				styleBuf.Reset()
			}
		}
	}
}

func readAttrs(z *html.Tokenizer) map[string]string {
	attrs := make(map[string]string)
	for {
		k, v, more := z.TagAttr()
		key := string(k)
		if _, exists := attrs[key]; !exists {
			attrs[key] = string(v)
		}
		if !more {
			return attrs
		}
	}
}

func hasRelToken(rel, target string) bool {
	for tok := range strings.FieldsSeq(rel) {
		if strings.EqualFold(tok, target) {
			return true
		}
	}
	return false
}

func parsePositiveInt(raw string) int {
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || n <= 0 {
		return 0
	}
	return n
}

func resolveOptional(base *url.URL, raw string) *url.URL {
	if base == nil {
		return nil
	}
	u, err := navigation.Resolve(base, raw)
	if err != nil {
		return nil
	}
	return u
}
