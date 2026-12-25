package resource

import (
	"encoding/base64"
	"image/color"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/chinmay-sawant/own-browser/internal/navigation"
)

// MaxImportDepth bounds nested CSS @import chains.
const MaxImportDepth = 8

// CSSImport represents a parsed @import directive and its byte span in source.
type CSSImport struct {
	Raw   string
	URL   *url.URL
	Media string
	Start int
	End   int
}

// CSSURL represents a parsed url(...) reference and its byte span in source.
type CSSURL struct {
	Raw   string
	URL   *url.URL
	Start int
	End   int
}

// CSSInfo holds @import rules and url() references extracted from a stylesheet.
type CSSInfo struct {
	Imports  []CSSImport
	URLs     []CSSURL
	DataURLs []CSSURL
}

// ParseCSS scans a stylesheet for @import directives and url(...) references,
// ignoring comments and string literals, and resolves URLs relative to base.
func ParseCSS(source string, base *url.URL) CSSInfo {
	var info CSSInfo
	n := len(source)
	braceDepth := 0

	for i := 0; i < n; {
		// Skip CSS comments.
		if i+1 < n && source[i] == '/' && source[i+1] == '*' {
			i = skipCSSComment(source, i)
			continue
		}
		// Skip quoted strings.
		if source[i] == '"' || source[i] == '\'' {
			_, i = scanCSSString(source, i)
			continue
		}
		switch source[i] {
		case '{':
			braceDepth++
			i++
			continue
		case '}':
			if braceDepth > 0 {
				braceDepth--
			}
			i++
			continue
		}

		// Top-level @import rule.
		if braceDepth == 0 && source[i] == '@' && matchKeyword(source, i+1, "import") {
			if imp, next, ok := parseImportRule(source, i, base); ok {
				info.Imports = append(info.Imports, imp)
				i = next
				continue
			}
		}

		// url(...) function call (not preceded by an identifier character).
		if (source[i] == 'u' || source[i] == 'U') &&
			(i == 0 || !isCSSIdentChar(source[i-1])) &&
			matchURLPrefix(source, i) {
			if raw, end, ok := scanURLFunction(source, i); ok {
				trimmed := strings.TrimSpace(raw)
				if trimmed != "" {
					if isDataCSSURL(trimmed) {
						info.DataURLs = append(info.DataURLs, CSSURL{
							Raw:   trimmed,
							Start: i,
							End:   end,
						})
					} else if !isIgnoredCSSURL(trimmed) {
						var resolved *url.URL
						if base != nil {
							if u, err := navigation.Resolve(base, trimmed); err == nil {
								resolved = u
							}
						}
						info.URLs = append(info.URLs, CSSURL{
							Raw:   trimmed,
							URL:   resolved,
							Start: i,
							End:   end,
						})
					}
				}
				i = end
				continue
			}
		}

		i++
	}
	return info
}

