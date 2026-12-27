package document

import (
	"errors"
	"testing"
)

func idsOf(nodes []*Node) []string {
	out := make([]string, len(nodes))
	for i, n := range nodes {
		out[i] = n.ID()
	}
	return out
}

func assertIDs(t *testing.T, selector string, got []*Node, want ...string) {
	t.Helper()
	gotIDs := idsOf(got)
	if len(gotIDs) != len(want) {
		t.Fatalf("selector %q: got %v, want %v", selector, gotIDs, want)
	}
	for i := range want {
		if gotIDs[i] != want[i] {
			t.Fatalf("selector %q: index %d got %q, want %q (all=%v)", selector, i, gotIDs[i], want[i], gotIDs)
		}
	}
}

func TestSelectorAttributeOperatorsAndFlags(t *testing.T) {
	doc, err := Parse(`<!doctype html>
<div id="root">
  <a id="a1" href="https://example.com/docs" lang="en-US" data-tags="alpha beta gamma" data-case="HelloWorld">1</a>
  <a id="a2" href="http://example.org/guide.pdf" lang="en" data-tags="beta delta" data-case="helloworld">2</a>
  <a id="a3" href="https://sub.example.com/DOCS/intro" lang="fr-CA" data-tags="alphabet" data-empty="">3</a>
  <a id="a4" href="/local/path" lang="english">4</a>
</div>`)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}

	cases := []struct {
		sel  string
		want []string
	}{
		// Presence & exact
		{`a[data-empty]`, []string{"a3"}},
		{`a[data-empty=""]`, []string{"a3"}},
		{`a[lang="en"]`, []string{"a2"}},
		{`a[lang=en]`, []string{"a2"}},
		// Word (~=)
		{`a[data-tags~="beta"]`, []string{"a1", "a2"}},
		{`a[data-tags~="alpha"]`, []string{"a1"}},
		{`a[data-tags~=""]`, nil},
		{`a[data-tags~="alpha beta"]`, nil},
		// Dash-separated (|=)
		{`a[lang|="en"]`, []string{"a1", "a2"}},
		{`a[lang|="fr"]`, []string{"a3"}},
		// Prefix (^=)
		{`a[href^="https://"]`, []string{"a1", "a3"}},
		{`a[href^=""]`, nil},
		// Suffix ($=)
		{`a[href$=".pdf"]`, []string{"a2"}},
		{`a[href$="docs"]`, []string{"a1"}},
		{`a[href$=""]`, nil},
		// Substring (*=)
		{`a[href*="example.com"]`, []string{"a1", "a3"}},
		{`a[href*=""]`, nil},
		// Case-insensitive (i) and case-sensitive (s) flags
		{`a[data-case="helloworld"]`, []string{"a2"}},
		{`a[data-case="helloworld" s]`, []string{"a2"}},
		{`a[data-case="helloworld" i]`, []string{"a1", "a2"}},
		{`a[data-case="HELLOWORLD"I]`, []string{"a1", "a2"}},
		{`a[href*="/docs" i]`, []string{"a1", "a3"}},
		{`a[href*="/docs" s]`, []string{"a1"}},
		{`a[lang|="EN" i]`, []string{"a1", "a2"}},
		{`a[data-tags~="BETA" i]`, []string{"a1", "a2"}},
		{`a[href^="HTTPS://" i]`, []string{"a1", "a3"}},
		{`a[href$=".PDF" i]`, []string{"a2"}},
	}

	for _, tc := range cases {
		got, err := doc.QuerySelectorAll(tc.sel)
		if err != nil {
			t.Fatalf("QuerySelectorAll(%q) unexpected error: %v", tc.sel, err)
		}
		assertIDs(t, tc.sel, got, tc.want...)
	}
}

func TestSelectorCombinators(t *testing.T) {
	doc, err := Parse(`<!doctype html>
<section id="sec">
  <h1 id="h1">Title</h1>
  text node between siblings
  <p id="p1" class="lead">First</p>
  <!-- comment between siblings -->
  <p id="p2">Second</p>
  <div id="d1"><p id="p3">Nested</p></div>
  <p id="p4">Fourth</p>
</section>`)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}

	cases := []struct {
		sel  string
		want []string
	}{
		{`h1 + p`, []string{"p1"}},
		{`h1+p`, []string{"p1"}},
		{`h1 + p + p`, []string{"p2"}},
		{`h1 ~ p`, []string{"p1", "p2", "p4"}},
		{`h1~p`, []string{"p1", "p2", "p4"}},
		{`div + p`, []string{"p4"}},
		{`section > p`, []string{"p1", "p2", "p4"}},
		{`section p`, []string{"p1", "p2", "p3", "p4"}},
		{`section > h1 ~ div > p`, []string{"p3"}},
		{`p.lead ~ p`, []string{"p2", "p4"}},
	}

	for _, tc := range cases {
		got, err := doc.QuerySelectorAll(tc.sel)
		if err != nil {
			t.Fatalf("QuerySelectorAll(%q) unexpected error: %v", tc.sel, err)
		}
		assertIDs(t, tc.sel, got, tc.want...)
	}
}

