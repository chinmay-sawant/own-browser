package document

import (
	"strings"
	"unicode/utf8"
)

type attrOp uint8

const (
	attrOpPresent   attrOp = iota // [attr]
	attrOpExact                   // [attr=val]
	attrOpWord                    // [attr~=val]
	attrOpDash                    // [attr|=val]
	attrOpPrefix                  // [attr^=val]
	attrOpSuffix                  // [attr$=val]
	attrOpSubstring               // [attr*=val]
)

type attrMatcher struct {
	name            string
	op              attrOp
	value           string
	caseInsensitive bool
}

type pseudoKind uint8

const (
	pseudoRoot pseudoKind = iota + 1
	pseudoEmpty
	pseudoFirstChild
	pseudoLastChild
	pseudoOnlyChild
	pseudoNthChild
	pseudoNthLastChild
	pseudoFirstOfType
	pseudoLastOfType
	pseudoOnlyOfType
	pseudoNthOfType
	pseudoNthLastOfType
	pseudoNot
	pseudoIs
	pseudoWhere
	pseudoChecked
	pseudoDisabled
	pseudoEnabled
	pseudoRequired
	pseudoOptional
	pseudoReadOnly
	pseudoReadWrite
	pseudoLink
	pseudoAnyLink
	pseudoScope
)

type pseudoMatcher struct {
	kind pseudoKind
	a, b int
	list selectorList
}

type compoundSelector struct {
	universal bool
	tag       string
	tagLower  string
	ids       []string
	classes   []string
	attrs     []attrMatcher
	pseudos   []pseudoMatcher
}

type combinator uint8

const (
	combinatorNone combinator = iota
	combinatorDescendant
	combinatorChild
	combinatorAdjacentSibling
	combinatorGeneralSibling
)

type complexSegment struct {
	comb     combinator // combinator between previous segment and this segment
	compound compoundSelector
}

type complexSelector struct {
	segments []complexSegment
}

type selectorList []complexSelector

type selectorParser struct {
	src string
	pos int
}

func parseSelectorList(src string) (selectorList, error) {
	p := &selectorParser{src: src}
	list, err := p.parseSelectorListUntil(0)
	if err != nil {
		return nil, err
	}
	if !p.eof() {
		return nil, ErrInvalidSelector
	}
	return list, nil
}

func (p *selectorParser) parseSelectorListUntil(stop byte) (selectorList, error) {
	p.skipWS()
	if p.eof() || (stop != 0 && p.peek() == stop) {
		return nil, ErrInvalidSelector
	}

	var list selectorList
	for {
		cs, err := p.parseComplex(stop)
		if err != nil {
			return nil, err
		}
		list = append(list, cs)
		p.skipWS()
		if p.eof() || (stop != 0 && p.peek() == stop) {
			break
		}
		if p.peek() != ',' {
			return nil, ErrInvalidSelector
		}
		p.pos++ // consume ','
		p.skipWS()
		if p.eof() || (stop != 0 && p.peek() == stop) {
			return nil, ErrInvalidSelector
		}
	}
	return list, nil
}

func isCombinatorChar(b byte) bool {
	return b == '>' || b == '+' || b == '~'
}

func (p *selectorParser) parseComplex(stop byte) (complexSelector, error) {
	var cs complexSelector
	first, err := p.parseCompound()
	if err != nil {
		return cs, err
	}
	cs.segments = append(cs.segments, complexSegment{
		comb:     combinatorNone,
		compound: first,
	})

	for {
		hadWS := p.skipWS()
		if p.eof() || p.peek() == ',' || (stop != 0 && p.peek() == stop) {
			break
		}
		comb := combinatorNone
		switch p.peek() {
		case '>':
			p.pos++
			p.skipWS()
			comb = combinatorChild
		case '+':
			p.pos++
			p.skipWS()
			comb = combinatorAdjacentSibling
		case '~':
			p.pos++
			p.skipWS()
			comb = combinatorGeneralSibling
		default:
			if hadWS {
				comb = combinatorDescendant
			} else {
				return cs, ErrInvalidSelector
			}
		}
		if p.eof() || p.peek() == ',' || isCombinatorChar(p.peek()) || (stop != 0 && p.peek() == stop) {
			return cs, ErrInvalidSelector
		}
		next, err := p.parseCompound()
		if err != nil {
			return cs, err
		}
		cs.segments = append(cs.segments, complexSegment{
			comb:     comb,
			compound: next,
		})
	}
	return cs, nil
}

