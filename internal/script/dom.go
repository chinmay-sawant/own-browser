package script

import (
	"context"
	"errors"
	"strings"

	"github.com/chinmay-sawant/own-browser/internal/document"
	"github.com/chinmay-sawant/own-browser/internal/loop"
	"github.com/hajimehoshi/ekuma"
)

func (r *Runtime) installDOM(ctx context.Context, global ekuma.Value) error {
	objCtor, err := global.Get(ctx, "Object")
	if err != nil {
		return err
	}
	r.objectCreate, err = objCtor.Get(ctx, "create")
	if err != nil {
		return err
	}
	defineProp, err := objCtor.Get(ctx, "defineProperty")
	if err != nil {
		return err
	}

	proto := r.vm.ValueOf(map[string]any{})
	r.nodeProto = proto

	defAccessor := func(target ekuma.Value, name string, getter, setter ekuma.Func) error {
		desc := map[string]any{
			"configurable": true,
			"enumerable":   true,
		}
		if getter != nil {
			desc["get"] = r.vm.FuncOf("get "+name, getter)
		}
		if setter != nil {
			desc["set"] = r.vm.FuncOf("set "+name, setter)
		}
		_, err := defineProp.Invoke(ctx, target, name, desc)
		return err
	}

	// Node / Element properties on nodeProto.
	if err := defAccessor(proto, "id", r.nodeGetID, r.mutator(r.nodeSetID)); err != nil {
		return err
	}
	if err := defAccessor(proto, "textContent", r.nodeGetTextContent, r.mutator(r.nodeSetTextContent)); err != nil {
		return err
	}
	if err := defAccessor(proto, "innerHTML", r.nodeGetInnerHTML, r.mutator(r.nodeSetInnerHTML)); err != nil {
		return err
	}
	if err := defAccessor(proto, "children", r.nodeGetChildren, nil); err != nil {
		return err
	}
	if err := defAccessor(proto, "childNodes", r.nodeGetChildNodes, nil); err != nil {
		return err
	}
	if err := defAccessor(proto, "firstChild", r.nodeGetFirstChild, nil); err != nil {
		return err
	}
	if err := defAccessor(proto, "lastChild", r.nodeGetLastChild, nil); err != nil {
		return err
	}
	if err := defAccessor(proto, "parentNode", r.nodeGetParentNode, nil); err != nil {
		return err
	}
	if err := defAccessor(proto, "nextSibling", r.nodeGetNextSibling, nil); err != nil {
		return err
	}
	if err := defAccessor(proto, "previousSibling", r.nodeGetPrevSibling, nil); err != nil {
		return err
	}
	if err := defAccessor(proto, "tagName", r.nodeGetTagName, nil); err != nil {
		return err
	}
	if err := defAccessor(proto, "nodeType", r.nodeGetNodeType, nil); err != nil {
		return err
	}
	if err := defAccessor(proto, "nodeName", r.nodeGetNodeName, nil); err != nil {
		return err
	}
	if err := defAccessor(proto, "localName", r.nodeGetLocalName, nil); err != nil {
		return err
	}
	if err := defAccessor(proto, "namespaceURI", r.nodeGetNamespaceURI, nil); err != nil {
		return err
	}
	if err := defAccessor(proto, "nodeValue", r.nodeGetNodeValue, r.mutator(r.nodeSetNodeValue)); err != nil {
		return err
	}
	if err := defAccessor(proto, "data", r.nodeGetData, r.mutator(r.nodeSetData)); err != nil {
		return err
	}
	if err := defAccessor(proto, "isConnected", r.nodeGetIsConnected, nil); err != nil {
		return err
	}
	if err := defAccessor(proto, "parentElement", r.nodeGetParentElement, nil); err != nil {
		return err
	}
	if err := defAccessor(proto, "firstElementChild", r.nodeGetFirstElementChild, nil); err != nil {
		return err
	}
	if err := defAccessor(proto, "lastElementChild", r.nodeGetLastElementChild, nil); err != nil {
		return err
	}
	if err := defAccessor(proto, "nextElementSibling", r.nodeGetNextElementSibling, nil); err != nil {
		return err
	}
	if err := defAccessor(proto, "previousElementSibling", r.nodeGetPrevElementSibling, nil); err != nil {
		return err
	}
	if err := defAccessor(proto, "childElementCount", r.nodeGetChildElementCount, nil); err != nil {
		return err
	}
	if err := defAccessor(proto, "outerHTML", r.nodeGetOuterHTML, r.mutator(r.nodeSetOuterHTML)); err != nil {
		return err
	}

	// Node / Element methods on nodeProto.
	methods := map[string]ekuma.Func{
		"appendChild":             r.mutator(r.nodeAppendChild),
		"insertBefore":            r.mutator(r.nodeInsertBefore),
		"replaceChild":            r.mutator(r.nodeReplaceChild),
		"removeChild":             r.mutator(r.nodeRemoveChild),
		"remove":                  r.mutator(r.nodeRemove),
		"getAttribute":            r.nodeGetAttribute,
		"setAttribute":            r.mutator(r.nodeSetAttribute),
		"removeAttribute":         r.mutator(r.nodeRemoveAttribute),
		"hasAttribute":            r.nodeHasAttribute,
		"hasAttributes":           r.nodeHasAttributes,
		"getAttributeNames":       r.nodeGetAttributeNames,
		"toggleAttribute":         r.mutator(r.nodeToggleAttribute),
		"setAttributeNS":          r.mutator(r.nodeSetAttributeNS),
		"getAttributeNS":          r.nodeGetAttributeNS,
		"removeAttributeNS":       r.mutator(r.nodeRemoveAttributeNS),
		"querySelector":           r.nodeQuerySelector,
		"querySelectorAll":        r.nodeQuerySelectorAll,
		"matches":                 r.nodeMatches,
		"closest":                 r.nodeClosest,
		"getElementsByTagName":    r.nodeGetElementsByTagName,
		"getElementsByClassName":  r.nodeGetElementsByClassName,
		"contains":                r.nodeContains,
		"cloneNode":               r.nodeCloneNode,
		"compareDocumentPosition": r.nodeCompareDocumentPosition,
		"hasChildNodes":           r.nodeHasChildNodes,
		"insertAdjacentHTML":      r.mutator(r.nodeInsertAdjacentHTML),
		"insertAdjacentElement":   r.mutator(r.nodeInsertAdjacentElement),
		"insertAdjacentText":      r.mutator(r.nodeInsertAdjacentText),
		"addEventListener":        r.nodeAddEventListener,
		"removeEventListener":     r.nodeRemoveEventListener,
		"dispatchEvent":           r.nodeDispatchEvent,
	}
	for name, fn := range methods {
		if err := proto.Set(ctx, name, r.vm.FuncOf(name, fn)); err != nil {
			return err
		}
	}

	// Build the document host object.
	docObj, err := r.wrapNode(ctx, r.doc.Root())
	if err != nil {
		return err
	}
	for name, fn := range map[string]ekuma.Value{
		"getElementById":         r.vm.FuncOf("getElementById", r.docGetElementById),
		"createElement":          r.vm.FuncOf("createElement", r.docCreateElement),
		"createElementNS":        r.vm.FuncOf("createElementNS", r.docCreateElementNS),
		"createTextNode":         r.vm.FuncOf("createTextNode", r.docCreateTextNode),
		"createComment":          r.vm.FuncOf("createComment", r.docCreateComment),
		"createDocumentFragment": r.vm.FuncOf("createDocumentFragment", r.docCreateDocumentFragment),
		"getElementsByName":      r.vm.FuncOf("getElementsByName", r.docGetElementsByName),
	} {
		if err := docObj.Set(ctx, name, fn); err != nil {
			return err
		}
	}

	if err := defAccessor(docObj, "body", func(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
		return r.wrapNode(ctx, r.doc.Body())
	}, nil); err != nil {
		return err
	}
	if err := defAccessor(docObj, "head", func(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
		return r.wrapNode(ctx, r.doc.Head())
	}, nil); err != nil {
		return err
	}
	if err := defAccessor(docObj, "documentElement", func(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
		return r.wrapNode(ctx, r.doc.DocumentElement())
	}, nil); err != nil {
		return err
	}
	if err := defAccessor(docObj, "title", r.docGetTitle, r.mutator(r.docSetTitle)); err != nil {
		return err
	}
	if err := defAccessor(docObj, "readyState", func(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
		if q := r.page.scripts; q != nil {
			if !q.parsed {
				return "loading", nil
			}
			if !r.ScriptsDone() {
				return "interactive", nil
			}
		}
		return "complete", nil
	}, nil); err != nil {
		return err
	}
	if err := defAccessor(docObj, "visibilityState", func(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
		return "visible", nil
	}, nil); err != nil {
		return err
	}
	if err := defAccessor(docObj, "hidden", func(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
		return false, nil
	}, nil); err != nil {
		return err
	}
	if err := defAccessor(docObj, "currentScript", func(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
		return r.wrapNode(ctx, r.currentScript)
	}, nil); err != nil {
		return err
	}
	if err := defAccessor(docObj, "defaultView", func(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
		return r.vm.Global(), nil
	}, nil); err != nil {
		return err
	}

	if err := global.Set(ctx, "document", docObj); err != nil {
		return err
	}
	return r.installBrowser(ctx)
}