func TestSelectorStructuralPseudoClasses(t *testing.T) {
	doc, err := Parse(`<!doctype html>
<html id="html">
<body>
  <ul id="list">
    <li id="li1">1</li>
    <li id="li2">2</li>
    <li id="li3">3</li>
    <li id="li4">4</li>
    <li id="li5">5</li>
  </ul>
  <div id="mixed">
    <span id="s1">a</span>
    <em id="e1">b</em>
    <span id="s2">c</span>
    <span id="s3">d</span>
    <p id="p1">only p</p>
  </div>
  <div id="only-wrap"><b id="only">solo</b></div>
  <div id="empty1"></div>
  <div id="empty2"><!-- comment only --></div>
  <div id="nonempty1">text</div>
  <div id="nonempty2"><span></span></div>
</body>
</html>`)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}

	cases := []struct {
		sel  string
		want []string
	}{
		{`:root`, []string{"html"}},
		{`#list > li:first-child`, []string{"li1"}},
		{`#list > li:last-child`, []string{"li5"}},
		{`#only-wrap > :only-child`, []string{"only"}},
		{`#list > :only-child`, nil},
		{`#list > li:nth-child(odd)`, []string{"li1", "li3", "li5"}},
		{`#list > li:nth-child(even)`, []string{"li2", "li4"}},
		{`#list > li:nth-child(2n+1)`, []string{"li1", "li3", "li5"}},
		{`#list > li:nth-child(2n + 1)`, []string{"li1", "li3", "li5"}},
		{`#list > li:nth-child(2n)`, []string{"li2", "li4"}},
		{`#list > li:nth-child(-n+3)`, []string{"li1", "li2", "li3"}},
		{`#list > li:nth-child(3n-1)`, []string{"li2", "li5"}},
		{`#list > li:nth-child(+4)`, []string{"li4"}},
		{`#list > li:nth-child(3)`, []string{"li3"}},
		{`#list > li:nth-last-child(1)`, []string{"li5"}},
		{`#list > li:nth-last-child(2)`, []string{"li4"}},
		{`#list > li:nth-last-child(-n+2)`, []string{"li4", "li5"}},
		{`#mixed > span:first-of-type`, []string{"s1"}},
		{`#mixed > span:last-of-type`, []string{"s3"}},
		{`#mixed > span:nth-of-type(2)`, []string{"s2"}},
		{`#mixed > span:nth-last-of-type(2)`, []string{"s2"}},
		{`#mixed > :only-of-type`, []string{"e1", "p1"}},
		{`div:empty`, []string{"empty1", "empty2"}},
	}

	for _, tc := range cases {
		got, err := doc.QuerySelectorAll(tc.sel)
		if err != nil {
			t.Fatalf("QuerySelectorAll(%q) unexpected error: %v", tc.sel, err)
		}
		assertIDs(t, tc.sel, got, tc.want...)
	}
}

func TestSelectorLogicalPseudoClasses(t *testing.T) {
	doc, err := Parse(`<!doctype html>
<div id="wrap">
  <button id="b1" class="btn primary">One</button>
  <button id="b2" class="btn secondary">Two</button>
  <button id="b3" class="btn danger" disabled>Three</button>
  <a id="a1" class="btn primary" href="/go">Link</a>
  <span id="s1" class="tag">Tag</span>
</div>`)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}

	cases := []struct {
		sel  string
		want []string
	}{
		{`#wrap > :not(button)`, []string{"a1", "s1"}},
		{`#wrap > button:not(.danger, .secondary)`, []string{"b1"}},
		{`#wrap > :is(a, span)`, []string{"a1", "s1"}},
		{`#wrap > :where(.primary, .danger)`, []string{"b1", "b3", "a1"}},
		// Recursive nesting
		{`#wrap > :is(button, a):not(:is(.danger, .secondary))`, []string{"b1", "a1"}},
		{`#wrap > :where(button:not(:disabled))`, []string{"b1", "b2"}},
	}

	for _, tc := range cases {
		got, err := doc.QuerySelectorAll(tc.sel)
		if err != nil {
			t.Fatalf("QuerySelectorAll(%q) unexpected error: %v", tc.sel, err)
		}
		assertIDs(t, tc.sel, got, tc.want...)
	}
}