func (p *selectorParser) parseCompound() (compoundSelector, error) {
	var c compoundSelector
	parsedAny := false

	// Optional leading universal or type selector.
	if !p.eof() {
		ch := p.peek()
		if ch == '*' {
			c.universal = true
			p.pos++
			parsedAny = true
		} else if isIdentStart(ch) {
			tag, err := p.parseIdent()
			if err != nil {
				return c, err
			}
			c.tag = tag
			c.tagLower = asciiToLower(tag)
			parsedAny = true
		}
	}

	for !p.eof() {
		ch := p.peek()
		switch ch {
		case '#':
			p.pos++
			id, err := p.parseIdent()
			if err != nil {
				return c, err
			}
			c.ids = append(c.ids, id)
			parsedAny = true
		case '.':
			p.pos++
			cls, err := p.parseIdent()
			if err != nil {
				return c, err
			}
			c.classes = append(c.classes, cls)
			parsedAny = true
		case '[':
			am, err := p.parseAttr()
			if err != nil {
				return c, err
			}
			c.attrs = append(c.attrs, am)
			parsedAny = true
		case ':':
			pm, err := p.parsePseudo()
			if err != nil {
				return c, err
			}
			c.pseudos = append(c.pseudos, pm)
			parsedAny = true
		default:
			if !parsedAny {
				return c, ErrInvalidSelector
			}
			return c, nil
		}
	}

	if !parsedAny {
		return c, ErrInvalidSelector
	}
	return c, nil
}

func (p *selectorParser) parseAttr() (attrMatcher, error) {
	var am attrMatcher
	p.pos++ // consume '['
	p.skipWS()
	name, err := p.parseIdent()
	if err != nil {
		return am, ErrInvalidSelector
	}
	am.name = asciiToLower(name)
	p.skipWS()
	if p.eof() {
		return am, ErrInvalidSelector
	}
	if p.peek() == ']' {
		am.op = attrOpPresent
		p.pos++
		return am, nil
	}

	switch p.peek() {
	case '=':
		am.op = attrOpExact
		p.pos++
	case '~':
		if p.pos+1 >= len(p.src) || p.src[p.pos+1] != '=' {
			return am, ErrInvalidSelector
		}
		am.op = attrOpWord
		p.pos += 2
	case '|':
		if p.pos+1 >= len(p.src) || p.src[p.pos+1] != '=' {
			return am, ErrInvalidSelector
		}
		am.op = attrOpDash
		p.pos += 2
	case '^':
		if p.pos+1 >= len(p.src) || p.src[p.pos+1] != '=' {
			return am, ErrInvalidSelector
		}
		am.op = attrOpPrefix
		p.pos += 2
	case '$':
		if p.pos+1 >= len(p.src) || p.src[p.pos+1] != '=' {
			return am, ErrInvalidSelector
		}
		am.op = attrOpSuffix
		p.pos += 2
	case '*':
		if p.pos+1 >= len(p.src) || p.src[p.pos+1] != '=' {
			return am, ErrInvalidSelector
		}
		am.op = attrOpSubstring
		p.pos += 2
	default:
		return am, ErrInvalidSelector
	}

	p.skipWS()
	if p.eof() {
		return am, ErrInvalidSelector
	}
	if p.peek() == '"' || p.peek() == '\'' {
		val, err := p.parseQuotedString()
		if err != nil {
			return am, err
		}
		am.value = val
	} else {
		val, err := p.parseAttrUnquotedValue()
		if err != nil {
			return am, err
		}
		am.value = val
	}

	p.skipWS()
	if !p.eof() && p.peek() != ']' {
		flag := p.peek()
		if flag == 'i' || flag == 'I' {
			am.caseInsensitive = true
			p.pos++
			p.skipWS()
		} else if flag == 's' || flag == 'S' {
			am.caseInsensitive = false
			p.pos++
			p.skipWS()
		} else {
			return am, ErrInvalidSelector
		}
	}
	if p.eof() || p.peek() != ']' {
		return am, ErrInvalidSelector
	}
	p.pos++ // consume ']'
	return am, nil
}