// RewriteCSS strips @import directives, sanitizes or neutralizes unsafe data:
// URIs, and rewrites non-data, non-fragment url(...) references using
// replaceURL. Any external reference that replaceURL declines (or that cannot
// be resolved) is neutralized to url("").
func RewriteCSS(source string, base *url.URL, replaceURL func(resolved *url.URL) (string, bool)) string {
	info := ParseCSS(source, base)
	if len(info.Imports) == 0 && len(info.URLs) == 0 && len(info.DataURLs) == 0 {
		return source
	}

	type edit struct {
		start int
		end   int
		text  string
	}
	edits := make([]edit, 0, len(info.Imports)+len(info.URLs)+len(info.DataURLs))
	for _, imp := range info.Imports {
		edits = append(edits, edit{start: imp.Start, end: imp.End, text: ""})
	}
	for _, ref := range info.URLs {
		replacement := `url("")`
		if inMaskProperty(source, ref.Start) {
			replacement = "none"
			// A fetched external SVG mask is handled like an inline one below.
			if replaceURL != nil && ref.URL != nil {
				if next, ok := replaceURL(ref.URL); ok && strings.HasPrefix(next, "data:image/svg+xml") {
					ref.Raw = next
					info.DataURLs = append(info.DataURLs, ref)
					continue
				}
			}
		}
		if replaceURL != nil && ref.URL != nil {
			if next, ok := replaceURL(ref.URL); ok {
				replacement = `url("` + escapeCSSString(next) + `")`
			}
		}
		edits = append(edits, edit{start: ref.Start, end: ref.End, text: replacement})
	}
	type maskDeclRef struct {
		ref       CSSURL
		declStart int
		declEnd   int
		hasSemi   bool
		svgBytes  []byte
	}
	type blockKey struct {
		start int
		end   int
	}
	maskBlocks := make(map[blockKey][]maskDeclRef)
	var maskBlockOrder []blockKey

	for _, ref := range info.DataURLs {
		if inMaskProperty(source, ref.Start) {
			if mimeType, svgBytes, err := DecodeDataURI(ref.Raw, DefaultMaxDataURIBytes); err == nil && mimeType == "image/svg+xml" {
				if dStart, dEnd, hasSemi, ok := findCSSDeclarationSpan(source, ref.Start, ref.End); ok {
					bStart, bEnd, bOK := findCSSBlockSpan(source, ref.Start)
					if bOK {
						bk := blockKey{start: bStart, end: bEnd}
						if _, exists := maskBlocks[bk]; !exists {
							maskBlockOrder = append(maskBlockOrder, bk)
						}
						maskBlocks[bk] = append(maskBlocks[bk], maskDeclRef{
							ref:       ref,
							declStart: dStart,
							declEnd:   dEnd,
							hasSemi:   hasSemi,
							svgBytes:  svgBytes,
						})
						continue
					}
				}
			}
		}
		// A raster mask cannot be applied, so hide the box it would have cut
		// out instead of painting it as a solid block.
		if inMaskProperty(source, ref.Start) && strings.HasPrefix(strings.ToLower(ref.Raw), "data:image/png") {
			edits = append(edits, edit{start: ref.Start, end: ref.End, text: "none; background-color: transparent !important"})
			continue
		}
		if replacement, changed := rewriteDataCSSURL(source, ref); changed {
			edits = append(edits, edit{start: ref.Start, end: ref.End, text: replacement})
		}
	}

	for _, bk := range maskBlockOrder {
		refs := maskBlocks[bk]
		blockBody := source[bk.start+1 : bk.end]
		tint, bgSpans := extractMaskBlockColorAndBGs(blockBody, bk.start+1)
		// Icon sets name their link-colored variant in the selector.

		// Rasterize the first valid SVG in this block once for all paired mask declarations.
		var pngB64 string
		for _, mr := range refs {
			pngBytes, _, _, err := RasterizeSVG(mr.svgBytes, SVGRasterOptions{
				MaxWidth:      128,
				MaxHeight:     128,
				MaxPixels:     128 * 128,
				MinDimension:  32,
				OverrideColor: &tint,
			})
			if err == nil {
				pngB64 = base64.StdEncoding.EncodeToString(pngBytes)
				break
			}
		}
		if pngB64 == "" {
			for _, mr := range refs {
				edits = append(edits, edit{start: mr.ref.Start, end: mr.ref.End, text: "none"})
			}
			continue
		}

		for i, mr := range refs {
			if i == 0 {
				repl := `background-image: url("data:image/png;base64,` + pngB64 + `"); background-repeat: no-repeat; background-size: contain; background-position: center; background-color: transparent !important; mask-image: none`
				if mr.hasSemi {
					repl += ";"
				}
				edits = append(edits, edit{start: mr.declStart, end: mr.declEnd, text: repl})
			} else {
				edits = append(edits, edit{start: mr.declStart, end: mr.declEnd, text: ""})
			}
		}
		for _, bg := range bgSpans {
			edits = append(edits, edit{start: bg[0], end: bg[1], text: "transparent"})
		}
	}
	if len(edits) == 0 {
		return source
	}

	// Edits from ParseCSS are non-overlapping; sort by start offset.
	for i := 1; i < len(edits); i++ {
		cur := edits[i]
		j := i - 1
		for j >= 0 && edits[j].start > cur.start {
			edits[j+1] = edits[j]
			j--
		}
		edits[j+1] = cur
	}

	var b strings.Builder
	b.Grow(len(source))
	pos := 0
	for _, e := range edits {
		if e.start < pos {
			continue
		}
		b.WriteString(source[pos:e.start])
		b.WriteString(e.text)
		pos = e.end
	}
	b.WriteString(source[pos:])
	return b.String()
}

func skipCSSComment(s string, i int) int {
	end := strings.Index(s[i+2:], "*/")
	if end < 0 {
		return len(s)
	}
	return i + 2 + end + 2
}

