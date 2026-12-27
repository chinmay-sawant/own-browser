package document

import (
	"errors"
	"strings"
	"sync"
	"testing"
)

func TestFixtureEIdentityAcrossEdits(t *testing.T) {
	const fixtureE = `<!doctype html>
<div id="left"><span id="same">first</span></div>
<div id="right"><span id="same">second</span></div>`

	doc, err := Parse(fixtureE)
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}

	left := doc.GetElementByID("left")
	right := doc.GetElementByID("right")
	first := doc.GetElementByID("same")
	if left == nil || right == nil || first == nil {
		t.Fatalf("expected left, right, first to resolve: left=%v right=%v first=%v", left, right, first)
	}
	if first.TextContent() != "first" {
		t.Fatalf("initial #same text = %q, want %q", first.TextContent(), "first")
	}

	firstKey := first.Key()
	initial, err := doc.QuerySelectorAll("#same")
	if err != nil {
		t.Fatalf("QuerySelectorAll(#same) failed: %v", err)
	}
	if len(initial) != 2 || initial[0] != first || initial[1].TextContent() != "second" {
		t.Fatalf("unexpected initial #same snapshot: len=%d", len(initial))
	}
	second := initial[1]

	// Move first into right (must move, not copy).
	moved, err := right.AppendChild(first)
	if err != nil {
		t.Fatalf("right.AppendChild(first) failed: %v", err)
	}
	if moved != first || right.LastChild() != first {
		t.Fatalf("first was not appended as right.LastChild")
	}
	if len(left.Children()) != 0 {
		t.Fatalf("left.Children() len = %d, want 0 (copy instead of move)", len(left.Children()))
	}
	if got := doc.GetElementByID("same"); got != second || got.TextContent() != "second" {
		t.Fatalf("after move, GetElementByID(same) = %v (%q), want second", got, got.TextContent())
	}

	// Remove first; detached node keeps identity, text, and static snapshot stays intact.
	first.Remove()
	if first.Connected() {
		t.Fatalf("expected detached first.Connected() == false")
	}
	if first.Parent() != nil {
		t.Fatalf("expected detached first.Parent() == nil")
	}
	if first.TextContent() != "first" {
		t.Fatalf("detached first.TextContent() = %q, want %q", first.TextContent(), "first")
	}
	if len(initial) != 2 || initial[0] != first {
		t.Fatalf("static query snapshot mutated after remove: len=%d initial[0]==first:%v", len(initial), initial[0] == first)
	}
	if resolved, ok := doc.NodeByKey(firstKey); !ok || resolved != first {
		t.Fatalf("NodeByKey(firstKey) failed while detached: ok=%v node=%v", ok, resolved)
	}

	// Rename ID, set literal text containing HTML markup, and reinsert into left.
	first.SetID("moved")
	first.SetTextContent("<b>literal</b>")
	if _, err := left.AppendChild(first); err != nil {
		t.Fatalf("left.AppendChild(first) failed: %v", err)
	}

	if got := doc.GetElementByID("moved"); got != first {
		t.Fatalf("GetElementByID(moved) = %v, want first", got)
	}
	if first.Key() != firstKey {
		t.Fatalf("first.Key() changed from %+v to %+v", firstKey, first.Key())
	}
	if !first.Connected() {
		t.Fatalf("expected reinserted first.Connected() == true")
	}
	if len(first.Children()) != 0 {
		t.Fatalf("SetTextContent must not create child elements, got %d children", len(first.Children()))
	}
	if first.TextContent() != "<b>literal</b>" {
		t.Fatalf("first.TextContent() = %q, want %q", first.TextContent(), "<b>literal</b>")
	}
	if got := doc.GetElementByID("same"); got != second {
		t.Fatalf("GetElementByID(same) = %v, want second", got)
	}

	serialized := doc.SerializeHTML()
	if !strings.Contains(serialized, "&lt;b&gt;literal&lt;/b&gt;") {
		t.Fatalf("SerializeHTML did not escape literal text: %s", serialized)
	}
	if strings.Contains(serialized, "<b>literal</b>") {
		t.Fatalf("SerializeHTML contains unescaped <b> element: %s", serialized)
	}
}

