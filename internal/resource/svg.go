package resource

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"io"
	"math"
	"strconv"
	"strings"

	"golang.org/x/image/vector"
)

const (
	// DefaultMaxSVGDim caps the maximum width or height (in pixels) of a rasterized SVG.
	DefaultMaxSVGDim = 2048
	// DefaultMaxSVGPixels caps the maximum pixel area of a rasterized SVG.
	DefaultMaxSVGPixels = 4 << 20

	maxSVGElements     = 20000
	maxSVGPathSegments = 100000
	maxSVGDepth        = 64
	maxSVGUseDepth     = 8
	svgBezierKappa     = 0.552284749831
)

// ErrInvalidSVG indicates an SVG payload that cannot be parsed or rasterized safely.
var ErrInvalidSVG = errors.New("invalid SVG")

// SVGRasterOptions configures bounded SVG-to-PNG rasterization.
type SVGRasterOptions struct {
	MaxWidth      int
	MaxHeight     int
	MaxPixels     int64
	TargetWidth   int
	TargetHeight  int
	MinDimension  int
	OverrideColor *color.RGBA
}

// LooksLikeSVG reports whether data appears to be an SVG XML document.
func LooksLikeSVG(data []byte) bool {
	trimmed := bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf})
	trimmed = bytes.TrimSpace(trimmed)
	if len(trimmed) < 4 || trimmed[0] != '<' {
		return false
	}
	probeLen := len(trimmed)
	if probeLen > 4096 {
		probeLen = 4096
	}
	probe := strings.ToLower(string(trimmed[:probeLen]))
	if strings.HasPrefix(probe, "<svg") {
		return true
	}
	if strings.HasPrefix(probe, "<?xml") || strings.HasPrefix(probe, "<!--") || strings.HasPrefix(probe, "<!doctype") {
		return strings.Contains(probe, "<svg")
	}
	return false
}

// RasterizeSVG sanitizes svg and rasterizes supported vector primitives into a
// bounded PNG image.
func RasterizeSVG(svg []byte, opts SVGRasterOptions) (encoded []byte, width, height int, err error) {
	defer Recover("SVG image", &err)
	sanitized, err := SanitizeSVG(svg)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("%w: %v", ErrInvalidSVG, err)
	}

	root, defs, err := parseSVGTree(sanitized)
	if err != nil {
		return nil, 0, 0, err
	}
	if root == nil || strings.ToLower(root.tag) != "svg" {
		return nil, 0, 0, fmt.Errorf("%w: missing <svg> root element", ErrInvalidSVG)
	}

	maxW := opts.MaxWidth
	if maxW <= 0 || maxW > DefaultMaxSVGDim {
		maxW = DefaultMaxSVGDim
	}
	maxH := opts.MaxHeight
	if maxH <= 0 || maxH > DefaultMaxSVGDim {
		maxH = DefaultMaxSVGDim
	}
	maxPx := opts.MaxPixels
	if maxPx <= 0 || maxPx > DefaultMaxSVGPixels {
		maxPx = DefaultMaxSVGPixels
	}

	vbX, vbY, vbW, vbH, outW, outH := resolveSVGDimensions(root, opts, maxW, maxH, maxPx)

	dst := image.NewRGBA(image.Rect(0, 0, outW, outH))

	// Map viewBox to output viewport preserving aspect ratio (xMidYMid meet).
	scaleX := float64(outW) / vbW
	scaleY := float64(outH) / vbH
	scale := math.Min(scaleX, scaleY)
	tx := (float64(outW)-vbW*scale)/2 - vbX*scale
	ty := (float64(outH)-vbH*scale)/2 - vbY*scale
	rootMat := svgMatrix{a: scale, d: scale, e: tx, f: ty}

	baseColor := color.RGBA{R: 0, G: 0, B: 0, A: 255}
	if opts.OverrideColor != nil {
		baseColor = *opts.OverrideColor
	}
	baseStyle := svgStyle{
		hasFill:       true,
		fill:          baseColor,
		hasStroke:     false,
		strokeWidth:   1,
		opacity:       1,
		fillOpacity:   1,
		strokeOpacity: 1,
		currentColor:  baseColor,
	}

	rc := &svgRenderCtx{
		dst:  dst,
		defs: defs,
	}
	rc.renderNode(root, rootMat, baseStyle, 0)

	if opts.OverrideColor != nil {
		tintRGBA(dst, *opts.OverrideColor)
	}

	var buf bytes.Buffer
	if err := png.Encode(&buf, dst); err != nil {
		return nil, 0, 0, fmt.Errorf("%w: encode PNG: %v", ErrInvalidSVG, err)
	}
	return buf.Bytes(), outW, outH, nil
}

type svgNode struct {
	tag      string
	attrs    map[string]string
	children []*svgNode
}

func parseSVGTree(data []byte) (*svgNode, map[string]*svgNode, error) {
	dec := xml.NewDecoder(bytes.NewReader(data))
	dec.Strict = true
	dec.Entity = map[string]string{}

	var (
		root  *svgNode
		stack []*svgNode
		defs  = make(map[string]*svgNode)
		count int
	)

	for {
		tok, err := dec.RawToken()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, nil, fmt.Errorf("%w: %v", ErrInvalidSVG, err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			count++
			if count > maxSVGElements {
				return nil, nil, fmt.Errorf("%w: element limit exceeded", ErrInvalidSVG)
			}
			if len(stack) >= maxSVGDepth {
				return nil, nil, fmt.Errorf("%w: nesting depth limit exceeded", ErrInvalidSVG)
			}
			attrs := make(map[string]string, len(t.Attr))
			for _, a := range t.Attr {
				key := strings.ToLower(a.Name.Local)
				if a.Name.Space != "" && key == "href" {
					if _, exists := attrs["href"]; !exists {
						attrs["href"] = a.Value
					}
					continue
				}
				attrs[key] = a.Value
			}
			node := &svgNode{
				tag:   strings.ToLower(t.Name.Local),
				attrs: attrs,
			}
			if id := strings.TrimSpace(attrs["id"]); id != "" {
				defs[id] = node
			}
			if len(stack) == 0 {
				root = node
			} else {
				parent := stack[len(stack)-1]
				parent.children = append(parent.children, node)
			}
			stack = append(stack, node)

		case xml.EndElement:
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		}
	}
	flattenSVGGradients(root, defs)
	return root, defs, nil
}

