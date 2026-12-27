package shell

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chinmay-sawant/own-browser/internal/resource"
	"github.com/chinmay-sawant/ownframe"
)

func TestDownloadsFilesAndMailLinks(t *testing.T) {
	h := newBrowserHost(t.Context(), RunOptions{})
	t.Cleanup(h.close)
	h.downloadDir = t.TempDir()
	h.client = resource.NewClientWithTransport(siteFunc(func(r *http.Request) (*http.Response, error) {
		header := http.Header{"Content-Type": {"text/html"}}
		body := `<title>home</title><a href="mailto:a%40b.example?subject=x">mail</a>`
		switch r.URL.Path {
		case "/file":
			header.Set("Content-Type", "application/pdf")
			header.Set("Content-Disposition", `attachment; filename="../../.evil.pdf"`)
			body = "%PDF"
		case "/notes":
			header.Set("Content-Type", "text/plain")
			body = `<script>x</script>`
		}
		return &http.Response{StatusCode: 200, Header: header, ContentLength: int64(len(body)),
			Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	}))
	page, err := ownframe.NewWithOptions(ownframe.Config{Width: 800, Height: 600, HTML: "<p></p>", StaticHTML: true})
	if err != nil {
		t.Fatal(err)
	}
	h.page = page
	page.Handle(h.handlers())
	wait := func(done func() bool) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for !done() {
			if time.Now().After(deadline) {
				t.Fatalf("timed out; message %q", h.message)
			}
			if err := h.onTick(t.Context()); err != nil {
				t.Fatal(err)
			}
			time.Sleep(time.Millisecond)
		}
	}
	files := func() []string {
		entries, err := os.ReadDir(h.downloadDir)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, e := range entries {
			names = append(names, e.Name())
		}
		return names
	}
	h.submit("https://a.example.com/home")
	wait(func() bool { return h.Tab.Title() == "home" })
	if !strings.Contains(h.bodyHTML, "mailto:") {
		t.Fatalf("mail link removed: %s", h.bodyHTML)
	}

	h.follow("mailto:a%40b.example?subject=x")
	if h.offer == nil || h.offer.text != "Email address: a@b.example" {
		t.Fatalf("mail offer = %+v", h.offer)
	}

	h.follow("/file")
	wait(func() bool { return h.offer != nil && h.offer.yes == "Save" })
	if len(files()) != 0 || h.Tab.Title() != "home" {
		t.Fatalf("saved before asking, or left the page: %v", files())
	}
	if err := os.WriteFile(filepath.Join(h.downloadDir, "evil.pdf"), []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := h.onClick(t.Context(), ownframe.Box{Action: "offer-yes"}); err != nil {
		t.Fatal(err)
	}
	wait(func() bool { return h.saving == 0 })
	saved, err := os.ReadFile(filepath.Join(h.downloadDir, "evil (1).pdf"))
	if err != nil || string(saved) != "%PDF" || len(files()) != 2 {
		t.Fatalf("saved %q, files %v, %v", saved, files(), err)
	}

	h.follow("/notes")
	wait(func() bool { return h.Tab.Title() == "notes" })
	if !strings.Contains(h.bodyHTML, "&lt;script&gt;") {
		t.Fatalf("text not shown as text: %s", h.bodyHTML)
	}
}