func TestTraversalChildrenVsChildNodes(t *testing.T) {
	doc, err := Parse(`<div id="box">   <span>one</span>  <!-- note --> <em>two</em> </div>`)
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	box := doc.GetElementByID("box")
	if box == nil {
		t.Fatalf("box not found")
	}

	childNodes := box.ChildNodes()
	children := box.Children()

	if len(children) != 2 {
		t.Fatalf("Children() len = %d, want 2", len(children))
	}
	if children[0].Tag() != "span" || children[1].Tag() != "em" {
		t.Fatalf("unexpected Children() tags: %q, %q", children[0].Tag(), children[1].Tag())
	}
	if len(childNodes) <= len(children) {
		t.Fatalf("ChildNodes() len = %d should include whitespace text and comments (> %d)", len(childNodes), len(children))
	}
	if childNodes[0].Type() != TextNode {
		t.Fatalf("first ChildNode type = %v, want TextNode", childNodes[0].Type())
	}
	if box.FirstChild() != childNodes[0] || box.LastChild() != childNodes[len(childNodes)-1] {
		t.Fatalf("FirstChild/LastChild mismatch with ChildNodes")
	}
	if childNodes[0].NextSibling() != children[0] {
		t.Fatalf("NextSibling of leading whitespace should be <span>")
	}
	if children[0].PrevSibling() != childNodes[0] {
		t.Fatalf("PrevSibling of <span> should be leading whitespace text node")
	}
	if children[0].Parent() != box || children[0].OwnerDocument() != doc {
		t.Fatalf("Parent/OwnerDocument mismatch")
	}
}

func TestCycleRejectionIsAtomic(t *testing.T) {
	doc, err := Parse(`<div id="parent"><section id="child"><span id="grand">ok</span></section></div>`)
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	parent := doc.GetElementByID("parent")
	child := doc.GetElementByID("child")
	grand := doc.GetElementByID("grand")

	revBefore := doc.Revision()
	parentChildrenBefore := parent.ChildNodes()
	childChildrenBefore := child.ChildNodes()
	grandChildrenBefore := grand.ChildNodes()

	if _, err := child.AppendChild(parent); !errors.Is(err, ErrHierarchyCycle) {
		t.Fatalf("child.AppendChild(parent) err = %v, want ErrHierarchyCycle", err)
	}
	if _, err := grand.InsertBefore(parent, nil); !errors.Is(err, ErrHierarchyCycle) {
		t.Fatalf("grand.InsertBefore(parent, nil) err = %v, want ErrHierarchyCycle", err)
	}
	if _, err := parent.AppendChild(parent); !errors.Is(err, ErrHierarchyCycle) {
		t.Fatalf("parent.AppendChild(parent) err = %v, want ErrHierarchyCycle", err)
	}
	if _, err := child.ReplaceChild(parent, grand); !errors.Is(err, ErrHierarchyCycle) {
		t.Fatalf("child.ReplaceChild(parent, grand) err = %v, want ErrHierarchyCycle", err)
	}

	if doc.Revision() != revBefore {
		t.Fatalf("Revision changed on rejected cycle: got %d, want %d", doc.Revision(), revBefore)
	}
	if len(parent.ChildNodes()) != len(parentChildrenBefore) || parent.FirstChild() != child {
		t.Fatalf("parent child list modified after rejected cycle")
	}
	if len(child.ChildNodes()) != len(childChildrenBefore) || child.FirstChild() != grand {
		t.Fatalf("child child list modified after rejected cycle")
	}
	if len(grand.ChildNodes()) != len(grandChildrenBefore) {
		t.Fatalf("grand child list modified after rejected cycle")
	}
}

