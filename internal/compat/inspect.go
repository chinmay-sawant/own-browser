package compat

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/chinmay-sawant/own-browser/internal/document"
	"github.com/chinmay-sawant/own-browser/internal/render"
)

// --- P10.08: DevTools node-selection highlight, sanitized timing & console capture ---

// NodeHighlightBounds computes the painted viewport-relative highlight rectangle
// for node after applying scroll offsets (scrollX, scrollY).
func NodeHighlightBounds(view *render.LiveView, node *document.Node, scrollX, scrollY float64) (Rect, bool) {
	if view == nil || node == nil {
		return Rect{}, false
	}
	box, ok := view.Box(node)
	if !ok {
		return Rect{}, false
	}
	return Rect{
		X: box.X - scrollX,
		Y: box.Y - scrollY,
		W: box.W,
		H: box.H,
	}, true
}

// RequestTiming is a DevTools-safe network timing record with credentials,
// query parameters, and fragments stripped.
type RequestTiming struct {
	Method     string `json:"method"`
	URL        string `json:"url"`
	Status     int    `json:"status"`
	DurationMs int64  `json:"duration_ms"`
}

// SanitizeRequestTiming strips userinfo, query strings, and fragments from rawURL
// so tokens and secrets never leak into developer tools panels or traces.
func SanitizeRequestTiming(rawURL, method string, status int, dur time.Duration) RequestTiming {
	cleaned := rawURL
	if u, err := url.Parse(rawURL); err == nil {
		u.User = nil
		u.RawQuery = ""
		u.Fragment = ""
		cleaned = u.String()
	}
	return RequestTiming{
		Method:     strings.ToUpper(strings.TrimSpace(method)),
		URL:        cleaned,
		Status:     status,
		DurationMs: dur.Milliseconds(),
	}
}

// --- P10.09: Release build default diagnostics / debug listener audit ---

// ReleaseConfig describes the default runtime flags for a clean release launch.
type ReleaseConfig struct {
	DevTools      bool
	DebugListener bool
	Perf          bool
}

// DefaultReleaseConfig returns the expected default release launch configuration:
// DevTools closed and no debug HTTP/pprof listener bound.
func DefaultReleaseConfig() ReleaseConfig {
	return ReleaseConfig{
		DevTools:      false,
		DebugListener: false,
		Perf:          true,
	}
}

// AuditReleaseMain verifies that cmd/own-browser/main.go defaults -dev to false
// and guards the pprof debug listener behind *dev so clean launches bind no
// debug port.
func AuditReleaseMain(mainGoPath string) error {
	raw, err := os.ReadFile(mainGoPath)
	if err != nil {
		return fmt.Errorf("read main.go: %w", err)
	}
	src := string(raw)
	if !strings.Contains(src, `flag.Bool("dev", false,`) {
		return errors.New("release audit failed: -dev flag does not default to false")
	}
	if !strings.Contains(src, `if *dev && *perf && *addr != ""`) {
		return errors.New("release audit failed: pprof debug listener is not gated by *dev")
	}
	return nil
}

// --- P10.10: Keyboard-only navigation & 200% zoom overlap/clipping check ---

// FocusTarget represents one keyboard-focusable element in navigation order.
type FocusTarget struct {
	ID       string `json:"id"`
	Tag      string `json:"tag"`
	TabIndex int    `json:"tabindex"`
}

// FocusableOrder walks doc in deterministic keyboard navigation order
// (positive tabindex ascending, then DOM order for tabindex 0 / naturally
// focusable controls), skipping disabled controls and tabindex="-1".
func FocusableOrder(doc *document.Document) []FocusTarget {
	if doc == nil {
		return nil
	}
	var positive []FocusTarget
	var normal []FocusTarget

	var walk func(n *document.Node)
	walk = func(n *document.Node) {
		if n == nil {
			return
		}
		if n.Type() == document.ElementNode {
			if target, ok := asFocusTarget(n); ok {
				if target.TabIndex > 0 {
					positive = append(positive, target)
				} else {
					normal = append(normal, target)
				}
			}
		}
		for _, c := range n.ChildNodes() {
			walk(c)
		}
	}
	walk(doc.Root())

	// Stable insertion sort for positive tabindex values.
	for i := 1; i < len(positive); i++ {
		cur := positive[i]
		j := i - 1
		for j >= 0 && positive[j].TabIndex > cur.TabIndex {
			positive[j+1] = positive[j]
			j--
		}
		positive[j+1] = cur
	}
	return append(positive, normal...)
}

