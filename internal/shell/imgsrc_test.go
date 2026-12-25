package shell

import (
	"net/url"
	"strings"
	"testing"

	"github.com/chinmay-sawant/own-browser/internal/resource"
)

// The URL discovery fetches must be the exact src the sanitized document
// carries, otherwise a downloaded image is never matched to its <img>.
func TestImageSourceDiscoveryMatchesDocument(t *testing.T) {
	const doc = `<html><body>
<img src="//cdn.test/a-250.png" srcset="//cdn.test/a-500.png 2x" width="250" height="100">
<img srcset="/b-400.png 400w, /b-1600.png 1600w" width="10" height="10">
<picture><source type="image/webp" srcset="/c.webp"><img src="/c.png" width="5" height="5"></picture>
<img src="/d.png" width="5" height="5">
</body></html>`
	base, _ := url.Parse("https://a.test/page")
	entry, disc, err := staticDocument(resource.Response{URL: base, Status: 200, Body: doc}, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(disc.Images) != 4 {
		t.Fatalf("discovered %d images", len(disc.Images))
	}
	for _, im := range disc.Images {
		if !strings.Contains(entry.BaseHTML, `src="`+im.URL.String()+`"`) {
			t.Errorf("fetched %s is not the src in the document:\n%s", im.URL, entry.BaseHTML)
		}
	}
}
