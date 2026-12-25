package document

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"weak"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// Sentinel errors returned by DOM operations.
var (
	ErrHierarchyCycle      = errors.New("document: hierarchy request would create a cycle")
	ErrWrongDocument       = errors.New("document: node belongs to a different document")
	ErrInvalidNode         = errors.New("document: invalid or nil node")
	ErrNotFound            = errors.New("document: reference node is not a child of this parent")
	ErrInvalidToken        = errors.New("document: invalid classList token")
	ErrInvalidSelector     = errors.New("document: invalid CSS selector")
	ErrUnsupportedMutation = errors.New("document: node type does not support this operation")
)

var nextDocumentID atomic.Uint64

// NodeKey uniquely and stably identifies a node within its owning Document.
// Two documents with matching serial numbers never resolve each other's keys.
type NodeKey struct {
	Document uint64
	Serial   uint64
}

// NodeType identifies the kind of DOM node.
type NodeType uint8

const (
	DocumentNode NodeType = iota + 1
	ElementNode
	TextNode
	DocumentFragmentNode
	CommentNode
)

// String returns a human-readable name for the NodeType.
func (t NodeType) String() string {
	switch t {
	case DocumentNode:
		return "Document"
	case ElementNode:
		return "Element"
	case TextNode:
		return "Text"
	case DocumentFragmentNode:
		return "DocumentFragment"
	case CommentNode:
		return "Comment"
	default:
		return fmt.Sprintf("NodeType(%d)", uint8(t))
	}
}

type attr struct {
	name  string
	value string
}

// Document is the single authoritative live DOM tree for a loaded document.
type Document struct {
	mu         sync.RWMutex
	id         uint64
	lastSerial uint64
	revision   uint64
	hasDoctype bool
	root       *Node
	nodes      map[NodeKey]weak.Pointer[Node]
	nextSweep  int
	observers  map[*MutationObserver]struct{}
}

// New creates an empty Document with a DocumentNode root.
func New() *Document {
	d := &Document{
		id:        nextDocumentID.Add(1),
		nodes:     make(map[NodeKey]weak.Pointer[Node]),
		nextSweep: 256,
		observers: make(map[*MutationObserver]struct{}),
	}
	d.root = d.allocNodeLocked(DocumentNode, "", "")
	return d
}

// Parse parses HTML source into a new authoritative Document.
func Parse(htmlSource string) (*Document, error) {
	parsed, err := html.Parse(strings.NewReader(htmlSource))
	if err != nil {
		return nil, err
	}
	d := New()
	d.mu.Lock()
	defer d.mu.Unlock()

	for child := parsed.FirstChild; child != nil; child = child.NextSibling {
		if child.Type == html.DoctypeNode {
			d.hasDoctype = true
			continue
		}
		converted := d.importHTMLNodeLocked(child, false)
		if converted != nil {
			d.linkChildLocked(d.root, converted, nil)
		}
	}
	return d, nil
}

// ID returns the document's globally unique identifier.
func (d *Document) ID() uint64 {
	return d.id
}

// Revision returns the document's mutation counter, incremented on every
// committed tree, attribute, or character data change.
func (d *Document) Revision() uint64 {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.revision
}

// Root returns the DocumentNode root of the tree.
func (d *Document) Root() *Node {
	return d.root
}

// Head returns the first <head> element in the document tree, or nil.
func (d *Document) Head() *Node {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return findFirstTagLocked(d.root, "head")
}

// Body returns the first <body> element in the document tree, or nil.
func (d *Document) Body() *Node {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return findFirstTagLocked(d.root, "body")
}