func resolveSVGDimensions(root *svgNode, opts SVGRasterOptions, maxW, maxH int, maxPx int64) (vbX, vbY, vbW, vbH float64, outW, outH int) {
	attrW, hasW := parseSVGLength(root.attrs["width"])
	attrH, hasH := parseSVGLength(root.attrs["height"])
	vbX, vbY, vbW, vbH, hasVB := parseSVGViewBox(root.attrs["viewbox"])

	if !hasVB {
		if hasW && hasH {
			vbX, vbY, vbW, vbH = 0, 0, attrW, attrH
		} else if hasW {
			vbX, vbY, vbW, vbH = 0, 0, attrW, attrW
		} else if hasH {
			vbX, vbY, vbW, vbH = 0, 0, attrH, attrH
		} else {
			vbX, vbY, vbW, vbH = 0, 0, 300, 150
		}
	}

	var w, h float64
	switch {
	case opts.TargetWidth > 0 && opts.TargetHeight > 0:
		w, h = float64(opts.TargetWidth), float64(opts.TargetHeight)
	case opts.TargetWidth > 0:
		w = float64(opts.TargetWidth)
		h = w * (vbH / vbW)
	case opts.TargetHeight > 0:
		h = float64(opts.TargetHeight)
		w = h * (vbW / vbH)
	case hasW && hasH:
		w, h = attrW, attrH
	case hasW:
		w = attrW
		h = w * (vbH / vbW)
	case hasH:
		h = attrH
		w = h * (vbW / vbH)
	default:
		w, h = vbW, vbH
	}

	if w <= 0 || math.IsNaN(w) || math.IsInf(w, 0) {
		w = 32
	}
	if h <= 0 || math.IsNaN(h) || math.IsInf(h, 0) {
		h = 32
	}

	if opts.MinDimension > 0 {
		maxDim := math.Max(w, h)
		if maxDim < float64(opts.MinDimension) {
			scale := float64(opts.MinDimension) / maxDim
			w *= scale
			h *= scale
		}
	}

	// Clamp to MaxWidth / MaxHeight / MaxPixels preserving aspect ratio.
	if w > float64(maxW) {
		scale := float64(maxW) / w
		w *= scale
		h *= scale
	}
	if h > float64(maxH) {
		scale := float64(maxH) / h
		w *= scale
		h *= scale
	}
	if w*h > float64(maxPx) {
		scale := math.Sqrt(float64(maxPx) / (w * h))
		w *= scale
		h *= scale
	}

	outW = int(math.Round(w))
	outH = int(math.Round(h))
	if outW < 1 {
		outW = 1
	}
	if outH < 1 {
		outH = 1
	}
	if outW > maxW {
		outW = maxW
	}
	if outH > maxH {
		outH = maxH
	}
	return vbX, vbY, vbW, vbH, outW, outH
}

func parseSVGLength(raw string) (float64, bool) {
	s := strings.TrimSpace(strings.ToLower(raw))
	if s == "" || strings.HasSuffix(s, "%") {
		return 0, false
	}
	mult := 1.0
	switch {
	case strings.HasSuffix(s, "px"):
		s = strings.TrimSpace(s[:len(s)-2])
	case strings.HasSuffix(s, "pt"):
		s = strings.TrimSpace(s[:len(s)-2])
		mult = 96.0 / 72.0
	case strings.HasSuffix(s, "pc"):
		s = strings.TrimSpace(s[:len(s)-2])
		mult = 16.0
	case strings.HasSuffix(s, "in"):
		s = strings.TrimSpace(s[:len(s)-2])
		mult = 96.0
	case strings.HasSuffix(s, "cm"):
		s = strings.TrimSpace(s[:len(s)-2])
		mult = 96.0 / 2.54
	case strings.HasSuffix(s, "mm"):
		s = strings.TrimSpace(s[:len(s)-2])
		mult = 96.0 / 25.4
	case strings.HasSuffix(s, "rem"):
		s = strings.TrimSpace(s[:len(s)-3])
		mult = 16.0
	case strings.HasSuffix(s, "em"):
		s = strings.TrimSpace(s[:len(s)-2])
		mult = 16.0
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || v <= 0 || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, false
	}
	return v * mult, true
}

func parseSVGCoord(raw string) float64 {
	s := strings.TrimSpace(strings.ToLower(raw))
	s = strings.TrimSuffix(s, "px")
	v, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return v
}

func parseSVGViewBox(raw string) (x, y, w, h float64, ok bool) {
	nums := parseSVGNumberList(raw)
	if len(nums) != 4 || nums[2] <= 0 || nums[3] <= 0 {
		return 0, 0, 0, 0, false
	}
	return nums[0], nums[1], nums[2], nums[3], true
}

type svgMatrix struct {
	a, b, c, d, e, f float64
}

func svgIdentity() svgMatrix {
	return svgMatrix{a: 1, d: 1}
}

func (m svgMatrix) mul(n svgMatrix) svgMatrix {
	return svgMatrix{
		a: m.a*n.a + m.c*n.b,
		b: m.b*n.a + m.d*n.b,
		c: m.a*n.c + m.c*n.d,
		d: m.b*n.c + m.d*n.d,
		e: m.a*n.e + m.c*n.f + m.e,
		f: m.b*n.e + m.d*n.f + m.f,
	}
}

func (m svgMatrix) apply(x, y float64) (float64, float64) {
	return m.a*x + m.c*y + m.e, m.b*x + m.d*y + m.f
}

func (m svgMatrix) avgScale() float64 {
	sx := math.Hypot(m.a, m.b)
	sy := math.Hypot(m.c, m.d)
	return (sx + sy) / 2
}

func parseSVGTransform(raw string) svgMatrix {
	m := svgIdentity()
	s := strings.TrimSpace(raw)
	for len(s) > 0 {
		open := strings.IndexByte(s, '(')
		if open < 0 {
			break
		}
		closeIdx := strings.IndexByte(s[open+1:], ')')
		if closeIdx < 0 {
			break
		}
		fn := strings.ToLower(strings.TrimSpace(s[:open]))
		fn = strings.TrimLeft(fn, ", ")
		args := parseSVGNumberList(s[open+1 : open+1+closeIdx])
		s = strings.TrimSpace(s[open+1+closeIdx+1:])

		switch fn {
		case "matrix":
			if len(args) >= 6 {
				m = m.mul(svgMatrix{a: args[0], b: args[1], c: args[2], d: args[3], e: args[4], f: args[5]})
			}
		case "translate":
			if len(args) >= 1 {
				ty := 0.0
				if len(args) >= 2 {
					ty = args[1]
				}
				m = m.mul(svgMatrix{a: 1, d: 1, e: args[0], f: ty})
			}
		case "scale":
			if len(args) >= 1 {
				sy := args[0]
				if len(args) >= 2 {
					sy = args[1]
				}
				m = m.mul(svgMatrix{a: args[0], d: sy})
			}
		case "rotate":
			if len(args) >= 1 {
				rad := args[0] * math.Pi / 180.0
				cos, sin := math.Cos(rad), math.Sin(rad)
				rot := svgMatrix{a: cos, b: sin, c: -sin, d: cos}
				if len(args) >= 3 {
					cx, cy := args[1], args[2]
					t1 := svgMatrix{a: 1, d: 1, e: cx, f: cy}
					t2 := svgMatrix{a: 1, d: 1, e: -cx, f: -cy}
					m = m.mul(t1.mul(rot).mul(t2))
				} else {
					m = m.mul(rot)
				}
			}
		case "skewx":
			if len(args) >= 1 {
				m = m.mul(svgMatrix{a: 1, c: math.Tan(args[0] * math.Pi / 180.0), d: 1})
			}
		case "skewy":
			if len(args) >= 1 {
				m = m.mul(svgMatrix{a: 1, b: math.Tan(args[0] * math.Pi / 180.0), d: 1})
			}
		}
	}
	return m
}

