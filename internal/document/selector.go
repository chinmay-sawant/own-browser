package document

import "strings"

type attrMatcher struct {
	name     string
	hasValue bool
	value    string
}

type compoundSelector struct {
	universal bool
	tag       string
	ids       []string
	classes   []string
	attrs     []attrMatcher
}

type combinator uint8

const (
	combinatorNone combinator = iota
	combinatorDescendant
	combinatorChild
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
	p.skipWS()
	if p.eof() {
		return nil, ErrInvalidSelector
	}

	var list selectorList
	for {
		cs, err := p.parseComplex()
		if err != nil {
			return nil, err
		}
		list = append(list, cs)
		p.skipWS()
		if p.eof() {
			break
		}
		if p.peek() != ',' {
			return nil, ErrInvalidSelector
		}
		p.pos++ // consume ','
		p.skipWS()
		if p.eof() {
			return nil, ErrInvalidSelector
		}
	}
	return list, nil
}

func (p *selectorParser) parseComplex() (complexSelector, error) {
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
		if p.eof() || p.peek() == ',' {
			break
		}
		comb := combinatorNone
		if p.peek() == '>' {
			p.pos++
			p.skipWS()
			comb = combinatorChild
		} else if hadWS {
			comb = combinatorDescendant
		} else {
			return cs, ErrInvalidSelector
		}
		if p.eof() || p.peek() == ',' || p.peek() == '>' {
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
			c.tag = strings.ToLower(tag)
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
	am.name = strings.ToLower(name)
	p.skipWS()
	if p.eof() {
		return am, ErrInvalidSelector
	}
	if p.peek() == ']' {
		p.pos++
		return am, nil
	}
	if p.peek() != '=' {
		return am, ErrInvalidSelector
	}
	p.pos++ // consume '='
	p.skipWS()
	if p.eof() {
		return am, ErrInvalidSelector
	}
	am.hasValue = true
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
	if p.eof() || p.peek() != ']' {
		return am, ErrInvalidSelector
	}
	p.pos++ // consume ']'
	return am, nil
}

func (p *selectorParser) parseQuotedString() (string, error) {
	quote := p.peek()
	p.pos++
	var sb strings.Builder
	for !p.eof() {
		ch := p.peek()
		p.pos++
		if ch == '\\' {
			if p.eof() {
				return "", ErrInvalidSelector
			}
			sb.WriteByte(p.peek())
			p.pos++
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
	start := p.pos
	for !p.eof() {
		ch := p.peek()
		if isASCIIWhitespace(ch) || ch == ']' || ch == '"' || ch == '\'' {
			break
		}
		p.pos++
	}
	if p.pos == start {
		return "", ErrInvalidSelector
	}
	return p.src[start:p.pos], nil
}

func (p *selectorParser) parseIdent() (string, error) {
	if p.eof() || !isIdentStart(p.peek()) {
		return "", ErrInvalidSelector
	}
	start := p.pos
	p.pos++
	for !p.eof() && isIdentChar(p.peek()) {
		p.pos++
	}
	return p.src[start:p.pos], nil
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
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || b == '_' || b == '-'
}

func isIdentChar(b byte) bool {
	return isIdentStart(b) || (b >= '0' && b <= '9')
}

func (c *compoundSelector) matchLocked(n *Node) bool {
	if n == nil || n.nodeType != ElementNode {
		return false
	}
	if c.tag != "" && n.tag != c.tag {
		return false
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
	for _, am := range c.attrs {
		val, ok := n.getAttrRawLocked(am.name)
		if !ok {
			return false
		}
		if am.hasValue && val != am.value {
			return false
		}
	}
	return true
}

func (cs *complexSelector) matchLocked(n *Node) bool {
	return cs.matchAtLocked(n, len(cs.segments)-1)
}

func (cs *complexSelector) matchAtLocked(n *Node, idx int) bool {
	seg := &cs.segments[idx]
	if !seg.compound.matchLocked(n) {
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
		return cs.matchAtLocked(n.parent, idx-1)
	case combinatorDescendant:
		for anc := n.parent; anc != nil; anc = anc.parent {
			if anc.nodeType == ElementNode && cs.matchAtLocked(anc, idx-1) {
				return true
			}
		}
		return false
	default:
		return false
	}
}

func (sl selectorList) matchLocked(n *Node) bool {
	for i := range sl {
		if sl[i].matchLocked(n) {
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
	return querySelectorLocked(root, parsed), nil
}

func querySelectorLocked(parent *Node, parsed selectorList) *Node {
	for c := parent.firstChild; c != nil; c = c.nextSibling {
		if c.nodeType == ElementNode {
			if parsed.matchLocked(c) {
				return c
			}
			if found := querySelectorLocked(c, parsed); found != nil {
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
	querySelectorAllLocked(root, parsed, &results)
	return results, nil
}

func querySelectorAllLocked(parent *Node, parsed selectorList, out *[]*Node) {
	for c := parent.firstChild; c != nil; c = c.nextSibling {
		if c.nodeType == ElementNode {
			if parsed.matchLocked(c) {
				*out = append(*out, c)
			}
			querySelectorAllLocked(c, parsed, out)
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
	return parsed.matchLocked(node), nil
}