func scanCSSString(s string, i int) (string, int) {
	quote := s[i]
	var b strings.Builder
	i++
	for i < len(s) {
		ch := s[i]
		if ch == '\\' {
			if i+1 >= len(s) {
				i++
				break
			}
			next := s[i+1]
			if next == '\n' {
				i += 2
				continue
			}
			if next == '\r' {
				if i+2 < len(s) && s[i+2] == '\n' {
					i += 3
				} else {
					i += 2
				}
				continue
			}
			b.WriteByte(next)
			i += 2
			continue
		}
		if ch == quote {
			return b.String(), i + 1
		}
		b.WriteByte(ch)
		i++
	}
	return b.String(), i
}

func skipCSSSpaceAndComments(s string, i int) int {
	for i < len(s) {
		if isCSSSpace(s[i]) {
			i++
			continue
		}
		if i+1 < len(s) && s[i] == '/' && s[i+1] == '*' {
			i = skipCSSComment(s, i)
			continue
		}
		break
	}
	return i
}

func parseImportRule(s string, start int, base *url.URL) (CSSImport, int, bool) {
	i := start + 1 + len("import")
	if i < len(s) && isCSSIdentChar(s[i]) {
		return CSSImport{}, 0, false
	}
	i = skipCSSSpaceAndComments(s, i)
	if i >= len(s) {
		return CSSImport{}, 0, false
	}

	var raw string
	switch {
	case s[i] == '"' || s[i] == '\'':
		raw, i = scanCSSString(s, i)
	case matchURLPrefix(s, i):
		var ok bool
		raw, i, ok = scanURLFunction(s, i)
		if !ok {
			return CSSImport{}, 0, false
		}
	default:
		return CSSImport{}, 0, false
	}

	// Advance to the terminating ';' (or '{' / EOF) while respecting comments and strings,
	// capturing any optional media query list between the URL and the terminator.
	var mediaBuf strings.Builder
	for i < len(s) {
		if i+1 < len(s) && s[i] == '/' && s[i+1] == '*' {
			i = skipCSSComment(s, i)
			mediaBuf.WriteByte(' ')
			continue
		}
		if s[i] == '"' || s[i] == '\'' {
			startStr := i
			_, i = scanCSSString(s, i)
			mediaBuf.WriteString(s[startStr:i])
			continue
		}
		if s[i] == ';' {
			i++
			break
		}
		if s[i] == '{' {
			break
		}
		mediaBuf.WriteByte(s[i])
		i++
	}

	trimmed := strings.TrimSpace(raw)
	var resolved *url.URL
	if base != nil && trimmed != "" && !isIgnoredCSSURL(trimmed) {
		if u, err := navigation.Resolve(base, trimmed); err == nil {
			resolved = u
		}
	}
	return CSSImport{
		Raw:   trimmed,
		URL:   resolved,
		Media: strings.TrimSpace(mediaBuf.String()),
		Start: start,
		End:   i,
	}, i, true
}

func matchKeyword(s string, i int, kw string) bool {
	if i+len(kw) > len(s) {
		return false
	}
	if !strings.EqualFold(s[i:i+len(kw)], kw) {
		return false
	}
	if i+len(kw) < len(s) && isCSSIdentChar(s[i+len(kw)]) {
		return false
	}
	return true
}

func matchURLPrefix(s string, i int) bool {
	return i+4 <= len(s) && strings.EqualFold(s[i:i+4], "url(")
}

func scanURLFunction(s string, start int) (string, int, bool) {
	i := skipCSSSpaceAndComments(s, start+4)
	if i >= len(s) {
		return "", 0, false
	}

	var raw string
	if s[i] == '"' || s[i] == '\'' {
		raw, i = scanCSSString(s, i)
		i = skipCSSSpaceAndComments(s, i)
		if i >= len(s) || s[i] != ')' {
			return "", 0, false
		}
		return raw, i + 1, true
	}

	var b strings.Builder
	for i < len(s) {
		ch := s[i]
		if ch == ')' {
			return b.String(), i + 1, true
		}
		if isCSSSpace(ch) {
			i = skipCSSSpaceAndComments(s, i)
			if i < len(s) && s[i] == ')' {
				return b.String(), i + 1, true
			}
			return "", 0, false
		}
		if ch == '\\' && i+1 < len(s) {
			b.WriteByte(s[i+1])
			i += 2
			continue
		}
		if ch == '"' || ch == '\'' || ch == '(' {
			return "", 0, false
		}
		b.WriteByte(ch)
		i++
	}
	return "", 0, false
}

