package shell

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"

	browser "github.com/chinmay-sawant/own-browser"
	"github.com/chinmay-sawant/own-browser/internal/navigation"
	"github.com/chinmay-sawant/own-browser/internal/policy"
	"github.com/chinmay-sawant/own-browser/internal/render"
	"github.com/chinmay-sawant/own-browser/internal/resource"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

const homeURL = "https://a.test/start"

type loader interface {
	Load(context.Context, *url.URL) (resource.Response, error)
}

// Only toolbar submissions and already embedded pages can select the demo.
// A remote link or redirect never acquires access to the fixture loader.
func demoURL(u *url.URL) bool { return u.Scheme == "https" && u.Host == "a.test" }

func loadDocument(ctx context.Context, client loader, target *url.URL, embedded bool) (entry navigation.Entry, disc resource.Discovery, err error) {
	defer resource.Recover("page load", &err)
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
		resp, err = client.Load(ctx, target)
		if err != nil {
			return navigation.Entry{}, resource.Discovery{}, err
		}
	}
	if err := ctx.Err(); err != nil {
		return navigation.Entry{}, resource.Discovery{}, err
	}
	entry, disc, err = prepareDocument(resp, embedded, func() []ytVideoItem {
		if resource.IsFormPost(ctx) || resp.Status != 200 {
			return nil
		}
		return exploreYouTube(ctx, client)
	})
	entry.Fixture = fixture
	return entry, disc, err
}

// Prepare a read-only document. The shell only handles link rectangles and
// never dispatches page commands, file pickers or arbitrary host callbacks.
func staticDocument(resp resource.Response, embedded bool) (navigation.Entry, resource.Discovery, error) {
	return prepareDocument(resp, embedded, nil)
}