func asFocusTarget(n *document.Node) (FocusTarget, bool) {
	if n.HasAttribute("disabled") {
		return FocusTarget{}, false
	}
	tag := n.Tag()
	naturallyFocusable := false
	switch tag {
	case "button", "input", "select", "textarea":
		naturallyFocusable = true
	case "a":
		naturallyFocusable = n.HasAttribute("href")
	}
	if raw, has := n.GetAttribute("tabindex"); has {
		ti, err := strconv.Atoi(strings.TrimSpace(raw))
		if err != nil {
			return FocusTarget{}, false
		}
		if ti < 0 {
			return FocusTarget{}, false
		}
		id, _ := n.GetAttribute("id")
		return FocusTarget{ID: id, Tag: tag, TabIndex: ti}, true
	}
	if !naturallyFocusable {
		return FocusTarget{}, false
	}
	id, _ := n.GetAttribute("id")
	return FocusTarget{ID: id, Tag: tag, TabIndex: 0}, true
}

// ZoomIssue describes a clipped or overlapping element box detected at zoom.
type ZoomIssue struct {
	Kind   string `json:"kind"` // "clipped" or "overlap"
	First  string `json:"first"`
	Second string `json:"second,omitempty"`
	Detail string `json:"detail"`
}

// ZoomAudit summarizes a layout check at a target zoom factor (e.g. 2.0 = 200%).
type ZoomAudit struct {
	Zoom            float64     `json:"zoom"`
	EffectiveWidth  int         `json:"effective_width"`
	EffectiveHeight int         `json:"effective_height"`
	CheckedNodes    int         `json:"checked_nodes"`
	Issues          []ZoomIssue `json:"issues"`
}

// CheckZoomOverlap lays out htmlSource at the effective CSS viewport for zoom
// (baseWidth/zoom x baseHeight/zoom) and inspects interactive/text elements
// for horizontal clipping or pairwise box overlap.
func CheckZoomOverlap(ctx context.Context, htmlSource string, baseWidth, baseHeight int, zoom float64) (*ZoomAudit, error) {
	if zoom <= 0 {
		zoom = 1.0
	}
	effW := int(math.Round(float64(baseWidth) / zoom))
	effH := int(math.Round(float64(baseHeight) / zoom))
	if effW < 160 {
		effW = 160
	}
	if effH < 160 {
		effH = 160
	}

	doc, err := document.Parse(htmlSource)
	if err != nil {
		return nil, err
	}
	page, err := render.NewSize(ctx, "<body></body>", effW, effH)
	if err != nil {
		return nil, err
	}
	view := render.NewLiveView(page, doc, nil)
	if _, err := view.Sync(ctx); err != nil {
		return nil, err
	}

	type item struct {
		label string
		rect  Rect
	}
	var items []item
	var walk func(n *document.Node)
	walk = func(n *document.Node) {
		if n == nil {
			return
		}
		if n.Type() == document.ElementNode {
			switch n.Tag() {
			case "a", "button", "input", "select", "textarea", "h1", "h2", "p", "label":
				if b, ok := view.Box(n); ok && b.W > 0 && b.H > 0 {
					id, _ := n.GetAttribute("id")
					label := n.Tag()
					if id != "" {
						label += "#" + id
					}
					items = append(items, item{
						label: label,
						rect:  Rect{X: b.X, Y: b.Y, W: b.W, H: b.H},
					})
				}
			}
		}
		for _, c := range n.ChildNodes() {
			walk(c)
		}
	}
	walk(doc.Root())

	audit := &ZoomAudit{
		Zoom:            zoom,
		EffectiveWidth:  effW,
		EffectiveHeight: effH,
		CheckedNodes:    len(items),
	}

	const eps = 1.0
	for i, a := range items {
		if a.rect.X < -eps || a.rect.X+a.rect.W > float64(effW)+eps {
			audit.Issues = append(audit.Issues, ZoomIssue{
				Kind:   "clipped",
				First:  a.label,
				Detail: fmt.Sprintf("box [%.1f..%.1f] exceeds viewport width %d", a.rect.X, a.rect.X+a.rect.W, effW),
			})
		}
		for j := i + 1; j < len(items); j++ {
			b := items[j]
			if rectsOverlap(a.rect, b.rect, eps) {
				audit.Issues = append(audit.Issues, ZoomIssue{
					Kind:   "overlap",
					First:  a.label,
					Second: b.label,
					Detail: fmt.Sprintf("%+v overlaps %+v", a.rect, b.rect),
				})
			}
		}
	}
	return audit, nil
}