func isIgnoredCSSURL(raw string) bool {
	if strings.HasPrefix(raw, "#") {
		return true
	}
	return isDataCSSURL(raw)
}

func isDataCSSURL(raw string) bool {
	return len(raw) >= 5 && strings.EqualFold(raw[:5], "data:")
}

func rewriteDataCSSURL(source string, ref CSSURL) (string, bool) {
	neutral := `url("")`
	if inMaskProperty(source, ref.Start) {
		neutral = "none"
	}

	s := strings.TrimSpace(ref.Raw)
	if len(s) < 5 || !strings.EqualFold(s[:5], "data:") {
		return neutral, true
	}
	rest := s[5:]
	comma := strings.IndexByte(rest, ',')
	if comma < 0 {
		return neutral, true
	}
	mediaType, _, _, err := parseDataURIMeta(rest[:comma])
	if err != nil {
		return neutral, true
	}

	// Preserve inline font data URIs untouched (e.g. @font-face src).
	if strings.HasPrefix(mediaType, "font/") ||
		mediaType == "application/font-woff" ||
		mediaType == "application/font-woff2" ||
		mediaType == "application/octet-stream" {
		return "", false
	}

	// Disallow non-image data URIs (such as text/html or application/javascript).
	if _, ok := allowedDataURIMIMEs[mediaType]; !ok {
		return neutral, true
	}

	// Sanitize inline SVG data URIs and re-encode safely as base64.
	if mediaType == "image/svg+xml" {
		_, sanitized, err := DecodeDataURI(s, DefaultMaxDataURIBytes)
		if err != nil {
			return neutral, true
		}
		encoded := "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString(sanitized)
		return `url("` + encoded + `")`, true
	}

	// Validate raster image data URIs fit within limits and are well-formed.
	if _, _, err := DecodeDataURI(s, DefaultMaxDataURIBytes); err != nil {
		return neutral, true
	}
	return "", false
}

// FilterMediaCSS evaluates @media rules and @import media conditions against
// viewportWidth and colorScheme ("light" or "dark"). Non-matching @media blocks
// (such as print-only rules or non-matching color schemes/widths) are dropped,
// while matching @media blocks are unwrapped so their inner rules apply directly.
func FilterMediaCSS(css string, viewportWidth int, colorScheme string) string {
	var out strings.Builder
	out.Grow(len(css))

	n := len(css)
	i := 0
	for i < n {
		// Preserve comments verbatim.
		if i+1 < n && css[i] == '/' && css[i+1] == '*' {
			end := skipCSSComment(css, i)
			out.WriteString(css[i:end])
			i = end
			continue
		}
		// Preserve quoted strings verbatim.
		if css[i] == '"' || css[i] == '\'' {
			_, end := scanCSSString(css, i)
			out.WriteString(css[i:end])
			i = end
			continue
		}

		// Handle @import with a media query list.
		if css[i] == '@' && matchKeyword(css, i+1, "import") {
			if imp, next, ok := parseImportRule(css, i, nil); ok {
				if imp.Media == "" || EvalMediaQuery(imp.Media, viewportWidth, colorScheme) {
					out.WriteString(css[i:next])
				}
				i = next
				continue
			}
		}

		// Handle @media blocks.
		if css[i] == '@' && matchKeyword(css, i+1, "media") {
			preludeStart := i + 1 + len("media")
			bodyStart, ok := findMediaBlockStart(css, preludeStart)
			if ok {
				bodyEnd := findMatchingBrace(css, bodyStart)
				prelude := css[preludeStart:bodyStart]
				body := css[bodyStart+1 : bodyEnd]
				if EvalMediaQuery(prelude, viewportWidth, colorScheme) {
					out.WriteString(FilterMediaCSS(body, viewportWidth, colorScheme))
				}
				if bodyEnd < n && css[bodyEnd] == '}' {
					i = bodyEnd + 1
				} else {
					i = bodyEnd
				}
				continue
			}
		}

		out.WriteByte(css[i])
		i++
	}
	return out.String()
}