// flattenSVGGradients paints a gradient fill with its first stop colour, so a
// gradient shape shows as a flat one instead of disappearing.
func flattenSVGGradients(node *svgNode, defs map[string]*svgNode) {
	if node == nil {
		return
	}
	if ref, ok := strings.CutPrefix(strings.TrimSpace(node.attrs["fill"]), "url(#"); ok {
		id, _, _ := strings.Cut(ref, ")")
		if stop := firstSVGStopColor(defs, id); stop != "" {
			node.attrs["fill"] = stop
		}
	}
	for _, child := range node.children {
		flattenSVGGradients(child, defs)
	}
}

func firstSVGStopColor(defs map[string]*svgNode, id string) string {
	// A gradient may take its stops from another one through href.
	for range maxSVGUseDepth {
		gradient := defs[id]
		if gradient == nil {
			return ""
		}
		for _, stop := range gradient.children {
			if stop.tag != "stop" {
				continue
			}
			if c := stop.attrs["stop-color"]; c != "" {
				return c
			}
			for decl := range strings.SplitSeq(stop.attrs["style"], ";") {
				if name, value, ok := strings.Cut(decl, ":"); ok && strings.TrimSpace(name) == "stop-color" {
					return strings.TrimSpace(value)
				}
			}
		}
		id = strings.TrimPrefix(gradient.attrs["href"], "#")
	}
	return ""
}

type svgStyle struct {
	hasFill       bool
	fill          color.RGBA
	hasStroke     bool
	stroke        color.RGBA
	strokeWidth   float64
	opacity       float64
	fillOpacity   float64
	strokeOpacity float64
	currentColor  color.RGBA
	hidden        bool
}

func (st svgStyle) applyAttrs(attrs map[string]string) svgStyle {
	applyProp := func(k, v string) {
		v = strings.TrimSpace(v)
		if v == "" || strings.EqualFold(v, "inherit") {
			return
		}
		switch k {
		case "display":
			if strings.EqualFold(v, "none") {
				st.hidden = true
			}
		case "visibility":
			if strings.EqualFold(v, "hidden") || strings.EqualFold(v, "collapse") {
				st.hidden = true
			} else if strings.EqualFold(v, "visible") {
				st.hidden = false
			}
		case "color":
			if c, ok := parseSVGColor(v, st.currentColor); ok {
				st.currentColor = c
			}
		case "fill":
			if strings.EqualFold(v, "none") {
				st.hasFill = false
			} else if c, ok := parseSVGColor(v, st.currentColor); ok {
				st.hasFill = true
				st.fill = c
			}
		case "stroke":
			if strings.EqualFold(v, "none") {
				st.hasStroke = false
			} else if c, ok := parseSVGColor(v, st.currentColor); ok {
				st.hasStroke = true
				st.stroke = c
			}
		case "stroke-width":
			if w, ok := parseSVGLength(v); ok {
				st.strokeWidth = w
			} else if v == "0" {
				st.strokeWidth = 0
			}
		case "opacity":
			if op, err := strconv.ParseFloat(v, 64); err == nil {
				st.opacity *= clamp01(op)
			}
		case "fill-opacity":
			if op, err := strconv.ParseFloat(v, 64); err == nil {
				st.fillOpacity = clamp01(op)
			}
		case "stroke-opacity":
			if op, err := strconv.ParseFloat(v, 64); err == nil {
				st.strokeOpacity = clamp01(op)
			}
		}
	}

	// Presentation attributes first.
	for _, k := range []string{"display", "visibility", "color", "fill", "stroke", "stroke-width", "opacity", "fill-opacity", "stroke-opacity"} {
		if v, ok := attrs[k]; ok {
			applyProp(k, v)
		}
	}
	// Inline style="..." overrides presentation attributes.
	if rawStyle, ok := attrs["style"]; ok && rawStyle != "" {
		for _, decl := range strings.Split(rawStyle, ";") {
			colon := strings.IndexByte(decl, ':')
			if colon < 0 {
				continue
			}
			k := strings.ToLower(strings.TrimSpace(decl[:colon]))
			v := strings.TrimSpace(decl[colon+1:])
			v = strings.TrimSuffix(strings.TrimSpace(v), "!important")
			applyProp(k, strings.TrimSpace(v))
		}
	}
	return st
}

