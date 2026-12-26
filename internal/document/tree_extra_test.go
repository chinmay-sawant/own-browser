package document

import (
	"errors"
	"strings"
	"testing"
)

func TestNamespaceAndDocumentElement(t *testing.T) {
	doc, err := Parse(`<!doctype html><html><body><svg><linearGradient id="g"></linearGradient></svg></body></html>`)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}

	de := doc.DocumentElement()
	if de == nil || de.Tag() != "html" {
		t.Fatalf("DocumentElement() = %v, want <html>", de)
	}
	if de.NamespaceURI() != HTMLNamespace {
		t.Fatalf("html.NamespaceURI() = %q, want %q", de.NamespaceURI(), HTMLNamespace)
	}

	svg, _ := doc.QuerySelector("svg")
	if svg == nil || svg.NamespaceURI() != SVGNamespace {
		t.Fatalf("svg.NamespaceURI() = %q, want %q", svg.NamespaceURI(), SVGNamespace)
	}

	div := doc.CreateElement("DIV")
	if div.Tag() != "div" || div.NamespaceURI() != HTMLNamespace {
		t.Fatalf("CreateElement(DIV) tag=%q ns=%q", div.Tag(), div.NamespaceURI())
	}

	svgPath := doc.CreateElementNS(SVGNamespace, "linearGradient")
	if svgPath.Tag() != "linearGradient" || svgPath.NamespaceURI() != SVGNamespace {
		t.Fatalf("CreateElementNS(SVG, linearGradient) tag=%q ns=%q", svgPath.Tag(), svgPath.NamespaceURI())
	}

	htmlNS := doc.CreateElementNS(HTMLNamespace, "SPAN")
	if htmlNS.Tag() != "span" || htmlNS.NamespaceURI() != HTMLNamespace {
		t.Fatalf("CreateElementNS(HTML, SPAN) tag=%q ns=%q", htmlNS.Tag(), htmlNS.NamespaceURI())
	}

	txt := doc.CreateTextNode("hi")
	if txt.NamespaceURI() != "" {
		t.Fatalf("TextNode.NamespaceURI() = %q, want empty", txt.NamespaceURI())
	}
}

func TestCloneNodeShallowAndDeep(t *testing.T) {
	doc, err := Parse(`<div id="orig" data-k="v"><span class="child">hello</span><!-- c --></div>`)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	orig := doc.GetElementByID("orig")

	shallow := orig.CloneNode(false)
	if shallow == orig || shallow.Key() == orig.Key() {
		t.Fatalf("shallow clone must be a distinct node")
	}
	if shallow.Tag() != "div" || shallow.NamespaceURI() != HTMLNamespace {
		t.Fatalf("shallow clone tag=%q ns=%q", shallow.Tag(), shallow.NamespaceURI())
	}
	if v, ok := shallow.GetAttribute("data-k"); !ok || v != "v" {
		t.Fatalf("shallow clone missing attribute data-k: ok=%v v=%q", ok, v)
	}
	if shallow.FirstChild() != nil || shallow.Parent() != nil {
		t.Fatalf("shallow clone must be detached and have no children")
	}
	// Mutating clone attribute must not affect original.
	shallow.SetAttribute("data-k", "changed")
	if v, _ := orig.GetAttribute("data-k"); v != "v" {
		t.Fatalf("mutating clone affected original: %q", v)
	}

	deep := orig.CloneNode(true)
	if deep.ChildElementCount() != 1 || deep.TextContent() != "hello" {
		t.Fatalf("deep clone children mismatch: count=%d text=%q", deep.ChildElementCount(), deep.TextContent())
	}
	if deep.FirstChild() == orig.FirstChild() {
		t.Fatalf("deep clone must clone child nodes, not share them")
	}
	if deep.OuterHTML() != orig.OuterHTML() {
		t.Fatalf("deep.OuterHTML() = %q, want %q", deep.OuterHTML(), orig.OuterHTML())
	}
}