func findMediaBlockStart(s string, i int) (int, bool) {
	n := len(s)
	for i < n {
		if i+1 < n && s[i] == '/' && s[i+1] == '*' {
			i = skipCSSComment(s, i)
			continue
		}
		if s[i] == '"' || s[i] == '\'' {
			_, i = scanCSSString(s, i)
			continue
		}
		if s[i] == '{' {
			return i, true
		}
		if s[i] == ';' || s[i] == '}' {
			return i, false
		}
		i++
	}
	return n, false
}

func findMatchingBrace(s string, openPos int) int {
	n := len(s)
	depth := 1
	i := openPos + 1
	for i < n {
		if i+1 < n && s[i] == '/' && s[i+1] == '*' {
			i = skipCSSComment(s, i)
			continue
		}
		if s[i] == '"' || s[i] == '\'' {
			_, i = scanCSSString(s, i)
			continue
		}
		if s[i] == '{' {
			depth++
		} else if s[i] == '}' {
			depth--
			if depth == 0 {
				return i
			}
		}
		i++
	}
	return n
}

// EvalMediaQuery evaluates a CSS media query list (comma-separated OR list)
// against viewportWidth (in CSS px) and colorScheme ("light" or "dark").
func EvalMediaQuery(query string, viewportWidth int, colorScheme string) bool {
	if viewportWidth <= 0 {
		viewportWidth = DefaultViewportWidth
	}
	scheme := strings.ToLower(strings.TrimSpace(colorScheme))
	if scheme == "" {
		scheme = "light"
	}

	cleaned := stripCSSComments(query)
	cleaned = strings.TrimSpace(cleaned)
	if cleaned == "" {
		return true
	}

	parts := splitTopLevelCommas(cleaned)
	for _, part := range parts {
		if evalSingleMediaQuery(strings.TrimSpace(part), viewportWidth, scheme) {
			return true
		}
	}
	return false
}

func stripCSSComments(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		if i+1 < len(s) && s[i] == '/' && s[i+1] == '*' {
			i = skipCSSComment(s, i)
			b.WriteByte(' ')
			continue
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}

func splitTopLevelCommas(s string) []string {
	var parts []string
	depth := 0
	start := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '(':
			depth++
		case ')':
			if depth > 0 {
				depth--
			}
		case ',':
			if depth == 0 {
				parts = append(parts, s[start:i])
				start = i + 1
			}
		}
	}
	parts = append(parts, s[start:])
	return parts
}

func evalSingleMediaQuery(q string, viewportWidth int, scheme string) bool {
	if q == "" {
		return false
	}

	tokens := tokenizeMediaQuery(q)
	if len(tokens) == 0 {
		return false
	}

	negate := false
	idx := 0
	if strings.EqualFold(tokens[idx], "not") {
		negate = true
		idx++
	} else if strings.EqualFold(tokens[idx], "only") {
		idx++
	}
	if idx >= len(tokens) {
		return false
	}

	result := true
	expectTerm := true
	for idx < len(tokens) {
		tok := tokens[idx]
		idx++

		if !expectTerm {
			if strings.EqualFold(tok, "and") {
				expectTerm = true
				continue
			}
			// Malformed media query without 'and' combinator.
			result = false
			break
		}

		expectTerm = false
		if strings.HasPrefix(tok, "(") && strings.HasSuffix(tok, ")") {
			if !evalMediaFeature(strings.TrimSpace(tok[1:len(tok)-1]), viewportWidth, scheme) {
				result = false
			}
		} else {
			if !evalMediaType(strings.ToLower(tok)) {
				result = false
			}
		}
	}

	if expectTerm {
		// Trailing 'and' with no following term.
		result = false
	}
	if negate {
		return !result
	}
	return result
}

func tokenizeMediaQuery(s string) []string {
	var tokens []string
	n := len(s)
	i := 0
	for i < n {
		for i < n && isCSSSpace(s[i]) {
			i++
		}
		if i >= n {
			break
		}
		if s[i] == '(' {
			start := i
			depth := 1
			i++
			for i < n && depth > 0 {
				if s[i] == '(' {
					depth++
				} else if s[i] == ')' {
					depth--
				}
				i++
			}
			tokens = append(tokens, s[start:i])
			continue
		}
		start := i
		for i < n && !isCSSSpace(s[i]) && s[i] != '(' {
			i++
		}
		tokens = append(tokens, s[start:i])
	}
	return tokens
}

func evalMediaType(mt string) bool {
	switch mt {
	case "all", "screen":
		return true
	case "print", "speech", "aural", "braille", "embossed", "handheld", "projection", "tty", "tv":
		return false
	default:
		return false
	}
}

