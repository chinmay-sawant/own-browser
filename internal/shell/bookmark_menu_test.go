package shell

import (
	"strconv"
	"testing"

	"github.com/chinmay-sawant/ownframe"

	"github.com/chinmay-sawant/own-browser/internal/render"
)

func TestAllBookmarksMenu(t *testing.T) {
	h := &browserHost{ctx: t.Context()}
	h.Tab = &Tab{}
	h.tabs = []*Tab{h.Tab}
	page, err := render.NewSize(t.Context(), h.composeHTML("<p>hi</p>", ""), 1280, 720)
	if err != nil {
		t.Fatal(err)
	}
	h.page = page
	h.bodyHTML = "<p>hi</p>"
	if _, ok := page.BoxByID("ob-bm-all"); !ok {
		t.Fatal("no All bookmarks button")
	}
	if _, ok := page.BoxByID("ob-bmm-0"); ok {
		t.Fatal("menu showing before the click")
	}
	if err := h.onClick(t.Context(), ownframe.Box{ID: "ob-bm-all", Action: "bookmarks-all"}); err != nil {
		t.Fatal(err)
	}
	last := len(bookmarks) - 1
	box, ok := page.BoxByID("ob-bmm-" + strconv.Itoa(last))
	if !ok || box.W <= 0 || box.Y < 84 || box.X < 900 {
		t.Fatalf("last menu item missing or misplaced: %+v ok=%v", box, ok)
	}
	if err := h.onKeyDown(t.Context(), "escape"); err != nil {
		t.Fatal(err)
	}
	if _, ok := page.BoxByID("ob-bmm-0"); ok {
		t.Fatal("Escape left the menu open")
	}
}