// NodeByKey resolves connected nodes and detached nodes still held by a
// caller or script. A key alone does not keep a detached subtree alive.
func (d *Document) NodeByKey(k NodeKey) (*Node, bool) {
	if k.Document != d.id {
		return nil, false
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	n := d.nodes[k].Value()
	return n, n != nil
}

// CreateElement creates a detached ElementNode owned by this Document.
func (d *Document) CreateElement(tag string) *Node {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.allocNodeLocked(ElementNode, strings.ToLower(tag), "")
}

// CreateTextNode creates a detached TextNode owned by this Document.
func (d *Document) CreateTextNode(data string) *Node {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.allocNodeLocked(TextNode, "", data)
}

// CreateDocumentFragment creates a detached DocumentFragmentNode owned by this Document.
func (d *Document) CreateDocumentFragment() *Node {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.allocNodeLocked(DocumentFragmentNode, "", "")
}

// CreateComment creates a detached CommentNode owned by this Document.
func (d *Document) CreateComment(data string) *Node {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.allocNodeLocked(CommentNode, "", data)
}

// GetElementByID searches the connected document tree in tree order for the
// first ElementNode whose id attribute equals id.
func (d *Document) GetElementByID(id string) *Node {
	if id == "" {
		return nil
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	return findElementByIDLocked(d.root, id)
}

// QuerySelector finds the first descendant element of the document matching selector.
func (d *Document) QuerySelector(selector string) (*Node, error) {
	return QuerySelector(d.root, selector)
}

// QuerySelectorAll returns a static slice of all descendant elements of the
// document matching selector in tree order.
func (d *Document) QuerySelectorAll(selector string) ([]*Node, error) {
	return QuerySelectorAll(d.root, selector)
}

// SerializeHTML renders the authoritative document tree to literal HTML.
// Text nodes are escaped so literal markup in text never becomes elements.
func (d *Document) SerializeHTML() string {
	var buf bytes.Buffer
	_ = html.Render(&buf, d.snapshot(nil))
	return buf.String()
}

// HTMLSnapshot returns a detached copy of the connected tree and the key of
// each element. Renderers may annotate the copy without mutating DOM state or
// exposing private hit-test attributes to script and selector queries.
func (d *Document) HTMLSnapshot() (*html.Node, map[*html.Node]NodeKey) {
	keys := make(map[*html.Node]NodeKey)
	return d.snapshot(keys), keys
}

func (d *Document) snapshot(keys map[*html.Node]NodeKey) *html.Node {
	d.mu.RLock()
	defer d.mu.RUnlock()

	root := &html.Node{Type: html.DocumentNode}
	if d.hasDoctype {
		root.AppendChild(&html.Node{Type: html.DoctypeNode, Data: "html"})
	}
	for c := d.root.firstChild; c != nil; c = c.nextSibling {
		if hn := exportHTMLNodeLocked(c, keys); hn != nil {
			root.AppendChild(hn)
		}
	}
	return root
}

func (d *Document) allocNodeLocked(typ NodeType, tag, data string) *Node {
	d.lastSerial++
	key := NodeKey{Document: d.id, Serial: d.lastSerial}
	n := &Node{
		key:      key,
		nodeType: typ,
		tag:      tag,
		data:     data,
		owner:    d,
	}
	// Grow the sweep interval with the live set so parsing a large tree
	// does not repeatedly rescan every node. No per-node finalizer is needed.
	if len(d.nodes) >= d.nextSweep {
		for k, ref := range d.nodes {
			if ref.Value() == nil {
				delete(d.nodes, k)
			}
		}
		d.nextSweep = max(256, 2*len(d.nodes))
	}
	d.nodes[key] = weak.Make(n)
	return n
}

func (d *Document) importHTMLNodeLocked(hn *html.Node, markScriptsInert bool) *Node {
	switch hn.Type {
	case html.ElementNode:
		tag := strings.ToLower(hn.Data)
		n := d.allocNodeLocked(ElementNode, tag, "")
		if markScriptsInert && tag == "script" {
			n.inert = true
		}
		if len(hn.Attr) > 0 {
			n.attrs = make([]attr, 0, len(hn.Attr))
			for _, a := range hn.Attr {
				name := strings.ToLower(a.Key)
				if a.Namespace != "" {
					name = strings.ToLower(a.Namespace) + ":" + name
				}
				n.setAttrRawLocked(name, a.Val)
			}
		}
		for c := hn.FirstChild; c != nil; c = c.NextSibling {
			if child := d.importHTMLNodeLocked(c, markScriptsInert); child != nil {
				d.linkChildLocked(n, child, nil)
			}
		}
		return n
	case html.TextNode:
		return d.allocNodeLocked(TextNode, "", hn.Data)
	case html.CommentNode:
		return d.allocNodeLocked(CommentNode, "", hn.Data)
	default:
		return nil
	}
}

func exportHTMLNodeLocked(n *Node, keys map[*html.Node]NodeKey) *html.Node {
	switch n.nodeType {
	case ElementNode:
		hn := &html.Node{
			Type:     html.ElementNode,
			DataAtom: atom.Lookup([]byte(n.tag)),
			Data:     n.tag,
		}
		if keys != nil {
			keys[hn] = n.key
		}
		if len(n.attrs) > 0 {
			hn.Attr = make([]html.Attribute, len(n.attrs))
			for i, a := range n.attrs {
				hn.Attr[i] = html.Attribute{Key: a.name, Val: a.value}
			}
		}
		for c := n.firstChild; c != nil; c = c.nextSibling {
			if child := exportHTMLNodeLocked(c, keys); child != nil {
				hn.AppendChild(child)
			}
		}
		return hn
	case TextNode:
		return &html.Node{Type: html.TextNode, Data: n.data}
	case CommentNode:
		return &html.Node{Type: html.CommentNode, Data: n.data}
	default:
		return nil
	}
}

func findFirstTagLocked(root *Node, tag string) *Node {
	for c := root.firstChild; c != nil; c = c.nextSibling {
		if c.nodeType == ElementNode && c.tag == tag {
			return c
		}
		if found := findFirstTagLocked(c, tag); found != nil {
			return found
		}
	}
	return nil
}

func findElementByIDLocked(root *Node, id string) *Node {
	for c := root.firstChild; c != nil; c = c.nextSibling {
		if c.nodeType == ElementNode {
			if val, ok := c.getAttrRawLocked("id"); ok && val == id {
				return c
			}
			if found := findElementByIDLocked(c, id); found != nil {
				return found
			}
		}
	}
	return nil
}

// Node represents a node in a Document's authoritative DOM tree.
type Node struct {
	key         NodeKey
	nodeType    NodeType
	tag         string
	data        string
	owner       *Document
	parent      *Node
	firstChild  *Node
	lastChild   *Node
	prevSibling *Node
	nextSibling *Node
	attrs       []attr
	inert       bool
	hostData    any
}

// HostData returns the wrapper cached by this document's script runtime.
func (n *Node) HostData() any {
	n.owner.mu.RLock()
	defer n.owner.mu.RUnlock()
	return n.hostData
}

// SetHostData binds the wrapper to the node's lifetime. A detached node and
// its wrapper can be collected together once neither is reachable.
func (n *Node) SetHostData(value any) {
	n.owner.mu.Lock()
	defer n.owner.mu.Unlock()
	n.hostData = value
}

// ClearHostData releases the document's wrapper references on VM disposal.
func (d *Document) ClearHostData() {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, ref := range d.nodes {
		if n := ref.Value(); n != nil {
			n.hostData = nil
		}
	}
}

// Key returns the node's immutable, document-scoped handle.
func (n *Node) Key() NodeKey { return n.key }

// Type returns the node's immutable NodeType.
func (n *Node) Type() NodeType { return n.nodeType }

// Tag returns the lowercase tag name for ElementNode, or "" for other node types.
func (n *Node) Tag() string { return n.tag }

// OwnerDocument returns the Document that owns this node.
func (n *Node) OwnerDocument() *Document { return n.owner }

// Inert reports whether this node is marked inert (e.g. a <script> inserted via InnerHTML).
func (n *Node) Inert() bool {
	n.owner.mu.RLock()
	defer n.owner.mu.RUnlock()
	return n.inert
}

// Connected reports whether this node is currently attached to its owning Document's root tree.
func (n *Node) Connected() bool {
	n.owner.mu.RLock()
	defer n.owner.mu.RUnlock()
	for cur := n; cur != nil; cur = cur.parent {
		if cur == n.owner.root {
			return true
		}
	}
	return false
}

// Parent returns the parent node, or nil if detached or root.
func (n *Node) Parent() *Node {
	n.owner.mu.RLock()
	defer n.owner.mu.RUnlock()
	return n.parent
}

// FirstChild returns the first direct child node, or nil.
func (n *Node) FirstChild() *Node {
	n.owner.mu.RLock()
	defer n.owner.mu.RUnlock()
	return n.firstChild
}

// LastChild returns the last direct child node, or nil.
func (n *Node) LastChild() *Node {
	n.owner.mu.RLock()
	defer n.owner.mu.RUnlock()
	return n.lastChild
}

// NextSibling returns the next sibling node, or nil.
func (n *Node) NextSibling() *Node {
	n.owner.mu.RLock()
	defer n.owner.mu.RUnlock()
	return n.nextSibling
}

// PrevSibling returns the previous sibling node, or nil.
func (n *Node) PrevSibling() *Node {
	n.owner.mu.RLock()
	defer n.owner.mu.RUnlock()
	return n.prevSibling
}

// ChildNodes returns a snapshot slice of all direct child nodes (including text and comments).
func (n *Node) ChildNodes() []*Node {
	n.owner.mu.RLock()
	defer n.owner.mu.RUnlock()
	var out []*Node
	for c := n.firstChild; c != nil; c = c.nextSibling {
		out = append(out, c)
	}
	return out
}

// Children returns a snapshot slice of direct ElementNode children only.
func (n *Node) Children() []*Node {
	n.owner.mu.RLock()
	defer n.owner.mu.RUnlock()
	var out []*Node
	for c := n.firstChild; c != nil; c = c.nextSibling {
		if c.nodeType == ElementNode {
			out = append(out, c)
		}
	}
	return out
}

// QuerySelector finds the first descendant element of n matching selector.
func (n *Node) QuerySelector(selector string) (*Node, error) {
	return QuerySelector(n, selector)
}

// QuerySelectorAll returns a static slice of all descendant elements of n matching selector.
func (n *Node) QuerySelectorAll(selector string) ([]*Node, error) {
	return QuerySelectorAll(n, selector)
}

// Matches reports whether n matches selector.
func (n *Node) Matches(selector string) (bool, error) {
	return Matches(n, selector)
}

// AppendChild appends child to the end of n's children.
// If child is already attached elsewhere, it is moved (not copied).
// If child is a DocumentFragmentNode, its children are moved atomically.
func (n *Node) AppendChild(child *Node) (*Node, error) {
	return n.InsertBefore(child, nil)
}

// InsertBefore inserts newChild before refChild (or at the end if refChild is nil).
// Validation happens before any tree state or Document.Revision is modified.
func (n *Node) InsertBefore(newChild, refChild *Node) (*Node, error) {
	d := n.owner
	d.mu.Lock()
	defer d.mu.Unlock()

	if err := d.validateInsertLocked(n, newChild, refChild); err != nil {
		return nil, err
	}

	if newChild == refChild {
		return newChild, nil
	}

	if newChild.nodeType == DocumentFragmentNode {
		added := d.drainFragmentLocked(newChild)
		if len(added) > 0 {
			for _, c := range added {
				d.linkChildLocked(n, c, refChild)
			}
			d.revision++
			d.notifyChildListLocked(n, added, nil)
		}
		return newChild, nil
	}

	if oldParent := newChild.parent; oldParent != nil {
		d.unlinkChildLocked(oldParent, newChild)
		d.notifyChildListLocked(oldParent, nil, []*Node{newChild})
	}
	d.linkChildLocked(n, newChild, refChild)
	d.revision++
	d.notifyChildListLocked(n, []*Node{newChild}, nil)
	return newChild, nil
}

// ReplaceChild replaces oldChild with newChild within n's children and returns oldChild.
func (n *Node) ReplaceChild(newChild, oldChild *Node) (*Node, error) {
	d := n.owner
	d.mu.Lock()
	defer d.mu.Unlock()

	if oldChild == nil || oldChild.parent != n {
		return nil, ErrNotFound
	}
	if err := d.validateChildForParentLocked(n, newChild); err != nil {
		return nil, err
	}
	if newChild == oldChild {
		return oldChild, nil
	}

	ref := oldChild.nextSibling
	if ref == newChild {
		ref = newChild.nextSibling
	}

	if newChild.nodeType == DocumentFragmentNode {
		added := d.drainFragmentLocked(newChild)
		d.unlinkChildLocked(n, oldChild)
		for _, c := range added {
			d.linkChildLocked(n, c, ref)
		}
		d.revision++
		d.notifyChildListLocked(n, added, []*Node{oldChild})
		return oldChild, nil
	}

	if oldParent := newChild.parent; oldParent != nil && oldParent != n {
		d.unlinkChildLocked(oldParent, newChild)
		d.notifyChildListLocked(oldParent, nil, []*Node{newChild})
	} else if oldParent == n {
		d.unlinkChildLocked(n, newChild)
	}

	d.unlinkChildLocked(n, oldChild)
	d.linkChildLocked(n, newChild, ref)
	d.revision++
	d.notifyChildListLocked(n, []*Node{newChild}, []*Node{oldChild})
	return oldChild, nil
}

// RemoveChild detaches child from n and returns it.
// The detached node retains its NodeKey, children, attributes, and text content.
func (n *Node) RemoveChild(child *Node) (*Node, error) {
	d := n.owner
	d.mu.Lock()
	defer d.mu.Unlock()

	if child == nil || child.parent != n {
		return nil, ErrNotFound
	}
	d.unlinkChildLocked(n, child)
	d.revision++
	d.notifyChildListLocked(n, nil, []*Node{child})
	return child, nil
}

// Remove detaches n from its parent if it has one.
func (n *Node) Remove() {
	d := n.owner
	d.mu.Lock()
	defer d.mu.Unlock()

	p := n.parent
	if p == nil {
		return
	}
	d.unlinkChildLocked(p, n)
	d.revision++
	d.notifyChildListLocked(p, nil, []*Node{n})
}

func (n *Node) canHaveChildren() bool {
	return n.nodeType == DocumentNode || n.nodeType == ElementNode || n.nodeType == DocumentFragmentNode
}

func (d *Document) validateChildForParentLocked(parent, child *Node) error {
	if child == nil {
		return ErrInvalidNode
	}
	if child.owner != d {
		return ErrWrongDocument
	}
	if !parent.canHaveChildren() {
		return ErrUnsupportedMutation
	}
	if child.nodeType == DocumentNode {
		return ErrHierarchyCycle
	}
	if isInclusiveAncestorLocked(child, parent) {
		return ErrHierarchyCycle
	}
	return nil
}

func (d *Document) validateInsertLocked(parent, child, ref *Node) error {
	if err := d.validateChildForParentLocked(parent, child); err != nil {
		return err
	}
	if ref != nil && ref.parent != parent {
		return ErrNotFound
	}
	return nil
}

func isInclusiveAncestorLocked(ancestor, node *Node) bool {
	for cur := node; cur != nil; cur = cur.parent {
		if cur == ancestor {
			return true
		}
	}
	return false
}

func (d *Document) drainFragmentLocked(frag *Node) []*Node {
	var children []*Node
	for c := frag.firstChild; c != nil; {
		next := c.nextSibling
		c.parent = nil
		c.prevSibling = nil
		c.nextSibling = nil
		children = append(children, c)
		c = next
	}
	frag.firstChild = nil
	frag.lastChild = nil
	if len(children) > 0 {
		d.notifyChildListLocked(frag, nil, children)
	}
	return children
}

func (d *Document) linkChildLocked(parent, child, ref *Node) {
	child.parent = parent
	if ref == nil {
		child.prevSibling = parent.lastChild
		child.nextSibling = nil
		if parent.lastChild != nil {
			parent.lastChild.nextSibling = child
		} else {
			parent.firstChild = child
		}
		parent.lastChild = child
		return
	}
	child.nextSibling = ref
	child.prevSibling = ref.prevSibling
	if ref.prevSibling != nil {
		ref.prevSibling.nextSibling = child
	} else {
		parent.firstChild = child
	}
	ref.prevSibling = child
}

func (d *Document) unlinkChildLocked(parent, child *Node) {
	if child.prevSibling != nil {
		child.prevSibling.nextSibling = child.nextSibling
	} else {
		parent.firstChild = child.nextSibling
	}
	if child.nextSibling != nil {
		child.nextSibling.prevSibling = child.prevSibling
	} else {
		parent.lastChild = child.prevSibling
	}
	child.parent = nil
	child.prevSibling = nil
	child.nextSibling = nil
}

// TextContent returns the node's text data (for TextNode/CommentNode) or the
// concatenation of all descendant TextNode data in tree order.
func (n *Node) TextContent() string {
	n.owner.mu.RLock()
	defer n.owner.mu.RUnlock()

	if n.nodeType == TextNode || n.nodeType == CommentNode {
		return n.data
	}
	var sb strings.Builder
	collectTextLocked(n, &sb)
	return sb.String()
}

func collectTextLocked(n *Node, sb *strings.Builder) {
	for c := n.firstChild; c != nil; c = c.nextSibling {
		switch c.nodeType {
		case TextNode:
			sb.WriteString(c.data)
		case ElementNode, DocumentFragmentNode, DocumentNode:
			collectTextLocked(c, sb)
		}
	}
}

// SetTextContent replaces the text data of a TextNode/CommentNode, or replaces
// all children of an ElementNode/DocumentFragmentNode with a single literal
// TextNode (or removes all children when s == ""). HTML is never parsed.
func (n *Node) SetTextContent(s string) {
	d := n.owner
	d.mu.Lock()
	defer d.mu.Unlock()

	if n.nodeType == TextNode || n.nodeType == CommentNode {
		oldVal := n.data
		n.data = s
		d.revision++
		d.notifyCharacterDataLocked(n, oldVal)
		return
	}
	if n.nodeType != ElementNode && n.nodeType != DocumentFragmentNode {
		return
	}

	var removed []*Node
	for c := n.firstChild; c != nil; {
		next := c.nextSibling
		d.unlinkChildLocked(n, c)
		removed = append(removed, c)
		c = next
	}

	var added []*Node
	if s != "" {
		t := d.allocNodeLocked(TextNode, "", s)
		d.linkChildLocked(n, t, nil)
		added = []*Node{t}
	}
	if len(removed) > 0 || len(added) > 0 {
		d.revision++
		d.notifyChildListLocked(n, added, removed)
	}
}

// InnerHTML serializes all direct and descendant children of n to HTML.
func (n *Node) InnerHTML() string {
	n.owner.mu.RLock()
	defer n.owner.mu.RUnlock()

	var buf bytes.Buffer
	for c := n.firstChild; c != nil; c = c.nextSibling {
		if hn := exportHTMLNodeLocked(c, nil); hn != nil {
			_ = html.Render(&buf, hn)
		}
	}
	return buf.String()
}

// SetInnerHTML parses s as an HTML fragment in n's element context, marks any
// inserted <script> elements as inert, and replaces n's children atomically.
func (n *Node) SetInnerHTML(s string) error {
	if n.nodeType != ElementNode && n.nodeType != DocumentFragmentNode {
		return ErrUnsupportedMutation
	}

	ctxTag := n.tag
	if ctxTag == "" {
		ctxTag = "div"
	}
	ctxNode := &html.Node{
		Type:     html.ElementNode,
		DataAtom: atom.Lookup([]byte(ctxTag)),
		Data:     ctxTag,
	}
	parsedNodes, err := html.ParseFragment(strings.NewReader(s), ctxNode)
	if err != nil {
		return err
	}

	d := n.owner
	d.mu.Lock()
	defer d.mu.Unlock()

	var removed []*Node
	for c := n.firstChild; c != nil; {
		next := c.nextSibling
		d.unlinkChildLocked(n, c)
		removed = append(removed, c)
		c = next
	}

	var added []*Node
	for _, hn := range parsedNodes {
		if child := d.importHTMLNodeLocked(hn, true); child != nil {
			d.linkChildLocked(n, child, nil)
			added = append(added, child)
		}
	}

	if len(removed) > 0 || len(added) > 0 {
		d.revision++
		d.notifyChildListLocked(n, added, removed)
	}
	return nil
}

// GetAttribute returns the attribute value and true if present, or ("", false)
// if absent (distinguishing missing attributes from empty/boolean attributes).
func (n *Node) GetAttribute(name string) (string, bool) {
	n.owner.mu.RLock()
	defer n.owner.mu.RUnlock()
	return n.getAttrRawLocked(strings.ToLower(name))
}

// HasAttribute reports whether the named attribute is present on n.
func (n *Node) HasAttribute(name string) bool {
	_, ok := n.GetAttribute(name)
	return ok
}

// SetAttribute sets or updates the named attribute on n.
func (n *Node) SetAttribute(name, val string) {
	d := n.owner
	d.mu.Lock()
	defer d.mu.Unlock()
	n.setAttributeLocked(strings.ToLower(name), val)
}

// RemoveAttribute removes the named attribute from n if present.
func (n *Node) RemoveAttribute(name string) {
	d := n.owner
	d.mu.Lock()
	defer d.mu.Unlock()
	n.removeAttributeLocked(strings.ToLower(name))
}

// ID returns the element's id attribute value, or "".
func (n *Node) ID() string {
	v, _ := n.GetAttribute("id")
	return v
}

// SetID sets the element's id attribute.
func (n *Node) SetID(id string) {
	n.SetAttribute("id", id)
}

func (n *Node) getAttrRawLocked(lowerName string) (string, bool) {
	for _, a := range n.attrs {
		if a.name == lowerName {
			return a.value, true
		}
	}
	return "", false
}

func (n *Node) setAttrRawLocked(lowerName, val string) (oldVal string, existed bool) {
	for i := range n.attrs {
		if n.attrs[i].name == lowerName {
			oldVal = n.attrs[i].value
			n.attrs[i].value = val
			return oldVal, true
		}
	}
	n.attrs = append(n.attrs, attr{name: lowerName, value: val})
	return "", false
}

func (n *Node) setAttributeLocked(lowerName, val string) {
	oldVal, existed := n.setAttrRawLocked(lowerName, val)
	n.owner.revision++
	n.owner.notifyAttributeLocked(n, lowerName, oldVal, existed)
}

func (n *Node) removeAttributeLocked(lowerName string) {
	for i := range n.attrs {
		if n.attrs[i].name == lowerName {
			oldVal := n.attrs[i].value
			n.attrs = append(n.attrs[:i], n.attrs[i+1:]...)
			n.owner.revision++
			n.owner.notifyAttributeLocked(n, lowerName, oldVal, true)
			return
		}
	}
}

// ClassList provides DOMTokenList operations backed by a Node's class attribute.
type ClassList struct {
	node *Node
}

// ClassList returns a ClassList view over n's class attribute.
func (n *Node) ClassList() *ClassList {
	return &ClassList{node: n}
}

func validateClassToken(token string) error {
	if token == "" {
		return ErrInvalidToken
	}
	for i := 0; i < len(token); i++ {
		if isASCIIWhitespace(token[i]) {
			return ErrInvalidToken
		}
	}
	return nil
}

func isASCIIWhitespace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\f' || b == '\r'
}

func parseClassTokens(raw string) []string {
	var tokens []string
	seen := make(map[string]struct{})
	i := 0
	for i < len(raw) {
		for i < len(raw) && isASCIIWhitespace(raw[i]) {
			i++
		}
		start := i
		for i < len(raw) && !isASCIIWhitespace(raw[i]) {
			i++
		}
		if start < i {
			tok := raw[start:i]
			if _, ok := seen[tok]; !ok {
				seen[tok] = struct{}{}
				tokens = append(tokens, tok)
			}
		}
	}
	return tokens
}

// Contains reports whether token is present in the element's class list.
func (cl *ClassList) Contains(token string) bool {
	if validateClassToken(token) != nil {
		return false
	}
	cl.node.owner.mu.RLock()
	defer cl.node.owner.mu.RUnlock()
	raw, ok := cl.node.getAttrRawLocked("class")
	if !ok {
		return false
	}
	for _, t := range parseClassTokens(raw) {
		if t == token {
			return true
		}
	}
	return false
}

// Add adds one or more tokens to the element's class list, deduplicating tokens
// and reflecting immediately to the class attribute. Returns ErrInvalidToken if
// any token is empty or contains whitespace (without modifying the node).
func (cl *ClassList) Add(tokens ...string) error {
	for _, tok := range tokens {
		if err := validateClassToken(tok); err != nil {
			return err
		}
	}
	d := cl.node.owner
	d.mu.Lock()
	defer d.mu.Unlock()

	raw, _ := cl.node.getAttrRawLocked("class")
	existing := parseClassTokens(raw)
	seen := make(map[string]struct{}, len(existing))
	for _, t := range existing {
		seen[t] = struct{}{}
	}
	for _, tok := range tokens {
		if _, ok := seen[tok]; !ok {
			seen[tok] = struct{}{}
			existing = append(existing, tok)
		}
	}
	cl.node.setAttributeLocked("class", strings.Join(existing, " "))
	return nil
}

// Remove removes one or more tokens from the element's class list and reflects
// immediately to the class attribute.
func (cl *ClassList) Remove(tokens ...string) error {
	for _, tok := range tokens {
		if err := validateClassToken(tok); err != nil {
			return err
		}
	}
	d := cl.node.owner
	d.mu.Lock()
	defer d.mu.Unlock()

	raw, ok := cl.node.getAttrRawLocked("class")
	if !ok {
		return nil
	}
	toRemove := make(map[string]struct{}, len(tokens))
	for _, tok := range tokens {
		toRemove[tok] = struct{}{}
	}
	existing := parseClassTokens(raw)
	kept := existing[:0]
	for _, t := range existing {
		if _, rm := toRemove[t]; !rm {
			kept = append(kept, t)
		}
	}
	cl.node.setAttributeLocked("class", strings.Join(kept, " "))
	return nil
}

// Toggle toggles token in the class list. When force is provided, force[0]==true
// ensures the token is present and force[0]==false ensures it is absent.
func (cl *ClassList) Toggle(token string, force ...bool) (bool, error) {
	if err := validateClassToken(token); err != nil {
		return false, err
	}
	d := cl.node.owner
	d.mu.Lock()
	defer d.mu.Unlock()

	raw, _ := cl.node.getAttrRawLocked("class")
	existing := parseClassTokens(raw)
	idx := -1
	for i, t := range existing {
		if t == token {
			idx = i
			break
		}
	}
	present := idx >= 0

	if len(force) > 0 {
		want := force[0]
		if want {
			if !present {
				existing = append(existing, token)
				cl.node.setAttributeLocked("class", strings.Join(existing, " "))
			}
			return true, nil
		}
		if present {
			existing = append(existing[:idx], existing[idx+1:]...)
			cl.node.setAttributeLocked("class", strings.Join(existing, " "))
		}
		return false, nil
	}

	if present {
		existing = append(existing[:idx], existing[idx+1:]...)
		cl.node.setAttributeLocked("class", strings.Join(existing, " "))
		return false, nil
	}
	existing = append(existing, token)
	cl.node.setAttributeLocked("class", strings.Join(existing, " "))
	return true, nil
}

// InlineStyle provides inline CSS property access reflected to/from the style attribute.
type InlineStyle struct {
	node *Node
}

// Style returns an InlineStyle view over n's style attribute.
func (n *Node) Style() *InlineStyle {
	return &InlineStyle{node: n}
}

type styleDecl struct {
	name  string
	value string
}

func parseInlineStyle(raw string) []styleDecl {
	var decls []styleDecl
	for _, part := range strings.Split(raw, ";") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		colon := strings.IndexByte(part, ':')
		if colon <= 0 {
			continue
		}
		name := strings.ToLower(strings.TrimSpace(part[:colon]))
		val := strings.TrimSpace(part[colon+1:])
		if name == "" || val == "" {
			continue
		}
		updated := false
		for i := range decls {
			if decls[i].name == name {
				decls[i].value = val
				updated = true
				break
			}
		}
		if !updated {
			decls = append(decls, styleDecl{name: name, value: val})
		}
	}
	return decls
}

