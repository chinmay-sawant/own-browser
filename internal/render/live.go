package render

import (
	"context"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/chinmay-sawant/own-browser/internal/document"
	"github.com/chinmay-sawant/ownframe"
	"golang.org/x/net/html"
)

// LiveView belongs to the shell loop. The DOM is the source of truth. The last
// successful snapshot is retained only to identify safe text-only differences.
type LiveView struct {
	page     *ownframe.Page
	doc      *document.Document
	compose  func(string) string
	revision uint64
	last     snapshot
}

type snapshot struct {
	root      *html.Node
	source    string
	actions   map[string]document.NodeKey
	ids       map[string]document.NodeKey
	duplicate map[string]bool
}

// NewLiveView uses compose to wrap the script-free document in browser chrome.
// A nil compose renders the document alone.
func NewLiveView(page *ownframe.Page, doc *document.Document, compose func(string) string) *LiveView {
	return &LiveView{page: page, doc: doc, compose: compose}
}

// Source returns the last successfully synchronized, annotated HTML.
func (v *LiveView) Source() string { return v.last.source }

func action(key document.NodeKey) string {
	return fmt.Sprintf("node:%d:%d", key.Document, key.Serial)
}

func (v *LiveView) connected(k document.NodeKey) *document.Node {
	n, ok := v.doc.NodeByKey(k)
	if !ok || !n.Connected() {
		return nil
	}
	return n
}

// Target resolves the native hit, independent of HTML ID and box ordering.
func (v *LiveView) Target(box ownframe.Box) *document.Node {
	return v.connected(v.last.actions[box.Action])
}

// ByID resolves a native form control identifier.
func (v *LiveView) ByID(id string) *document.Node { return v.connected(v.last.ids[id]) }

// Box returns the current CSS-pixel layout box, including any synthetic native
// control ID. Read the current display each time because resizing moves boxes.
func (v *LiveView) Box(n *document.Node) (ownframe.Box, bool) {
	if n != nil && n.OwnerDocument() == v.doc && n.Connected() {
		want := action(n.Key())
		display := v.page.Probe().Display()
		var boxes []ownframe.Box
		if display != nil {
			boxes = display.Boxes
		} else {
			boxes = v.page.Boxes()
		}
		for _, b := range boxes {
			if b.Action == want {
				return b, true
			}
		}
	}
	return ownframe.Box{}, false
}

// Style reports used box dimensions and painted text color, alongside the
// element's inline declarations. Blinkless does not expose a full CSSOM.
func (v *LiveView) Style(n *document.Node) map[string]string {
	box, ok := v.Box(n)
	if !ok {
		return nil
	}
	style := n.Style().Properties()
	style["width"] = strconv.FormatFloat(box.W, 'f', -1, 64) + "px"
	style["height"] = strconv.FormatFloat(box.H, 'f', -1, 64) + "px"
	if d := v.page.Probe().Display(); d != nil {
		for i, op := range d.Ops {
			if op.Kind != ownframe.DisplayOpText || i >= len(d.OpOwners) {
				continue
			}
			owner := d.OpOwners[i]
			if owner >= 0 && owner < len(d.Boxes) && d.Boxes[owner].Action == box.Action {
				style["color"] = fmt.Sprintf("rgb(%.0f, %.0f, %.0f)", math.Round(op.R*255), math.Round(op.G*255), math.Round(op.B*255))
				break
			}
		}
	}
	return style
}

const liveStrictReplayCSS = StrictReplayTheme + "\n" +
	"*, *::before, *::after {backdrop-filter: none !important; -webkit-backdrop-filter: none !important}"

func injectStrictReplayCSS(source string) string {
	tag := "<style>" + liveStrictReplayCSS + "</style>"
	if i := strings.Index(strings.ToLower(source), "</head>"); i >= 0 {
		return source[:i] + tag + source[i:]
	}
	return tag + source
}

// Sync coalesces a task's writes. A zero outcome indicates no visible change.
// A refusal rebuilds the fully composed document once without evaluating code.
func (v *LiveView) Sync(ctx context.Context) (PatchOutcome, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	rev := v.doc.Revision()
	if v.last.root != nil && v.revision == rev {
		return 0, nil
	}
	next, err := makeSnapshot(v.doc)
	if err != nil {
		return 0, err
	}
	rebuild := func(ctx context.Context) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		source := next.source
		if v.compose != nil {
			source = v.compose(source)
		}
		err := UpdateDocument(ctx, v.page, source)
		if err != nil || v.page.Probe().Display() == nil {
			if ctx.Err() != nil {
				return err
			}
			if retryErr := UpdateDocument(ctx, v.page, injectStrictReplayCSS(source)); retryErr == nil {
				return nil
			} else if err == nil {
				return retryErr
			}
		}
		return err
	}
	var patches []ownframe.ElementPatch
	var outcome PatchOutcome
	switch {
	case v.last.source == next.source:
	case v.last.root == nil || !next.textDiff(v.last.root, next.root, &patches) || len(patches) == 0:
		outcome, err = PatchRebuilt, rebuild(ctx)
	case len(patches) == 1:
		p := patches[0]
		patcher := TextPatcher{Page: v.page, Rebuild: rebuild}
		outcome, err = patcher.ApplyText(ctx, p.ID, *p.Edits[0].Text)
	default:
		outcome, err = ApplyPatches(ctx, v.page, patches, rebuild)
	}
	if err != nil {
		return 0, err
	}
	v.last, v.revision = next, rev
	return outcome, nil
}

