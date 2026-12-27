package shell

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

// Sites load most of their code by inserting script elements.
func TestInsertedScriptsRun(t *testing.T) {
	files := map[string]string{
		"/dyn.js": `console.log('dyn ' + document.currentScript.src.slice(-6))`,
		"/o1.js":  `console.log('ordered1')`,
		"/o2.js":  `console.log('ordered2')`,
	}
	page := `<!doctype html><body><script>
	var s = document.createElement('script'); s.src = '/dyn.js'; s.onload = () => console.log('onload'); document.head.appendChild(s);
	for (const u of ['/o1.js', '/o2.js']) { const e = document.createElement('script'); e.async = false; e.src = u; document.body.append(e) }
	var i = document.createElement('script'); i.text = "console.log('inline')"; document.head.appendChild(i);
	var d = document.createElement('div'); d.innerHTML = "<script>console.log('markup')<\/script>"; document.body.appendChild(d);
	d.setAttribute('data-k', 'v'); console.log('attr ' + d.attributes['data-k'].value);
	</script></body>`
	tr := remoteSiteTransport(func(r *http.Request) (*http.Response, error) {
		if body, ok := files[r.URL.Path]; ok {
			return makeHTTPResp(r, 200, "text/javascript", body), nil
		}
		return makeHTTPResp(r, 200, "text/html; charset=utf-8", page), nil
	})
	h := newRemoteTestHost(t, RunOptions{SandboxFactory: remoteScriptSandboxFactory(t), DisableAudio: true}, tr)
	navigateAndWait(t, h, "http://app.test/")

	want := []string{"inline", "attr v", "dyn dyn.js", "onload", "ordered1", "ordered2"}
	var got []string
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		_ = h.onTick(t.Context())
		if got = h.live.runtime.Console().Entries(); len(got) >= len(want) {
			break
		}
	}
	for _, w := range want {
		if !slices.Contains(got, w) {
			t.Fatalf("missing %q in %q (msg=%q)", w, got, h.message)
		}
	}
	if slices.Contains(got, "markup") || slices.Index(got, "ordered1") > slices.Index(got, "ordered2") {
		t.Fatalf("markup script ran or order broke: %q", got)
	}
}

// Markup that follows a script upgrades as the parser reaches it, before the
// next script runs.
func TestParsedElementsAfterAScriptUpgrade(t *testing.T) {
	page := `<!doctype html><head><script>
	customElements.define('x-p', class extends HTMLElement{connectedCallback(){console.log('connected ' + this.id)}});
	</script></head><body><div><x-p id="one"></x-p></div><script>console.log('next script')</script><x-p id="two"></x-p></body>`
	tr := remoteSiteTransport(func(r *http.Request) (*http.Response, error) {
		return makeHTTPResp(r, 200, "text/html; charset=utf-8", page), nil
	})
	h := newRemoteTestHost(t, RunOptions{SandboxFactory: remoteScriptSandboxFactory(t), DisableAudio: true}, tr)
	navigateAndWait(t, h, "http://app.test/")
	_ = h.onTick(t.Context())

	want := []string{"connected one", "next script", "connected two"}
	if got := h.live.runtime.Console().Entries(); !slices.Equal(got, want) {
		t.Fatalf("console = %q, want %q (msg=%q)", got, want, h.message)
	}
}

// Sites ship whole-application stylesheets of several megabytes. Dropping one
// leaves the page unstyled.
func TestLargeStylesheetApplies(t *testing.T) {
	sheet := "#box{width:123px;height:45px}\n" + strings.Repeat(".unused{color:#000000}\n", 200_000)
	tr := remoteSiteTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/app.css" {
			return makeHTTPResp(r, 200, "text/css", sheet), nil
		}
		return makeHTTPResp(r, 200, "text/html; charset=utf-8", `<!doctype html><head><link rel="stylesheet" href="/app.css"></head><body><div id="box">x</div></body>`), nil
	})
	h := newRemoteTestHost(t, RunOptions{DisableAudio: true}, tr)
	navigateAndWait(t, h, "http://app.test/")
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		_ = h.onTick(t.Context())
		if box, ok := h.page.BoxByID("box"); ok && box.W == 123 {
			return
		}
	}
	box, _ := h.page.BoxByID("box")
	t.Fatalf("stylesheet of %d bytes not applied: box=%+v msg=%q", len(sheet), box, h.message)
}

// The toolbar covers the top of the window, so a page's viewport starts below
// it. A fixed site header must not end up underneath.
func TestFixedPageHeaderSitsBelowTheToolbar(t *testing.T) {
	page := `<!doctype html><body style="margin:0"><div id="bar" style="position:fixed;top:0;left:0;width:100%;height:56px">Header</div></body>`
	tr := remoteSiteTransport(func(r *http.Request) (*http.Response, error) {
		return makeHTTPResp(r, 200, "text/html; charset=utf-8", page), nil
	})
	h := newRemoteTestHost(t, RunOptions{DisableAudio: true}, tr)
	navigateAndWait(t, h, "http://app.test/")
	_ = h.onTick(t.Context())

	if box, ok := h.page.BoxByID("bar"); !ok || box.Y != contentTop {
		t.Fatalf("header y = %v (found %v), want %d", box.Y, ok, contentTop)
	}
}
