package shell

import (
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/chinmay-sawant/own-browser/internal/resource"
	"github.com/chinmay-sawant/ownframe"
)

func TestLinksOpenInNewTabs(t *testing.T) {
	h := newBrowserHost(t.Context(), RunOptions{})
	t.Cleanup(h.close)
	h.client = resource.NewClientWithTransport(siteFunc(func(r *http.Request) (*http.Response, error) {
		page := `<title>` + r.URL.Path + `</title><a href="/marked" target="_blank">m</a>`
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/html"}},
			Body: io.NopCloser(strings.NewReader(page)), Request: r}, nil
	}))
	page, err := ownframe.NewWithOptions(ownframe.Config{Width: 800, Height: 600, HTML: "<p></p>", StaticHTML: true})
	if err != nil {
		t.Fatal(err)
	}
	h.page = page
	page.Handle(h.handlers())
	wait := func(tab *Tab, path string) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for tab.Title() != path {
			if time.Now().After(deadline) {
				t.Fatalf("tab title %q, want %q", tab.Title(), path)
			}
			if err := h.onTick(t.Context()); err != nil {
				t.Fatal(err)
			}
			time.Sleep(time.Millisecond)
		}
	}
	link := func(path string) *url.URL {
		return &url.URL{Scheme: "https", Host: "a.example.com", Path: path}
	}
	first := h.Tab
	h.submit(link("/start").String())
	wait(first, "/start")

	if err := h.onOpenLinkNewTab(t.Context(), link("/middle")); err != nil {
		t.Fatal(err)
	}
	if h.Tab != first || len(h.tabs) != 2 {
		t.Fatalf("middle click left %d tabs, switched = %v", len(h.tabs), h.Tab != first)
	}
	background := h.tabs[1]
	wait(background, "/middle")
	h.SwitchToTab(t.Context(), background.ID)
	if background.unshown != nil || h.addressText != link("/middle").String() {
		t.Fatalf("background tab shows %q", h.addressText)
	}
	h.SwitchToTab(t.Context(), first.ID)

	h.newTabKey = func() bool { return true }
	if err := h.onOpenLink(t.Context(), link("/ctrl")); err != nil {
		t.Fatal(err)
	}
	if h.Tab != first || len(h.tabs) != 3 {
		t.Fatalf("Ctrl+click left %d tabs, switched = %v", len(h.tabs), h.Tab != first)
	}

	h.newTabKey = func() bool { return false }
	if err := h.onOpenLink(t.Context(), link("/marked")); err != nil {
		t.Fatal(err)
	}
	if h.Tab == first || len(h.tabs) != 4 {
		t.Fatalf("target=_blank left %d tabs, switched = %v", len(h.tabs), h.Tab != first)
	}
	wait(h.Tab, "/marked")
}
