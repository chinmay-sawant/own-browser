package script

import (
	"context"
	"errors"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/chinmay-sawant/own-browser/internal/document"
	"github.com/chinmay-sawant/own-browser/internal/loop"
)

func browserRuntime(t *testing.T, html string, opts Options) *Runtime {
	t.Helper()
	doc, err := document.Parse(html)
	if err != nil {
		t.Fatal(err)
	}
	if opts.OnDiagnostic == nil {
		opts.OnDiagnostic = func(d Diagnostic) { t.Errorf("unexpected diagnostic: %+v", d) }
	}
	rt, err := NewRuntime(testCapability(t), doc, loop.New(1, loop.NewFakeClock(time.Unix(0, 0))), nil, nil, opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(rt.Dispose)
	return rt
}

func runJS(t *testing.T, rt *Runtime, src string) {
	t.Helper()
	if _, err := rt.Eval(t.Context(), "embedded://test", src); err != nil {
		t.Fatal(err)
	}
}

func checkLog(t *testing.T, rt *Runtime, want ...string) {
	t.Helper()
	got := rt.Console().Entries()
	if !slices.Equal(got, want) {
		t.Fatalf("log = %q, want %q", got, want)
	}
	t.Logf("generation %d: %q", rt.Loop().Generation(), got)
	rt.Console().Clear()
}

func TestOnlyTrailingClassicScripts(t *testing.T) {
	const html = `<head><script>console.log("head")</script></head>
	<body>
	<script>console.log("before content")</script>
	<p><script>console.log("nested")</script></p>
	<script src="">console.log("external")</script>
	<script type="module">console.log("module")</script>
	<script>console.log("first")</script>
	<!-- ignored -->
	<script>
		throw Error("recover")
	</script>
	<script>console.log("last")</script>
	</body>`
	rt := browserRuntime(t, html, Options{OnDiagnostic: func(Diagnostic) {}})
	diags := rt.RunClassicScripts(t.Context(), "embedded://test", ExtractScripts(rt.Document()))
	if len(diags) != 6 || !strings.Contains(diags[3].Message, "external") || !strings.Contains(diags[4].Message, "module") || diags[5].Line != 2 || diags[5].URL != "embedded://test" {
		t.Fatalf("diagnostics = %+v", diags)
	}
	checkLog(t, rt, "first", "last")
}

func TestNativeAndScriptJobCheckpoints(t *testing.T) {
	ctx := t.Context()
	html := strings.Replace(fixtureD2HTML, "<button", `<div id="outer"><button`, 1)
	html = strings.Replace(html, "</button>", "</button></div>", 1)
	rt := browserRuntime(t, html, Options{})
	rt.RunClassicScripts(ctx, "embedded://d2", ExtractScripts(rt.Document()))
	runJS(t, rt, `
		const outer=document.querySelector("#outer");
		outer.addEventListener("click", () => console.log("capture"), true);
		outer.addEventListener("click", () => console.log("bubble"));
	`)
	if _, err := rt.DispatchClick(ctx, rt.Document().GetElementByID("inc")); err != nil {
		t.Fatal(err)
	}
	rt.Loop().RunDue()
	checkLog(t, rt, "capture", "click 1", "promise", "microtask", "bubble", "timer")
	runJS(t, rt, `button.click()`)
	rt.Loop().RunDue()
	checkLog(t, rt, "capture", "click 2", "bubble", "promise", "microtask", "timer")
	runJS(t, rt, `
		queueMicrotask(() => console.log("first"));
		Promise.resolve().then(() => console.log("second"));
	`)
	checkLog(t, rt, "first", "second")
}

func TestWindowAndControlEvents(t *testing.T) {
	ctx := t.Context()
	var x, y float64
	rt := browserRuntime(t, `<input id="name">`, Options{Viewport: func() (float64, float64, float64, float64) { return 640, 480, x, y }})
	doc := rt.Document()
	runJS(t, rt, `
		const field = document.querySelector("input");
		document.addEventListener("DOMContentLoaded", function(e) {
			console.log("ready",this===document,e.target===document);
		});
		addEventListener("load",function(e){console.log("load",this===window,e.currentTarget===window)});
		window.addEventListener("scroll",()=>console.log("scroll",scrollX,scrollY));
		window.addEventListener("resize",()=>console.log("resize",innerWidth,innerHeight));
		field.addEventListener("keydown",e=>{console.log(e.type,e.key); e.preventDefault()});
		field.addEventListener("input",e=>console.log(e.type,e.target.value));
		document.addEventListener("change",function(e){console.log(this===document,e.target===field,e.target.value)});
	`)
	fire := func(n *document.Node, typ string) bool {
		t.Helper()
		ev := &loop.Event{Type: typ, Key: "a", Bubbles: true, Cancelable: true}
		var ok bool
		var err error
		if n == nil {
			ok, err = rt.DispatchWindow(ctx, ev)
		} else {
			ok, err = rt.DispatchEvent(ctx, n, ev)
		}
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	fire(doc.Root(), "DOMContentLoaded")
	fire(nil, "load")
	x, y = 9, 20
	fire(doc.Root(), "scroll")
	fire(nil, "resize")
	field := doc.GetElementByID("name")
	if fire(field, "keydown") {
		t.Fatal("keydown should have been canceled")
	}
	field.SetAttribute("value", "a")
	fire(field, "input")
	fire(field, "change")
	checkLog(t, rt, "ready true true", "load true true", "scroll 9 20", "resize 640 480", "keydown a", "input a", "true true a")
	other, err := document.Parse(`<input id="name">`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = rt.DispatchClick(ctx, other.GetElementByID("name")); !errors.Is(err, document.ErrWrongDocument) {
		t.Fatalf("foreign event error = %v", err)
	}
}

func TestLiveStyleAndLayout(t *testing.T) {
	rt := browserRuntime(t, `<p id="t"> <b>x</b></p>`, Options{Layout: func(ctx context.Context, n *document.Node) (Layout, error) {
		if _, ok := ctx.Deadline(); !ok {
			t.Error("no layout deadline")
		}
		return Layout{X: 1.5, Y: 7, Width: 140, Height: 33, Style: map[string]string{"background-color": n.Style().GetProperty("background-color")}}, nil
	}})
	runJS(t, rt, `
		const p = document.querySelector("p");
		console.log(p.ownerDocument===document,document.ownerDocument===null,p.firstChild.nodeType,p.children.length,p.childNodes.length);
		p.classList.add("a","a","b");
		p.classList.toggle("b",false);
		p.classList.toggle("b",false);
		console.log(p.className,p.matches(".a"),p.classList.contains("b"));
		try { p.classList.add("c","bad token"); } catch (e) { console.log(p.className); }
		p.style.backgroundColor = "red";
		const css = getComputedStyle(p);
		console.log(css.backgroundColor,css.getPropertyValue("background-color"));
		const box = p.getBoundingClientRect();
		console.log(box.left,box.right,box.bottom,box.height);
		p.style.setProperty("background-color","blue");
		console.log(css.backgroundColor,p.style.removeProperty("background-color"),css.backgroundColor==="");
	`)
	checkLog(t, rt, "true true 3 1 2", "a true false", "a", "red red", "1.5 141.5 40 33", "blue blue true")
}

func TestObserverBatchAndReentry(t *testing.T) {
	rt := browserRuntime(t, `<div id="box" class="old"></div>`, Options{})
	runJS(t, rt, `
		const node = document.getElementById("box");
		const span = document.createElement("span");
		const observer = new MutationObserver((records,self)=>{
			console.log(records.length,records[0].target===node,self===observer);
			if(records.length===2) {
				console.log(records[0].attributeName,records[0].oldValue,records[1].addedNodes[0]===span);
				span.remove();
			} else {
				console.log(records[0].type,records[0].removedNodes[0]===span);
				self.disconnect();
				node.id = "done";
			}
		});
		observer.observe(node,{attributeOldValue:true,childList:true});
		node.className = "new";
		node.appendChild(span);
		queueMicrotask(()=>console.log("next"));
		console.log("sync");
	`)
	checkLog(t, rt, "sync", "2 true true", "class old true", "next", "1 true true", "childList true")
}

func TestListenerExceptionAndRemoval(t *testing.T) {
	var diagnostics []Diagnostic
	rt := browserRuntime(t, `<a id="link">x</a><script>
		const a=document.querySelector("a");
		a.addEventListener("click",e=>{e.preventDefault(); throw Error("boom")},{once:true});
		const gone=()=>console.log("removed");
		function second(e){a.removeEventListener("click",gone); console.log("second",e.defaultPrevented)}
		a.addEventListener("click",second);
		a.addEventListener("click",second);
		a.addEventListener("click",gone);
	</script>`, Options{OnDiagnostic: func(d Diagnostic) { diagnostics = append(diagnostics, d) }})
	rt.RunClassicScripts(t.Context(), "embedded://listener", ExtractScripts(rt.Document()))
	for _, want := range []bool{false, true} {
		if ok, err := rt.DispatchClick(t.Context(), rt.Document().GetElementByID("link")); err != nil || ok != want {
			t.Fatalf("allowed=%v, err=%v, want %v", ok, err, want)
		}
	}
	if len(diagnostics) != 1 || diagnostics[0].Line != 3 || diagnostics[0].URL != "embedded://listener" || !strings.Contains(diagnostics[0].Message, "boom") {
		t.Fatalf("diagnostics: %+v", diagnostics)
	}
	checkLog(t, rt, "second true", "second false")
}

func TestObserverEmptyOldValue(t *testing.T) {
	rt := browserRuntime(t, `<div id="box"></div>`, Options{})
	runJS(t, rt, `
		const box = document.getElementById("box");
		const obs = new MutationObserver(() => console.log("unexpected delivery"));
		obs.observe(box, {attributeOldValue:true});
		box.setAttribute("hidden", "");
		box.removeAttribute("hidden");
		const batch = obs.takeRecords();
		console.log(batch.length, batch[0].oldValue === null, batch[1].oldValue === "");
	`)
	checkLog(t, rt, "2 true true")
}

func TestDetachedWrapperLifetime(t *testing.T) {
	rt := browserRuntime(t, `<div id="host"></div>`, Options{})
	runJS(t, rt, `
		const host = document.getElementById("host");
		function createNode() {
			const n = document.createElement("span");
			n.addEventListener("click", () => console.log(n.id));
			host.appendChild(n);
			n.remove();
			return n;
		}
		const retained = createNode();
		retained.id = "held";
		for (let i=0; i<1024; i++) createNode();
	`)
	// Promote a weak handle only when checking it. The first retained node
	// and its callback must survive even though no live element points to it.
	doc := rt.Document()
	key := doc.GetElementByID("host").Key()
	key.Serial++ // retained
	var dead int
	for attempt := 0; attempt < 8; attempt++ {
		runtime.GC()
		dead = 0
		for i := 1; i <= 1024; i++ {
			k := key
			k.Serial += uint64(i)
			if _, ok := doc.NodeByKey(k); !ok {
				dead++
			}
		}
		if dead >= 1000 {
			break
		}
	}
	t.Logf("detached handles released after GC: %d/1024", dead)
	if dead < 1000 {
		t.Fatalf("detached wrapper leak: %d remain", 1024-dead)
	}
	n, ok := doc.NodeByKey(key)
	if !ok || n.ID() != "held" {
		t.Fatal("retained node missing")
	}
	runJS(t, rt, `host.appendChild(retained); console.log(document.getElementById("held")===retained); retained.click();`)
	checkLog(t, rt, "true", "held")
	rt.Dispose()
	if n.HostData() != nil {
		t.Fatal("disposed VM still attached to document")
	}
}

func TestSelectorErrors(t *testing.T) {
	rt := browserRuntime(t, `<div></div>`, Options{})
	runJS(t, rt, `
		const div = document.querySelector("div");
		console.log(document.querySelector(".absent") === null, div.querySelectorAll("p").length);
		for(const query of [() => document.querySelector("["), () => div.querySelectorAll(".."), () => div.matches("#")]) {
			try { query(); } catch (error) { console.log(error.name); }
		}
	`)
	checkLog(t, rt, "true 0", "SyntaxError", "SyntaxError", "SyntaxError")
}
