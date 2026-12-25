package script

import (
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chinmay-sawant/own-browser/internal/loop"
	"github.com/chinmay-sawant/own-browser/internal/resource"
)

type testOrigin func(*http.Request) (*http.Response, error)

func (f testOrigin) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func reply(code int, media, body string) *http.Response {
	return &http.Response{StatusCode: code, Header: http.Header{"Content-Type": {media}, "Set-Cookie": {"private=1"}}, Body: io.NopCloser(strings.NewReader(body))}
}
func pageOptions(f testOrigin) Options {
	return Options{Page: PageOptions{URL: &url.URL{Scheme: "https", Host: "a.test", Path: "/todo/"}, Transport: f}}
}
func pump(t *testing.T, r *Runtime, ready func() bool) {
	t.Helper()
	deadline := time.After(3 * time.Second)
	for !ready() {
		select {
		case <-r.Loop().Wake():
			r.Loop().Tick()
		case <-deadline:
			t.Fatalf("pending=%d console=%q", len(r.page.pending), r.Console().Entries())
		}
	}
}
func settle(t *testing.T, r *Runtime) {
	t.Helper()
	pump(t, r, func() bool { return !r.Pending() && r.ScriptsDone() })
}
func TestScriptOrderClassic(t *testing.T) {
	const html = `<p id="first"></p><script src="block"></script><form id="add"></form>
 <script defer src="one"></script><script defer src="two"></script><script async src="async"></script>`
	gates := map[string]chan struct{}{}
	for _, s := range []string{"block", "one", "two", "async"} {
		gates["/todo/"+s] = make(chan struct{})
	}
	rt := browserRuntime(t, html, pageOptions(func(req *http.Request) (*http.Response, error) {
		select {
		case <-gates[req.URL.Path]:
		case <-req.Context().Done():
			return nil, req.Context().Err()
		}
		body := `console.log('` + req.URL.Path + `',!!document.getElementById("first"),!!document.getElementById("add"))`
		return reply(200, "text/javascript", body), nil
	}))
	runJS(t, rt, `document.addEventListener("DOMContentLoaded",()=>console.log("DOMContentLoaded"))`)
	rt.StartDocument(t.Context(), ExtractScripts(rt.Document()))
	for i, name := range []string{"block", "two", "async", "one"} {
		close(gates["/todo/"+name])
		pump(t, rt, func() bool { return len(rt.page.pending) == 3-i })
		if i == 1 && len(rt.Console().Entries()) != 1 {
			t.Fatal("defer executed too early")
		}
	}
	checkLog(t, rt, "/todo/block true false", "/todo/async true true", "/todo/one true true", "/todo/two true true", "DOMContentLoaded")
}

func TestScriptOrderModules(t *testing.T) {
	var a, b, missing atomic.Int32
	opt := pageOptions(func(req *http.Request) (*http.Response, error) {
		switch req.URL.Path {
		case "/todo/a.js":
			a.Add(1)
			return reply(200, "application/javascript", `import "./sub/b.js"; import "./sub/../sub/b.js"; console.log("a");`), nil
		case "/todo/sub/b.js":
			b.Add(1)
			return reply(200, "text/javascript", `import "../a.js"; console.log("b");`), nil
		case "/todo/missing.js":
			missing.Add(1)
			return reply(404, "text/javascript", `console.log("oops")`), nil
		}
		return nil, errors.New("unexpected module")
	})
	var failures []Diagnostic
	opt.OnDiagnostic = func(d Diagnostic) { failures = append(failures, d) }
	rt := browserRuntime(t, `<script type=module src="a.js"></script><script type=module src="./a.js"></script>
 <script type=module>import "./missing.js"; console.log("missing ran")</script>`, opt)
	rt.StartDocument(t.Context(), ExtractScripts(rt.Document()))
	settle(t, rt)
	if a.Load() != 1 || b.Load() != 1 || missing.Load() != 1 || len(failures) != 1 {
		t.Fatalf("a=%d b=%d missing=%d failures=%+v", a.Load(), b.Load(), missing.Load(), failures)
	}
	checkLog(t, rt, "b", "a")
}

func TestScriptOrderPolicy(t *testing.T) {
	var calls atomic.Int32
	opt := pageOptions(func(req *http.Request) (*http.Response, error) {
		calls.Add(1)
		switch req.URL.Path {
		case "/redirect":
			res := reply(302, "text/javascript", "")
			res.Header.Set("Location", "https://other.test/leak")
			return res, nil
		case "/large":
			return reply(200, "text/javascript", strings.Repeat(" ", 2<<20+1)), nil
		default:
			return reply(200, "text/plain", `console.log("oops")`), nil
		}
	})
	var failures []Diagnostic
	opt.OnDiagnostic = func(d Diagnostic) { failures = append(failures, d) }
	rt := browserRuntime(t, `<script src="/redirect"></script><script src="/large"></script><script src="/text"></script><script>console.log("after")</script>`, opt)
	rt.StartDocument(t.Context(), ExtractScripts(rt.Document()))
	settle(t, rt)
	if calls.Load() != 3 || len(failures) != 3 {
		t.Fatalf("calls=%d diagnostics=%+v", calls.Load(), failures)
	}
	checkLog(t, rt, "after")
}

