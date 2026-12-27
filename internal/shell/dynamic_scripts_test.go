package shell

import (
	"net/http"
	"slices"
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