func (r *Runtime) wrapNode(ctx context.Context, n *document.Node) (ekuma.Value, error) {
	if n == nil {
		return ekuma.Null(), nil
	}
	if host, ok := n.HostData().(*eventTarget); ok {
		return host.wrapper, nil
	}
	obj, err := r.objectCreate.Invoke(ctx, r.nodeProto)
	if err != nil {
		return ekuma.Undefined(), err
	}
	obj.SetHostData(n)
	n.SetHostData(&eventTarget{wrapper: obj})
	return obj, nil
}

func (r *Runtime) wrapNodeSlice(ctx context.Context, nodes []*document.Node) (any, error) {
	out := make([]any, len(nodes))
	for i, n := range nodes {
		w, err := r.wrapNode(ctx, n)
		if err != nil {
			return nil, err
		}
		out[i] = w
	}
	return out, nil
}

func unwrapNode(v ekuma.Value) (*document.Node, bool) {
	if v.IsNull() || v.IsUndefined() {
		return nil, false
	}
	n, ok := v.HostData().(*document.Node)
	return n, ok && n != nil
}

func requireThisNode(this ekuma.Value) (*document.Node, error) {
	n, ok := unwrapNode(this)
	if !ok {
		return nil, errors.New("illegal invocation: receiver is not a DOM node")
	}
	return n, nil
}

func (r *Runtime) nodeBySerial(serial loop.NodeID) *document.Node {
	if serial == 0 {
		return nil
	}
	n, ok := r.doc.NodeByKey(document.NodeKey{
		Document: r.doc.ID(),
		Serial:   uint64(serial),
	})
	if !ok {
		return nil
	}
	return n
}

// --- document methods ---

func (r *Runtime) docGetElementById(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
	if len(args) < 1 {
		return nil, nil
	}
	n := r.doc.GetElementByID(formatJSValue(args[0]))
	return r.wrapNode(ctx, n)
}

func (r *Runtime) docCreateElement(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
	if len(args) < 1 {
		return nil, errors.New("createElement requires a tag name")
	}
	return r.wrapNode(ctx, r.doc.CreateElement(formatJSValue(args[0])))
}