func clamp01(v float64) float64 {
	if v < 0 || math.IsNaN(v) {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func applyAlpha(c color.RGBA, opacity float64) color.RGBA {
	a := float64(c.A) / 255.0 * clamp01(opacity)
	if a <= 0 {
		return color.RGBA{}
	}
	return color.RGBA{
		R: uint8(math.Round(float64(c.R) * a)),
		G: uint8(math.Round(float64(c.G) * a)),
		B: uint8(math.Round(float64(c.B) * a)),
		A: uint8(math.Round(255.0 * a)),
	}
}

type svgRenderCtx struct {
	dst      *image.RGBA
	defs     map[string]*svgNode
	segments int
}

func (rc *svgRenderCtx) renderNode(n *svgNode, mat svgMatrix, parentStyle svgStyle, useDepth int) {
	if n == nil || rc.segments >= maxSVGPathSegments {
		return
	}
	switch n.tag {
	case "defs", "clippath", "mask", "title", "desc", "metadata", "style", "lineargradient", "radialgradient", "pattern", "filter":
		return
	}

	st := parentStyle.applyAttrs(n.attrs)
	if st.hidden || st.opacity <= 0 {
		return
	}
	if tr := strings.TrimSpace(n.attrs["transform"]); tr != "" {
		mat = mat.mul(parseSVGTransform(tr))
	}

	if maskID := extractSVGMaskID(n.attrs); maskID != "" && useDepth < maxSVGUseDepth {
		if maskNode, ok := rc.defs[maskID]; ok && maskNode != nil && maskNode.tag == "mask" {
			rc.renderMaskedNode(n, maskNode, mat, st, useDepth)
			return
		}
	}

	rc.renderNodeBody(n, mat, st, useDepth)
}

func (rc *svgRenderCtx) renderNodeBody(n *svgNode, mat svgMatrix, st svgStyle, useDepth int) {
	switch n.tag {
	case "svg", "g", "a", "symbol":
		for _, child := range n.children {
			rc.renderNode(child, mat, st, useDepth)
		}
	case "use":
		if useDepth >= maxSVGUseDepth {
			return
		}
		href := strings.TrimSpace(n.attrs["href"])
		if strings.HasPrefix(href, "#") {
			if target, ok := rc.defs[href[1:]]; ok {
				x := parseSVGCoord(n.attrs["x"])
				y := parseSVGCoord(n.attrs["y"])
				if x != 0 || y != 0 {
					mat = mat.mul(svgMatrix{a: 1, d: 1, e: x, f: y})
				}
				rc.renderNode(target, mat, st, useDepth+1)
			}
		}
	case "path":
		if d := n.attrs["d"]; d != "" {
			ops := parseSVGPathData(d)
			rc.paintOps(ops, mat, st)
		}
	case "rect":
		ops := buildRectOps(n.attrs)
		rc.paintOps(ops, mat, st)
	case "circle":
		cx := parseSVGCoord(n.attrs["cx"])
		cy := parseSVGCoord(n.attrs["cy"])
		r := parseSVGCoord(n.attrs["r"])
		if r > 0 {
			rc.paintOps(buildEllipseOps(cx, cy, r, r), mat, st)
		}
	case "ellipse":
		cx := parseSVGCoord(n.attrs["cx"])
		cy := parseSVGCoord(n.attrs["cy"])
		rx := parseSVGCoord(n.attrs["rx"])
		ry := parseSVGCoord(n.attrs["ry"])
		if rx > 0 && ry > 0 {
			rc.paintOps(buildEllipseOps(cx, cy, rx, ry), mat, st)
		}
	case "polygon":
		ops := buildPolyOps(n.attrs["points"], true)
		rc.paintOps(ops, mat, st)
	case "polyline":
		ops := buildPolyOps(n.attrs["points"], false)
		rc.paintOps(ops, mat, st)
	case "line":
		x1 := parseSVGCoord(n.attrs["x1"])
		y1 := parseSVGCoord(n.attrs["y1"])
		x2 := parseSVGCoord(n.attrs["x2"])
		y2 := parseSVGCoord(n.attrs["y2"])
		st.hasFill = false
		ops := []svgPathOp{
			{kind: opMoveTo, x: x1, y: y1},
			{kind: opLineTo, x: x2, y: y2},
		}
		rc.paintOps(ops, mat, st)
	}
}

func extractSVGMaskID(attrs map[string]string) string {
	raw := strings.TrimSpace(attrs["mask"])
	if rawStyle, ok := attrs["style"]; ok && rawStyle != "" {
		for _, decl := range strings.Split(rawStyle, ";") {
			colon := strings.IndexByte(decl, ':')
			if colon < 0 {
				continue
			}
			if strings.EqualFold(strings.TrimSpace(decl[:colon]), "mask") {
				val := strings.TrimSpace(decl[colon+1:])
				val = strings.TrimSuffix(strings.TrimSpace(val), "!important")
				raw = strings.TrimSpace(val)
			}
		}
	}
	return parseSVGLocalURLRef(raw)
}

func parseSVGLocalURLRef(raw string) string {
	s := strings.TrimSpace(raw)
	if len(s) < 6 || !strings.EqualFold(s[:4], "url(") || s[len(s)-1] != ')' {
		return ""
	}
	inner := strings.TrimSpace(s[4 : len(s)-1])
	if len(inner) >= 2 && ((inner[0] == '"' && inner[len(inner)-1] == '"') || (inner[0] == '\'' && inner[len(inner)-1] == '\'')) {
		inner = strings.TrimSpace(inner[1 : len(inner)-1])
	}
	if !strings.HasPrefix(inner, "#") || len(inner) == 1 {
		return ""
	}
	return inner[1:]
}

func isSVGAlphaMask(maskNode *svgNode) bool {
	if strings.EqualFold(strings.TrimSpace(maskNode.attrs["mask-type"]), "alpha") {
		return true
	}
	if rawStyle, ok := maskNode.attrs["style"]; ok && rawStyle != "" {
		for _, decl := range strings.Split(rawStyle, ";") {
			colon := strings.IndexByte(decl, ':')
			if colon < 0 {
				continue
			}
			if strings.EqualFold(strings.TrimSpace(decl[:colon]), "mask-type") {
				val := strings.TrimSpace(decl[colon+1:])
				val = strings.TrimSuffix(strings.TrimSpace(val), "!important")
				return strings.EqualFold(strings.TrimSpace(val), "alpha")
			}
		}
	}
	return false
}

func (rc *svgRenderCtx) renderMaskedNode(n, maskNode *svgNode, mat svgMatrix, st svgStyle, useDepth int) {
	bounds := rc.dst.Bounds()
	contentBuf := image.NewRGBA(bounds)
	contentCtx := &svgRenderCtx{
		dst:      contentBuf,
		defs:     rc.defs,
		segments: rc.segments,
	}
	contentCtx.renderNodeBody(n, mat, st, useDepth+1)
	rc.segments = contentCtx.segments

	maskBuf := image.NewRGBA(bounds)
	maskCtx := &svgRenderCtx{
		dst:      maskBuf,
		defs:     rc.defs,
		segments: rc.segments,
	}
	maskMat := mat
	if tr := strings.TrimSpace(maskNode.attrs["transform"]); tr != "" {
		maskMat = maskMat.mul(parseSVGTransform(tr))
	}
	maskStyle := svgStyle{
		hasFill:       true,
		fill:          color.RGBA{R: 0, G: 0, B: 0, A: 255},
		strokeWidth:   1,
		opacity:       1,
		fillOpacity:   1,
		strokeOpacity: 1,
		currentColor:  st.currentColor,
	}.applyAttrs(maskNode.attrs)
	for _, child := range maskNode.children {
		maskCtx.renderNode(child, maskMat, maskStyle, useDepth+1)
	}
	rc.segments = maskCtx.segments

	alphaMask := isSVGAlphaMask(maskNode)
	for i := 0; i+3 < len(contentBuf.Pix); i += 4 {
		if contentBuf.Pix[i+3] == 0 {
			continue
		}
		var factor float64
		if alphaMask {
			factor = float64(maskBuf.Pix[i+3]) / 255.0
		} else {
			// In premultiplied RGBA, R/G/B already include the mask pixel's alpha,
			// so Rec. 709 luminance directly yields luminance * alpha in [0, 1].
			factor = (0.2126*float64(maskBuf.Pix[i]) + 0.7152*float64(maskBuf.Pix[i+1]) + 0.0722*float64(maskBuf.Pix[i+2])) / 255.0
		}
		if factor <= 0 {
			contentBuf.Pix[i] = 0
			contentBuf.Pix[i+1] = 0
			contentBuf.Pix[i+2] = 0
			contentBuf.Pix[i+3] = 0
			continue
		}
		if factor < 1 {
			contentBuf.Pix[i] = uint8(math.Round(float64(contentBuf.Pix[i]) * factor))
			contentBuf.Pix[i+1] = uint8(math.Round(float64(contentBuf.Pix[i+1]) * factor))
			contentBuf.Pix[i+2] = uint8(math.Round(float64(contentBuf.Pix[i+2]) * factor))
			contentBuf.Pix[i+3] = uint8(math.Round(float64(contentBuf.Pix[i+3]) * factor))
		}
	}

	draw.Draw(rc.dst, bounds, contentBuf, image.Point{}, draw.Over)
}

type pathOpKind uint8

const (
	opMoveTo pathOpKind = iota
	opLineTo
	opQuadTo
	opCubeTo
	opClose
)

type svgPathOp struct {
	kind           pathOpKind
	x1, y1, x2, y2 float64
	x, y           float64
}

func (rc *svgRenderCtx) paintOps(ops []svgPathOp, mat svgMatrix, st svgStyle) {
	if len(ops) == 0 || rc.segments >= maxSVGPathSegments {
		return
	}
	rc.segments += len(ops)

	bounds := rc.dst.Bounds()
	w, h := bounds.Dx(), bounds.Dy()

	if st.hasFill && st.fillOpacity > 0 {
		fillCol := applyAlpha(st.fill, st.opacity*st.fillOpacity)
		if fillCol.A > 0 {
			r := vector.NewRasterizer(w, h)
			r.DrawOp = draw.Src
			inSubpath := false
			for _, op := range ops {
				switch op.kind {
				case opMoveTo:
					if inSubpath {
						r.ClosePath()
					}
					x, y := mat.apply(op.x, op.y)
					r.MoveTo(float32(x), float32(y))
					inSubpath = true
				case opLineTo:
					x, y := mat.apply(op.x, op.y)
					r.LineTo(float32(x), float32(y))
				case opQuadTo:
					x1, y1 := mat.apply(op.x1, op.y1)
					x, y := mat.apply(op.x, op.y)
					r.QuadTo(float32(x1), float32(y1), float32(x), float32(y))
				case opCubeTo:
					x1, y1 := mat.apply(op.x1, op.y1)
					x2, y2 := mat.apply(op.x2, op.y2)
					x, y := mat.apply(op.x, op.y)
					r.CubeTo(float32(x1), float32(y1), float32(x2), float32(y2), float32(x), float32(y))
				case opClose:
					if inSubpath {
						r.ClosePath()
						inSubpath = false
					}
				}
			}
			if inSubpath {
				r.ClosePath()
			}
			mask := image.NewAlpha(bounds)
			r.Draw(mask, bounds, image.Opaque, image.Point{})
			draw.DrawMask(rc.dst, bounds, image.NewUniform(fillCol), image.Point{}, mask, image.Point{}, draw.Over)
		}
	}

	if st.hasStroke && st.strokeWidth > 0 && st.strokeOpacity > 0 {
		strokeCol := applyAlpha(st.stroke, st.opacity*st.strokeOpacity)
		if strokeCol.A > 0 {
			halfW := st.strokeWidth * mat.avgScale() * 0.5
			if halfW < 0.35 {
				halfW = 0.35
			}
			rc.strokeOps(ops, mat, halfW, strokeCol)
		}
	}
}

func (rc *svgRenderCtx) strokeOps(ops []svgPathOp, mat svgMatrix, halfW float64, col color.RGBA) {
	bounds := rc.dst.Bounds()
	r := vector.NewRasterizer(bounds.Dx(), bounds.Dy())
	r.DrawOp = draw.Src

	var (
		curX, curY     float64
		startX, startY float64
		hasPoint       bool
	)

	emitSeg := func(x0, y0, x1, y1 float64) {
		dx := x1 - x0
		dy := y1 - y0
		dist := math.Hypot(dx, dy)
		if dist < 1e-6 {
			return
		}
		nx := -dy / dist * halfW
		ny := dx / dist * halfW
		r.MoveTo(float32(x0+nx), float32(y0+ny))
		r.LineTo(float32(x1+nx), float32(y1+ny))
		r.LineTo(float32(x1-nx), float32(y1-ny))
		r.LineTo(float32(x0-nx), float32(y0-ny))
		r.ClosePath()
	}

	emitCap := func(cx, cy float64) {
		k := halfW * svgBezierKappa
		r.MoveTo(float32(cx+halfW), float32(cy))
		r.CubeTo(float32(cx+halfW), float32(cy+k), float32(cx+k), float32(cy+halfW), float32(cx), float32(cy+halfW))
		r.CubeTo(float32(cx-k), float32(cy+halfW), float32(cx-halfW), float32(cy+k), float32(cx-halfW), float32(cy))
		r.CubeTo(float32(cx-halfW), float32(cy-k), float32(cx-k), float32(cy-halfW), float32(cx), float32(cy-halfW))
		r.CubeTo(float32(cx+k), float32(cy-halfW), float32(cx+halfW), float32(cy-k), float32(cx+halfW), float32(cy))
		r.ClosePath()
	}

	for _, op := range ops {
		switch op.kind {
		case opMoveTo:
			curX, curY = mat.apply(op.x, op.y)
			startX, startY = curX, curY
			hasPoint = true
		case opLineTo:
			nx, ny := mat.apply(op.x, op.y)
			if hasPoint {
				emitSeg(curX, curY, nx, ny)
				emitCap(nx, ny)
			}
			curX, curY = nx, ny
			hasPoint = true
		case opQuadTo:
			x1, y1 := mat.apply(op.x1, op.y1)
			nx, ny := mat.apply(op.x, op.y)
			if hasPoint {
				const steps = 12
				px, py := curX, curY
				for i := 1; i <= steps; i++ {
					t := float64(i) / steps
					mt := 1 - t
					qx := mt*mt*curX + 2*mt*t*x1 + t*t*nx
					qy := mt*mt*curY + 2*mt*t*y1 + t*t*ny
					emitSeg(px, py, qx, qy)
					px, py = qx, qy
				}
				emitCap(nx, ny)
			}
			curX, curY = nx, ny
			hasPoint = true
		case opCubeTo:
			x1, y1 := mat.apply(op.x1, op.y1)
			x2, y2 := mat.apply(op.x2, op.y2)
			nx, ny := mat.apply(op.x, op.y)
			if hasPoint {
				const steps = 16
				px, py := curX, curY
				for i := 1; i <= steps; i++ {
					t := float64(i) / steps
					mt := 1 - t
					cx := mt*mt*mt*curX + 3*mt*mt*t*x1 + 3*mt*t*t*x2 + t*t*t*nx
					cy := mt*mt*mt*curY + 3*mt*mt*t*y1 + 3*mt*t*t*y2 + t*t*t*ny
					emitSeg(px, py, cx, cy)
					px, py = cx, cy
				}
				emitCap(nx, ny)
			}
			curX, curY = nx, ny
			hasPoint = true
		case opClose:
			if hasPoint {
				emitSeg(curX, curY, startX, startY)
				curX, curY = startX, startY
			}
		}
	}
	mask := image.NewAlpha(bounds)
	r.Draw(mask, bounds, image.Opaque, image.Point{})
	draw.DrawMask(rc.dst, bounds, image.NewUniform(col), image.Point{}, mask, image.Point{}, draw.Over)
}

func buildRectOps(attrs map[string]string) []svgPathOp {
	x := parseSVGCoord(attrs["x"])
	y := parseSVGCoord(attrs["y"])
	w := parseSVGCoord(attrs["width"])
	h := parseSVGCoord(attrs["height"])
	if w <= 0 || h <= 0 {
		return nil
	}
	rx := parseSVGCoord(attrs["rx"])
	ry := parseSVGCoord(attrs["ry"])
	if rx > 0 && ry == 0 {
		ry = rx
	} else if ry > 0 && rx == 0 {
		rx = ry
	}
	if rx > w/2 {
		rx = w / 2
	}
	if ry > h/2 {
		ry = h / 2
	}
	if rx <= 0 || ry <= 0 {
		return []svgPathOp{
			{kind: opMoveTo, x: x, y: y},
			{kind: opLineTo, x: x + w, y: y},
			{kind: opLineTo, x: x + w, y: y + h},
			{kind: opLineTo, x: x, y: y + h},
			{kind: opClose},
		}
	}
	kx := rx * svgBezierKappa
	ky := ry * svgBezierKappa
	return []svgPathOp{
		{kind: opMoveTo, x: x + rx, y: y},
		{kind: opLineTo, x: x + w - rx, y: y},
		{kind: opCubeTo, x1: x + w - rx + kx, y1: y, x2: x + w, y2: y + ry - ky, x: x + w, y: y + ry},
		{kind: opLineTo, x: x + w, y: y + h - ry},
		{kind: opCubeTo, x1: x + w, y1: y + h - ry + ky, x2: x + w - rx + kx, y2: y + h, x: x + w - rx, y: y + h},
		{kind: opLineTo, x: x + rx, y: y + h},
		{kind: opCubeTo, x1: x + rx - kx, y1: y + h, x2: x, y2: y + h - ry + ky, x: x, y: y + h - ry},
		{kind: opLineTo, x: x, y: y + ry},
		{kind: opCubeTo, x1: x, y1: y + ry - ky, x2: x + rx - kx, y2: y, x: x + rx, y: y},
		{kind: opClose},
	}
}

func buildEllipseOps(cx, cy, rx, ry float64) []svgPathOp {
	kx := rx * svgBezierKappa
	ky := ry * svgBezierKappa
	return []svgPathOp{
		{kind: opMoveTo, x: cx + rx, y: cy},
		{kind: opCubeTo, x1: cx + rx, y1: cy + ky, x2: cx + kx, y2: cy + ry, x: cx, y: cy + ry},
		{kind: opCubeTo, x1: cx - kx, y1: cy + ry, x2: cx - rx, y2: cy + ky, x: cx - rx, y: cy},
		{kind: opCubeTo, x1: cx - rx, y1: cy - ky, x2: cx - kx, y2: cy - ry, x: cx, y: cy - ry},
		{kind: opCubeTo, x1: cx + kx, y1: cy - ry, x2: cx + rx, y2: cy - ky, x: cx + rx, y: cy},
		{kind: opClose},
	}
}

func buildPolyOps(points string, closePath bool) []svgPathOp {
	nums := parseSVGNumberList(points)
	if len(nums) < 4 {
		return nil
	}
	ops := make([]svgPathOp, 0, len(nums)/2+1)
	ops = append(ops, svgPathOp{kind: opMoveTo, x: nums[0], y: nums[1]})
	for i := 2; i+1 < len(nums); i += 2 {
		ops = append(ops, svgPathOp{kind: opLineTo, x: nums[i], y: nums[i+1]})
	}
	if closePath {
		ops = append(ops, svgPathOp{kind: opClose})
	}
	return ops
}

type svgPathScanner struct {
	s string
	i int
}

func (p *svgPathScanner) skipSep() {
	for p.i < len(p.s) {
		switch p.s[p.i] {
		case ' ', '\t', '\n', '\r', '\f', ',':
			p.i++
		default:
			return
		}
	}
}

func (p *svgPathScanner) hasNumber() bool {
	p.skipSep()
	if p.i >= len(p.s) {
		return false
	}
	ch := p.s[p.i]
	return (ch >= '0' && ch <= '9') || ch == '+' || ch == '-' || ch == '.'
}

func (p *svgPathScanner) readNumber() (float64, bool) {
	p.skipSep()
	start := p.i
	if p.i >= len(p.s) {
		return 0, false
	}
	if p.s[p.i] == '+' || p.s[p.i] == '-' {
		p.i++
	}
	digits := 0
	for p.i < len(p.s) && p.s[p.i] >= '0' && p.s[p.i] <= '9' {
		p.i++
		digits++
	}
	if p.i < len(p.s) && p.s[p.i] == '.' {
		p.i++
		for p.i < len(p.s) && p.s[p.i] >= '0' && p.s[p.i] <= '9' {
			p.i++
			digits++
		}
	}
	if digits == 0 {
		p.i = start
		return 0, false
	}
	if p.i < len(p.s) && (p.s[p.i] == 'e' || p.s[p.i] == 'E') {
		expPos := p.i
		p.i++
		if p.i < len(p.s) && (p.s[p.i] == '+' || p.s[p.i] == '-') {
			p.i++
		}
		expDigits := 0
		for p.i < len(p.s) && p.s[p.i] >= '0' && p.s[p.i] <= '9' {
			p.i++
			expDigits++
		}
		if expDigits == 0 {
			p.i = expPos
		}
	}
	v, err := strconv.ParseFloat(p.s[start:p.i], 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, false
	}
	return v, true
}

func (p *svgPathScanner) readFlag() (bool, bool) {
	p.skipSep()
	if p.i >= len(p.s) {
		return false, false
	}
	switch p.s[p.i] {
	case '0':
		p.i++
		return false, true
	case '1':
		p.i++
		return true, true
	default:
		return false, false
	}
}

func parseSVGNumberList(raw string) []float64 {
	sc := svgPathScanner{s: raw}
	var out []float64
	for sc.hasNumber() {
		v, ok := sc.readNumber()
		if !ok {
			break
		}
		out = append(out, v)
	}
	return out
}

func parseSVGPathData(d string) []svgPathOp {
	sc := svgPathScanner{s: d}
	var (
		ops            []svgPathOp
		cmd            byte
		curX, curY     float64
		startX, startY float64
		lastCtrlX      float64
		lastCtrlY      float64
		lastCmd        byte
	)

	for len(ops) < maxSVGPathSegments {
		sc.skipSep()
		if sc.i >= len(sc.s) {
			break
		}
		ch := sc.s[sc.i]
		if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') {
			cmd = ch
			sc.i++
		} else if cmd == 0 {
			break
		}

		switch cmd {
		case 'M', 'm':
			x, ok1 := sc.readNumber()
			y, ok2 := sc.readNumber()
			if !ok1 || !ok2 {
				return ops
			}
			if cmd == 'm' {
				x += curX
				y += curY
			}
			curX, curY = x, y
			startX, startY = x, y
			ops = append(ops, svgPathOp{kind: opMoveTo, x: x, y: y})
			lastCmd = cmd
			if cmd == 'M' {
				cmd = 'L'
			} else {
				cmd = 'l'
			}

		case 'L', 'l':
			x, ok1 := sc.readNumber()
			y, ok2 := sc.readNumber()
			if !ok1 || !ok2 {
				return ops
			}
			if cmd == 'l' {
				x += curX
				y += curY
			}
			curX, curY = x, y
			ops = append(ops, svgPathOp{kind: opLineTo, x: x, y: y})
			lastCmd = cmd

		case 'H', 'h':
			x, ok := sc.readNumber()
			if !ok {
				return ops
			}
			if cmd == 'h' {
				x += curX
			}
			curX = x
			ops = append(ops, svgPathOp{kind: opLineTo, x: curX, y: curY})
			lastCmd = cmd

		case 'V', 'v':
			y, ok := sc.readNumber()
			if !ok {
				return ops
			}
			if cmd == 'v' {
				y += curY
			}
			curY = y
			ops = append(ops, svgPathOp{kind: opLineTo, x: curX, y: curY})
			lastCmd = cmd

		case 'C', 'c':
			x1, ok1 := sc.readNumber()
			y1, ok2 := sc.readNumber()
			x2, ok3 := sc.readNumber()
			y2, ok4 := sc.readNumber()
			x, ok5 := sc.readNumber()
			y, ok6 := sc.readNumber()
			if !ok1 || !ok2 || !ok3 || !ok4 || !ok5 || !ok6 {
				return ops
			}
			if cmd == 'c' {
				x1 += curX
				y1 += curY
				x2 += curX
				y2 += curY
				x += curX
				y += curY
			}
			ops = append(ops, svgPathOp{kind: opCubeTo, x1: x1, y1: y1, x2: x2, y2: y2, x: x, y: y})
			lastCtrlX, lastCtrlY = x2, y2
			curX, curY = x, y
			lastCmd = cmd

		case 'S', 's':
			x2, ok1 := sc.readNumber()
			y2, ok2 := sc.readNumber()
			x, ok3 := sc.readNumber()
			y, ok4 := sc.readNumber()
			if !ok1 || !ok2 || !ok3 || !ok4 {
				return ops
			}
			if cmd == 's' {
				x2 += curX
				y2 += curY
				x += curX
				y += curY
			}
			x1, y1 := curX, curY
			if lastCmd == 'C' || lastCmd == 'c' || lastCmd == 'S' || lastCmd == 's' {
				x1 = 2*curX - lastCtrlX
				y1 = 2*curY - lastCtrlY
			}
			ops = append(ops, svgPathOp{kind: opCubeTo, x1: x1, y1: y1, x2: x2, y2: y2, x: x, y: y})
			lastCtrlX, lastCtrlY = x2, y2
			curX, curY = x, y
			lastCmd = cmd

		case 'Q', 'q':
			x1, ok1 := sc.readNumber()
			y1, ok2 := sc.readNumber()
			x, ok3 := sc.readNumber()
			y, ok4 := sc.readNumber()
			if !ok1 || !ok2 || !ok3 || !ok4 {
				return ops
			}
			if cmd == 'q' {
				x1 += curX
				y1 += curY
				x += curX
				y += curY
			}
			ops = append(ops, svgPathOp{kind: opQuadTo, x1: x1, y1: y1, x: x, y: y})
			lastCtrlX, lastCtrlY = x1, y1
			curX, curY = x, y
			lastCmd = cmd

		case 'T', 't':
			x, ok1 := sc.readNumber()
			y, ok2 := sc.readNumber()
			if !ok1 || !ok2 {
				return ops
			}
			if cmd == 't' {
				x += curX
				y += curY
			}
			x1, y1 := curX, curY
			if lastCmd == 'Q' || lastCmd == 'q' || lastCmd == 'T' || lastCmd == 't' {
				x1 = 2*curX - lastCtrlX
				y1 = 2*curY - lastCtrlY
			}
			ops = append(ops, svgPathOp{kind: opQuadTo, x1: x1, y1: y1, x: x, y: y})
			lastCtrlX, lastCtrlY = x1, y1
			curX, curY = x, y
			lastCmd = cmd

		case 'A', 'a':
			rx, ok1 := sc.readNumber()
			ry, ok2 := sc.readNumber()
			rot, ok3 := sc.readNumber()
			largeArc, ok4 := sc.readFlag()
			sweep, ok5 := sc.readFlag()
			x, ok6 := sc.readNumber()
			y, ok7 := sc.readNumber()
			if !ok1 || !ok2 || !ok3 || !ok4 || !ok5 || !ok6 || !ok7 {
				return ops
			}
			if cmd == 'a' {
				x += curX
				y += curY
			}
			ops = append(ops, arcToCubics(curX, curY, rx, ry, rot, largeArc, sweep, x, y)...)
			curX, curY = x, y
			lastCmd = cmd

		case 'Z', 'z':
			ops = append(ops, svgPathOp{kind: opClose})
			curX, curY = startX, startY
			lastCmd = cmd
			cmd = 0

		default:
			return ops
		}
	}
	return ops
}

// arcToCubics converts an SVG elliptical arc into one or more cubic Bezier
// segments using W3C SVG 1.1 Implementation Notes F.6.5 / F.6.6.
func arcToCubics(x1, y1, rx, ry, angleDeg float64, largeArc, sweep bool, x2, y2 float64) []svgPathOp {
	if x1 == x2 && y1 == y2 {
		return nil
	}
	rx = math.Abs(rx)
	ry = math.Abs(ry)
	if rx < 1e-6 || ry < 1e-6 {
		return []svgPathOp{{kind: opLineTo, x: x2, y: y2}}
	}

	phi := angleDeg * math.Pi / 180.0
	cosPhi, sinPhi := math.Cos(phi), math.Sin(phi)

	dx2 := (x1 - x2) / 2.0
	dy2 := (y1 - y2) / 2.0
	x1p := cosPhi*dx2 + sinPhi*dy2
	y1p := -sinPhi*dx2 + cosPhi*dy2

	rxSq := rx * rx
	rySq := ry * ry
	x1pSq := x1p * x1p
	y1pSq := y1p * y1p

	lambda := x1pSq/rxSq + y1pSq/rySq
	if lambda > 1 {
		s := math.Sqrt(lambda)
		rx *= s
		ry *= s
		rxSq = rx * rx
		rySq = ry * ry
	}

	num := rxSq*rySq - rxSq*y1pSq - rySq*x1pSq
	den := rxSq*y1pSq + rySq*x1pSq
	if num < 0 {
		num = 0
	}
	factor := 0.0
	if den > 0 {
		factor = math.Sqrt(num / den)
	}
	if largeArc == sweep {
		factor = -factor
	}

	cxp := factor * (rx * y1p / ry)
	cyp := factor * (-ry * x1p / rx)

	cx := cosPhi*cxp - sinPhi*cyp + (x1+x2)/2.0
	cy := sinPhi*cxp + cosPhi*cyp + (y1+y2)/2.0

	vecAngle := func(ux, uy, vx, vy float64) float64 {
		dot := ux*vx + uy*vy
		mag := math.Hypot(ux, uy) * math.Hypot(vx, vy)
		if mag == 0 {
			return 0
		}
		cosVal := dot / mag
		if cosVal < -1 {
			cosVal = -1
		} else if cosVal > 1 {
			cosVal = 1
		}
		ang := math.Acos(cosVal)
		if ux*vy-uy*vx < 0 {
			ang = -ang
		}
		return ang
	}

	ux := (x1p - cxp) / rx
	uy := (y1p - cyp) / ry
	vx := (-x1p - cxp) / rx
	vy := (-y1p - cyp) / ry

	theta1 := vecAngle(1, 0, ux, uy)
	dTheta := vecAngle(ux, uy, vx, vy)
	if !sweep && dTheta > 0 {
		dTheta -= 2 * math.Pi
	} else if sweep && dTheta < 0 {
		dTheta += 2 * math.Pi
	}

	segs := int(math.Ceil(math.Abs(dTheta) / (math.Pi / 2.0)))
	if segs < 1 {
		segs = 1
	}
	delta := dTheta / float64(segs)
	alpha := (4.0 / 3.0) * math.Tan(delta/4.0)

	ops := make([]svgPathOp, 0, segs)
	t1 := theta1
	for i := 0; i < segs; i++ {
		t2 := t1 + delta
		sin1, cos1 := math.Sin(t1), math.Cos(t1)
		sin2, cos2 := math.Sin(t2), math.Cos(t2)

		e1x, e1y := cos1, sin1
		e2x, e2y := cos2, sin2
		c1x, c1y := e1x-alpha*sin1, e1y+alpha*cos1
		c2x, c2y := e2x+alpha*sin2, e2y-alpha*cos2

		mapPt := func(px, py float64) (float64, float64) {
			return cx + cosPhi*rx*px - sinPhi*ry*py, cy + sinPhi*rx*px + cosPhi*ry*py
		}
		p1x, p1y := mapPt(c1x, c1y)
		p2x, p2y := mapPt(c2x, c2y)
		ex, ey := mapPt(e2x, e2y)
		if i == segs-1 {
			ex, ey = x2, y2
		}
		ops = append(ops, svgPathOp{kind: opCubeTo, x1: p1x, y1: p1y, x2: p2x, y2: p2y, x: ex, y: ey})
		t1 = t2
	}
	return ops
}

func tintRGBA(img *image.RGBA, tint color.RGBA) {
	pix := img.Pix
	ta := float64(tint.A) / 255.0
	for i := 0; i < len(pix); i += 4 {
		a := pix[i+3]
		if a == 0 {
			continue
		}
		af := float64(a) / 255.0 * ta
		pix[i+0] = uint8(math.Round(float64(tint.R) * af))
		pix[i+1] = uint8(math.Round(float64(tint.G) * af))
		pix[i+2] = uint8(math.Round(float64(tint.B) * af))
		pix[i+3] = uint8(math.Round(255.0 * af))
	}
}

func parseSVGColor(raw string, current color.RGBA) (color.RGBA, bool) {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" || s == "none" {
		return color.RGBA{}, false
	}
	if s == "transparent" {
		return color.RGBA{}, true
	}
	if s == "currentcolor" {
		return current, true
	}
	if strings.HasPrefix(s, "#") {
		hex := s[1:]
		switch len(hex) {
		case 3:
			r, ok1 := parseHexNibble(hex[0])
			g, ok2 := parseHexNibble(hex[1])
			b, ok3 := parseHexNibble(hex[2])
			if ok1 && ok2 && ok3 {
				return color.RGBA{R: r * 17, G: g * 17, B: b * 17, A: 255}, true
			}
		case 4:
			r, ok1 := parseHexNibble(hex[0])
			g, ok2 := parseHexNibble(hex[1])
			b, ok3 := parseHexNibble(hex[2])
			a, ok4 := parseHexNibble(hex[3])
			if ok1 && ok2 && ok3 && ok4 {
				return color.RGBA{R: r * 17, G: g * 17, B: b * 17, A: a * 17}, true
			}
		case 6:
			v, err := strconv.ParseUint(hex, 16, 32)
			if err == nil {
				return color.RGBA{R: uint8(v >> 16), G: uint8(v >> 8), B: uint8(v), A: 255}, true
			}
		case 8:
			v, err := strconv.ParseUint(hex, 16, 32)
			if err == nil {
				return color.RGBA{R: uint8(v >> 24), G: uint8(v >> 16), B: uint8(v >> 8), A: uint8(v)}, true
			}
		}
		return color.RGBA{}, false
	}
	if (strings.HasPrefix(s, "rgb(") || strings.HasPrefix(s, "rgba(")) && strings.HasSuffix(s, ")") {
		inner := s[strings.IndexByte(s, '(')+1 : len(s)-1]
		inner = strings.ReplaceAll(inner, "/", " ")
		inner = strings.ReplaceAll(inner, ",", " ")
		fields := strings.Fields(inner)
		if len(fields) >= 3 {
			r, ok1 := parseCSSColorChannel(fields[0])
			g, ok2 := parseCSSColorChannel(fields[1])
			b, ok3 := parseCSSColorChannel(fields[2])
			if !ok1 || !ok2 || !ok3 {
				return color.RGBA{}, false
			}
			a := uint8(255)
			if len(fields) >= 4 {
				if af, ok := parseCSSAlpha(fields[3]); ok {
					a = uint8(math.Round(af * 255.0))
				}
			}
			return color.RGBA{R: r, G: g, B: b, A: a}, true
		}
		return color.RGBA{}, false
	}
	if c, ok := svgNamedColors[s]; ok {
		return c, true
	}
	return color.RGBA{}, false
}