func TestCrossDocumentKeyIsolation(t *testing.T) {
	const src = `<!doctype html><div id="a">hello</div>`
	doc1, err := Parse(src)
	if err != nil {
		t.Fatalf("Parse doc1 failed: %v", err)
	}
	doc2, err := Parse(src)
	if err != nil {
		t.Fatalf("Parse doc2 failed: %v", err)
	}

	if doc1.ID() == doc2.ID() {
		t.Fatalf("expected distinct document IDs, both were %d", doc1.ID())
	}

	a1 := doc1.GetElementByID("a")
	a2 := doc2.GetElementByID("a")
	if a1.Key().Serial != a2.Key().Serial {
		t.Fatalf("expected matching serials for identical parses: %d vs %d", a1.Key().Serial, a2.Key().Serial)
	}
	if a1.Key() == a2.Key() {
		t.Fatalf("keys across documents must not be equal: %+v", a1.Key())
	}

	if got, ok := doc2.NodeByKey(a1.Key()); ok || got != nil {
		t.Fatalf("doc2 resolved doc1's key: ok=%v node=%v", ok, got)
	}
	if got, ok := doc1.NodeByKey(a2.Key()); ok || got != nil {
		t.Fatalf("doc1 resolved doc2's key: ok=%v node=%v", ok, got)
	}

	// Cross-document mutation must be rejected before modifying revision.
	rev2 := doc2.Revision()
	if _, err := doc2.Body().AppendChild(a1); !errors.Is(err, ErrWrongDocument) {
		t.Fatalf("cross-document AppendChild err = %v, want ErrWrongDocument", err)
	}
	if doc2.Revision() != rev2 {
		t.Fatalf("doc2 revision changed on rejected cross-document append")
	}
}

func TestSelectorsAndErrors(t *testing.T) {
	doc, err := Parse(`<!doctype html>
<div id="wrap" class="card active">
  <span id="same" class="badge primary">one</span>
  <section><span class="badge">two</span></section>
  <a href="/notes" data-role="nav">Notes</a>
  <button type="button" disabled>Go</button>
</div>`)
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}

	// No-match returns nil, nil.
	none, err := doc.QuerySelector(".does-not-exist")
	if err != nil || none != nil {
		t.Fatalf("no-match QuerySelector = (%v, %v), want (nil, nil)", none, err)
	}

	// Compound selector.
	same, err := doc.QuerySelector("span#same.badge.primary")
	if err != nil || same == nil || same.TextContent() != "one" {
		t.Fatalf("compound selector failed: node=%v err=%v", same, err)
	}
	if ok, err := Matches(same, "div#wrap > span#same.primary"); err != nil || !ok {
		t.Fatalf("Matches child combinator = (%v, %v), want (true, nil)", ok, err)
	}

	// Child vs descendant combinators.
	directSpans, err := doc.QuerySelectorAll("#wrap > span")
	if err != nil || len(directSpans) != 1 || directSpans[0] != same {
		t.Fatalf("#wrap > span = %v (err=%v), want [same]", directSpans, err)
	}
	allSpans, err := doc.QuerySelectorAll("#wrap span")
	if err != nil || len(allSpans) != 2 {
		t.Fatalf("#wrap span len = %d (err=%v), want 2", len(allSpans), err)
	}

	// Attribute selectors.
	btn, err := doc.QuerySelector(`button[type="button"][disabled]`)
	if err != nil || btn == nil || btn.Tag() != "button" {
		t.Fatalf("attribute selector failed: btn=%v err=%v", btn, err)
	}
	link, err := doc.QuerySelector(`[href]`)
	if err != nil || link == nil || link.Tag() != "a" {
		t.Fatalf("[href] selector failed: link=%v err=%v", link, err)
	}

	// Comma-separated selector list (tree order, deduplicated).
	list, err := doc.QuerySelectorAll(`a[href], button[type="button"], a[data-role="nav"]`)
	if err != nil || len(list) != 2 || list[0] != link || list[1] != btn {
		t.Fatalf("selector list = %v (err=%v), want [link, btn]", list, err)
	}

	// Universal selector under #wrap.
	wrap := doc.GetElementByID("wrap")
	universal, err := wrap.QuerySelectorAll("*")
	if err != nil || len(universal) != 5 {
		t.Fatalf("wrap * len = %d (err=%v), want 5", len(universal), err)
	}

	// Static snapshot guarantee: removing a node doesn't mutate prior result.
	same.Remove()
	if len(allSpans) != 2 || allSpans[0] != same {
		t.Fatalf("QuerySelectorAll result was not static")
	}

	// Syntax errors must return ErrInvalidSelector.
	badSelectors := []string{
		"",
		"   ",
		"div >",
		"> div",
		"div > > span",
		"[unclosed",
		"[href=\"unclosed]",
		"##bad",
		"..bad",
		"div,",
		",div",
	}
	for _, bad := range badSelectors {
		if _, err := doc.QuerySelector(bad); !errors.Is(err, ErrInvalidSelector) {
			t.Errorf("QuerySelector(%q) err = %v, want ErrInvalidSelector", bad, err)
		}
		if _, err := doc.QuerySelectorAll(bad); !errors.Is(err, ErrInvalidSelector) {
			t.Errorf("QuerySelectorAll(%q) err = %v, want ErrInvalidSelector", bad, err)
		}
		if _, err := Matches(wrap, bad); !errors.Is(err, ErrInvalidSelector) {
			t.Errorf("Matches(%q) err = %v, want ErrInvalidSelector", bad, err)
		}
	}
}