func evalMediaFeature(expr string, viewportWidth int, scheme string) bool {
	if expr == "" {
		return false
	}

	// Standard colon form: (feature: value)
	if colon := strings.IndexByte(expr, ':'); colon >= 0 {
		name := strings.ToLower(strings.TrimSpace(expr[:colon]))
		val := strings.ToLower(strings.TrimSpace(expr[colon+1:]))
		switch name {
		case "min-width":
			px, ok := parseCSSLengthPx(val, viewportWidth)
			return ok && float64(viewportWidth) >= px
		case "max-width":
			px, ok := parseCSSLengthPx(val, viewportWidth)
			return ok && float64(viewportWidth) <= px
		case "width":
			px, ok := parseCSSLengthPx(val, viewportWidth)
			return ok && float64(viewportWidth) == px
		case "prefers-color-scheme":
			return val == scheme
		case "orientation":
			return val == "landscape"
		case "hover":
			return val == "hover"
		case "pointer":
			return val == "fine"
		case "prefers-reduced-motion":
			return val == "no-preference"
		default:
			return false
		}
	}

	// Media Queries Level 4 range form: e.g. (width >= 768px), (600px <= width <= 1200px)
	if strings.ContainsAny(expr, "<>=") {
		return evalWidthRangeFeature(expr, viewportWidth)
	}

	// Bare boolean features, e.g. (color), (grid)
	switch strings.ToLower(expr) {
	case "color", "hover":
		return true
	default:
		return false
	}
}

func evalWidthRangeFeature(expr string, viewportWidth int) bool {
	// Tokenize around <=, >=, <, >, =
	var parts []string
	var ops []string
	i := 0
	start := 0
	for i < len(expr) {
		if i+1 < len(expr) && (expr[i:i+2] == "<=" || expr[i:i+2] == ">=") {
			parts = append(parts, strings.TrimSpace(expr[start:i]))
			ops = append(ops, expr[i:i+2])
			i += 2
			start = i
			continue
		}
		if expr[i] == '<' || expr[i] == '>' || expr[i] == '=' {
			parts = append(parts, strings.TrimSpace(expr[start:i]))
			ops = append(ops, expr[i:i+1])
			i++
			start = i
			continue
		}
		i++
	}
	parts = append(parts, strings.TrimSpace(expr[start:]))

	vw := float64(viewportWidth)
	evalVal := func(tok string) (float64, bool) {
		if strings.EqualFold(tok, "width") {
			return vw, true
		}
		return parseCSSLengthPx(strings.ToLower(tok), viewportWidth)
	}

	if len(ops) == 1 && len(parts) == 2 {
		if !strings.EqualFold(parts[0], "width") && !strings.EqualFold(parts[1], "width") {
			return false
		}
		lhs, ok1 := evalVal(parts[0])
		rhs, ok2 := evalVal(parts[1])
		return ok1 && ok2 && compareRangeOp(lhs, ops[0], rhs)
	}
	if len(ops) == 2 && len(parts) == 3 && strings.EqualFold(parts[1], "width") {
		lhs, ok1 := evalVal(parts[0])
		rhs, ok2 := evalVal(parts[2])
		return ok1 && ok2 && compareRangeOp(lhs, ops[0], vw) && compareRangeOp(vw, ops[1], rhs)
	}
	return false
}

func compareRangeOp(a float64, op string, b float64) bool {
	switch op {
	case "<":
		return a < b
	case "<=":
		return a <= b
	case ">":
		return a > b
	case ">=":
		return a >= b
	case "=":
		return a == b
	default:
		return false
	}
}

func parseCSSLengthPx(val string, viewportWidth int) (float64, bool) {
	val = strings.TrimSpace(val)
	if val == "" {
		return 0, false
	}
	if val == "0" {
		return 0, true
	}
	switch {
	case strings.HasSuffix(val, "px"):
		n, err := strconv.ParseFloat(strings.TrimSpace(val[:len(val)-2]), 64)
		return n, err == nil
	case strings.HasSuffix(val, "rem"):
		n, err := strconv.ParseFloat(strings.TrimSpace(val[:len(val)-3]), 64)
		return n * 16.0, err == nil
	case strings.HasSuffix(val, "em"):
		n, err := strconv.ParseFloat(strings.TrimSpace(val[:len(val)-2]), 64)
		return n * 16.0, err == nil
	case strings.HasSuffix(val, "vw"):
		n, err := strconv.ParseFloat(strings.TrimSpace(val[:len(val)-2]), 64)
		return n * float64(viewportWidth) / 100.0, err == nil
	default:
		return 0, false
	}
}