func (r *Runtime) docCreateTextNode(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
	data := ""
	if len(args) >= 1 {
		data = formatJSValue(args[0])
	}
	return r.wrapNode(ctx, r.doc.CreateTextNode(data))
}

func (r *Runtime) docCreateDocumentFragment(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
	return r.wrapNode(ctx, r.doc.CreateDocumentFragment())
}

func (r *Runtime) docCreateComment(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
	data := ""
	if len(args) >= 1 {
		data = formatJSValue(args[0])
	}
	return r.wrapNode(ctx, r.doc.CreateComment(data))
}

func (r *Runtime) docCreateElementNS(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
	if len(args) < 2 {
		return nil, errors.New("createElementNS requires namespace and tag name")
	}
	ns := ""
	if !args[0].IsNull() && !args[0].IsUndefined() {
		ns = formatJSValue(args[0])
	}
	return r.wrapNode(ctx, r.doc.CreateElementNS(ns, formatJSValue(args[1])))
}

func (r *Runtime) docGetElementsByName(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
	if len(args) < 1 {
		return []any{}, nil
	}
	return r.wrapNodeSlice(ctx, r.doc.Root().GetElementsByName(formatJSValue(args[0])))
}

func (r *Runtime) docGetTitle(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
	title, err := r.doc.QuerySelector("title")
	if err != nil || title == nil {
		return "", nil
	}
	return strings.TrimSpace(title.TextContent()), nil
}

func (r *Runtime) docSetTitle(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
	val := ""
	if len(args) >= 1 && !args[0].IsNull() && !args[0].IsUndefined() {
		val = formatJSValue(args[0])
	}
	title, err := r.doc.QuerySelector("title")
	if err != nil {
		return ekuma.Undefined(), nil
	}
	if title == nil {
		head := r.doc.Head()
		if head == nil {
			return ekuma.Undefined(), nil
		}
		title = r.doc.CreateElement("title")
		_, _ = head.AppendChild(title)
	}
	title.SetTextContent(val)
	return ekuma.Undefined(), nil
}

// --- node property getters & setters ---

func (r *Runtime) nodeGetID(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
	n, err := requireThisNode(this)
	if err != nil {
		return nil, err
	}
	return n.ID(), nil
}

func (r *Runtime) nodeSetID(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
	n, err := requireThisNode(this)
	if err != nil {
		return nil, err
	}
	val := ""
	if len(args) >= 1 && !args[0].IsNull() && !args[0].IsUndefined() {
		val = formatJSValue(args[0])
	}
	n.SetID(val)
	return ekuma.Undefined(), nil
}

func (r *Runtime) nodeGetTextContent(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
	n, err := requireThisNode(this)
	if err != nil {
		return nil, err
	}
	return n.TextContent(), nil
}

func (r *Runtime) nodeSetTextContent(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
	n, err := requireThisNode(this)
	if err != nil {
		return nil, err
	}
	val := ""
	if len(args) >= 1 && !args[0].IsNull() && !args[0].IsUndefined() {
		val = formatJSValue(args[0])
	}
	n.SetTextContent(val)
	return ekuma.Undefined(), nil
}

func (r *Runtime) nodeGetInnerHTML(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
	n, err := requireThisNode(this)
	if err != nil {
		return nil, err
	}
	return n.InnerHTML(), nil
}

func (r *Runtime) nodeSetInnerHTML(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
	n, err := requireThisNode(this)
	if err != nil {
		return nil, err
	}
	val := ""
	if len(args) >= 1 && !args[0].IsNull() && !args[0].IsUndefined() {
		val = formatJSValue(args[0])
	}
	if err := n.SetInnerHTML(val); err != nil {
		return nil, err
	}
	r.markScriptsStarted(n)
	return ekuma.Undefined(), nil
}

func (r *Runtime) nodeGetChildren(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
	n, err := requireThisNode(this)
	if err != nil {
		return nil, err
	}
	return r.wrapNodeSlice(ctx, n.Children())
}

func (r *Runtime) nodeGetChildNodes(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
	n, err := requireThisNode(this)
	if err != nil {
		return nil, err
	}
	return r.wrapNodeSlice(ctx, n.ChildNodes())
}

func (r *Runtime) nodeGetFirstChild(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
	n, err := requireThisNode(this)
	if err != nil {
		return nil, err
	}
	return r.wrapNode(ctx, n.FirstChild())
}

func (r *Runtime) nodeGetLastChild(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
	n, err := requireThisNode(this)
	if err != nil {
		return nil, err
	}
	return r.wrapNode(ctx, n.LastChild())
}

func (r *Runtime) nodeGetParentNode(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
	n, err := requireThisNode(this)
	if err != nil {
		return nil, err
	}
	return r.wrapNode(ctx, n.Parent())
}

func (r *Runtime) nodeGetNextSibling(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
	n, err := requireThisNode(this)
	if err != nil {
		return nil, err
	}
	return r.wrapNode(ctx, n.NextSibling())
}

func (r *Runtime) nodeGetPrevSibling(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
	n, err := requireThisNode(this)
	if err != nil {
		return nil, err
	}
	return r.wrapNode(ctx, n.PrevSibling())
}

func (r *Runtime) nodeGetTagName(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
	n, err := requireThisNode(this)
	if err != nil {
		return nil, err
	}
	if n.Type() != document.ElementNode {
		return ekuma.Undefined(), nil
	}
	return strings.ToUpper(n.Tag()), nil
}