func (p *selectorParser) parsePseudo() (pseudoMatcher, error) {
	var pm pseudoMatcher
	p.pos++ // consume ':'
	if p.eof() || p.peek() == ':' {
		return pm, ErrInvalidSelector
	}
	rawName, err := p.parseIdent()
	if err != nil {
		return pm, ErrInvalidSelector
	}
	name := asciiToLower(rawName)

	if !p.eof() && p.peek() == '(' {
		p.pos++ // consume '('
		switch name {
		case "nth-child", "nth-last-child", "nth-of-type", "nth-last-of-type":
			start := p.pos
			for !p.eof() && p.peek() != ')' {
				p.pos++
			}
			if p.eof() {
				return pm, ErrInvalidSelector
			}
			arg := p.src[start:p.pos]
			p.pos++ // consume ')'
			a, b, err := parseAnPlusB(arg)
			if err != nil {
				return pm, err
			}
			pm.a = a
			pm.b = b
			switch name {
			case "nth-child":
				pm.kind = pseudoNthChild
			case "nth-last-child":
				pm.kind = pseudoNthLastChild
			case "nth-of-type":
				pm.kind = pseudoNthOfType
			case "nth-last-of-type":
				pm.kind = pseudoNthLastOfType
			}
			return pm, nil

		case "not", "is", "where":
			list, err := p.parseSelectorListUntil(')')
			if err != nil {
				return pm, err
			}
			if p.eof() || p.peek() != ')' {
				return pm, ErrInvalidSelector
			}
			p.pos++ // consume ')'
			pm.list = list
			switch name {
			case "not":
				pm.kind = pseudoNot
			case "is":
				pm.kind = pseudoIs
			case "where":
				pm.kind = pseudoWhere
			}
			return pm, nil

		default:
			return pm, ErrInvalidSelector
		}
	}

	switch name {
	case "root":
		pm.kind = pseudoRoot
	case "empty":
		pm.kind = pseudoEmpty
	case "first-child":
		pm.kind = pseudoFirstChild
	case "last-child":
		pm.kind = pseudoLastChild
	case "only-child":
		pm.kind = pseudoOnlyChild
	case "first-of-type":
		pm.kind = pseudoFirstOfType
	case "last-of-type":
		pm.kind = pseudoLastOfType
	case "only-of-type":
		pm.kind = pseudoOnlyOfType
	case "checked":
		pm.kind = pseudoChecked
	case "disabled":
		pm.kind = pseudoDisabled
	case "enabled":
		pm.kind = pseudoEnabled
	case "required":
		pm.kind = pseudoRequired
	case "optional":
		pm.kind = pseudoOptional
	case "read-only":
		pm.kind = pseudoReadOnly
	case "read-write":
		pm.kind = pseudoReadWrite
	case "link":
		pm.kind = pseudoLink
	case "any-link":
		pm.kind = pseudoAnyLink
	case "scope":
		pm.kind = pseudoScope
	default:
		return pm, ErrInvalidSelector
	}
	return pm, nil
}

