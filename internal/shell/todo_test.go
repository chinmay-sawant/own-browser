package shell

import (
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	browser "github.com/chinmay-sawant/own-browser"
	"github.com/chinmay-sawant/own-browser/internal/document"
	"github.com/chinmay-sawant/ownframe"
)

type localRoundTrip func(*http.Request) (*http.Response, error)

func (f localRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func awaitPage(t *testing.T, h *browserHost, ready func() bool) {
	t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for !ready() {
		if time.Now().After(deadline) || h.message != "" {
			t.Fatalf("waiting for page: %q %q", h.message, contentText(t, h))
		}
		if err := h.onTick(t.Context()); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Millisecond)
	}
}
func evalPage(t *testing.T, h *browserHost, src string) {
	t.Helper()
	if _, err := h.live.runtime.Eval(t.Context(), "probe.js", src); err != nil {
		t.Fatal(err)
	}
	if err := h.flushLive(t.Context(), h.live); err != nil {
		t.Fatal(err)
	}
}
func enterForm(t *testing.T, h *browserHost) {
	t.Helper()
	e, ctx := h.page.Edit(), t.Context()
	for _, err := range []error{e.KeyDown(ctx, "enter"), e.Submit(ctx), e.KeyUp(ctx, "enter")} {
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestTodoLifecycle(t *testing.T) {
	h := liveHost(t)
	_, site, err := browser.LoadChapter("/todo/")
	if err != nil {
		t.Fatal(err)
	}
	var scripts, requests atomic.Int32
	slow, canceled := make(chan struct{}), make(chan struct{})
	h.fixtureTransport = localRoundTrip(func(req *http.Request) (*http.Response, error) {
		switch req.URL.Path {
		case "/todo/app.js":
			scripts.Add(1)
		case "/api/items":
			switch requests.Add(1) {
			case 2:
				return &http.Response{StatusCode: 500, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(`["lost"]`))}, nil
			case 4:
				close(slow)
				<-req.Context().Done()
				close(canceled)
				return nil, req.Context().Err()
			}
		default:
			return nil, errors.New("unexpected request")
		}
		return site.RoundTrip(req)
	})
	p := visitDemo(t, h, "todo/")
	doc := p.runtime.Document()
	items, status, retry := doc.GetElementByID("items"), doc.GetElementByID("status"), doc.GetElementByID("retry")
	check := func(name, state string, count int32, want ...string) {
		t.Helper()
		awaitPage(t, h, func() bool { return status.TextContent() == state })
		var rows, paint []string
		nodes, _ := items.QuerySelectorAll("li")
		for _, n := range nodes {
			rows = append(rows, n.TextContent())
		}
		display := h.page.Probe().Display()
		top := liveBox(t, p, items).Y
		for _, op := range display.Ops {
			if op.Kind == ownframe.DisplayOpText && op.Y/display.PointsPerPixel >= top && (op.Text == "Read" || op.Text == "Write" || op.Text == "lost") {
				paint = append(paint, op.Text)
			}
		}
		t.Logf("%s generation=%d scripts=%d items=%d status=%s DOM=%q painted=%q", name, p.runtime.Loop().Generation(), scripts.Load(), requests.Load(), state, rows, paint)
		if h.live != p || !p.loaded || h.addressText != "https://a.test/todo/" || h.history.Pending() || scripts.Load() != 1 || requests.Load() != count || !slices.Equal(rows, want) || !slices.Equal(paint, want) || !strings.Contains(contentText(t, h), state) {
			t.FailNow()
		}
		liveFrame(t, h, name)
	}
	check("ready", "Ready", 1, "Read")
	input, _ := doc.QuerySelector("input")
	clickLive(t, h, liveBox(t, p, input))
	if err := h.page.Edit().Type(t.Context(), "Write"); err != nil {
		t.Fatal(err)
	}
	evalPage(t, h, `console.log(document.querySelector("input").value)`)
	if !slices.Equal(p.runtime.Console().Entries(), []string{"Write"}) || !strings.Contains(contentText(t, h), "Write") {
		t.Fatalf("field %q %q", p.runtime.Console().Entries(), contentText(t, h))
	}
	enterForm(t, h)
	check("add", "Ready", 1, "Read", "Write")
	first, _ := items.QuerySelector("li")
	clickLive(t, h, liveBox(t, p, first))
	check("remove", "Ready", 1, "Write")
	clickLive(t, h, liveBox(t, p, retry))
	check("failure", "Retry", 2, "Write")
	clickLive(t, h, liveBox(t, p, retry))
	check("recovered", "Ready", 3, "Read")
	clickLive(t, h, liveBox(t, p, retry))
	select {
	case <-slow:
	case <-time.After(3 * time.Second):
		t.Fatal("slow request missing")
	}
	check("slow", "Loading", 4, "Read")
	next := visitDemo(t, h, "d1")
	select {
	case <-canceled:
	case <-time.After(3 * time.Second):
		t.Fatal("transport still active")
	}
	if !p.runtime.Disposed() || next.runtime.Loop().Generation() == p.runtime.Loop().Generation() || requests.Load() != 4 || contentText(t, h) != "Ready" {
		t.Fatal("old page survived navigation")
	}
	t.Logf("slow request canceled, next generation=%d", next.runtime.Loop().Generation())
}

func TestHistoryStateTraversal(t *testing.T) {
	h := liveHost(t)
	p := visitDemo(t, h, "d1")
	p.runtime.Console().Clear()
	evalPage(t, h, `
 const before=document;
 console.log(window===globalThis,navigator.language,location.origin);
 const u=new URL("./tags?a=x+y&a=%25",location.href);
 u.searchParams.append("q","a & b");
 console.log(u.href,u.searchParams.getAll("a").join(","));
 history.replaceState({n:1},"","?first");
 history.pushState({n:2},"","/second");
 try{history.pushState({},"","https://other.test/")}catch{console.log("blocked")}
 try{location.origin="https://other.test"}catch{}
 console.log(location.href,history.state.n);
 window.addEventListener("popstate",e=>console.log(document===before,location.href,e.state.n));
 history.back();`)
	if h.addressText != "https://a.test/second" {
		t.Fatal(h.addressText)
	}
	h.tickLive(t.Context())
	if h.addressText != "https://a.test/d1?first" {
		t.Fatal(h.addressText)
	}
	h.move(t.Context(), 1)
	want := []string{"true en-US https://a.test", "https://a.test/tags?a=x+y&a=%25&q=a+%26+b x y,%", "blocked", "https://a.test/second 2", "true https://a.test/d1?first 1", "true https://a.test/second 2"}
	if got := p.runtime.Console().Entries(); !slices.Equal(got, want) || h.live != p || h.addressText != "https://a.test/second" {
		t.Fatalf("history %q %q", got, h.message)
	}
}

func formProbe(t *testing.T, h *browserHost) *document.Node {
	t.Helper()
	p := visitDemo(t, h, "todo/")
	awaitPage(t, h, func() bool { return !p.runtime.Pending() })
	evalPage(t, h, `document.getElementById("tasks").innerHTML='<form id="probe" action="/book/next.html"><input id="a" name="task" value="A"><input name="task" value="B"><input id="c" name="task" value="C"><input type="checkbox" name="omit"><input id="box" name="ok" type="checkbox"><select id="sel" name="tag"><option>X</option><option value="a &amp; b">Y</option></select><button name="via" value="first">Go</button><button id="other" name="via" value="second">Other</button></form>';
 const probe=document.getElementById("probe"), sel=document.getElementById("sel");
 document.getElementById("c").disabled=true;
 document.getElementById("box").checked=true;
 sel.value="a & b";`)
	return p.runtime.Document().GetElementByID("probe")
}

const encodedFields = "task=A&task=B&ok=on&tag=a+%26+b&via="

func TestFormCanceledAndSubmitter(t *testing.T) {
	h := liveHost(t)
	form := formProbe(t, h)
	p := h.live
	evalPage(t, h, `probe.addEventListener("submit",event=>{
 event.preventDefault();
 console.log(new FormData(event.currentTarget).getAll("task").join(","),sel.selectedOptions[0].value,new URLSearchParams(new FormData(probe,event.submitter)).toString());
 });`)
	first, _ := form.QuerySelector("#a")
	clickLive(t, h, liveBox(t, p, first))
	enterForm(t, h)
	other, _ := form.QuerySelector("#other")
	clickLive(t, h, liveBox(t, p, other))
	want := []string{"A,B a & b " + encodedFields + "first", "A,B a & b " + encodedFields + "second"}
	if got := p.runtime.Console().Entries(); !slices.Equal(got, want) || h.history.Pending() || h.addressText != "https://a.test/todo/" {
		t.Fatalf("submit=%q %q", got, h.message)
	}
}

func TestFormDefaultNavigation(t *testing.T) {
	for _, method := range []string{"GET", "POST"} {
		t.Run(method, func(t *testing.T) {
			h := liveHost(t)
			form := formProbe(t, h)
			form.SetAttribute("method", method)
			var calls atomic.Int32
			h.live.transport = localRoundTrip(func(req *http.Request) (*http.Response, error) {
				calls.Add(1)
				b, err := io.ReadAll(req.Body)
				if err != nil || req.Method != "POST" || req.Header.Get("Content-Type") != "application/x-www-form-urlencoded" || string(b) != encodedFields+"first" {
					t.Errorf("unexpected POST %s %q %v", req.Method, b, err)
				}
				return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/html"}}, Body: io.NopCloser(strings.NewReader("<p>Posted</p>"))}, nil
			})
			clickLive(t, h, liveBox(t, h.live, form.DefaultSubmitter()))
			awaitPage(t, h, func() bool { return !h.history.Pending() })
			entry, _ := h.history.Current()
			if entry.URL.Path != "/book/next.html" || h.live != nil || method == "GET" && (calls.Load() != 0 || entry.URL.RawQuery != encodedFields+"first") || method == "POST" && (calls.Load() != 1 || entry.URL.RawQuery != "" || !strings.Contains(contentText(t, h), "Posted")) {
				t.Fatalf("%s calls=%d %q %q", entry.URL, calls.Load(), h.message, contentText(t, h))
			}
		})
	}
}