func (r *Runtime) nodeGetNodeType(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
	n, err := requireThisNode(this)
	if err != nil {
		return nil, err
	}
	switch n.Type() {
	case document.ElementNode:
		return 1, nil
	case document.TextNode:
		return 3, nil
	case document.CommentNode:
		return 8, nil
	case document.DocumentNode:
		return 9, nil
	case document.DocumentFragmentNode:
		return 11, nil
	default:
		return 0, nil
	}
}

func (r *Runtime) nodeGetNodeName(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
	n, err := requireThisNode(this)
	if err != nil {
		return nil, err
	}
	switch n.Type() {
	case document.ElementNode:
		return strings.ToUpper(n.Tag()), nil
	case document.TextNode:
		return "#text", nil
	case document.CommentNode:
		return "#comment", nil
	case document.DocumentNode:
		return "#document", nil
	case document.DocumentFragmentNode:
		return "#document-fragment", nil
	default:
		return "", nil
	}
}

func (r *Runtime) nodeGetLocalName(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
	n, err := requireThisNode(this)
	if err != nil {
		return nil, err
	}
	if n.Type() != document.ElementNode {
		return ekuma.Undefined(), nil
	}
	return n.Tag(), nil
}

func (r *Runtime) nodeGetNamespaceURI(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
	n, err := requireThisNode(this)
	if err != nil {
		return nil, err
	}
	ns := n.NamespaceURI()
	if ns == "" {
		return nil, nil
	}
	return ns, nil
}

func (r *Runtime) nodeGetNodeValue(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
	n, err := requireThisNode(this)
	if err != nil {
		return nil, err
	}
	if n.Type() == document.TextNode || n.Type() == document.CommentNode {
		return n.TextContent(), nil
	}
	return nil, nil
}

func (r *Runtime) nodeSetNodeValue(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
	n, err := requireThisNode(this)
	if err != nil {
		return nil, err
	}
	if n.Type() != document.TextNode && n.Type() != document.CommentNode {
		return ekuma.Undefined(), nil
	}
	val := ""
	if len(args) >= 1 && !args[0].IsNull() && !args[0].IsUndefined() {
		val = formatJSValue(args[0])
	}
	n.SetTextContent(val)
	return ekuma.Undefined(), nil
}

func (r *Runtime) nodeGetData(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
	n, err := requireThisNode(this)
	if err != nil {
		return nil, err
	}
	if n.Type() == document.TextNode || n.Type() == document.CommentNode {
		return n.TextContent(), nil
	}
	return ekuma.Undefined(), nil
}

func (r *Runtime) nodeSetData(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
	n, err := requireThisNode(this)
	if err != nil {
		return nil, err
	}
	if n.Type() != document.TextNode && n.Type() != document.CommentNode {
		return ekuma.Undefined(), nil
	}
	val := ""
	if len(args) >= 1 && !args[0].IsNull() && !args[0].IsUndefined() {
		val = formatJSValue(args[0])
	}
	n.SetTextContent(val)
	return ekuma.Undefined(), nil
}

func (r *Runtime) nodeGetIsConnected(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
	n, err := requireThisNode(this)
	if err != nil {
		return nil, err
	}
	return n.Connected(), nil
}

func (r *Runtime) nodeGetParentElement(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
	n, err := requireThisNode(this)
	if err != nil {
		return nil, err
	}
	return r.wrapNode(ctx, n.ParentElement())
}

func (r *Runtime) nodeGetFirstElementChild(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
	n, err := requireThisNode(this)
	if err != nil {
		return nil, err
	}
	return r.wrapNode(ctx, n.FirstElementChild())
}

func (r *Runtime) nodeGetLastElementChild(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
	n, err := requireThisNode(this)
	if err != nil {
		return nil, err
	}
	return r.wrapNode(ctx, n.LastElementChild())
}

func (r *Runtime) nodeGetNextElementSibling(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
	n, err := requireThisNode(this)
	if err != nil {
		return nil, err
	}
	return r.wrapNode(ctx, n.NextElementSibling())
}

func (r *Runtime) nodeGetPrevElementSibling(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
	n, err := requireThisNode(this)
	if err != nil {
		return nil, err
	}
	return r.wrapNode(ctx, n.PrevElementSibling())
}

func (r *Runtime) nodeGetChildElementCount(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
	n, err := requireThisNode(this)
	if err != nil {
		return nil, err
	}
	return n.ChildElementCount(), nil
}

func (r *Runtime) nodeGetOuterHTML(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
	n, err := requireThisNode(this)
	if err != nil {
		return nil, err
	}
	return n.OuterHTML(), nil
}

func (r *Runtime) nodeSetOuterHTML(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
	n, err := requireThisNode(this)
	if err != nil {
		return nil, err
	}
	if n.Parent() == nil {
		return ekuma.Undefined(), nil
	}
	val := ""
	if len(args) >= 1 && !args[0].IsNull() && !args[0].IsUndefined() {
		val = formatJSValue(args[0])
	}
	parent := n.Parent()
	before := scriptsUnder(parent)
	if err := n.InsertAdjacentHTML("afterend", val); err != nil {
		return nil, err
	}
	r.markNewScripts(parent, before)
	n.Remove()
	return ekuma.Undefined(), nil
}

// --- node tree & attribute methods ---

func (r *Runtime) nodeAppendChild(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
	n, err := requireThisNode(this)
	if err != nil {
		return nil, err
	}
	if len(args) < 1 {
		return nil, errors.New("appendChild requires a child node")
	}
	child, ok := unwrapNode(args[0])
	if !ok {
		return nil, document.ErrInvalidNode
	}
	res, err := n.AppendChild(child)
	if err != nil {
		return nil, err
	}
	return r.wrapNode(ctx, res)
}