func parseAnPlusB(raw string) (int, int, error) {
	s := asciiToLower(trimASCIIWhitespace(raw))
	if s == "" {
		return 0, 0, ErrInvalidSelector
	}
	if s == "odd" {
		return 2, 1, nil
	}
	if s == "even" {
		return 2, 0, nil
	}

	nIdx := strings.IndexByte(s, 'n')
	if nIdx < 0 {
		b, err := parseSignedInt(s)
		if err != nil {
			return 0, 0, ErrInvalidSelector
		}
		return 0, b, nil
	}

	aPart := s[:nIdx]
	bPart := trimASCIIWhitespace(s[nIdx+1:])

	var a int
	switch aPart {
	case "", "+":
		a = 1
	case "-":
		a = -1
	default:
		var err error
		a, err = parseSignedInt(aPart)
		if err != nil {
			return 0, 0, ErrInvalidSelector
		}
	}

	if bPart == "" {
		return a, 0, nil
	}

	sign := 1
	switch bPart[0] {
	case '+':
		sign = 1
	case '-':
		sign = -1
	default:
		return 0, 0, ErrInvalidSelector
	}
	rest := trimASCIIWhitespace(bPart[1:])
	if rest == "" {
		return 0, 0, ErrInvalidSelector
	}
	bVal, err := parseUnsignedInt(rest)
	if err != nil {
		return 0, 0, ErrInvalidSelector
	}
	return a, sign * bVal, nil
}

func parseSignedInt(s string) (int, error) {
	if s == "" {
		return 0, ErrInvalidSelector
	}
	sign := 1
	if s[0] == '+' {
		s = s[1:]
	} else if s[0] == '-' {
		sign = -1
		s = s[1:]
	}
	v, err := parseUnsignedInt(s)
	if err != nil {
		return 0, err
	}
	return sign * v, nil
}

func parseUnsignedInt(s string) (int, error) {
	if s == "" {
		return 0, ErrInvalidSelector
	}
	val := 0
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if ch < '0' || ch > '9' {
			return 0, ErrInvalidSelector
		}
		val = val*10 + int(ch-'0')
	}
	return val, nil
}

func matchAnPlusB(a, b, idx int) bool {
	if idx < 1 {
		return false
	}
	if a == 0 {
		return idx == b
	}
	diff := idx - b
	if diff%a != 0 {
		return false
	}
	return diff/a >= 0
}

func (p *selectorParser) parseQuotedString() (string, error) {
	quote := p.peek()
	p.pos++
	var sb strings.Builder
	for !p.eof() {
		ch := p.peek()
		p.pos++
		if ch == '\\' {
			r, err := p.parseEscape()
			if err != nil {
				return "", err
			}
			sb.WriteRune(r)
			continue
		}
		if ch == quote {
			return sb.String(), nil
		}
		sb.WriteByte(ch)
	}
	return "", ErrInvalidSelector
}

func (p *selectorParser) parseAttrUnquotedValue() (string, error) {
	var sb strings.Builder
	parsedAny := false
	for !p.eof() {
		ch := p.peek()
		if isASCIIWhitespace(ch) || ch == ']' || ch == '"' || ch == '\'' {
			break
		}
		if ch == '\\' {
			p.pos++
			r, err := p.parseEscape()
			if err != nil {
				return "", err
			}
			sb.WriteRune(r)
			parsedAny = true
			continue
		}
		sb.WriteByte(ch)
		p.pos++
		parsedAny = true
	}
	if !parsedAny {
		return "", ErrInvalidSelector
	}
	return sb.String(), nil
}

func (p *selectorParser) parseIdent() (string, error) {
	if p.eof() || !isIdentStart(p.peek()) {
		return "", ErrInvalidSelector
	}
	var sb strings.Builder
	for !p.eof() {
		ch := p.peek()
		if ch == '\\' {
			p.pos++
			r, err := p.parseEscape()
			if err != nil {
				return "", err
			}
			sb.WriteRune(r)
			continue
		}
		if !isIdentChar(ch) {
			break
		}
		sb.WriteByte(ch)
		p.pos++
	}
	if sb.Len() == 0 {
		return "", ErrInvalidSelector
	}
	return sb.String(), nil
}