func parseHexNibble(ch byte) (uint8, bool) {
	v, ok := unhex(ch)
	return v, ok
}

func parseCSSColorChannel(tok string) (uint8, bool) {
	if strings.HasSuffix(tok, "%") {
		v, err := strconv.ParseFloat(strings.TrimSuffix(tok, "%"), 64)
		if err != nil {
			return 0, false
		}
		return uint8(math.Round(clamp01(v/100.0) * 255.0)), true
	}
	v, err := strconv.ParseFloat(tok, 64)
	if err != nil {
		return 0, false
	}
	if v < 0 {
		v = 0
	} else if v > 255 {
		v = 255
	}
	return uint8(math.Round(v)), true
}

func parseCSSAlpha(tok string) (float64, bool) {
	if strings.HasSuffix(tok, "%") {
		v, err := strconv.ParseFloat(strings.TrimSuffix(tok, "%"), 64)
		if err != nil {
			return 0, false
		}
		return clamp01(v / 100.0), true
	}
	v, err := strconv.ParseFloat(tok, 64)
	if err != nil {
		return 0, false
	}
	return clamp01(v), true
}

var svgNamedColors = map[string]color.RGBA{
	"black":         {0, 0, 0, 255},
	"white":         {255, 255, 255, 255},
	"red":           {255, 0, 0, 255},
	"green":         {0, 128, 0, 255},
	"lime":          {0, 255, 0, 255},
	"blue":          {0, 0, 255, 255},
	"yellow":        {255, 255, 0, 255},
	"cyan":          {0, 255, 255, 255},
	"aqua":          {0, 255, 255, 255},
	"magenta":       {255, 0, 255, 255},
	"fuchsia":       {255, 0, 255, 255},
	"gray":          {128, 128, 128, 255},
	"grey":          {128, 128, 128, 255},
	"silver":        {192, 192, 192, 255},
	"darkgray":      {169, 169, 169, 255},
	"darkgrey":      {169, 169, 169, 255},
	"lightgray":     {211, 211, 211, 255},
	"lightgrey":     {211, 211, 211, 255},
	"maroon":        {128, 0, 0, 255},
	"olive":         {128, 128, 0, 255},
	"purple":        {128, 0, 128, 255},
	"teal":          {0, 128, 128, 255},
	"navy":          {0, 0, 128, 255},
	"orange":        {255, 165, 0, 255},
	"pink":          {255, 192, 203, 255},
	"brown":         {165, 42, 42, 255},
	"gold":          {255, 215, 0, 255},
	"indigo":        {75, 0, 130, 255},
	"violet":        {238, 130, 238, 255},
	"coral":         {255, 127, 80, 255},
	"crimson":       {220, 20, 60, 255},
	"steelblue":     {70, 130, 180, 255},
	"dodgerblue":    {30, 144, 255, 255},
	"royalblue":     {65, 105, 225, 255},
	"forestgreen":   {34, 139, 34, 255},
	"rebeccapurple": {102, 51, 153, 255},
}