func (r *Runtime) nodeInsertBefore(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
	n, err := requireThisNode(this)
	if err != nil {
		return nil, err
	}
	if len(args) < 1 {
		return nil, errors.New("insertBefore requires a child node")
	}
	newChild, ok := unwrapNode(args[0])
	if !ok {
		return nil, document.ErrInvalidNode
	}
	var refChild *document.Node
	if len(args) >= 2 && !args[1].IsNull() && !args[1].IsUndefined() {
		refChild, ok = unwrapNode(args[1])
		if !ok {
			return nil, document.ErrInvalidNode
		}
	}
	res, err := n.InsertBefore(newChild, refChild)
	if err != nil {
		return nil, err
	}
	return r.wrapNode(ctx, res)
}

func (r *Runtime) nodeReplaceChild(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
	n, err := requireThisNode(this)
	if err != nil {
		return nil, err
	}
	if len(args) < 2 {
		return nil, errors.New("replaceChild requires newChild and oldChild")
	}
	newChild, ok1 := unwrapNode(args[0])
	oldChild, ok2 := unwrapNode(args[1])
	if !ok1 || !ok2 {
		return nil, document.ErrInvalidNode
	}
	res, err := n.ReplaceChild(newChild, oldChild)
	if err != nil {
		return nil, err
	}
	return r.wrapNode(ctx, res)
}

func (r *Runtime) nodeRemoveChild(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
	n, err := requireThisNode(this)
	if err != nil {
		return nil, err
	}
	if len(args) < 1 {
		return nil, errors.New("removeChild requires a child node")
	}
	child, ok := unwrapNode(args[0])
	if !ok {
		return nil, document.ErrInvalidNode
	}
	res, err := n.RemoveChild(child)
	if err != nil {
		return nil, err
	}
	return r.wrapNode(ctx, res)
}

func (r *Runtime) nodeRemove(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
	n, err := requireThisNode(this)
	if err != nil {
		return nil, err
	}
	n.Remove()
	return ekuma.Undefined(), nil
}

func (r *Runtime) nodeGetAttribute(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
	n, err := requireThisNode(this)
	if err != nil {
		return nil, err
	}
	if len(args) < 1 {
		return nil, nil
	}
	val, ok := n.GetAttribute(formatJSValue(args[0]))
	if !ok {
		return nil, nil
	}
	return val, nil
}

func (r *Runtime) nodeSetAttribute(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
	n, err := requireThisNode(this)
	if err != nil {
		return nil, err
	}
	if len(args) < 2 {
		return nil, errors.New("setAttribute requires name and value")
	}
	n.SetAttribute(formatJSValue(args[0]), formatJSValue(args[1]))
	return ekuma.Undefined(), nil
}

func (r *Runtime) nodeRemoveAttribute(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
	n, err := requireThisNode(this)
	if err != nil {
		return nil, err
	}
	if len(args) >= 1 {
		n.RemoveAttribute(formatJSValue(args[0]))
	}
	return ekuma.Undefined(), nil
}

func (r *Runtime) nodeHasAttribute(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
	n, err := requireThisNode(this)
	if err != nil {
		return nil, err
	}
	if len(args) < 1 {
		return false, nil
	}
	return n.HasAttribute(formatJSValue(args[0])), nil
}

func (r *Runtime) selectorError(ctx context.Context, err error) error {
	if !errors.Is(err, document.ErrInvalidSelector) {
		return err
	}
	ctor, err := r.vm.Global().Get(ctx, "SyntaxError")
	if err != nil {
		return err
	}
	value, err := ctor.New(ctx, "Invalid selector")
	if err != nil {
		return err
	}
	return &ekuma.ScriptError{Value: value}
}

func (r *Runtime) nodeQuerySelector(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
	n, err := requireThisNode(this)
	if err != nil {
		return nil, err
	}
	if len(args) < 1 {
		return nil, errors.New("querySelector requires a selector argument")
	}
	found, err := n.QuerySelector(formatJSValue(args[0]))
	if err != nil {
		return nil, r.selectorError(ctx, err)
	}
	return r.wrapNode(ctx, found)
}

func (r *Runtime) nodeQuerySelectorAll(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
	n, err := requireThisNode(this)
	if err != nil {
		return nil, err
	}
	if len(args) < 1 {
		return nil, errors.New("querySelectorAll requires a selector argument")
	}
	found, err := n.QuerySelectorAll(formatJSValue(args[0]))
	if err != nil {
		return nil, r.selectorError(ctx, err)
	}
	return r.wrapNodeSlice(ctx, found)
}

func (r *Runtime) nodeMatches(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
	n, err := requireThisNode(this)
	if err != nil {
		return nil, err
	}
	if len(args) < 1 {
		return nil, errors.New("matches requires a selector argument")
	}
	match, err := n.Matches(formatJSValue(args[0]))
	return match, r.selectorError(ctx, err)
}

func (r *Runtime) nodeClosest(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
	n, err := requireThisNode(this)
	if err != nil {
		return nil, err
	}
	if len(args) < 1 {
		return nil, errors.New("closest requires a selector argument")
	}
	found, err := n.Closest(formatJSValue(args[0]))
	if err != nil {
		return nil, r.selectorError(ctx, err)
	}
	return r.wrapNode(ctx, found)
}

func (r *Runtime) nodeGetElementsByTagName(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
	n, err := requireThisNode(this)
	if err != nil {
		return nil, err
	}
	if len(args) < 1 {
		return []any{}, nil
	}
	return r.wrapNodeSlice(ctx, n.GetElementsByTagName(formatJSValue(args[0])))
}

func (r *Runtime) nodeGetElementsByClassName(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
	n, err := requireThisNode(this)
	if err != nil {
		return nil, err
	}
	if len(args) < 1 {
		return []any{}, nil
	}
	return r.wrapNodeSlice(ctx, n.GetElementsByClassName(formatJSValue(args[0])))
}