// parseEscape decodes a CSS backslash escape sequence (the leading '\' has
// already been consumed). Supports 1-6 hex digits with optional single trailing
// whitespace, as well as single-character escapes such as \: \. \/ \[ \].
func (p *selectorParser) parseEscape() (rune, error) {
	if p.eof() {
		return 0, ErrInvalidSelector
	}
	ch := p.peek()
	if ch == '\n' || ch == '\r' || ch == '\f' {
		return 0, ErrInvalidSelector
	}
	if isHexDigit(ch) {
		var code rune
		digits := 0
		for !p.eof() && digits < 6 && isHexDigit(p.peek()) {
			code = code*16 + hexVal(p.peek())
			p.pos++
			digits++
		}
		// CSS allows a single trailing whitespace character after a hex escape.
		if !p.eof() && isASCIIWhitespace(p.peek()) {
			if p.peek() == '\r' && p.pos+1 < len(p.src) && p.src[p.pos+1] == '\n' {
				p.pos += 2
			} else {
				p.pos++
			}
		}
		if code == 0 || code > 0x10FFFF || (code >= 0xD800 && code <= 0xDFFF) {
			return '\uFFFD', nil
		}
		return code, nil
	}
	r, size := utf8.DecodeRuneInString(p.src[p.pos:])
	p.pos += size
	return r, nil
}

func isHexDigit(b byte) bool {
	return (b >= '0' && b <= '9') || (b >= 'a' && b <= 'f') || (b >= 'A' && b <= 'F')
}

func hexVal(b byte) rune {
	switch {
	case b >= '0' && b <= '9':
		return rune(b - '0')
	case b >= 'a' && b <= 'f':
		return rune(b - 'a' + 10)
	default:
		return rune(b - 'A' + 10)
	}
}

func (p *selectorParser) skipWS() bool {
	start := p.pos
	for !p.eof() && isASCIIWhitespace(p.peek()) {
		p.pos++
	}
	return p.pos > start
}

func (p *selectorParser) eof() bool {
	return p.pos >= len(p.src)
}

func (p *selectorParser) peek() byte {
	return p.src[p.pos]
}

func isIdentStart(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || b == '_' || b == '-' || b == '\\' || b >= 0x80
}

func isIdentChar(b byte) bool {
	return isIdentStart(b) || (b >= '0' && b <= '9')
}

func asciiToLower(s string) string {
	var sb strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			if sb.Len() == 0 {
				sb.Grow(len(s))
				sb.WriteString(s[:i])
			}
			sb.WriteByte(c + ('a' - 'A'))
		} else if sb.Len() > 0 {
			sb.WriteByte(c)
		}
	}
	if sb.Len() == 0 {
		return s
	}
	return sb.String()
}

func trimASCIIWhitespace(s string) string {
	start := 0
	for start < len(s) && isASCIIWhitespace(s[start]) {
		start++
	}
	end := len(s)
	for end > start && isASCIIWhitespace(s[end-1]) {
		end--
	}
	return s[start:end]
}

func (am *attrMatcher) match(val string) bool {
	if am.op == attrOpPresent {
		return true
	}
	want := am.value
	if am.caseInsensitive {
		val = asciiToLower(val)
		want = asciiToLower(want)
	}
	switch am.op {
	case attrOpExact:
		return val == want
	case attrOpWord:
		if want == "" {
			return false
		}
		for i := 0; i < len(want); i++ {
			if isASCIIWhitespace(want[i]) {
				return false
			}
		}
		for _, tok := range parseClassTokens(val) {
			if tok == want {
				return true
			}
		}
		return false
	case attrOpDash:
		return val == want || (len(val) > len(want) && val[len(want)] == '-' && strings.HasPrefix(val, want))
	case attrOpPrefix:
		return want != "" && strings.HasPrefix(val, want)
	case attrOpSuffix:
		return want != "" && strings.HasSuffix(val, want)
	case attrOpSubstring:
		return want != "" && strings.Contains(val, want)
	default:
		return false
	}
}

func prevElementSiblingLocked(n *Node) *Node {
	for s := n.prevSibling; s != nil; s = s.prevSibling {
		if s.nodeType == ElementNode {
			return s
		}
	}
	return nil
}

func nextElementSiblingLocked(n *Node) *Node {
	for s := n.nextSibling; s != nil; s = s.nextSibling {
		if s.nodeType == ElementNode {
			return s
		}
	}
	return nil
}

func sameTypeLocked(a, b *Node) bool {
	return a.tag == b.tag && a.namespace == b.namespace
}