func inMaskProperty(source string, offset int) bool {
	if offset <= 0 || offset > len(source) {
		return false
	}
	// Walk back to the ':' starting this declaration value, stopping at ';' or '{'.
	colon := -1
	for i := offset - 1; i >= 0; i-- {
		switch source[i] {
		case ';', '{', '}':
			return false
		case ':':
			colon = i
			goto foundColon
		}
	}
foundColon:
	if colon <= 0 {
		return false
	}
	start := colon
	for start > 0 && source[start-1] != ';' && source[start-1] != '{' && source[start-1] != '}' {
		start--
	}
	prop := strings.ToLower(strings.TrimSpace(source[start:colon]))
	return prop == "mask" || prop == "mask-image" || prop == "-webkit-mask" || prop == "-webkit-mask-image"
}

// findCSSDeclarationSpan returns the [start, end) byte span of the CSS
// declaration containing [urlStart, urlEnd), along with whether the declaration
// ended with a semicolon.
func findCSSDeclarationSpan(source string, urlStart, urlEnd int) (start, end int, hasSemi, ok bool) {
	if urlStart < 0 || urlEnd > len(source) || urlStart >= urlEnd {
		return 0, 0, false, false
	}
	start = urlStart
	for start > 0 && source[start-1] != ';' && source[start-1] != '{' && source[start-1] != '}' {
		start--
	}
	for start < urlStart && isCSSSpace(source[start]) {
		start++
	}
	i := urlEnd
	depth := 0
	for i < len(source) {
		if i+1 < len(source) && source[i] == '/' && source[i+1] == '*' {
			i = skipCSSComment(source, i)
			continue
		}
		if source[i] == '"' || source[i] == '\'' {
			_, i = scanCSSString(source, i)
			continue
		}
		switch source[i] {
		case '(':
			depth++
		case ')':
			if depth > 0 {
				depth--
			}
		case ';':
			if depth == 0 {
				return start, i + 1, true, true
			}
		case '}':
			if depth == 0 {
				return start, i, false, true
			}
		}
		i++
	}
	return start, len(source), false, true
}

// findCSSBlockSpan returns the indices of the enclosing '{' and matching '}'
// around offset.
func findCSSBlockSpan(source string, offset int) (openIdx, closeIdx int, ok bool) {
	if offset <= 0 || offset >= len(source) {
		return 0, 0, false
	}
	depth := 0
	openIdx = -1
	for i := offset - 1; i >= 0; i-- {
		switch source[i] {
		case '}':
			depth++
		case '{':
			if depth == 0 {
				openIdx = i
				goto foundOpen
			}
			depth--
		}
	}
foundOpen:
	if openIdx < 0 {
		return 0, 0, false
	}
	closeIdx = findMatchingBrace(source, openIdx)
	if closeIdx >= len(source) || source[closeIdx] != '}' {
		return 0, 0, false
	}
	return openIdx, closeIdx, true
}

var (
	defaultMaskIconColor = color.RGBA{R: 0x20, G: 0x21, B: 0x22, A: 0xff}
)

// cssSelector returns the prelude of the rule whose block opens at openIdx.
func cssSelector(source string, openIdx int) string {
	start := openIdx
	for start > 0 && source[start-1] != '{' && source[start-1] != '}' && source[start-1] != ';' {
		start--
	}
	return source[start:openIdx]
}

var cssClassPattern = regexp.MustCompile(`\.(-?[_a-zA-Z][-_a-zA-Z0-9]*)`)

// isIconReference reports a mask image, or an SVG painted as a background such
// as the arrow after an external link.
func isIconReference(css string, ref CSSURL) bool {
	if inMaskProperty(css, ref.Start) {
		return true
	}
	property := cssSelector(css, ref.Start)
	property = strings.ToLower(strings.TrimSpace(property[:max(strings.IndexByte(property, ':'), 0)]))
	return strings.HasPrefix(property, "background") &&
		strings.HasSuffix(strings.ToLower(ref.URL.Path), ".svg")
}