func TestSelectorFormStateAndScopePseudoClasses(t *testing.T) {
	doc, err := Parse(`<!doctype html>
<form id="f">
  <input id="cb1" type="checkbox" checked>
  <input id="cb2" type="checkbox">
  <input id="txt1" type="text" required>
  <input id="txt2" type="text" readonly>
  <input id="txt3" type="text" disabled>
  <textarea id="ta1"></textarea>
  <select id="sel1" required>
    <option id="o1" value="1">One</option>
    <option id="o2" value="2" selected>Two</option>
  </select>
  <fieldset id="fs" disabled>
    <legend><input id="in-legend" type="text"></legend>
    <input id="in-fs" type="text">
  </fieldset>
  <a id="link1" href="https://example.com">Go</a>
  <a id="nolink">No href</a>
  <div id="editable" contenteditable="true">Edit me</div>
</form>`)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}

	cases := []struct {
		sel  string
		want []string
	}{
		{`:checked`, []string{"cb1", "o2"}},
		{`input:disabled`, []string{"txt3", "in-fs"}},
		{`input:enabled`, []string{"cb1", "cb2", "txt1", "txt2", "in-legend"}},
		{`:required`, []string{"txt1", "sel1"}},
		{`input:optional`, []string{"cb1", "cb2", "txt2", "txt3", "in-legend", "in-fs"}},
		{`:read-write`, []string{"txt1", "ta1", "in-legend", "editable"}},
		{`input:read-only`, []string{"cb1", "cb2", "txt2", "txt3", "in-fs"}},
		{`:link`, []string{"link1"}},
		{`:any-link`, []string{"link1"}},
	}

	for _, tc := range cases {
		got, err := doc.QuerySelectorAll(tc.sel)
		if err != nil {
			t.Fatalf("QuerySelectorAll(%q) unexpected error: %v", tc.sel, err)
		}
		assertIDs(t, tc.sel, got, tc.want...)
	}

	// :scope on element query
	form := doc.GetElementByID("f")
	scoped, err := form.QuerySelectorAll(":scope > a")
	if err != nil {
		t.Fatalf("QuerySelectorAll(:scope > a) failed: %v", err)
	}
	assertIDs(t, ":scope > a", scoped, "link1", "nolink")

	// :scope on Matches
	ok, err := form.Matches(":scope")
	if err != nil || !ok {
		t.Fatalf("form.Matches(:scope) = (%v, %v), want (true, nil)", ok, err)
	}
}

func TestSelectorEscapedIdentifiers(t *testing.T) {
	doc, err := Parse(`<!doctype html>
<div>
  <span id="a:b" class="sm:flex w-1/2">one</span>
  <span id="123" class="hover:bg-blue-500">two</span>
</div>`)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}

	cases := []struct {
		sel  string
		want []string
	}{
		{`#a\:b`, []string{"a:b"}},
		{`.sm\:flex`, []string{"a:b"}},
		{`.w-1\/2`, []string{"a:b"}},
		{`#\31 23`, []string{"123"}},
		{`.hover\:bg-blue-500`, []string{"123"}},
	}

	for _, tc := range cases {
		got, err := doc.QuerySelectorAll(tc.sel)
		if err != nil {
			t.Fatalf("QuerySelectorAll(%q) unexpected error: %v", tc.sel, err)
		}
		assertIDs(t, tc.sel, got, tc.want...)
	}
}

func TestSelectorInvalidErrors(t *testing.T) {
	doc, _ := Parse(`<div></div>`)
	invalid := []string{
		"",
		"   ",
		"div >",
		"div +",
		"div ~",
		"> div",
		"+ div",
		"~ div",
		"div > > p",
		"div,,p",
		"[attr",
		"[attr!=val]",
		"[attr=val z]",
		":unknown",
		"::before",
		":not()",
		":is()",
		":where()",
		":nth-child()",
		":nth-child(2 n)",
		":nth-child(2n++1)",
		":nth-child(foo)",
		"div:not(.a",
	}
	for _, sel := range invalid {
		if _, err := doc.QuerySelector(sel); !errors.Is(err, ErrInvalidSelector) {
			t.Errorf("QuerySelector(%q) error = %v, want ErrInvalidSelector", sel, err)
		}
	}
}