func childIndexLocked(n *Node, fromEnd, ofType bool) int {
	if n.parent == nil {
		return 0
	}
	idx := 1
	if !fromEnd {
		for s := n.prevSibling; s != nil; s = s.prevSibling {
			if s.nodeType == ElementNode && (!ofType || sameTypeLocked(s, n)) {
				idx++
			}
		}
	} else {
		for s := n.nextSibling; s != nil; s = s.nextSibling {
			if s.nodeType == ElementNode && (!ofType || sameTypeLocked(s, n)) {
				idx++
			}
		}
	}
	return idx
}

func isEmptyElementLocked(n *Node) bool {
	for c := n.firstChild; c != nil; c = c.nextSibling {
		switch c.nodeType {
		case ElementNode:
			return false
		case TextNode:
			if c.data != "" {
				return false
			}
		}
	}
	return true
}

func isDisableableTag(tag string) bool {
	switch tag {
	case "button", "input", "select", "textarea", "optgroup", "option", "fieldset":
		return true
	default:
		return false
	}
}

func isDisabledLocked(n *Node) bool {
	if !isDisableableTag(n.tag) {
		return false
	}
	if _, ok := n.getAttrRawLocked("disabled"); ok {
		return true
	}
	if n.tag == "option" {
		if n.parent != nil && n.parent.nodeType == ElementNode && n.parent.tag == "optgroup" {
			if _, ok := n.parent.getAttrRawLocked("disabled"); ok {
				return true
			}
		}
		return false
	}
	if n.tag == "optgroup" {
		return false
	}
	// Check disabled <fieldset> ancestors, excluding descendants of its first <legend> child.
	for anc := n.parent; anc != nil; anc = anc.parent {
		if anc.nodeType == ElementNode && anc.tag == "fieldset" {
			if _, ok := anc.getAttrRawLocked("disabled"); ok {
				var firstLegend *Node
				for c := anc.firstChild; c != nil; c = c.nextSibling {
					if c.nodeType == ElementNode && c.tag == "legend" {
						firstLegend = c
						break
					}
				}
				if firstLegend == nil || !isInclusiveAncestorLocked(firstLegend, n) {
					return true
				}
			}
		}
	}
	return false
}

func isOptionSelectedLocked(n *Node) bool {
	if _, ok := n.getAttrRawLocked("selected"); ok {
		return true
	}
	parent := n.parent
	if parent == nil || parent.nodeType != ElementNode || parent.tag != "select" {
		return false
	}
	if _, multi := parent.getAttrRawLocked("multiple"); multi {
		return false
	}
	// Find all descendant <option> elements in the <select> and check if n is the
	// first one and none has the selected attribute.
	var firstOpt *Node
	anySelected := false
	var walk func(cur *Node)
	walk = func(cur *Node) {
		for c := cur.firstChild; c != nil; c = c.nextSibling {
			if c.nodeType == ElementNode {
				if c.tag == "option" {
					if firstOpt == nil {
						firstOpt = c
					}
					if _, ok := c.getAttrRawLocked("selected"); ok {
						anySelected = true
					}
				}
				walk(c)
			}
		}
	}
	walk(parent)
	return firstOpt == n && !anySelected
}

func isCheckedLocked(n *Node) bool {
	switch n.tag {
	case "input":
		typ, _ := n.getAttrRawLocked("type")
		lt := asciiToLower(typ)
		if lt == "checkbox" || lt == "radio" {
			_, ok := n.getAttrRawLocked("checked")
			return ok
		}
		return false
	case "option":
		return isOptionSelectedLocked(n)
	default:
		return false
	}
}

func isRequiredCapableTag(tag string) bool {
	return tag == "input" || tag == "select" || tag == "textarea"
}

