package resource

import (
	"net/url"
	"strings"

	"github.com/chinmay-sawant/own-browser/internal/navigation"
)

// MaxImportDepth bounds nested CSS @import chains.
const MaxImportDepth = 8

// CSSImport represents a parsed @import directive and its byte span in source.
type CSSImport struct {
	Raw   string
	URL   *url.URL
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
	Imports []CSSImport
	URLs    []CSSURL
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
				if trimmed != "" && !isIgnoredCSSURL(trimmed) {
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
				i = end
				continue
			}
		}

		i++
	}
	return info
}

// RewriteCSS strips @import directives and rewrites non-data, non-fragment
// url(...) references using replaceURL. Any external reference that replaceURL
// declines (or that cannot be resolved) is neutralized to url("").
func RewriteCSS(source string, base *url.URL, replaceURL func(resolved *url.URL) (string, bool)) string {
	info := ParseCSS(source, base)
	if len(info.Imports) == 0 && len(info.URLs) == 0 {
		return source
	}

	type edit struct {
		start int
		end   int
		text  string
	}
	edits := make([]edit, 0, len(info.Imports)+len(info.URLs))
	for _, imp := range info.Imports {
		edits = append(edits, edit{start: imp.Start, end: imp.End, text: ""})
	}
	for _, ref := range info.URLs {
		replacement := `url("")`
		if inMaskProperty(source, ref.Start) {
			replacement = "none"
		}
		if replaceURL != nil && ref.URL != nil {
			if next, ok := replaceURL(ref.URL); ok {
				replacement = `url("` + escapeCSSString(next) + `")`
			}
		}
		edits = append(edits, edit{start: ref.Start, end: ref.End, text: replacement})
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

	// Advance to the terminating ';' (or '{' / EOF) while respecting comments and strings.
	for i < len(s) {
		if i+1 < len(s) && s[i] == '/' && s[i+1] == '*' {
			i = skipCSSComment(s, i)
			continue
		}
		if s[i] == '"' || s[i] == '\'' {
			_, i = scanCSSString(s, i)
			continue
		}
		if s[i] == ';' {
			i++
			break
		}
		if s[i] == '{' {
			break
		}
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
	return len(raw) >= 5 && strings.EqualFold(raw[:5], "data:")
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
