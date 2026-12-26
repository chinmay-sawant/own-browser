package render

import (
	"io"
	"strings"

	"golang.org/x/net/html"
)

// normalizeHTML prepares literal HTML for OwnFrame/Blinkless:
//   - Maps legacy HTML presentational bgcolor attributes (on body, table,
//     thead, tbody, tfoot, tr, td, th) to zero-specificity CSS rules so
//     author stylesheets still take precedence.
//   - Neutralizes :visited pseudo-class selectors in <style> blocks to
//     :not(*) because Blinkless matches :visited on every <a href>, which
//     otherwise causes a:visited rules to clobber a:link colors on unvisited
//     links.
func normalizeHTML(source string) string {
	if source == "" {
		return source
	}
	hasBgcolor := containsASCIIFold(source, "bgcolor")
	hasVisited := containsASCIIFold(source, ":visited")
	if !hasBgcolor && !hasVisited {
		return source
	}

	out := source
	if hasVisited {
		out = neutralizeVisitedInStyles(out)
	}
	if hasBgcolor {
		if css := bgcolorPresentationalCSS(out); css != "" {
			out = injectHeadStartStyle(out, css)
		}
	}
	return out
}

func containsASCIIFold(s, needle string) bool {
	n := len(needle)
	if n == 0 || len(s) < n {
		return false
	}
	first := lowerASCII(needle[0])
	for i := 0; i <= len(s)-n; i++ {
		if lowerASCII(s[i]) != first {
			continue
		}
		match := true
		for j := 1; j < n; j++ {
			if lowerASCII(s[i+j]) != lowerASCII(needle[j]) {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}

func lowerASCII(b byte) byte {
	if b >= 'A' && b <= 'Z' {
		return b + ('a' - 'A')
	}
	return b
}

func isBgcolorElement(tag string) bool {
	switch tag {
	case "body", "table", "thead", "tbody", "tfoot", "tr", "td", "th":
		return true
	}
	return false
}

// bgcolorPresentationalCSS scans HTML start tags for legacy bgcolor attributes
// on table/body elements and returns zero-specificity CSS rules for each unique
// valid color value.
func bgcolorPresentationalCSS(source string) string {
	z := html.NewTokenizer(strings.NewReader(source))
	seen := make(map[string]struct{})
	var rules strings.Builder

	for {
		tt := z.Next()
		if tt == html.ErrorToken {
			if z.Err() == io.EOF {
				break
			}
			break
		}
		if tt != html.StartTagToken && tt != html.SelfClosingTagToken {
			continue
		}
		nameBytes, hasAttr := z.TagName()
		if !hasAttr || !isBgcolorElement(string(nameBytes)) {
			continue
		}
		for {
			key, val, more := z.TagAttr()
			if string(key) == "bgcolor" {
				raw := string(val)
				if _, dup := seen[raw]; !dup {
					if color, ok := normalizeLegacyColor(raw); ok && isSafeAttrSelectorValue(raw) {
						seen[raw] = struct{}{}
						rules.WriteString(`:where(body,table,thead,tbody,tfoot,tr,td,th):where([bgcolor="`)
						rules.WriteString(raw)
						rules.WriteString(`"]){background-color:`)
						rules.WriteString(color)
						rules.WriteString("}\n")
					}
				}
			}
			if !more {
				break
			}
		}
	}
	return rules.String()
}

// normalizeLegacyColor validates and normalizes an HTML bgcolor attribute
// value to a safe CSS color token. Supports #rgb/#rgba/#rrggbb/#rrggbbaa,
// bare 6-digit hex (legacy HTML without '#'), and ASCII named colors.
func normalizeLegacyColor(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", false
	}
	if s[0] == '#' {
		hex := s[1:]
		if (len(hex) == 3 || len(hex) == 4 || len(hex) == 6 || len(hex) == 8) && isAllHex(hex) {
			return s, true
		}
		return "", false
	}
	if len(s) == 6 && isAllHex(s) {
		return "#" + s, true
	}
	if len(s) >= 3 && len(s) <= 24 && isAllASCIIAlpha(s) {
		return s, true
	}
	return "", false
}

func isAllHex(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

func isAllASCIIAlpha(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')) {
			return false
		}
	}
	return true
}

func isSafeAttrSelectorValue(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '"' || c == '\\' || c == '\n' || c == '\r' || c == 0 {
			return false
		}
	}
	return true
}

// injectHeadStartStyle inserts a <style> tag at the start of <head> (so
// presentational hints precede author stylesheets) or before the first <style>
// tag / document start if no <head> tag is present.
func injectHeadStartStyle(source, css string) string {
	tag := "<style>" + css + "</style>"
	if idx := findOpenTagEnd(source, "head"); idx >= 0 {
		return source[:idx] + tag + source[idx:]
	}
	return tag + source
}