func rectsOverlap(a, b Rect, eps float64) bool {
	return a.X+eps < b.X+b.W && b.X+eps < a.X+a.W &&
		a.Y+eps < b.Y+b.H && b.Y+eps < a.Y+a.H
}

// --- P10.11: Accessibility snapshot with strict password redaction ---

// AXNode represents one node in the accessibility tree snapshot.
type AXNode struct {
	ID       string   `json:"id,omitempty"`
	Role     string   `json:"role"`
	Name     string   `json:"name"`
	States   []string `json:"states,omitempty"`
	Focused  bool     `json:"focused,omitempty"`
	Value    string   `json:"value,omitempty"`
	Children []AXNode `json:"children,omitempty"`
}

// AXSnapshot is an OS-tagged accessibility tree snapshot.
type AXSnapshot struct {
	OS   string `json:"os"`
	Root AXNode `json:"root"`
}

// BuildAXSnapshot constructs an accessibility snapshot from doc, recording
// role, accessible name, state, and focus. Password input values are NEVER
// included in the snapshot (P10.11).
func BuildAXSnapshot(doc *document.Document, focused *document.Node, osName string) AXSnapshot {
	labels := collectLabels(doc)
	root := AXNode{Role: "document", Name: documentTitle(doc)}
	if doc != nil && doc.Body() != nil {
		root.Children = buildAXChildren(doc.Body(), focused, labels)
	}
	return AXSnapshot{OS: osName, Root: root}
}

func documentTitle(doc *document.Document) string {
	if doc == nil {
		return ""
	}
	var title string
	var walk func(n *document.Node)
	walk = func(n *document.Node) {
		if n == nil || title != "" {
			return
		}
		if n.Type() == document.ElementNode && n.Tag() == "title" {
			title = strings.TrimSpace(n.TextContent())
			return
		}
		for _, c := range n.ChildNodes() {
			walk(c)
		}
	}
	walk(doc.Root())
	return title
}

func collectLabels(doc *document.Document) map[string]string {
	out := make(map[string]string)
	if doc == nil {
		return out
	}
	var walk func(n *document.Node)
	walk = func(n *document.Node) {
		if n == nil {
			return
		}
		if n.Type() == document.ElementNode && n.Tag() == "label" {
			if target, ok := n.GetAttribute("for"); ok && target != "" {
				out[target] = strings.TrimSpace(n.TextContent())
			}
		}
		for _, c := range n.ChildNodes() {
			walk(c)
		}
	}
	walk(doc.Root())
	return out
}

func buildAXChildren(parent, focused *document.Node, labels map[string]string) []AXNode {
	var out []AXNode
	for _, c := range parent.ChildNodes() {
		if c.Type() != document.ElementNode {
			continue
		}
		role, keep := axRole(c)
		if !keep {
			out = append(out, buildAXChildren(c, focused, labels)...)
			continue
		}
		id, _ := c.GetAttribute("id")
		node := AXNode{
			ID:      id,
			Role:    role,
			Name:    axName(c, labels),
			States:  axStates(c),
			Focused: focused != nil && c == focused,
		}
		if c.Tag() == "input" {
			inputType, _ := c.GetAttribute("type")
			if strings.EqualFold(strings.TrimSpace(inputType), "password") {
				// Security invariant (P10.11): password values must never enter snapshots.
				node.Value = ""
				node.States = append(node.States, "protected")
			} else if !strings.EqualFold(inputType, "checkbox") {
				if val, ok := c.GetAttribute("value"); ok {
					node.Value = val
				}
			}
		}
		node.Children = buildAXChildren(c, focused, labels)
		out = append(out, node)
	}
	return out
}

