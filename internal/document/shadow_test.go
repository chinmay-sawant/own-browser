package document

import (
	"strings"
	"testing"
)

func TestShadowRootFlatTreeSerializationAndConnected(t *testing.T) {
	doc, err := Parse(`<!doctype html><html><body><my-card id="c"><b slot="title">Title</b><p>Body</p></my-card></body></html>`)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	card := doc.GetElementByID("c")
	if card == nil {
		t.Fatal("missing #c")
	}
	sr, err := card.AttachShadow()
	if err != nil {
		t.Fatalf("AttachShadow: %v", err)
	}
	if !sr.Connected() {
		t.Fatal("expected shadow root of connected host to report Connected()=true")
	}

	hdr := doc.CreateElement("header")
	titleSlot := doc.CreateElement("slot")
	titleSlot.SetAttribute("name", "title")
	_, _ = hdr.AppendChild(titleSlot)

	bodyWrap := doc.CreateElement("section")
	defaultSlot := doc.CreateElement("slot")
	_, _ = bodyWrap.AppendChild(defaultSlot)

	emptySlot := doc.CreateElement("slot")
	emptySlot.SetAttribute("name", "footer")
	_, _ = emptySlot.AppendChild(doc.CreateTextNode("DefaultFooter"))

	_, _ = sr.AppendChild(hdr)
	_, _ = sr.AppendChild(bodyWrap)
	_, _ = sr.AppendChild(emptySlot)

	if !hdr.Connected() {
		t.Fatal("expected element inside shadow root to report Connected()=true")
	}

	html := doc.SerializeHTML()
	for _, want := range []string{
		`<header><b slot="title">Title</b></header>`,
		`<section><p>Body</p></section>`,
		`DefaultFooter`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("SerializeHTML missing %q;\ngot:\n%s", want, html)
		}
	}
}