func (r *Runtime) nodeContains(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
	n, err := requireThisNode(this)
	if err != nil {
		return nil, err
	}
	if len(args) < 1 {
		return false, nil
	}
	other, ok := unwrapNode(args[0])
	if !ok {
		return false, nil
	}
	return n.Contains(other), nil
}

func (r *Runtime) nodeCloneNode(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
	n, err := requireThisNode(this)
	if err != nil {
		return nil, err
	}
	deep := false
	if len(args) >= 1 {
		deep = args[0].Truthy()
	}
	return r.wrapNode(ctx, n.CloneNode(deep))
}

func (r *Runtime) nodeCompareDocumentPosition(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
	n, err := requireThisNode(this)
	if err != nil {
		return nil, err
	}
	if len(args) < 1 {
		return nil, errors.New("compareDocumentPosition requires a node argument")
	}
	other, ok := unwrapNode(args[0])
	if !ok {
		return nil, document.ErrInvalidNode
	}
	return int(n.CompareDocumentPosition(other)), nil
}

func (r *Runtime) nodeHasChildNodes(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
	n, err := requireThisNode(this)
	if err != nil {
		return nil, err
	}
	return n.FirstChild() != nil, nil
}

func (r *Runtime) nodeHasAttributes(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
	n, err := requireThisNode(this)
	if err != nil {
		return nil, err
	}
	return n.HasAttributes(), nil
}

func (r *Runtime) nodeGetAttributeNames(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
	n, err := requireThisNode(this)
	if err != nil {
		return nil, err
	}
	names := n.AttributeNames()
	out := make([]any, len(names))
	for i, name := range names {
		out[i] = name
	}
	return out, nil
}

func (r *Runtime) nodeToggleAttribute(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
	n, err := requireThisNode(this)
	if err != nil {
		return nil, err
	}
	if len(args) < 1 {
		return nil, errors.New("toggleAttribute requires an attribute name")
	}
	name := formatJSValue(args[0])
	if len(args) >= 2 && !args[1].IsUndefined() {
		if args[1].Truthy() {
			if !n.HasAttribute(name) {
				n.SetAttribute(name, "")
			}
			return true, nil
		}
		n.RemoveAttribute(name)
		return false, nil
	}
	if n.HasAttribute(name) {
		n.RemoveAttribute(name)
		return false, nil
	}
	n.SetAttribute(name, "")
	return true, nil
}

func (r *Runtime) nodeSetAttributeNS(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
	n, err := requireThisNode(this)
	if err != nil {
		return nil, err
	}
	if len(args) < 3 {
		return nil, errors.New("setAttributeNS requires namespace, name, and value")
	}
	n.SetAttribute(formatJSValue(args[1]), formatJSValue(args[2]))
	return ekuma.Undefined(), nil
}

func (r *Runtime) nodeGetAttributeNS(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
	n, err := requireThisNode(this)
	if err != nil {
		return nil, err
	}
	if len(args) < 2 {
		return nil, nil
	}
	val, ok := n.GetAttribute(formatJSValue(args[1]))
	if !ok {
		return nil, nil
	}
	return val, nil
}

func (r *Runtime) nodeRemoveAttributeNS(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
	n, err := requireThisNode(this)
	if err != nil {
		return nil, err
	}
	if len(args) >= 2 {
		n.RemoveAttribute(formatJSValue(args[1]))
	}
	return ekuma.Undefined(), nil
}

func (r *Runtime) nodeInsertAdjacentHTML(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
	n, err := requireThisNode(this)
	if err != nil {
		return nil, err
	}
	if len(args) < 2 {
		return nil, errors.New("insertAdjacentHTML requires position and html")
	}
	scope := n
	if n.Parent() != nil {
		scope = n.Parent()
	}
	before := scriptsUnder(scope)
	if err := n.InsertAdjacentHTML(formatJSValue(args[0]), formatJSValue(args[1])); err != nil {
		return nil, err
	}
	r.markNewScripts(scope, before)
	return ekuma.Undefined(), nil
}

func (r *Runtime) nodeInsertAdjacentElement(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
	n, err := requireThisNode(this)
	if err != nil {
		return nil, err
	}
	if len(args) < 2 {
		return nil, errors.New("insertAdjacentElement requires position and element")
	}
	el, ok := unwrapNode(args[1])
	if !ok {
		return nil, document.ErrInvalidNode
	}
	res, err := n.InsertAdjacentElement(formatJSValue(args[0]), el)
	if err != nil {
		return nil, err
	}
	return r.wrapNode(ctx, res)
}

func (r *Runtime) nodeInsertAdjacentText(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
	n, err := requireThisNode(this)
	if err != nil {
		return nil, err
	}
	if len(args) < 2 {
		return nil, errors.New("insertAdjacentText requires position and text")
	}
	pos := strings.ToLower(formatJSValue(args[0]))
	txt := r.doc.CreateTextNode(formatJSValue(args[1]))
	switch pos {
	case "beforebegin":
		if p := n.Parent(); p != nil {
			if _, err := p.InsertBefore(txt, n); err != nil {
				return nil, err
			}
		}
	case "afterbegin":
		if _, err := n.InsertBefore(txt, n.FirstChild()); err != nil {
			return nil, err
		}
	case "beforeend":
		if _, err := n.AppendChild(txt); err != nil {
			return nil, err
		}
	case "afterend":
		if p := n.Parent(); p != nil {
			if _, err := p.InsertBefore(txt, n.NextSibling()); err != nil {
				return nil, err
			}
		}
	default:
		return nil, errors.New("SyntaxError: invalid insertAdjacentText position")
	}
	return ekuma.Undefined(), nil
}

// --- event listener bindings ---

