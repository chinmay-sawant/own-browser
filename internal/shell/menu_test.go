package shell

import (
	"strings"
	"testing"

	"github.com/chinmay-sawant/own-browser/internal/resource"
)

// A checkbox outside a form opens menus through CSS, so it has to stay.
func TestMenuCheckboxIsKept(t *testing.T) {
	resp := formResponse(t)
	resp.Body = `<input type="checkbox" id="m" class="toggle" data-action="win-close" onclick="x()"><label for="m">Menu</label><input type="text" id="t">`
	entry, _, err := staticDocument(resource.Response(resp), false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(entry.HTML, `type="checkbox"`) || strings.Contains(entry.HTML, `for="m"`) ||
		strings.Contains(entry.HTML, "win-close") || strings.Contains(entry.HTML, "onclick") || strings.Contains(entry.HTML, `type="text"`) {
		t.Fatalf("prepared page: %s", entry.HTML)
	}
}