func isReadWriteLocked(n *Node) bool {
	if val, ok := n.getAttrRawLocked("contenteditable"); ok {
		lv := asciiToLower(val)
		if lv == "" || lv == "true" || lv == "plaintext-only" {
			return true
		}
	}
	switch n.tag {
	case "textarea":
		_, ro := n.getAttrRawLocked("readonly")
		return !ro && !isDisabledLocked(n)
	case "input":
		typ, _ := n.getAttrRawLocked("type")
		switch asciiToLower(typ) {
		case "hidden", "range", "color", "checkbox", "radio", "file", "submit", "reset", "button", "image":
			return false
		}
		_, ro := n.getAttrRawLocked("readonly")
		return !ro && !isDisabledLocked(n)
	default:
		return false
	}
}

func (pm *pseudoMatcher) matchLocked(n, scope *Node) bool {
	switch pm.kind {
	case pseudoRoot:
		return n.parent != nil && n.parent.nodeType == DocumentNode
	case pseudoEmpty:
		return isEmptyElementLocked(n)
	case pseudoFirstChild:
		return n.parent != nil && prevElementSiblingLocked(n) == nil
	case pseudoLastChild:
		return n.parent != nil && nextElementSiblingLocked(n) == nil
	case pseudoOnlyChild:
		return n.parent != nil && prevElementSiblingLocked(n) == nil && nextElementSiblingLocked(n) == nil
	case pseudoNthChild:
		idx := childIndexLocked(n, false, false)
		return matchAnPlusB(pm.a, pm.b, idx)
	case pseudoNthLastChild:
		idx := childIndexLocked(n, true, false)
		return matchAnPlusB(pm.a, pm.b, idx)
	case pseudoFirstOfType:
		return childIndexLocked(n, false, true) == 1
	case pseudoLastOfType:
		return childIndexLocked(n, true, true) == 1
	case pseudoOnlyOfType:
		return childIndexLocked(n, false, true) == 1 && childIndexLocked(n, true, true) == 1
	case pseudoNthOfType:
		idx := childIndexLocked(n, false, true)
		return matchAnPlusB(pm.a, pm.b, idx)
	case pseudoNthLastOfType:
		idx := childIndexLocked(n, true, true)
		return matchAnPlusB(pm.a, pm.b, idx)
	case pseudoNot:
		return !pm.list.matchLocked(n, scope)
	case pseudoIs, pseudoWhere:
		return pm.list.matchLocked(n, scope)
	case pseudoChecked:
		return isCheckedLocked(n)
	case pseudoDisabled:
		return isDisabledLocked(n)
	case pseudoEnabled:
		return isDisableableTag(n.tag) && !isDisabledLocked(n)
	case pseudoRequired:
		if !isRequiredCapableTag(n.tag) {
			return false
		}
		_, ok := n.getAttrRawLocked("required")
		return ok
	case pseudoOptional:
		if !isRequiredCapableTag(n.tag) {
			return false
		}
		_, ok := n.getAttrRawLocked("required")
		return !ok
	case pseudoReadWrite:
		return isReadWriteLocked(n)
	case pseudoReadOnly:
		return !isReadWriteLocked(n)
	case pseudoLink, pseudoAnyLink:
		if n.tag != "a" && n.tag != "area" {
			return false
		}
		_, ok := n.getAttrRawLocked("href")
		return ok
	case pseudoScope:
		if scope == nil {
			return false
		}
		if scope.nodeType == DocumentNode {
			return n.parent == scope
		}
		return n == scope
	default:
		return false
	}
}

func (c *compoundSelector) matchLocked(n, scope *Node) bool {
	if n == nil || n.nodeType != ElementNode {
		return false
	}
	if c.tag != "" {
		if n.namespace == HTMLNamespace || n.namespace == "" {
			if n.tag != c.tagLower {
				return false
			}
		} else if n.tag != c.tag {
			return false
		}
	}
	for _, wantID := range c.ids {
		val, ok := n.getAttrRawLocked("id")
		if !ok || val != wantID {
			return false
		}
	}
	if len(c.classes) > 0 {
		raw, ok := n.getAttrRawLocked("class")
		if !ok {
			return false
		}
		tokens := parseClassTokens(raw)
		for _, wantClass := range c.classes {
			found := false
			for _, tok := range tokens {
				if tok == wantClass {
					found = true
					break
				}
			}
			if !found {
				return false
			}
		}
	}
	for i := range c.attrs {
		val, ok := n.getAttrRawLocked(c.attrs[i].name)
		if !ok {
			return false
		}
		if !c.attrs[i].match(val) {
			return false
		}
	}
	for i := range c.pseudos {
		if !c.pseudos[i].matchLocked(n, scope) {
			return false
		}
	}
	return true
}