func axRole(n *document.Node) (string, bool) {
	switch n.Tag() {
	case "nav":
		return "navigation", true
	case "main":
		return "main", true
	case "form":
		return "form", true
	case "h1", "h2", "h3", "h4", "h5", "h6":
		return "heading", true
	case "a":
		if n.HasAttribute("href") {
			return "link", true
		}
		return "", false
	case "button":
		return "button", true
	case "select":
		return "combobox", true
	case "textarea":
		return "textbox", true
	case "output":
		return "status", true
	case "input":
		t, _ := n.GetAttribute("type")
		switch strings.ToLower(strings.TrimSpace(t)) {
		case "checkbox":
			return "checkbox", true
		case "button", "submit":
			return "button", true
		default:
			return "textbox", true
		}
	default:
		return "", false
	}
}

func axName(n *document.Node, labels map[string]string) string {
	if aria, ok := n.GetAttribute("aria-label"); ok && strings.TrimSpace(aria) != "" {
		return strings.TrimSpace(aria)
	}
	if id, ok := n.GetAttribute("id"); ok && labels[id] != "" {
		return labels[id]
	}
	if n.Tag() == "input" {
		if name, ok := n.GetAttribute("name"); ok {
			return name
		}
		return ""
	}
	return strings.TrimSpace(n.TextContent())
}

func axStates(n *document.Node) []string {
	var states []string
	if n.HasAttribute("disabled") {
		states = append(states, "disabled")
	}
	if n.HasAttribute("checked") {
		states = append(states, "checked")
	}
	return states
}

// --- P10.12: Multilingual composition, selection & isolated clipboard double ---

// ClipboardDouble is an isolated in-memory clipboard test double that never
// touches the host OS clipboard.
type ClipboardDouble struct {
	text   string
	writes int
}

// Write stores text in the isolated test double.
func (c *ClipboardDouble) Write(text string) {
	c.text = text
	c.writes++
}

// Read returns the current isolated clipboard contents.
func (c *ClipboardDouble) Read() string { return c.text }

// Writes returns the number of clipboard writes performed.
func (c *ClipboardDouble) Writes() int { return c.writes }

// CompositionSession models IME composition, rune-safe text selection, and
// clipboard copy for multilingual text (P10.12).
type CompositionSession struct {
	buffer      string
	composing   string
	active      bool
	selStart    int // rune index
	selEnd      int // rune index
	Unsupported []string
}

// Start begins an IME composition sequence.
func (s *CompositionSession) Start() {
	s.active = true
	s.composing = ""
}

// Update updates the in-progress IME preedit string.
func (s *CompositionSession) Update(preedit string) {
	if !s.active {
		s.active = true
	}
	s.composing = preedit
}

// Commit finalizes the composition text into the document buffer.
func (s *CompositionSession) Commit(text string) {
	s.buffer += text
	s.composing = ""
	s.active = false
}

// Text returns the committed buffer text.
func (s *CompositionSession) Text() string { return s.buffer }

// Select sets the selection range by rune indices [start, end), clamped safely
// so multi-byte UTF-8 sequences are never split.
func (s *CompositionSession) Select(start, end int) {
	n := utf8.RuneCountInString(s.buffer)
	if start < 0 {
		start = 0
	}
	if end > n {
		end = n
	}
	if end < start {
		start, end = end, start
	}
	s.selStart = start
	s.selEnd = end
}

// SelectedText returns the currently selected UTF-8 substring.
func (s *CompositionSession) SelectedText() string {
	runes := []rune(s.buffer)
	if s.selStart >= s.selEnd || s.selStart < 0 || s.selEnd > len(runes) {
		return ""
	}
	return string(runes[s.selStart:s.selEnd])
}

// CopyTo copies the selected text into an isolated ClipboardDouble.
func (s *CompositionSession) CopyTo(clip *ClipboardDouble) string {
	sel := s.SelectedText()
	if clip != nil && sel != "" {
		clip.Write(sel)
	}
	return sel
}

// RecordUnsupportedPath explicitly logs a host IME/platform path not supported
// in headless Linux test environments.
func (s *CompositionSession) RecordUnsupportedPath(path string) {
	s.Unsupported = append(s.Unsupported, path)
}
