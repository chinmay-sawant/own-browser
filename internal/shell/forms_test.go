package shell

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/chinmay-sawant/own-browser/internal/render"
	"github.com/chinmay-sawant/own-browser/internal/resource"
	"github.com/chinmay-sawant/ownframe"
)

const formHTML = `<form action="/s" method="get"><input type="hidden" name="h" value="1">
<label for="q">Find</label><input id="q" name="q"><input type="checkbox" name="c" checked>
<input type="file" name="f"><button name="go" value="yes">Go</button></form>
<input id="ob-address"><div data-action="win-close">x</div>`

func formResponse(t *testing.T) resource.Response {
	t.Helper()
	u, err := url.Parse("https://a.example.com/x")
	if err != nil {
		t.Fatal(err)
	}
	return resource.Response{URL: u, Status: 200, Body: formHTML}
}

func TestStaticFormsKeepControlsAndEncode(t *testing.T) {
	first, _, err := staticDocument(formResponse(t), false)
	if err != nil {
		t.Fatal(err)
	}
	second, _, _ := staticDocument(formResponse(t), false)
	form := first.Forms[0]
	if form.Action.String() != "https://a.example.com/s" || len(form.Fields) != 4 {
		t.Fatalf("form = %v with %d fields", form.Action, len(form.Fields))
	}
	if form.Fields[1].ID == second.Forms[0].Fields[1].ID {
		t.Fatal("two documents share a control id, so typed text would carry over")
	}
	for _, bad := range []string{`type="file"`, `type="hidden"`, `id="ob-address"`, "win-close"} {
		if strings.Contains(first.HTML, bad) {
			t.Errorf("page kept %s", bad)
		}
	}
	if !strings.Contains(first.HTML, `for="`+form.Fields[1].ID+`"`) {
		t.Error("label lost its field")
	}
	got := encodeForm(form, defaultSubmitter(form),
		func(string) string { return "a b&c" }, func(string) bool { return true })
	if want := "h=1&q=a+b%26c&c=on&go=yes"; got != want {
		t.Fatalf("encoded %q, want %q", got, want)
	}
}

type siteFunc func(*http.Request) (*http.Response, error)

func (f siteFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// Drives a laid out page through typing, Enter and a button click.
func TestTypeAndSubmitForm(t *testing.T) {
	seen := make(chan string, 8)
	h := newBrowserHost(t.Context(), RunOptions{})
	t.Cleanup(h.close)
	h.client = resource.NewClientWithTransport(siteFunc(func(r *http.Request) (*http.Response, error) {
		body := ""
		if r.Body != nil {
			b, _ := io.ReadAll(r.Body)
			body = string(b)
		}
		seen <- r.Method + " " + r.URL.RequestURI() + " " + body
		page := `<form action="/search"><input name="q"><select name="s"><option value="a">A</option>` +
			`<option value="b" selected>B</option></select><textarea name="t">hi</textarea>` +
			`<input type="checkbox" name="on" checked><input type="checkbox" name="off" checked><button>Go</button></form>`
		if r.URL.Path == "/search" {
			page = `<form action="/login" method="post"><input type="password" name="p"><button>In</button></form>`
		}
		return &http.Response{StatusCode: 200, Request: r, Header: http.Header{"Content-Type": {"text/html; charset=utf-8"}},
			Body: io.NopCloser(strings.NewReader(page))}, nil
	}))
	page, err := ownframe.NewWithOptions(ownframe.Config{
		HTML: h.composeHTML("", ""), StaticHTML: true, Width: 800, Height: 600, RetainState: true, Theme: render.DefaultTheme,
	})
	if err != nil {
		t.Fatal(err)
	}
	h.page = page
	page.Handle(h.handlers())
	wait := func(want string) {
		t.Helper()
		select {
		case res := <-h.results:
			h.finish(context.Background(), res)
		case <-time.After(5 * time.Second):
			t.Fatal("no navigation for " + want)
		}
		if got := <-seen; got != want {
			t.Fatalf("request = %q, want %q", got, want)
		}
	}
	field := func(i int) string {
		current, _ := h.history.Current()
		return current.Forms[0].Fields[i].ID
	}
	click := func(id string) {
		t.Helper()
		box, ok := page.BoxByID(id)
		if !ok {
			t.Fatalf("control %s was not laid out", id)
		}
		if err := page.Click(t.Context(), box.X+box.W/2, box.Y+box.H/2); err != nil {
			t.Fatal(err)
		}
	}
	h.submit("http://site.example.com/")
	wait("GET / ")

	click(field(4)) // unticks the box named "off"
	click(field(0))
	page.Form().SetFormValue(field(0), "cats")
	if page.Form().FocusID() != field(0) {
		t.Fatalf("clicking the input focused %q", page.Form().FocusID())
	}
	// OwnFrame calls this handler for Enter.
	if err := h.onSubmit(t.Context()); err != nil {
		t.Fatal(err)
	}
	wait("GET /search?q=cats&s=b&t=hi&on=on ")

	page.Form().SetFormValue(field(0), "secret")
	click(field(1))
	wait("POST /login p=secret")
}