func TestAttributesClassListStyleAndInnerHTML(t *testing.T) {
	doc, err := Parse(`<!doctype html><div id="box" disabled empty=""></div>`)
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	box := doc.GetElementByID("box")

	// Missing vs empty vs boolean attributes.
	if v, ok := box.GetAttribute("missing"); ok || v != "" {
		t.Fatalf("missing attr = (%q, %v), want (\"\", false)", v, ok)
	}
	if v, ok := box.GetAttribute("disabled"); !ok || v != "" {
		t.Fatalf("boolean attr disabled = (%q, %v), want (\"\", true)", v, ok)
	}
	if v, ok := box.GetAttribute("empty"); !ok || v != "" {
		t.Fatalf("empty attr = (%q, %v), want (\"\", true)", v, ok)
	}
	box.SetAttribute("data-x", "42")
	if v, ok := box.GetAttribute("DATA-X"); !ok || v != "42" {
		t.Fatalf("case-insensitive attr = (%q, %v), want (\"42\", true)", v, ok)
	}
	box.RemoveAttribute("disabled")
	if box.HasAttribute("disabled") {
		t.Fatalf("disabled should be removed")
	}

	// ClassList: dedup, invalid tokens, forced toggle, immediate selector reflection.
	cl := box.ClassList()
	if err := cl.Add("card", "active", "card"); err != nil {
		t.Fatalf("ClassList.Add failed: %v", err)
	}
	if raw, _ := box.GetAttribute("class"); raw != "card active" {
		t.Fatalf("class attr = %q, want %q", raw, "card active")
	}
	if ok, err := box.Matches(".card.active"); err != nil || !ok {
		t.Fatalf("box should match .card.active immediately: ok=%v err=%v", ok, err)
	}
	if err := cl.Add("valid", "bad token"); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("Add with whitespace err = %v, want ErrInvalidToken", err)
	}
	if cl.Contains("valid") {
		t.Fatalf("failed Add must be atomic and not add earlier tokens")
	}
	if err := cl.Add(""); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("Add empty token err = %v, want ErrInvalidToken", err)
	}
	if added, err := cl.Toggle("active", true); err != nil || !added {
		t.Fatalf("forced Toggle(active, true) = (%v, %v), want (true, nil)", added, err)
	}
	if added, err := cl.Toggle("active", false); err != nil || added || cl.Contains("active") {
		t.Fatalf("forced Toggle(active, false) = (%v, %v), contains=%v", added, err, cl.Contains("active"))
	}
	if added, err := cl.Toggle("active", false); err != nil || added {
		t.Fatalf("idempotent forced Toggle(active, false) = (%v, %v), want (false, nil)", added, err)
	}
	if err := cl.Remove("card"); err != nil || cl.Contains("card") {
		t.Fatalf("ClassList.Remove failed: err=%v contains=%v", err, cl.Contains("card"))
	}

	// Inline Style: set, update, remove, reflect to style attribute.
	st := box.Style()
	st.SetProperty("color", "red")
	st.SetProperty("background-color", "blue")
	if got := st.GetProperty("COLOR"); got != "red" {
		t.Fatalf("GetProperty(COLOR) = %q, want %q", got, "red")
	}
	if got := st.CSSText(); got != "color: red; background-color: blue" {
		t.Fatalf("CSSText = %q", got)
	}
	if raw, ok := box.GetAttribute("style"); !ok || raw != "color: red; background-color: blue" {
		t.Fatalf("style attr = (%q, %v)", raw, ok)
	}
	st.RemoveProperty("color")
	if st.GetProperty("color") != "" || st.CSSText() != "background-color: blue" {
		t.Fatalf("after RemoveProperty(color), cssText = %q", st.CSSText())
	}
	st.RemoveProperty("background-color")
	if st.CSSText() != "" || box.HasAttribute("style") {
		t.Fatalf("expected empty style attribute to be removed: cssText=%q has=%v", st.CSSText(), box.HasAttribute("style"))
	}

	// InnerHTML: entity decoding, mixed content, and inert <script>.
	if err := box.SetInnerHTML(`Hello &amp; <em>world</em><script>alert("xss")</script>`); err != nil {
		t.Fatalf("SetInnerHTML failed: %v", err)
	}
	if got := box.TextContent(); got != `Hello & worldalert("xss")` {
		t.Fatalf("TextContent after SetInnerHTML = %q", got)
	}
	em, err := box.QuerySelector("em")
	if err != nil || em == nil || em.TextContent() != "world" {
		t.Fatalf("expected <em>world</em> child: em=%v err=%v", em, err)
	}
	sc, err := box.QuerySelector("script")
	if err != nil || sc == nil {
		t.Fatalf("expected <script> node in DOM: sc=%v err=%v", sc, err)
	}
	if !sc.Inert() {
		t.Fatalf("inserted <script> via SetInnerHTML must be marked inert")
	}
	if !strings.Contains(box.InnerHTML(), "<em>world</em>") {
		t.Fatalf("InnerHTML() = %q", box.InnerHTML())
	}
}