func (r *Runtime) eventTarget(id loop.NodeID) *eventTarget {
	if id == windowID {
		return &r.window
	}
	if n := r.nodeBySerial(id); n != nil {
		host, _ := n.HostData().(*eventTarget)
		return host
	}
	return nil
}

func (h *eventTarget) listenerID(eventType string, capture bool, fn ekuma.Value) uint64 {
	for id, slot := range h.listeners {
		if slot.eventType == eventType && slot.capture == capture && slot.fn.Equal(fn) {
			return id
		}
	}
	return 0
}

func parseListenerOptions(ctx context.Context, args []ekuma.Value, idx int) (loop.ListenerOptions, error) {
	var opts loop.ListenerOptions
	if idx >= len(args) || args[idx].IsNull() || args[idx].IsUndefined() {
		return opts, nil
	}
	optVal := args[idx]
	if optVal.Type() == ekuma.TypeBoolean {
		opts.Capture = optVal.Bool()
		return opts, nil
	}
	if optVal.Type() == ekuma.TypeObject {
		capVal, err := optVal.Get(ctx, "capture")
		if err != nil {
			return opts, err
		}
		opts.Capture = capVal.Truthy()
		onceVal, err := optVal.Get(ctx, "once")
		if err != nil {
			return opts, err
		}
		opts.Once = onceVal.Truthy()
	}
	return opts, nil
}

func (r *Runtime) listenerTarget(this ekuma.Value) (loop.NodeID, error) {
	if this.Equal(r.vm.Global()) {
		return windowID, nil
	}
	n, err := requireThisNode(this)
	if err != nil {
		return 0, err
	}
	return loop.NodeID(n.Key().Serial), nil
}

func (r *Runtime) wrapTarget(ctx context.Context, id loop.NodeID) (ekuma.Value, error) {
	if id == windowID {
		return r.vm.Global(), nil
	}
	return r.wrapNode(ctx, r.nodeBySerial(id))
}

func (r *Runtime) nodeAddEventListener(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
	if r.Disposed() {
		return ekuma.Undefined(), nil
	}
	nodeID, err := r.listenerTarget(this)
	if err != nil {
		return nil, err
	}
	if len(args) < 2 || args[1].Type() != ekuma.TypeFunction {
		return ekuma.Undefined(), nil
	}
	evType := formatJSValue(args[0])
	cb := args[1]
	opts, err := parseListenerOptions(ctx, args, 2)
	if err != nil {
		return nil, err
	}

	host := r.eventTarget(nodeID)
	if host == nil || host.listenerID(evType, opts.Capture, cb) != 0 {
		return ekuma.Undefined(), nil
	}
	if host.listeners == nil {
		host.listeners = make(map[uint64]listenerSlot)
	}
	r.nextListenerID++
	lid := r.nextListenerID
	if lid >= r.nextListenerSweep {
		live := r.reg.PruneTargets(func(id loop.NodeID) bool { return id == windowID || r.nodeBySerial(id) != nil })
		r.nextListenerSweep = lid + max(256, uint64(live))
	}
	host.listeners[lid] = listenerSlot{eventType: evType, capture: opts.Capture, fn: cb}
	// Capture only the listener ID, never the JS callback or its node.
	r.reg.AddEventListener(nodeID, evType, lid, func(ev *loop.Event) error {
		current := r.eventTarget(ev.CurrentTarget)
		if r.Disposed() || current == nil {
			return nil
		}
		slot, ok := current.listeners[lid]
		if !ok {
			return nil
		}
		if opts.Once {
			delete(current.listeners, lid)
		}
		callCtx, cancel := r.callbackContext()
		defer cancel()

		var evObj ekuma.Value
		var jsEv ekuma.Value
		isJSEv := false
		if r.jsEvents != nil {
			jsEv, isJSEv = r.jsEvents[ev]
		}
		if isJSEv {
			targetVal, err := r.wrapTarget(callCtx, ev.Target)
			if err != nil {
				r.handleVMError(callCtx, err)
				return err
			}
			currentVal, err := r.wrapTarget(callCtx, ev.CurrentTarget)
			if err != nil {
				r.handleVMError(callCtx, err)
				return err
			}
			_ = jsEv.Set(callCtx, "_target", targetVal)
			_ = jsEv.Set(callCtx, "_currentTarget", currentVal)
			_ = jsEv.Set(callCtx, "_eventPhase", int(ev.Phase))
			evObj = jsEv
		} else {
			var err error
			evObj, err = r.wrapEvent(callCtx, ev)
			if err != nil {
				r.handleVMError(callCtx, err)
				return err
			}
		}
		thisVal, err := r.wrapTarget(callCtx, ev.CurrentTarget)
		if err != nil {
			r.handleVMError(callCtx, err)
			return err
		}
		if _, err := slot.fn.InvokeWithThis(callCtx, thisVal, evObj); err != nil {
			if isJSEv {
				r.syncJSEventFlags(callCtx, jsEv, ev)
			}
			r.handleVMError(callCtx, err)
			if r.opts.OnDiagnostic != nil {
				r.opts.OnDiagnostic(formatDiagnostic(r.sourceURL, err))
			}
			return err
		}
		if isJSEv {
			r.syncJSEventFlags(callCtx, jsEv, ev)
		}
		return nil
	}, opts)

	return ekuma.Undefined(), nil
}