func TestContainsAndCompareDocumentPosition(t *testing.T) {
	doc, err := Parse(`<div id="a"><span id="b"><em id="c"></em></span><p id="d"></p></div>`)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	a := doc.GetElementByID("a")
	b := doc.GetElementByID("b")
	c := doc.GetElementByID("c")
	d := doc.GetElementByID("d")
	detached := doc.CreateElement("div")

	if !a.Contains(a) || !a.Contains(b) || !a.Contains(c) {
		t.Fatalf("expected a to contain a, b, c")
	}
	if b.Contains(a) || b.Contains(d) || a.Contains(detached) || a.Contains(nil) {
		t.Fatalf("unexpected Contains == true")
	}

	if pos := a.CompareDocumentPosition(a); pos != 0 {
		t.Fatalf("a.CompareDocumentPosition(a) = %d, want 0", pos)
	}
	if pos := a.CompareDocumentPosition(c); pos != (DocumentPositionContainedBy | DocumentPositionFollowing) {
		t.Fatalf("a.CompareDocumentPosition(c) = %d, want %d", pos, DocumentPositionContainedBy|DocumentPositionFollowing)
	}
	if pos := c.CompareDocumentPosition(a); pos != (DocumentPositionContains | DocumentPositionPreceding) {
		t.Fatalf("c.CompareDocumentPosition(a) = %d, want %d", pos, DocumentPositionContains|DocumentPositionPreceding)
	}
	if pos := b.CompareDocumentPosition(d); pos != DocumentPositionFollowing {
		t.Fatalf("b.CompareDocumentPosition(d) = %d, want %d", pos, DocumentPositionFollowing)
	}
	if pos := d.CompareDocumentPosition(b); pos != DocumentPositionPreceding {
		t.Fatalf("d.CompareDocumentPosition(b) = %d, want %d", pos, DocumentPositionPreceding)
	}
	if pos := a.CompareDocumentPosition(detached); pos&DocumentPositionDisconnected == 0 {
		t.Fatalf("a.CompareDocumentPosition(detached) = %d, want Disconnected bit set", pos)
	}
}

func TestOuterHTMLHasAttributesAndAttributeNames(t *testing.T) {
	doc, err := Parse(`<div id="box" class="a b" data-x="1"><span>hi</span></div>`)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	box := doc.GetElementByID("box")
	if got := box.OuterHTML(); got != `<div id="box" class="a b" data-x="1"><span>hi</span></div>` {
		t.Fatalf("OuterHTML() = %q", got)
	}
	if !box.HasAttributes() {
		t.Fatalf("expected box.HasAttributes() == true")
	}
	names := box.AttributeNames()
	if len(names) != 3 || names[0] != "id" || names[1] != "class" || names[2] != "data-x" {
		t.Fatalf("AttributeNames() = %v", names)
	}

	plain := doc.CreateElement("p")
	if plain.HasAttributes() || len(plain.AttributeNames()) != 0 {
		t.Fatalf("expected plain element to have no attributes")
	}
}

func TestClosestAndGetElementsBy(t *testing.T) {
	doc, err := Parse(`<!doctype html>
<section id="sec" class="card active">
  <div id="inner" class="card">
    <button id="btn" name="submit" class="btn primary">Go</button>
    <input id="inp" name="submit" class="btn primary active">
  </div>
</section>`)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}

	btn := doc.GetElementByID("btn")
	got, err := btn.Closest("button")
	if err != nil || got != btn {
		t.Fatalf("btn.Closest(button) = (%v, %v), want btn", got, err)
	}
	got, err = btn.Closest(".card.active")
	if err != nil || got != doc.GetElementByID("sec") {
		t.Fatalf("btn.Closest(.card.active) = (%v, %v), want sec", got, err)
	}
	got, err = btn.Closest("form")
	if err != nil || got != nil {
		t.Fatalf("btn.Closest(form) = (%v, %v), want (nil, nil)", got, err)
	}
	if _, err := btn.Closest("div >"); !errors.Is(err, ErrInvalidSelector) {
		t.Fatalf("btn.Closest(invalid) err = %v, want ErrInvalidSelector", err)
	}

	// GetElementsByTagName
	sec := doc.GetElementByID("sec")
	if all := sec.GetElementsByTagName("*"); len(all) != 3 {
		t.Fatalf("GetElementsByTagName(*) len = %d, want 3", len(all))
	}
	if btns := sec.GetElementsByTagName("BUTTON"); len(btns) != 1 || btns[0] != btn {
		t.Fatalf("GetElementsByTagName(BUTTON) = %v, want [btn]", idsOf(btns))
	}

	// GetElementsByClassName
	if res := sec.GetElementsByClassName("btn primary"); len(res) != 2 {
		t.Fatalf("GetElementsByClassName(btn primary) = %v", idsOf(res))
	}
	if res := sec.GetElementsByClassName("  active   btn "); len(res) != 1 || res[0].ID() != "inp" {
		t.Fatalf("GetElementsByClassName(active btn) = %v", idsOf(res))
	}
	if res := sec.GetElementsByClassName("   "); res != nil {
		t.Fatalf("GetElementsByClassName(whitespace) = %v, want nil", res)
	}

	// GetElementsByName
	if res := sec.GetElementsByName("submit"); len(res) != 2 || res[0].ID() != "btn" || res[1].ID() != "inp" {
		t.Fatalf("GetElementsByName(submit) = %v", idsOf(res))
	}
}