func serializeInlineStyle(decls []styleDecl) string {
	if len(decls) == 0 {
		return ""
	}
	var sb strings.Builder
	for i, decl := range decls {
		if i > 0 {
			sb.WriteString("; ")
		}
		sb.WriteString(decl.name)
		sb.WriteString(": ")
		sb.WriteString(decl.value)
	}
	return sb.String()
}

// Properties returns a copy of the inline declarations.
func (s *InlineStyle) Properties() map[string]string {
	out := make(map[string]string)
	for _, decl := range parseInlineStyle(s.CSSText()) {
		out[decl.name] = decl.value
	}
	return out
}

// GetProperty returns the value of the named inline CSS property, or "".
func (s *InlineStyle) GetProperty(name string) string {
	lower := strings.ToLower(strings.TrimSpace(name))
	if lower == "" {
		return ""
	}
	s.node.owner.mu.RLock()
	defer s.node.owner.mu.RUnlock()
	raw, ok := s.node.getAttrRawLocked("style")
	if !ok {
		return ""
	}
	for _, decl := range parseInlineStyle(raw) {
		if decl.name == lower {
			return decl.value
		}
	}
	return ""
}

// SetProperty sets or updates an inline CSS property and reflects it to the style attribute.
// Setting an empty value removes the property.
func (s *InlineStyle) SetProperty(name, value string) {
	lower := strings.ToLower(strings.TrimSpace(name))
	val := strings.TrimSpace(value)
	if lower == "" {
		return
	}
	if val == "" {
		s.RemoveProperty(lower)
		return
	}
	d := s.node.owner
	d.mu.Lock()
	defer d.mu.Unlock()

	raw, _ := s.node.getAttrRawLocked("style")
	decls := parseInlineStyle(raw)
	updated := false
	for i := range decls {
		if decls[i].name == lower {
			decls[i].value = val
			updated = true
			break
		}
	}
	if !updated {
		decls = append(decls, styleDecl{name: lower, value: val})
	}
	s.node.setAttributeLocked("style", serializeInlineStyle(decls))
}

// RemoveProperty removes an inline CSS property and reflects the change to the style attribute.
func (s *InlineStyle) RemoveProperty(name string) {
	lower := strings.ToLower(strings.TrimSpace(name))
	if lower == "" {
		return
	}
	d := s.node.owner
	d.mu.Lock()
	defer d.mu.Unlock()

	raw, ok := s.node.getAttrRawLocked("style")
	if !ok {
		return
	}
	decls := parseInlineStyle(raw)
	found := false
	kept := decls[:0]
	for _, decl := range decls {
		if decl.name == lower {
			found = true
			continue
		}
		kept = append(kept, decl)
	}
	if !found {
		return
	}
	if len(kept) == 0 {
		s.node.removeAttributeLocked("style")
	} else {
		s.node.setAttributeLocked("style", serializeInlineStyle(kept))
	}
}

// CSSText returns the normalized inline style declaration text.
func (s *InlineStyle) CSSText() string {
	s.node.owner.mu.RLock()
	defer s.node.owner.mu.RUnlock()
	raw, ok := s.node.getAttrRawLocked("style")
	if !ok {
		return ""
	}
	return serializeInlineStyle(parseInlineStyle(raw))
}