func prepareDocument(resp resource.Response, embedded bool, explore func() []ytVideoItem) (navigation.Entry, resource.Discovery, error) {
	ytFallback := false
	if !embedded {
		if ytHTML, ok := renderYouTube(resp.URL, resp.Body, explore); ok {
			resp.Body = ytHTML
			ytFallback = true
		}
	}
	disc := resource.DiscoverHTML(resp.Body, resp.URL)
	doc, err := html.Parse(strings.NewReader(resp.Body))
	if err != nil {
		return navigation.Entry{}, resource.Discovery{}, errors.New("cannot parse HTML")
	}
	var csp *policy.CSPPolicy
	if cspHeaders := resp.Header.Values("Content-Security-Policy"); len(cspHeaders) > 0 {
		csp, _ = policy.ParseCSPHeaders(cspHeaders)
	}
	security := policy.IndicatorInsecure
	if embedded || (resp.URL != nil && strings.EqualFold(resp.URL.Scheme, "https")) {
		security = policy.IndicatorSecure
	}
	entry := navigation.Entry{
		URL:      resp.URL,
		Status:   resp.Status,
		Embedded: embedded,
		CSP:      csp,
		Security: security,
	}
	if !embedded && (!ytFallback || strings.Contains(resp.Body, "/s/player/")) {
		entry.RawHTML = resp.Body
	}
	if csp != nil && !csp.Allow(policy.CSPDirectiveStyleSrc, resp.URL, nil, true) {
		disc.Stylesheets = slices.DeleteFunc(disc.Stylesheets, func(s resource.StyleSlotSpec) bool {
			return s.Inline
		})
	}
	resolvePictureSources(doc)
	var forms pageForms
	if !embedded {
		forms = markForms(doc)
	}
	resolveDocumentBase(doc, &entry)
	videoKeep := prepareVideos(doc, &entry)
	stripActive(doc, &entry, forms.keep, videoKeep)
	if entry.Base == nil {
		entry.Base = entry.URL
	}
	entry.Forms = forms.resolve(entry.Base, entry.URL)
	entry.NewTabLinks = newTabLinks(doc, entry.Base)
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

// newTabLinks lists where the links marked target="_blank" lead.
// shortcut: keyed by address, so an unmarked link to the same address opens a
// new tab too. Telling them apart needs the renderer to report the element.
func newTabLinks(root *html.Node, base *url.URL) map[string]bool {
	links := map[string]bool{}
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && n.Data == "a" && strings.EqualFold(attrValue(n, "target"), "_blank") && hasAttribute(n, "href") {
			if u, err := navigation.Resolve(base, attrValue(n, "href")); err == nil {
				links[u.String()] = true
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(root)
	return links
}

// resolvePictureSources writes the <picture> candidate discovery would fetch
// into each fallback <img> before stripActive removes <source> attributes.
func resolvePictureSources(root *html.Node) {
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && n.Data == "picture" {
			chosen := ""
			var size []html.Attribute
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				if c.Type != html.ElementNode {
					continue
				}
				if c.Data == "source" && chosen == "" {
					sa := map[string]string{}
					for _, a := range c.Attr {
						sa[a.Key] = a.Val
					}
					chosen = resource.SelectPictureSource(sa["type"], sa["media"], sa["srcset"], resource.DefaultViewportWidth, resource.DefaultDPR)
					if chosen != "" && sa["width"] != "" && sa["height"] != "" {
						size = []html.Attribute{{Key: "width", Val: sa["width"]}, {Key: "height", Val: sa["height"]}}
					}
				}
				if c.Data == "img" && chosen != "" {
					for i, a := range c.Attr {
						if a.Key == "src" || a.Key == "srcset" {
							c.Attr[i].Key = "data-ob-orig-" + a.Key
						}
					}
					c.Attr = append(c.Attr, html.Attribute{Key: "src", Val: chosen})
					// The chosen source's size replaces the fallback image's.
					if size != nil {
						c.Attr = slices.DeleteFunc(c.Attr, func(a html.Attribute) bool {
							return a.Key == "width" || a.Key == "height"
						})
						c.Attr = append(c.Attr, size...)
					}
					break
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(root)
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

// resolveDocumentBase finds the first <base href="..."> element so passes
// running before stripActive can resolve relative URLs against the document base.
func resolveDocumentBase(root *html.Node, entry *navigation.Entry) {
	if entry.Base != nil {
		return
	}
	var walk func(*html.Node) bool
	walk = func(n *html.Node) bool {
		if n.Type == html.ElementNode {
			if n.Data == "template" {
				return false
			}
			if n.Data == "base" && n.Namespace == "" {
				for _, a := range n.Attr {
					if a.Key == "href" {
						if baseURL, err := navigation.Resolve(entry.URL, a.Val); err == nil {
							if entry.CSP == nil || entry.CSP.AllowBaseURI(entry.URL, baseURL) {
								entry.Base = baseURL
							}
						}
						return true
					}
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			if walk(c) {
				return true
			}
		}
		return false
	}
	walk(root)
}

// prepareVideos discovers HTML5 <video> elements, records their metadata in
// entry.Videos, and replaces each <video> node with a native player widget
// subtree. The returned map marks the generated widget roots so stripActive
// preserves their browser-owned IDs, image slot srcs, buttons, and sizing.
func prepareVideos(root *html.Node, entry *navigation.Entry) map[*html.Node]bool {
	videoKeep := map[*html.Node]bool{}
	base := entry.Base
	if base == nil {
		base = entry.URL
	}
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode {
			if n.Data == "template" {
				return
			}
			if n.Data == "video" && n.Namespace == "" {
				idx := len(entry.Videos)
				id := fmt.Sprintf("ob-video-%d", idx)
				spec := navigation.VideoSpec{
					ID:        id,
					Index:     idx,
					SrcURL:    extractVideoSource(n, base, entry),
					PosterURL: resolveVideoURL(attrValue(n, "poster"), base, entry),
					Width:     parsePositiveInt(attrValue(n, "width")),
					Height:    parsePositiveInt(attrValue(n, "height")),
					Controls:  hasAttribute(n, "controls"),
					Autoplay:  hasAttribute(n, "autoplay"),
					Loop:      hasAttribute(n, "loop"),
					Muted:     hasAttribute(n, "muted"),
				}
				entry.Videos = append(entry.Videos, spec)
				wrap := buildVideoWidget(spec)
				videoKeep[wrap] = true
				if n.Parent != nil {
					n.Parent.InsertBefore(wrap, n)
					n.Parent.RemoveChild(n)
				}
				return
			}
		}
		for c := n.FirstChild; c != nil; {
			next := c.NextSibling
			walk(c)
			c = next
		}
	}
	walk(root)
	return videoKeep
}

func extractVideoSource(video *html.Node, base *url.URL, entry *navigation.Entry) string {
	if raw := strings.TrimSpace(attrValue(video, "src")); raw != "" {
		return resolveVideoURL(raw, base, entry)
	}
	bestURL := ""
	bestRank := -1
	for c := video.FirstChild; c != nil; c = c.NextSibling {
		if c.Type != html.ElementNode || c.Data != "source" {
			continue
		}
		raw := strings.TrimSpace(attrValue(c, "src"))
		if raw == "" {
			continue
		}
		resolved := resolveVideoURL(raw, base, entry)
		if resolved == "" {
			continue
		}
		rank := videoSourceRank(attrValue(c, "type"))
		if rank > bestRank {
			bestRank = rank
			bestURL = resolved
		}
	}
	return bestURL
}

func videoSourceRank(rawType string) int {
	mimeType := strings.ToLower(strings.TrimSpace(strings.Split(rawType, ";")[0]))
	switch mimeType {
	case "video/mp4":
		return 2
	case "video/webm":
		return 1
	default:
		return 0
	}
}

func resolveVideoURL(raw string, base *url.URL, entry *navigation.Entry) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if base != nil {
		resolved, err := navigation.Resolve(base, trimmed)
		if err != nil {
			return ""
		}
		if entry.CSP != nil && entry.CSP.UpgradeInsecureRequests() {
			resolved = entry.CSP.UpgradeURL(resolved)
		}
		return resolved.String()
	}
	if entry.Embedded {
		ref, err := url.Parse(trimmed)
		if err == nil && !ref.IsAbs() && ref.Scheme == "" {
			return trimmed
		}
	}
	return ""
}

func parsePositiveInt(raw string) int {
	v, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || v <= 0 {
		return 0
	}
	return v
}

func buildVideoWidget(spec navigation.VideoSpec) *html.Node {
	idx := strconv.Itoa(spec.Index)
	wrap := &html.Node{
		Type:     html.ElementNode,
		DataAtom: atom.Div,
		Data:     "div",
		Attr: []html.Attribute{
			{Key: "class", Val: "ob-video-wrap"},
			{Key: "id", Val: "ob-video-wrap-" + idx},
		},
	}

	imgAttrs := []html.Attribute{
		{Key: "class", Val: "ob-video-frame"},
		{Key: "id", Val: "ob-video-img-" + idx},
		{Key: "src", Val: spec.ID},
		{Key: "alt", Val: "Video"},
	}
	if style := videoFrameStyle(spec.Width, spec.Height); style != "" {
		imgAttrs = append(imgAttrs, html.Attribute{Key: "style", Val: style})
	}
	wrap.AppendChild(&html.Node{
		Type:     html.ElementNode,
		DataAtom: atom.Img,
		Data:     "img",
		Attr:     imgAttrs,
	})

	if spec.Controls || spec.SrcURL != "" {
		track := &html.Node{Type: html.ElementNode, Data: "button", DataAtom: atom.Button, Attr: []html.Attribute{
			{Key: "type", Val: "button"}, {Key: "class", Val: "ob-video-track"}, {Key: "id", Val: "ob-video-track-" + idx}, {Key: "aria-label", Val: "Seek"},
		}}
		for _, name := range []string{"progress", "thumb", "buffer"} {
			class := "ob-video-" + name
			track.AppendChild(&html.Node{Type: html.ElementNode, Data: "span", DataAtom: atom.Span, Attr: []html.Attribute{{Key: "id", Val: class + "-" + idx}, {Key: "class", Val: class}}})
		}
		// The layout engine cannot restyle an out-of-flow box, so the positioned
		// overlay holds an in-flow one that is shown and hidden.
		overlay := &html.Node{Type: html.ElementNode, Data: "div", DataAtom: atom.Div, Attr: []html.Attribute{
			{Key: "class", Val: "ob-video-overlay"},
		}}
		controls := &html.Node{Type: html.ElementNode, Data: "div", DataAtom: atom.Div, Attr: []html.Attribute{
			{Key: "id", Val: "ob-video-controls-" + idx},
		}}
		overlay.AppendChild(controls)
		controls.AppendChild(track)
		bar := &html.Node{
			Type:     html.ElementNode,
			DataAtom: atom.Div,
			Data:     "div",
			Attr: []html.Attribute{
				{Key: "class", Val: "ob-video-bar"},
			},
		}
		bar.AppendChild(videoButton("ob-video-toggle-"+idx, videoToggleIcon(false)))
		timeSpan := &html.Node{
			Type:     html.ElementNode,
			DataAtom: atom.Span,
			Data:     "span",
			Attr: []html.Attribute{
				{Key: "id", Val: "ob-video-time-" + idx},
				{Key: "class", Val: "ob-video-time"},
			},
		}
		timeSpan.AppendChild(&html.Node{Type: html.TextNode, Data: "0:00 / 0:00"})
		bar.AppendChild(timeSpan)
		bar.AppendChild(videoButton("ob-video-back-"+idx, "-10s"))
		bar.AppendChild(videoButton("ob-video-fwd-"+idx, "+10s"))
		bar.AppendChild(videoButton("ob-video-mute-"+idx, "Mute"))
		controls.AppendChild(bar)
		wrap.AppendChild(overlay)
	}
	return wrap
}

func videoFrameStyle(width, height int) string {
	switch {
	case width > 0 && height > 0:
		return fmt.Sprintf("width: %dpx; height: %dpx;", width, height)
	case width > 0:
		return fmt.Sprintf("width: %dpx;", width)
	case height > 0:
		return fmt.Sprintf("height: %dpx;", height)
	default:
		return ""
	}
}

func videoButton(id, label string) *html.Node {
	btn := &html.Node{
		Type:     html.ElementNode,
		DataAtom: atom.Button,
		Data:     "button",
		Attr: []html.Attribute{
			{Key: "type", Val: "button"},
			{Key: "id", Val: id},
			{Key: "class", Val: "ob-video-btn"},
		},
	}
	btn.AppendChild(&html.Node{Type: html.TextNode, Data: label})
	return btn
}

func stripActive(parent *html.Node, entry *navigation.Entry, keep, videoKeep map[*html.Node]bool) {
	allowInlineStyle := entry.CSP == nil || entry.CSP.Allow(policy.CSPDirectiveStyleSrc, entry.URL, nil, true)
	for n := parent.FirstChild; n != nil; {
		next := n.NextSibling
		if n.Type == html.ElementNode {
			if videoKeep[n] {
				n = next
				continue
			}
			// Ids starting "ob-" belong to the browser's own controls.
			for i, a := range n.Attr {
				if a.Key == "id" && strings.HasPrefix(a.Val, "ob-") {
					n.Attr[i].Val = "page-" + a.Val
				}
			}
			if n.Data == "input" && keep[n] {
				keepInput(n, allowInlineStyle)
				n = next
				continue
			}
			if n.Data == "input" && showPlaceholder(n) {
				n = next
				continue
			}
			switch n.Data {
			case "title":
				if entry.Title == "" && n.Namespace == "" && n.FirstChild != nil {
					entry.Title = strings.Join(strings.Fields(n.FirstChild.Data), " ")
				}
			case "base":
				if entry.Base == nil && n.Namespace == "" {
					for _, a := range n.Attr {
						if a.Key == "href" {
							if baseURL, err := navigation.Resolve(entry.URL, a.Val); err == nil {
								if entry.CSP == nil || entry.CSP.AllowBaseURI(entry.URL, baseURL) {
									entry.Base = baseURL
								}
							}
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
				var widthHint, heightHint int
				for _, a := range n.Attr {
					switch a.Key {
					case "width":
						if v, err := strconv.Atoi(strings.TrimSpace(a.Val)); err == nil && v > 0 {
							widthHint = v
						}
					case "height":
						if v, err := strconv.Atoi(strings.TrimSpace(a.Val)); err == nil && v > 0 {
							heightHint = v
						}
					}
				}
				// Pick the same candidate discovery fetches so the image registered
				// under its URL matches the src written into the document.
				var rawSrc, rawSrcset string
				for _, a := range n.Attr {
					switch a.Key {
					case "src":
						rawSrc = a.Val
					case "srcset":
						rawSrcset = a.Val
					}
				}
				chosenSrc := resource.ResolveImageSource(rawSrc, rawSrcset, resource.DefaultViewportWidth, resource.DefaultDPR)
				if rawSrc == "" && chosenSrc != "" {
					n.Attr = append(n.Attr, html.Attribute{Key: "src", Val: chosenSrc})
				}
				kept := n.Attr[:0]
				for _, a := range n.Attr {
					switch a.Key {
					case "id", "class", "alt", "width", "height":
						kept = append(kept, a)
					case "style":
						if !allowInlineStyle {
							continue
						}
						a.Val = sanitizeInlineStyle(a.Val)
						kept = append(kept, a)
					case "src":
						trimmed := strings.TrimSpace(chosenSrc)
						if len(trimmed) >= 5 && strings.EqualFold(trimmed[:5], "data:") {
							if entry.CSP != nil {
								dataURL, err := url.Parse(trimmed)
								if err != nil || !entry.CSP.Allow(policy.CSPDirectiveImgSrc, entry.URL, dataURL, false) {
									continue
								}
							}
							if safeURI, ok := sanitizeImgDataURI(trimmed, widthHint, heightHint); ok {
								a.Val = safeURI
								kept = append(kept, a)
							}
							continue
						}
						if base == nil {
							continue
						}
						resolved, err := navigation.Resolve(base, trimmed)
						if err != nil || (resolved.Scheme != "http" && resolved.Scheme != "https") {
							continue
						}
						if entry.CSP != nil && entry.CSP.UpgradeInsecureRequests() {
							resolved = entry.CSP.UpgradeURL(resolved)
						}
						a.Val = resolved.String()
						kept = append(kept, a)
					default:
						if keepDataAttr(a) {
							kept = append(kept, a)
						}
					}
				}
				n.Attr = kept
				stripActive(n, entry, keep, videoKeep)
				n = next
				continue
			}
			kept := n.Attr[:0]
			for _, a := range n.Attr {
				if strings.HasPrefix(a.Key, "on") || (strings.HasPrefix(a.Key, "data-") && !keepDataAttr(a)) {
					continue
				}
				switch a.Key {
				case "href":
					if n.Data != "a" {
						continue
					}
					ref, err := url.Parse(strings.TrimSpace(a.Val))
					if err != nil || (ref.IsAbs() && ref.Scheme != "http" && ref.Scheme != "https" && ref.Scheme != "mailto") {
						continue
					}
				case "style":
					if !allowInlineStyle {
						continue
					}
					a.Val = sanitizeInlineStyle(a.Val)
				case "src", "srcset", "srcdoc", "action", "formaction", "download", "ping":
					continue
				}
				kept = append(kept, a)
			}
			n.Attr = kept
			stripActive(n, entry, keep, videoKeep)
		}
		n = next
	}
}

// maxDataAttr keeps large script payloads out of the renderer's source limit.
const maxDataAttr = 256

// keepDataAttr reports whether a page's data-* attribute may stay for CSS
// selectors to match. The names the shell and renderer act on are removed, so
// a page cannot trigger browser commands.
func keepDataAttr(a html.Attribute) bool {
	if !strings.HasPrefix(a.Key, "data-") || len(a.Val) > maxDataAttr {
		return false
	}
	for _, reserved := range []string{"data-action", "data-bind", "data-ownframe", "data-ob-", "data-wk-", "data-gowk-"} {
		if strings.HasPrefix(a.Key, reserved) {
			return false
		}
	}
	return true
}

// keepInput reduces a form's input to the attributes the renderer needs.
func keepInput(n *html.Node, allowInlineStyle bool) {
	kept := n.Attr[:0]
	for _, a := range n.Attr {
		switch a.Key {
		case "id", "class", "type", "name", "value", "checked", "disabled", "placeholder", "maxlength", "size":
			kept = append(kept, a)
		case "style":
			if !allowInlineStyle {
				continue
			}
			a.Val = sanitizeInlineStyle(a.Val)
			kept = append(kept, a)
		}
	}
	n.Attr = kept
}

// showPlaceholder turns a text input into an inert span carrying its
// placeholder, so search boxes keep their label without becoming live controls.
func showPlaceholder(n *html.Node) bool {
	attrs := map[string]string{}
	for _, a := range n.Attr {
		attrs[a.Key] = a.Val
	}
	kind := strings.ToLower(attrs["type"])
	if (kind != "" && kind != "text" && kind != "search") || attrs["placeholder"] == "" {
		return false
	}
	n.Data, n.DataAtom = "span", atom.Span
	n.Attr = []html.Attribute{
		{Key: "id", Val: attrs["id"]},
		{Key: "class", Val: attrs["class"]},
		{Key: "style", Val: "display:inline-block;color:#72777d"},
	}
	n.AppendChild(&html.Node{Type: html.TextNode, Data: attrs["placeholder"]})
	return true
}

// sanitizeInlineStyle neutralizes inline declarations (even with !important)
// that force OwnFrame out of its vector display-list path into the 64MP software
// bitmap fallback, while preserving all other inline styles and converting
// SVG mask-image data URIs into rasterized background-image icons.
func sanitizeInlineStyle(raw string) string {
	lower := strings.ToLower(raw)
	if !strings.Contains(lower, "background-attachment") && !strings.Contains(lower, "mask") {
		return raw
	}
	if strings.Contains(lower, "mask") && strings.Contains(lower, "data:") {
		rewritten := resource.RewriteCSS("x{"+raw+"}", nil, nil)
		if strings.HasPrefix(rewritten, "x{") && strings.HasSuffix(rewritten, "}") {
			raw = rewritten[2 : len(rewritten)-1]
		}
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

func sanitizeImgDataURI(raw string, widthHint, heightHint int) (string, bool) {
	mimeType, data, err := resource.DecodeDataURI(raw, resource.DefaultMaxDataURIBytes)
	if err != nil {
		return "", false
	}
	if mimeType == "image/svg+xml" {
		pngBytes, _, _, err := resource.RasterizeSVG(data, resource.SVGRasterOptions{
			MaxWidth:     resource.DefaultMaxSVGDim,
			MaxHeight:    resource.DefaultMaxSVGDim,
			MaxPixels:    resource.DefaultMaxSVGPixels,
			TargetWidth:  widthHint,
			TargetHeight: heightHint,
		})
		if err != nil {
			return "", false
		}
		return "data:image/png;base64," + base64.StdEncoding.EncodeToString(pngBytes), true
	}
	verified, err := render.VerifyImage(data, render.DefaultImageLimits)
	if err != nil {
		return "", false
	}
	return "data:" + mimeType + ";base64," + base64.StdEncoding.EncodeToString(verified.Bytes), true
}