// findOpenTagEnd returns the byte offset immediately after the first opening
// <tagName ...> tag, or -1 if not found.
func findOpenTagEnd(source, tagName string) int {
	n := len(tagName)
	for i := 0; i+n+1 < len(source); i++ {
		if source[i] != '<' {
			continue
		}
		j := i + 1
		match := true
		for k := 0; k < n; k++ {
			if lowerASCII(source[j+k]) != tagName[k] {
				match = false
				break
			}
		}
		if !match {
			continue
		}
		after := j + n
		if after < len(source) {
			c := source[after]
			if c != '>' && c != ' ' && c != '\t' && c != '\n' && c != '\r' && c != '/' {
				continue
			}
		}
		if end := strings.IndexByte(source[after:], '>'); end >= 0 {
			return after + end + 1
		}
	}
	return -1
}

// neutralizeVisitedInStyles rewrites :visited pseudo-classes inside <style>
// blocks to :not(*), leaving HTML markup, strings, comments, and URLs intact.
func neutralizeVisitedInStyles(source string) string {
	var b strings.Builder
	pos := 0
	changed := false
	for pos < len(source) {
		openIdx := findStyleOpenTag(source, pos)
		if openIdx < 0 {
			break
		}
		contentStart := strings.IndexByte(source[openIdx:], '>')
		if contentStart < 0 {
			break
		}
		contentStart += openIdx + 1
		closeIdx := findStyleCloseTag(source, contentStart)
		contentEnd := len(source)
		if closeIdx >= 0 {
			contentEnd = closeIdx
		}
		css := source[contentStart:contentEnd]
		if containsASCIIFold(css, ":visited") {
			rewritten := rewriteVisitedCSS(css)
			if rewritten != css {
				if !changed {
					b.Grow(len(source))
					changed = true
				}
				b.WriteString(source[pos:contentStart])
				b.WriteString(rewritten)
				pos = contentEnd
				continue
			}
		}
		if changed {
			b.WriteString(source[pos:contentEnd])
		}
		pos = contentEnd
	}
	if !changed {
		return source
	}
	b.WriteString(source[pos:])
	return b.String()
}

func findStyleOpenTag(source string, from int) int {
	for i := from; i+6 < len(source); i++ {
		if source[i] != '<' {
			continue
		}
		if lowerASCII(source[i+1]) == 's' &&
			lowerASCII(source[i+2]) == 't' &&
			lowerASCII(source[i+3]) == 'y' &&
			lowerASCII(source[i+4]) == 'l' &&
			lowerASCII(source[i+5]) == 'e' {
			c := source[i+6]
			if c == '>' || c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '/' {
				return i
			}
		}
	}
	return -1
}

func findStyleCloseTag(source string, from int) int {
	for i := from; i+7 < len(source); i++ {
		if source[i] != '<' || source[i+1] != '/' {
			continue
		}
		if lowerASCII(source[i+2]) == 's' &&
			lowerASCII(source[i+3]) == 't' &&
			lowerASCII(source[i+4]) == 'y' &&
			lowerASCII(source[i+5]) == 'l' &&
			lowerASCII(source[i+6]) == 'e' {
			c := source[i+7]
			if c == '>' || c == ' ' || c == '\t' || c == '\n' || c == '\r' {
				return i
			}
		}
	}
	return -1
}

func rewriteVisitedCSS(css string) string {
	var b strings.Builder
	b.Grow(len(css))
	n := len(css)
	for i := 0; i < n; {
		// Skip CSS comments.
		if i+1 < n && css[i] == '/' && css[i+1] == '*' {
			end := strings.Index(css[i+2:], "*/")
			if end < 0 {
				b.WriteString(css[i:])
				return b.String()
			}
			b.WriteString(css[i : i+2+end+2])
			i += 2 + end + 2
			continue
		}
		// Skip CSS string literals.
		if css[i] == '"' || css[i] == '\'' {
			quote := css[i]
			start := i
			i++
			for i < n {
				if css[i] == '\\' && i+1 < n {
					i += 2
					continue
				}
				if css[i] == quote {
					i++
					break
				}
				i++
			}
			b.WriteString(css[start:i])
			continue
		}
		// Match :visited pseudo-class (not ::visited, not :visited-foo).
		if css[i] == ':' && (i == 0 || css[i-1] != ':') && i+8 <= n &&
			lowerASCII(css[i+1]) == 'v' &&
			lowerASCII(css[i+2]) == 'i' &&
			lowerASCII(css[i+3]) == 's' &&
			lowerASCII(css[i+4]) == 'i' &&
			lowerASCII(css[i+5]) == 't' &&
			lowerASCII(css[i+6]) == 'e' &&
			lowerASCII(css[i+7]) == 'd' &&
			(i+8 == n || !isCSSIdentByte(css[i+8])) {
			b.WriteString(":not(*)")
			i += 8
			continue
		}
		b.WriteByte(css[i])
		i++
	}
	return b.String()
}

func isCSSIdentByte(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') ||
		(c >= '0' && c <= '9') || c == '-' || c == '_'
}