func (cs *complexSelector) matchLocked(n, scope *Node) bool {
	return cs.matchAtLocked(n, scope, len(cs.segments)-1)
}

func (cs *complexSelector) matchAtLocked(n, scope *Node, idx int) bool {
	seg := &cs.segments[idx]
	if !seg.compound.matchLocked(n, scope) {
		return false
	}
	if idx == 0 {
		return true
	}
	switch seg.comb {
	case combinatorChild:
		if n.parent == nil || n.parent.nodeType != ElementNode {
			return false
		}
		return cs.matchAtLocked(n.parent, scope, idx-1)
	case combinatorDescendant:
		for anc := n.parent; anc != nil; anc = anc.parent {
			if anc.nodeType == ElementNode && cs.matchAtLocked(anc, scope, idx-1) {
				return true
			}
		}
		return false
	case combinatorAdjacentSibling:
		prev := prevElementSiblingLocked(n)
		if prev == nil {
			return false
		}
		return cs.matchAtLocked(prev, scope, idx-1)
	case combinatorGeneralSibling:
		for prev := prevElementSiblingLocked(n); prev != nil; prev = prevElementSiblingLocked(prev) {
			if cs.matchAtLocked(prev, scope, idx-1) {
				return true
			}
		}
		return false
	default:
		return false
	}
}

func (sl selectorList) matchLocked(n, scope *Node) bool {
	for i := range sl {
		if sl[i].matchLocked(n, scope) {
			return true
		}
	}
	return false
}

// QuerySelector returns the first descendant ElementNode of root matching
// selector in tree order, or (nil, nil) if none match.
func QuerySelector(root *Node, selector string) (*Node, error) {
	parsed, err := parseSelectorList(selector)
	if err != nil {
		return nil, err
	}
	if root == nil {
		return nil, nil
	}
	root.owner.mu.RLock()
	defer root.owner.mu.RUnlock()
	return querySelectorLocked(root, root, parsed), nil
}

func querySelectorLocked(parent, scope *Node, parsed selectorList) *Node {
	for c := parent.firstChild; c != nil; c = c.nextSibling {
		if c.nodeType == ElementNode {
			if parsed.matchLocked(c, scope) {
				return c
			}
			if found := querySelectorLocked(c, scope, parsed); found != nil {
				return found
			}
		}
	}
	return nil
}

// QuerySelectorAll returns a static slice snapshot of all descendant
// ElementNodes of root matching selector in tree order.
func QuerySelectorAll(root *Node, selector string) ([]*Node, error) {
	parsed, err := parseSelectorList(selector)
	if err != nil {
		return nil, err
	}
	if root == nil {
		return nil, nil
	}
	root.owner.mu.RLock()
	defer root.owner.mu.RUnlock()
	var results []*Node
	querySelectorAllLocked(root, root, parsed, &results)
	return results, nil
}

func querySelectorAllLocked(parent, scope *Node, parsed selectorList, out *[]*Node) {
	for c := parent.firstChild; c != nil; c = c.nextSibling {
		if c.nodeType == ElementNode {
			if parsed.matchLocked(c, scope) {
				*out = append(*out, c)
			}
			querySelectorAllLocked(c, scope, parsed, out)
		}
	}
}

// Matches reports whether node matches the given CSS selector.
func Matches(node *Node, selector string) (bool, error) {
	parsed, err := parseSelectorList(selector)
	if err != nil {
		return false, err
	}
	if node == nil || node.nodeType != ElementNode {
		return false, nil
	}
	node.owner.mu.RLock()
	defer node.owner.mu.RUnlock()
	return parsed.matchLocked(node, node), nil
}