func TestDocumentFragmentAndDetachedRetention(t *testing.T) {
	doc, err := Parse(`<!doctype html><ul id="list"><li id="keep">old</li></ul>`)
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	list := doc.GetElementByID("list")
	oldItem := doc.GetElementByID("keep")

	frag := doc.CreateDocumentFragment()
	li1 := doc.CreateElement("li")
	li1.SetTextContent("one")
	li2 := doc.CreateElement("li")
	li2.SetTextContent("two")
	if _, err := frag.AppendChild(li1); err != nil {
		t.Fatalf("frag.AppendChild(li1) failed: %v", err)
	}
	if _, err := frag.AppendChild(li2); err != nil {
		t.Fatalf("frag.AppendChild(li2) failed: %v", err)
	}
	if li1.Connected() || li2.Connected() {
		t.Fatalf("fragment children must not be connected before insertion")
	}

	replaced, err := list.ReplaceChild(frag, oldItem)
	if err != nil {
		t.Fatalf("list.ReplaceChild(frag, oldItem) failed: %v", err)
	}
	if replaced != oldItem {
		t.Fatalf("ReplaceChild did not return oldItem")
	}
	if len(frag.ChildNodes()) != 0 {
		t.Fatalf("fragment should be empty after insertion, got %d", len(frag.ChildNodes()))
	}
	if oldItem.Connected() {
		t.Fatalf("removed oldItem should not be connected")
	}
	if oldItem.TextContent() != "old" {
		t.Fatalf("detached oldItem should remain readable, got %q", oldItem.TextContent())
	}
	children := list.Children()
	if len(children) != 2 || children[0] != li1 || children[1] != li2 {
		t.Fatalf("unexpected list children after ReplaceChild(frag): %v", children)
	}
}