// MaskIconURLs returns the external mask and SVG background images of rules that can match a
// document using classes. Icon stylesheets declare hundreds of unused icons,
// so fetching every one would be wasteful.
func MaskIconURLs(css string, base *url.URL, classes map[string]bool) []*url.URL {
	var out []*url.URL
	for _, ref := range ParseCSS(css, base).URLs {
		if ref.URL == nil || !isIconReference(css, ref) {
			continue
		}
		openIdx, _, ok := findCSSBlockSpan(css, ref.Start)
		if !ok {
			continue
		}
	selectors:
		for _, selector := range splitTopLevelCommas(cssSelector(css, openIdx)) {
			for _, m := range cssClassPattern.FindAllStringSubmatch(selector, -1) {
				if !classes[m[1]] {
					continue selectors
				}
			}
			out = append(out, ref.URL)
			break
		}
	}
	return out
}

// extractMaskBlockColorAndBGs scans declarations inside a CSS block body to
// pick an explicit icon tint color (from background-color or color) and collect
// the value byte spans of any background-color declarations so they can be
// cleared to transparent.
func extractMaskBlockColorAndBGs(blockBody string, baseOffset int) (color.RGBA, [][2]int) {
	tint := defaultMaskIconColor
	hasBGColor := false
	hasTextColor := false
	var bgSpans [][2]int

	n := len(blockBody)
	start := 0
	depth := 0
	flush := func(declStart, declEnd int) {
		decl := blockBody[declStart:declEnd]
		colon := strings.IndexByte(decl, ':')
		if colon < 0 {
			return
		}
		prop := strings.ToLower(strings.TrimSpace(decl[:colon]))
		valStartRel := colon + 1
		for valStartRel < len(decl) && isCSSSpace(decl[valStartRel]) {
			valStartRel++
		}
		valEndRel := len(decl)
		for valEndRel > valStartRel && isCSSSpace(decl[valEndRel-1]) {
			valEndRel--
		}
		if valStartRel >= valEndRel {
			return
		}
		rawVal := decl[valStartRel:valEndRel]
		cleanVal := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(rawVal), "!important"))

		switch prop {
		case "background-color":
			bgSpans = append(bgSpans, [2]int{baseOffset + declStart + valStartRel, baseOffset + declStart + valEndRel})
			if c, ok := parseConcreteCSSColor(cleanVal); ok {
				tint = c
				hasBGColor = true
			}
		case "color":
			if !hasBGColor {
				if c, ok := parseConcreteCSSColor(cleanVal); ok {
					tint = c
					hasTextColor = true
				}
			}
		}
		_ = hasTextColor
	}

	for i := 0; i < n; {
		if i+1 < n && blockBody[i] == '/' && blockBody[i+1] == '*' {
			i = skipCSSComment(blockBody, i)
			continue
		}
		if blockBody[i] == '"' || blockBody[i] == '\'' {
			_, i = scanCSSString(blockBody, i)
			continue
		}
		switch blockBody[i] {
		case '(', '{':
			depth++
		case ')', '}':
			if depth > 0 {
				depth--
			}
		case ';':
			if depth == 0 {
				flush(start, i)
				start = i + 1
			}
		}
		i++
	}
	if start < n {
		flush(start, n)
	}
	return tint, bgSpans
}

func parseConcreteCSSColor(raw string) (color.RGBA, bool) {
	lower := strings.ToLower(strings.TrimSpace(raw))
	if lower == "" || lower == "currentcolor" || lower == "transparent" || lower == "inherit" || lower == "initial" || lower == "unset" || strings.HasPrefix(lower, "var(") {
		return color.RGBA{}, false
	}
	c, ok := parseSVGColor(lower, defaultMaskIconColor)
	if !ok || c.A == 0 {
		return color.RGBA{}, false
	}
	return c, true
}

func isCSSSpace(ch byte) bool {
	return ch == ' ' || ch == '\t' || ch == '\n' || ch == '\r' || ch == '\f'
}

func isCSSIdentChar(ch byte) bool {
	return (ch >= 'a' && ch <= 'z') ||
		(ch >= 'A' && ch <= 'Z') ||
		(ch >= '0' && ch <= '9') ||
		ch == '-' || ch == '_' || ch >= 0x80
}

func escapeCSSString(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\', '"':
			b.WriteByte('\\')
			b.WriteByte(s[i])
		case '\n':
			b.WriteString(`\a `)
		case '\r':
			b.WriteString(`\d `)
		default:
			b.WriteByte(s[i])
		}
	}
	return b.String()
}