func (r *Runtime) nodeRemoveEventListener(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
	if r.Disposed() {
		return ekuma.Undefined(), nil
	}
	nodeID, err := r.listenerTarget(this)
	if err != nil {
		return nil, err
	}
	if len(args) < 2 || args[1].Type() != ekuma.TypeFunction {
		return ekuma.Undefined(), nil
	}
	evType := formatJSValue(args[0])
	cb := args[1]
	opts, err := parseListenerOptions(ctx, args, 2)
	if err != nil {
		return nil, err
	}

	if host := r.eventTarget(nodeID); host != nil {
		if lid := host.listenerID(evType, opts.Capture, cb); lid != 0 {
			delete(host.listeners, lid)
			r.reg.RemoveEventListener(nodeID, evType, lid, opts.Capture)
		}
	}
	return ekuma.Undefined(), nil
}

func (r *Runtime) syncJSEventFlags(ctx context.Context, jsEv ekuma.Value, ev *loop.Event) {
	if v, err := jsEv.Get(ctx, "_defaultPrevented"); err == nil && v.Truthy() {
		ev.PreventDefault()
	}
	if v, err := jsEv.Get(ctx, "_propagationStopped"); err == nil && v.Truthy() {
		ev.StopPropagation()
	}
	if v, err := jsEv.Get(ctx, "_immediatePropagationStopped"); err == nil && v.Truthy() {
		ev.StopImmediatePropagation()
	}
}

func (r *Runtime) nodeDispatchEvent(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
	if r.Disposed() {
		return false, nil
	}
	if len(args) < 1 || args[0].Type() != ekuma.TypeObject {
		return nil, errors.New("dispatchEvent requires an Event object")
	}
	jsEv := args[0]
	typeVal, err := jsEv.Get(ctx, "type")
	if err != nil {
		return nil, err
	}
	evType := formatJSValue(typeVal)
	bubblesVal, err := jsEv.Get(ctx, "bubbles")
	if err != nil {
		return nil, err
	}
	cancelableVal, err := jsEv.Get(ctx, "cancelable")
	if err != nil {
		return nil, err
	}

	ev := &loop.Event{
		Type:       evType,
		Bubbles:    bubblesVal.Truthy(),
		Cancelable: cancelableVal.Truthy(),
	}
	_ = jsEv.Set(ctx, "_target", this)
	_ = jsEv.Set(ctx, "_currentTarget", ekuma.Null())
	_ = jsEv.Set(ctx, "_eventPhase", 0)
	_ = jsEv.Set(ctx, "_defaultPrevented", false)
	_ = jsEv.Set(ctx, "_propagationStopped", false)
	_ = jsEv.Set(ctx, "_immediatePropagationStopped", false)

	if r.jsEvents == nil {
		r.jsEvents = make(map[*loop.Event]ekuma.Value)
	}
	r.jsEvents[ev] = jsEv
	defer func() {
		delete(r.jsEvents, ev)
		_ = jsEv.Set(ctx, "_currentTarget", ekuma.Null())
		_ = jsEv.Set(ctx, "_eventPhase", 0)
	}()

	var notPrevented bool
	if this.Equal(r.vm.Global()) {
		notPrevented, err = r.DispatchWindow(ctx, ev)
	} else {
		n, nerr := requireThisNode(this)
		if nerr != nil {
			return nil, nerr
		}
		notPrevented, err = r.DispatchEvent(ctx, n, ev)
	}
	if err != nil {
		return nil, err
	}
	return notPrevented, nil
}

func (r *Runtime) wrapEvent(ctx context.Context, ev *loop.Event) (ekuma.Value, error) {
	targetVal, err := r.wrapTarget(ctx, ev.Target)
	if err != nil {
		return ekuma.Undefined(), err
	}
	currentVal, err := r.wrapTarget(ctx, ev.CurrentTarget)
	if err != nil {
		return ekuma.Undefined(), err
	}
	evObj := r.vm.ValueOf(map[string]any{
		"type":          ev.Type,
		"key":           ev.Key,
		"bubbles":       ev.Bubbles,
		"cancelable":    ev.Cancelable,
		"eventPhase":    int(ev.Phase),
		"target":        targetVal,
		"currentTarget": currentVal,
		"preventDefault": r.vm.FuncOf("preventDefault", func(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
			ev.PreventDefault()
			return ekuma.Undefined(), nil
		}),
		"stopPropagation": r.vm.FuncOf("stopPropagation", func(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
			ev.StopPropagation()
			return ekuma.Undefined(), nil
		}),
		"stopImmediatePropagation": r.vm.FuncOf("stopImmediatePropagation", func(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
			ev.StopImmediatePropagation()
			return ekuma.Undefined(), nil
		}),
	})

	if ev.Type == "submit" {
		submitter, err := r.wrapNode(ctx, r.nodeBySerial(ev.Submitter))
		if err != nil {
			return ekuma.Undefined(), err
		}
		if err := evObj.Set(ctx, "submitter", submitter); err != nil {
			return ekuma.Undefined(), err
		}
	}
	if ev.Type == "popstate" {
		state, err := r.vm.Global().Get(ctx, "history")
		if err != nil {
			return ekuma.Undefined(), err
		}
		v, err := state.Get(ctx, "state")
		if err != nil {
			return ekuma.Undefined(), err
		}
		if err := evObj.Set(ctx, "state", v); err != nil {
			return ekuma.Undefined(), err
		}
	}
	// Expose live defaultPrevented getter via Object.defineProperty.
	objCtor, err := r.vm.Global().Get(ctx, "Object")
	if err != nil {
		return ekuma.Undefined(), err
	}
	defineProp, err := objCtor.Get(ctx, "defineProperty")
	if err != nil {
		return ekuma.Undefined(), err
	}
	_, err = defineProp.Invoke(ctx, evObj, "defaultPrevented", map[string]any{
		"configurable": true,
		"enumerable":   true,
		"get": r.vm.FuncOf("get defaultPrevented", func(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
			return ev.DefaultPrevented(), nil
		}),
	})
	if err != nil {
		return ekuma.Undefined(), err
	}
	return evObj, nil
}