func TestMutationObserverBatchingAndReentry(t *testing.T) {
	doc, err := Parse(`<!doctype html><div id="root"><p id="p">hi</p></div>`)
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	root := doc.GetElementByID("root")
	p := doc.GetElementByID("p")

	var batches [][]MutationRecord
	reentered := false
	obs := NewMutationObserver(func(records []MutationRecord, self *MutationObserver) {
		batches = append(batches, records)
		// Re-entrant mutation on the same node inside the callback must not deadlock.
		if !reentered {
			reentered = true
			p.SetAttribute("data-reentered", "yes")
		}
	})
	obs.Observe(root, MutationOptions{
		ChildList:         true,
		Attributes:        true,
		Subtree:           true,
		AttributeOldValue: true,
	})

	// Perform multiple mutations before flushing; they must batch into one delivery.
	p.SetAttribute("data-step", "1")
	p.SetAttribute("data-step", "2")
	span := doc.CreateElement("span")
	if _, err := root.AppendChild(span); err != nil {
		t.Fatalf("AppendChild failed: %v", err)
	}

	if len(batches) != 0 {
		t.Fatalf("records should not be delivered before FlushObservers")
	}

	doc.FlushObservers()
	if len(batches) != 1 {
		t.Fatalf("expected 1 batched delivery, got %d", len(batches))
	}
	if len(batches[0]) != 3 {
		t.Fatalf("expected 3 records in first batch, got %d", len(batches[0]))
	}
	if batches[0][0].Type != "attributes" || batches[0][0].AttributeName != "data-step" || batches[0][0].OldValue != "" {
		t.Fatalf("unexpected record 0: %+v", batches[0][0])
	}
	if batches[0][1].Type != "attributes" || batches[0][1].OldValue != "1" {
		t.Fatalf("unexpected record 1: %+v", batches[0][1])
	}
	if batches[0][2].Type != "childList" || len(batches[0][2].AddedNodes) != 1 || batches[0][2].AddedNodes[0] != span {
		t.Fatalf("unexpected record 2: %+v", batches[0][2])
	}

	// The re-entrant mutation queued a record for the next flush.
	doc.FlushObservers()
	if len(batches) != 2 || len(batches[1]) != 1 || batches[1][0].AttributeName != "data-reentered" {
		t.Fatalf("expected re-entrant mutation in second flush, got %+v", batches)
	}

	// Disconnect stops future observation and clears pending records.
	p.SetAttribute("data-step", "3")
	obs.Disconnect()
	if rem := obs.TakeRecords(); len(rem) != 0 {
		t.Fatalf("Disconnect should clear pending records, got %d", len(rem))
	}
	p.SetAttribute("data-step", "4")
	doc.FlushObservers()
	if len(batches) != 2 {
		t.Fatalf("disconnected observer received unexpected batch: %d", len(batches))
	}
}

func TestConcurrentAccessRaceSafe(t *testing.T) {
	doc, err := Parse(`<!doctype html><div id="root"><span class="item">0</span></div>`)
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	root := doc.GetElementByID("root")

	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 25; j++ {
				el := doc.CreateElement("span")
				el.ClassList().Add("item")
				el.SetTextContent("x")
				_, _ = root.AppendChild(el)
				_, _ = doc.QuerySelectorAll(".item")
				_ = doc.SerializeHTML()
				_ = doc.Revision()
				el.Remove()
			}
		}()
	}
	wg.Wait()
}