func attr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

func setAttr(n *html.Node, key, value string) {
	for i, a := range n.Attr {
		if a.Key == key {
			n.Attr[i].Val = value
			return
		}
	}
	n.Attr = append(n.Attr, html.Attribute{Key: key, Val: value})
}

func makeSnapshot(doc *document.Document) (snapshot, error) {
	root, keys := doc.HTMLSnapshot()
	s := snapshot{root: root, actions: make(map[string]document.NodeKey), ids: make(map[string]document.NodeKey), duplicate: make(map[string]bool)}
	for n, k := range keys {
		if n.Data == "script" {
			n.Parent.RemoveChild(n)
			continue
		}
		id := attr(n, "id")
		if id != "" {
			if _, ok := s.ids[id]; ok {
				s.duplicate[id] = true
			}
			s.ids[id] = k
		}
	}
	clear(s.ids)
	elemCount := 0
	for n := range root.Descendants() {
		if n.Type == html.ElementNode {
			elemCount++
		}
	}
	largeDoc := elemCount > 500
	for n := range root.Descendants() {
		if n.Type != html.ElementNode {
			continue
		}
		k := keys[n]
		a := action(k)
		id := attr(n, "id")
		control := n.Data == "button" || n.Data == "input" || n.Data == "textarea" || n.Data == "select"
		interactive := control || n.Data == "a" || n.Data == "label" || n.Data == "summary" ||
			attr(n, "onclick") != "" || attr(n, "role") == "button" || attr(n, "tabindex") != ""
		if !largeDoc || interactive {
			s.actions[a] = k
			setAttr(n, "data-action", a)
		}
		if strings.HasPrefix(id, "ob-") || (control && (id == "" || s.duplicate[id])) {
			id = "ob-live-" + a
			setAttr(n, "id", id)
		}
		if id != "" {
			if _, ok := s.ids[id]; !ok {
				s.ids[id] = k
			}
		}
	}
	// Blinkless omits inline text fragments from Display.Boxes. Give the
	// supported inline targets a box on small interactive pages, but avoid
	// turning thousands of inline spans/links on large articles into
	// inline-block boxes (which breaks wrapping and tanks scroll FPS).
	if !largeDoc {
		for n := range root.Descendants() {
			if n.Type == html.ElementNode && n.Data == "head" {
				style := &html.Node{Type: html.ElementNode, Data: "style"}
				style.AppendChild(&html.Node{Type: html.TextNode, Data: `:where(span, a, b, em, i, strong, label, output):where([data-action^="node:"]){display:inline-block}`})
				n.InsertBefore(style, n.FirstChild)
				break
			}
		}
	}
	var b strings.Builder
	if err := html.Render(&b, root); err != nil {
		return snapshot{}, err
	}
	s.source = b.String()
	return s, nil
}

// A patch must address a unique ID and replace all of its text. Mixed content,
// changes to attributes, and moves (including identically named siblings) all
// require fresh layout, hit boxes and accessibility state.
func (s *snapshot) textDiff(old, cur *html.Node, patches *[]ownframe.ElementPatch) bool {
	if old.Type != cur.Type || old.Data != cur.Data || !slices.Equal(old.Attr, cur.Attr) {
		return false
	}
	a, b := old.FirstChild, cur.FirstChild
	if cur.Type == html.ElementNode && a != nil && b != nil && a == old.LastChild && b == cur.LastChild && a.Type == html.TextNode && b.Type == html.TextNode && a.Data != b.Data {
		id := attr(cur, "id")
		if id == "" || s.duplicate[id] {
			return false
		}
		switch cur.Data {
		case "p", "div", "span", "output", "h1", "h2", "h3", "h4", "h5", "h6", "li":
			*patches = append(*patches, ownframe.ElementPatch{ID: id, Edits: []ownframe.ElementEdit{{Text: &b.Data}}})
			return true
		}
		return false
	}
	for a != nil && b != nil {
		if !s.textDiff(a, b, patches) {
			return false
		}
		a, b = a.NextSibling, b.NextSibling
	}
	return a == b
}