func TestElementTraversalHelpers(t *testing.T) {
	doc, err := Parse(`<div id="p">text1<span id="c1"></span><!-- c --><em id="c2"></em>text2<b id="c3"></b></div>`)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	p := doc.GetElementByID("p")
	c1 := doc.GetElementByID("c1")
	c2 := doc.GetElementByID("c2")
	c3 := doc.GetElementByID("c3")

	if p.ChildElementCount() != 3 {
		t.Fatalf("ChildElementCount() = %d, want 3", p.ChildElementCount())
	}
	if p.FirstElementChild() != c1 || p.LastElementChild() != c3 {
		t.Fatalf("First/LastElementChild mismatch")
	}
	if c1.NextElementSibling() != c2 || c2.NextElementSibling() != c3 || c3.NextElementSibling() != nil {
		t.Fatalf("NextElementSibling mismatch")
	}
	if c3.PrevElementSibling() != c2 || c2.PrevElementSibling() != c1 || c1.PrevElementSibling() != nil {
		t.Fatalf("PrevElementSibling mismatch")
	}
	if c1.ParentElement() != p {
		t.Fatalf("c1.ParentElement() != p")
	}
	if doc.DocumentElement().ParentElement() != nil {
		t.Fatalf("html.ParentElement() should be nil (parent is DocumentNode)")
	}
}

func TestInsertAdjacentHTMLAndElement(t *testing.T) {
	doc, err := Parse(`<div id="wrap"><p id="target">mid</p></div>`)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	wrap := doc.GetElementByID("wrap")
	target := doc.GetElementByID("target")

	if err := target.InsertAdjacentHTML("BEFOREBEGIN", `<span id="bb">bb</span>`); err != nil {
		t.Fatalf("beforebegin: %v", err)
	}
	if err := target.InsertAdjacentHTML("afterbegin", `<b id="ab">ab</b>`); err != nil {
		t.Fatalf("afterbegin: %v", err)
	}
	if err := target.InsertAdjacentHTML("beforeend", `<i id="be">be</i>`); err != nil {
		t.Fatalf("beforeend: %v", err)
	}
	if err := target.InsertAdjacentHTML("AfterEnd", `<u id="ae">ae</u>`); err != nil {
		t.Fatalf("afterend: %v", err)
	}

	want := `<span id="bb">bb</span><p id="target"><b id="ab">ab</b>mid<i id="be">be</i></p><u id="ae">ae</u>`
	if got := wrap.InnerHTML(); got != want {
		t.Fatalf("after InsertAdjacentHTML: got %q, want %q", got, want)
	}

	if err := target.InsertAdjacentHTML("invalid", `<span>x</span>`); !errors.Is(err, ErrInvalidPosition) {
		t.Fatalf("invalid position err = %v, want ErrInvalidPosition", err)
	}

	// InsertAdjacentElement
	e1 := doc.CreateElement("em")
	e1.SetID("e1")
	if got, err := target.InsertAdjacentElement("beforebegin", e1); err != nil || got != e1 {
		t.Fatalf("InsertAdjacentElement beforebegin: got=%v err=%v", got, err)
	}
	e2 := doc.CreateElement("strong")
	e2.SetID("e2")
	if got, err := target.InsertAdjacentElement("afterend", e2); err != nil || got != e2 {
		t.Fatalf("InsertAdjacentElement afterend: got=%v err=%v", got, err)
	}
	if !strings.Contains(wrap.InnerHTML(), `<em id="e1"></em><p id="target">`) ||
		!strings.Contains(wrap.InnerHTML(), `</p><strong id="e2"></strong>`) {
		t.Fatalf("unexpected wrap.InnerHTML() after InsertAdjacentElement: %q", wrap.InnerHTML())
	}

	// Detached element beforebegin returns (nil, nil)
	detached := doc.CreateElement("div")
	e3 := doc.CreateElement("span")
	if got, err := detached.InsertAdjacentElement("beforebegin", e3); err != nil || got != nil {
		t.Fatalf("detached beforebegin = (%v, %v), want (nil, nil)", got, err)
	}
}