func TestFetchResponse(t *testing.T) {
	var calls atomic.Int32
	rt := browserRuntime(t, "", pageOptions(func(req *http.Request) (*http.Response, error) {
		calls.Add(1)
		switch req.URL.Path {
		case "/data":
			return reply(200, "application/json", `["Read"]`), nil
		case "/bad":
			return reply(200, "application/json", `{`), nil
		default:
			return reply(404, "text/plain", "missing"), nil
		}
	}))
	runJS(t, rt, `(async()=>{
 const res=await fetch("/data");
 console.log(res.status,res.ok,res.headers.get("Content-Type"),res.headers.get("set-cookie")===null,(await res.json())[0],res.bodyUsed);
 try{await res.text()}catch(e){console.log("used",e.name)}
 try{await (await fetch("/bad")).json()}catch{console.log("bad JSON")}
 const missing=await fetch("/missing");
 console.log(missing.status,missing.ok,await missing.text());
 try{await fetch("https://other.test/")}catch{console.log("blocked")}
 })();console.log("sync")`)
	settle(t, rt)
	checkLog(t, rt, "sync", "200 true application/json true Read true", "used TypeError", "bad JSON", "404 false missing", "blocked")
	if calls.Load() != 3 {
		t.Fatalf("requests=%d", calls.Load())
	}
}

func TestFetchAbort(t *testing.T) {
	started, stopped := make(chan struct{}), make(chan struct{})
	rt := browserRuntime(t, "", pageOptions(func(req *http.Request) (*http.Response, error) {
		close(started)
		<-req.Context().Done()
		close(stopped)
		return reply(200, "text/plain", "late"), nil
	}))
	runJS(t, rt, `const c=new AbortController();fetch("/slow",{signal:c.signal}).then(()=>console.log("late"),e=>console.log(e.name))`)
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("request missing")
	}
	runJS(t, rt, `c.abort();c.abort()`)
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("request still active")
	}
	settle(t, rt)
	rt.Loop().Tick()
	checkLog(t, rt, "AbortError")
}

func TestFetchSingleDelivery(t *testing.T) {
	rt := browserRuntime(t, "", pageOptions(nil))
	var calls int
	rt.page.pending[1] = pendingRequest{cancel: func() {}, done: func(resp resource.Response, err error) {
		calls++
		if calls == 1 && rt.finishRequest(1, resp, err) {
			t.Fatal("re-entered callback")
		}
	}}
	if !rt.finishRequest(1, resource.Response{}, nil) || calls != 1 {
		t.Fatal("wrong completion count")
	}
}

func TestFetchXHR(t *testing.T) {
	rt := browserRuntime(t, "", pageOptions(func(req *http.Request) (*http.Response, error) {
		switch req.URL.Path {
		case "/ok":
			return reply(200, "text/plain", "data"), nil
		case "/slow":
			<-req.Context().Done()
		}
		return nil, errors.New("offline")
	}))
	runJS(t, rt, `function start(url,timeout=0){
 const x=new XMLHttpRequest();
 x.timeout=timeout;
 x.onreadystatechange=()=>console.log("state",x.readyState);
 for(const name of ["load","error","timeout","abort","loadend"])x.addEventListener(name,()=>console.log(name,x.status,x.responseText||"-"));
 x.open("GET",url);
 x.send();
 return x;
 }
 try{new XMLHttpRequest().open("GET","/",false)}catch{console.log("sync refused")}
 start("/ok")`)
	settle(t, rt)
	checkLog(t, rt, "sync refused", "state 1", "state 2", "state 3", "state 4", "load 200 data", "loadend 200 data")
	for _, name := range []string{"abort", "timeout", "error"} {
		switch name {
		case "abort":
			runJS(t, rt, `start("/slow").abort()`)
		case "timeout":
			runJS(t, rt, `start("/slow",5)`)
			rt.Loop().Clock().(*loop.FakeClock).Advance(time.Second)
			rt.Loop().Tick()
		case "error":
			runJS(t, rt, `start("/offline")`)
		}
		settle(t, rt)
		checkLog(t, rt, "state 1", "state 4", name+" 0 -", "loadend 0 -")
	}
}

func TestFetchQueuedAfterNavigation(t *testing.T) {
	rt := browserRuntime(t, "", pageOptions(func(req *http.Request) (*http.Response, error) {
		return reply(200, "text/plain", "late"), nil
	}))
	runJS(t, rt, `fetch("/queued").then(()=>console.log("late"))`)
	select {
	case <-rt.Loop().Wake():
	case <-time.After(time.Second):
		t.Fatal("missing posted response")
	}
	rt.Dispose()
	if rt.Loop().Tick() != 0 || rt.Pending() {
		t.Fatal("queued response survived disposal")
	}
	checkLog(t, rt)
}

func TestFormControlSelection(t *testing.T) {
	rt := browserRuntime(t, `<form id="f"><select name="letter"><option>A</option><option>B</option></select>
 <input name="mode" type="radio" checked value="left"><input name="mode" type="radio" value="right"></form>`, pageOptions(nil))
	runJS(t, rt, `
 const f=document.getElementById("f");
 const [a,b]=f.querySelectorAll("option"), [l,r]=f.querySelectorAll("input");
 console.log(a.selected,b.selected,l.checked,r.checked);
 b.selected=true;
 r.checked=true;
 console.log(a.selected,b.selected,l.checked,r.checked);
 const data=new FormData(f);
 console.log(data.getAll("letter").join(","),data.getAll("mode").join(","));
 `)
	checkLog(t, rt, "true false true false", "false true false true", "B right")
}
