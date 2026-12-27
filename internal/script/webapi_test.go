package script

import (
	"context"
	"github.com/chinmay-sawant/own-browser/internal/document"
	"regexp"
	"strings"
	"testing"
)

func TestWindowGlobalsAndConsole(t *testing.T) {
	rt := browserRuntime(t, `<html><head><title>Hello</title></head><body></body></html>`, Options{
		Viewport: func() (float64, float64, float64, float64) { return 1024, 768, 12, 34 },
	})
	runJS(t, rt, `
		console.log("aliases", self === window, top === window, parent === window, frames === window);
		console.warn("w", 1);
		console.error("e", 2);
		console.info("i", 3);
		console.debug("d", 4);
		console.log("viewport", screen.width, screen.height, screen.availWidth, screen.availHeight, screen.colorDepth, screen.pixelDepth, devicePixelRatio);
		console.log("scroll", pageXOffset, pageYOffset, typeof scrollTo, typeof scrollBy, typeof scroll);
		scrollTo(0, 100); scrollBy(0, 10); scroll(0, 0);
		console.log("nav", navigator.userAgent, navigator.language, navigator.languages.join(","), navigator.platform, navigator.onLine, navigator.cookieEnabled);
	`)
	checkLog(t, rt,
		"aliases true true true true",
		"w 1", "e 2", "i 3", "d 4",
		"viewport 1024 768 1024 768 24 24 1",
		"scroll 12 34 function function function",
		"nav OwnBrowser/0.1 en-US en-US,en Linux x86_64 true true",
	)
}

func TestMatchMediaAndImage(t *testing.T) {
	width := 800.0
	rt := browserRuntime(t, `<div></div>`, Options{
		Viewport: func() (float64, float64, float64, float64) { return width, 600, 0, 0 },
	})
	runJS(t, rt, `
		const m1 = matchMedia("(min-width: 600px)");
		const m2 = matchMedia("(max-width: 600px)");
		const m3 = matchMedia("(prefers-color-scheme: light)");
		const m4 = matchMedia("(prefers-color-scheme: dark)");
		const m5 = matchMedia("screen and (min-width: 700px) and (max-width: 900px)");
		const fn = () => {};
		m1.addEventListener("change", fn);
		m1.removeEventListener("change", fn);
		m1.addListener(fn);
		m1.removeListener(fn);
		console.log(m1.media, m1.matches, m2.matches, m3.matches, m4.matches, m5.matches, m1.onchange === null);

		const img1 = new Image();
		const img2 = new Image(320, 240);
		console.log(img1.tagName, img1.hasAttribute("width"), img2.tagName, img2.getAttribute("width"), img2.getAttribute("height"));
	`)
	checkLog(t, rt,
		"(min-width: 600px) true false true false true true",
		"IMG false IMG 320 240",
	)
}

func TestEventsCustomEventAndDispatch(t *testing.T) {
	rt := browserRuntime(t, `<div id="outer"><button id="btn">go</button></div>`, Options{})
	runJS(t, rt, `
		const outer = document.getElementById("outer");
		const btn = document.getElementById("btn");
		const log = [];

		window.addEventListener("ping", e => log.push("win-cap:" + e.eventPhase), true);
		document.addEventListener("ping", e => log.push("doc-cap:" + e.eventPhase), true);
		outer.addEventListener("ping", e => log.push("outer-cap:" + e.eventPhase), true);
		btn.addEventListener("ping", e => {
			log.push("btn:" + e.eventPhase + ":" + (e.target === btn) + ":" + (e.currentTarget === btn) + ":" + e.detail.n);
			e.preventDefault();
		});
		outer.addEventListener("ping", e => log.push("outer-bub:" + e.eventPhase + ":" + e.defaultPrevented));
		document.addEventListener("ping", e => log.push("doc-bub:" + e.eventPhase));
		window.addEventListener("ping", e => log.push("win-bub:" + e.eventPhase));

		const ev = new CustomEvent("ping", {bubbles: true, cancelable: true, detail: {n: 42}});
		const notCanceled = btn.dispatchEvent(ev);
		console.log(notCanceled, ev.defaultPrevented, log.join("|"));

		// stopPropagation
		const stopLog = [];
		btn.addEventListener("stoptest", e => { stopLog.push("btn"); e.stopPropagation(); });
		outer.addEventListener("stoptest", () => stopLog.push("outer"));
		btn.dispatchEvent(new Event("stoptest", {bubbles: true}));
		console.log("stop:", stopLog.join(","));

		// stopImmediatePropagation
		const immLog = [];
		btn.addEventListener("imm", e => { immLog.push("first"); e.stopImmediatePropagation(); });
		btn.addEventListener("imm", () => immLog.push("second"));
		btn.dispatchEvent(new Event("imm", {bubbles: true}));
		console.log("imm:", immLog.join(","));

		// document.createEvent + initCustomEvent
		const legacy = document.createEvent("CustomEvent");
		legacy.initCustomEvent("legacy", true, true, "hi");
		let gotDetail = "";
		outer.addEventListener("legacy", e => { gotDetail = e.detail; });
		btn.dispatchEvent(legacy);
		console.log("legacy:", gotDetail);

		// Standalone EventTarget
		const et = new EventTarget();
		let etHit = 0;
		const etFn = e => { etHit += e.detail; };
		et.addEventListener("tick", etFn);
		et.dispatchEvent(new CustomEvent("tick", {detail: 7}));
		et.removeEventListener("tick", etFn);
		et.dispatchEvent(new CustomEvent("tick", {detail: 5}));
		console.log("et:", etHit, et instanceof EventTarget, btn instanceof EventTarget, window instanceof EventTarget);
	`)
	checkLog(t, rt,
		"false true win-cap:1|doc-cap:1|outer-cap:1|btn:2:true:true:42|outer-bub:3:true|doc-bub:3|win-bub:3",
		"stop: btn",
		"imm: first",
		"legacy: hi",
		"et: 7 true true true",
	)
}

func TestPerformanceAPI(t *testing.T) {
	rt := browserRuntime(t, ``, Options{})
	runJS(t, rt, `
		const t0 = performance.now();
		performance.mark("start");
		const t1 = performance.now();
		performance.mark("end");
		const m = performance.measure("work", "start", "end");
		console.log(
			typeof performance.timeOrigin === "number" && performance.timeOrigin > 0,
			typeof t0 === "number" && t1 >= t0,
			m.name, m.entryType, m.duration >= 0,
			performance.getEntriesByType("mark").length,
			performance.getEntriesByType("measure").length,
			performance.getEntriesByName("start").length
		);
		performance.clearMarks("start");
		performance.clearMeasures();
		console.log(performance.getEntriesByType("mark").length, performance.getEntriesByType("measure").length);
		performance.clearMarks();
		console.log(performance.getEntriesByType("mark").length);
	`)
	checkLog(t, rt,
		"true true work measure true 2 1 1",
		"1 0",
		"0",
	)
}

func TestBase64AndTextEncoding(t *testing.T) {
	rt := browserRuntime(t, ``, Options{})
	runJS(t, rt, `
		const enc = btoa("Hello, World!");
		const dec = atob(enc);
		const bin = String.fromCharCode(0, 127, 128, 255);
		const binRT = atob(btoa(bin));
		console.log(enc, dec, binRT.length, binRT.charCodeAt(0), binRT.charCodeAt(2), binRT.charCodeAt(3));
		let bad = false;
		try { btoa("\u0100"); } catch { bad = true; }
		console.log("latin1-reject:", bad);

		const te = new TextEncoder();
		const td = new TextDecoder();
		const sample = "Hello 世界 🚀";
		const bytes = te.encode(sample);
		console.log(te.encoding, td.encoding, bytes instanceof Uint8Array, td.decode(bytes) === sample, td.decode(bytes.buffer) === sample);

		const dest = new Uint8Array(8);
		const res = te.encodeInto("abc世界", dest);
		console.log("encodeInto:", res.read, res.written, td.decode(dest.subarray(0, res.written)));
	`)
	checkLog(t, rt,
		"SGVsbG8sIFdvcmxkIQ== Hello, World! 4 0 128 255",
		"latin1-reject: true",
		"utf-8 utf-8 true true true",
		"encodeInto: 4 6 abc世",
	)
}

func TestCryptoAndStructuredClone(t *testing.T) {
	rt := browserRuntime(t, ``, Options{})
	runJS(t, rt, `
		const u1 = crypto.randomUUID();
		const u2 = crypto.randomUUID();
		console.log(u1, u1 !== u2);
		const arr = new Uint8Array(16);
		const ret = crypto.getRandomValues(arr);
		let nonZero = false;
		for (let i = 0; i < arr.length; i++) if (arr[i] !== 0) nonZero = true;
		console.log(ret === arr, nonZero);

		const orig = {
			n: 42, s: "ok", d: new Date(1700000000000), r: /abc/gi,
			m: new Map([["k", {v: 1}]]),
			set: new Set([1, 2, 3]),
			u8: new Uint8Array([10, 20, 30]),
			arr: [1, [2, 3]]
		};
		orig.self = orig;
		const copy = structuredClone(orig);
		copy.m.get("k").v = 99;
		copy.u8[0] = 77;
		console.log(
			copy !== orig,
			copy.self === copy,
			copy.d instanceof Date && copy.d.getTime() === 1700000000000,
			copy.r instanceof RegExp && copy.r.source === "abc" && copy.r.flags === "gi",
			orig.m.get("k").v === 1 && copy.m.get("k").v === 99,
			copy.set.has(2) && copy.set.size === 3,
			orig.u8[0] === 10 && copy.u8[0] === 77,
			copy.arr[1][1] === 3
		);
		let threw = false;
		try { structuredClone(() => {}); } catch { threw = true; }
		console.log("fn-clone-threw:", threw);
	`)
	entries := rt.Console().Entries()
	if len(entries) != 4 {
		t.Fatalf("entries = %q", entries)
	}
	uuidRe := regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12} true$`)
	if !uuidRe.MatchString(entries[0]) {
		t.Fatalf("invalid uuid line: %q", entries[0])
	}
	if entries[1] != "true true" || entries[2] != "true true true true true true true true" || entries[3] != "fn-clone-threw: true" {
		t.Fatalf("unexpected entries: %q", entries)
	}
}

func TestGlobalURLFetchPrimitivesAndObservers(t *testing.T) {
	// Note: opts.Page.URL is nil here; URL, URLSearchParams, AbortSignal, Headers, Request, Response must all exist!
	rt := browserRuntime(t, `<div id="box"></div>`, Options{})
	runJS(t, rt, `
		console.log("canParse:", URL.canParse("https://example.com/a?x=1"), URL.canParse("not a url"));
		const u = new URL("https://example.com/path?b=2&a=1&b=3");
		u.searchParams.sort();
		const keys = [...u.searchParams.keys()].join(",");
		const vals = [...u.searchParams.values()].join(",");
		const pairs = [];
		u.searchParams.forEach((v, k) => pairs.push(k + "=" + v));
		console.log("usp:", u.searchParams.size, keys, vals, pairs.join("&"), u.search);

		const s = AbortSignal.abort("cancelled");
		let caught = "";
		try { s.throwIfAborted(); } catch (e) { caught = String(e); }
		console.log("signal:", s.aborted, s.reason, caught);

		const h = new Headers({"Content-Type": "text/plain"});
		h.append("X-Test", "1");
		h.append("x-test", "2");
		console.log("headers:", h.get("content-type"), h.get("X-Test"), h.has("x-test"));

		const req = new Request("https://example.com/api", {method: "post", headers: h, body: "payload"});
		console.log("req:", req.method, req.url, req.headers.get("content-type"));

		const resp = Response.json({ok: true}, {status: 201});
		resp.json().then(d => console.log("resp:", resp.status, resp.ok, resp.headers.get("content-type"), d.ok));

		const box = document.getElementById("box");
		const ro = new ResizeObserver(() => {});
		ro.observe(box); ro.unobserve(box); ro.disconnect();
		const io = new IntersectionObserver(() => {}, {threshold: [0, 1]});
		io.observe(box); io.unobserve(box); console.log("io:", io.takeRecords().length, io.thresholds.join(","));
		io.disconnect();
	`)
	checkLog(t, rt,
		"canParse: true false",
		"usp: 3 a,b,b 1,2,3 a=1&b=2&b=3 ?a=1&b=2&b=3",
		"signal: true cancelled cancelled",
		"headers: text/plain 1, 2 true",
		"req: POST https://example.com/api text/plain",
		"io: 0 0,1",
		"resp: 201 true application/json true",
	)
}

func TestDOMBindingsAndConstructors(t *testing.T) {
	rt := browserRuntime(t, `<html><head><title>Old</title></head><body><div id="root" class="a b" data-user-id="7"><span class="item" name="n1">hi</span><!--note--><p class="item">bye</p></div></body></html>`, Options{})
	runJS(t, rt, `
		const root = document.getElementById("root");
		const span = root.firstElementChild;
		const p = root.lastElementChild;
		const comment = span.nextSibling;

		console.log("ctors:",
			Node.ELEMENT_NODE, Node.TEXT_NODE, Node.COMMENT_NODE, Node.DOCUMENT_NODE, Node.DOCUMENT_FRAGMENT_NODE,
			NodeFilter.SHOW_ELEMENT, NodeFilter.FILTER_ACCEPT,
			root instanceof Node, root instanceof Element, root instanceof HTMLElement,
			document instanceof Document, comment instanceof Comment, span.firstChild instanceof Text,
			document.createDocumentFragment() instanceof DocumentFragment
		);

		console.log("doc:",
			document.documentElement.tagName,
			document.title,
			document.readyState,
			document.visibilityState,
			document.hidden,
			document.defaultView === window,
			document.currentScript === null,
			document.getElementsByName("n1").length,
			document.getElementsByTagName("span").length,
			document.getElementsByClassName("item").length,
			document.contains(span)
		);
		document.title = "New Title";
		console.log("title:", document.title);

		// focus / blur / activeElement
		span.focus();
		console.log("active:", document.activeElement === span);
		span.blur();
		console.log("activeAfterBlur:", document.activeElement === document.body);
		span.scrollIntoView();

		// createComment & createElementNS
		const c2 = document.createComment("hello");
		const svg = document.createElementNS("http://www.w3.org/2000/svg", "svg");
		console.log("ns:", c2.nodeType, c2.nodeName, c2.data, svg.namespaceURI, svg.localName);
		c2.data = "updated";
		console.log("commentData:", c2.data, c2.nodeValue);

		// Element traversal, contains, cloneNode, compareDocumentPosition
		console.log("trav:",
			span.parentElement === root,
			span.nextElementSibling === p,
			p.previousElementSibling === span,
			root.childElementCount,
			root.hasChildNodes(),
			root.isConnected,
			c2.isConnected,
			span.closest("#root") === root,
			(span.compareDocumentPosition(p) & Node.DOCUMENT_POSITION_FOLLOWING) !== 0
		);
		const shallow = root.cloneNode(false);
		const deep = root.cloneNode(true);
		console.log("clone:", shallow.childElementCount, deep.childElementCount, deep.getAttribute("id"));

		// dataset, attributes, classList extras
		console.log("data:", root.dataset.userId, "userId" in root.dataset, Object.keys(root.dataset).join(","));
		root.dataset.firstName = "Ada";
		console.log("dataSet:", root.getAttribute("data-first-name"));
		delete root.dataset.userId;
		console.log("dataDel:", root.hasAttribute("data-user-id"), root.hasAttributes(), root.getAttributeNames().includes("data-first-name"));
		console.log("toggle:", root.toggleAttribute("disabled"), root.hasAttribute("disabled"), root.toggleAttribute("disabled"), root.hasAttribute("disabled"));
		root.setAttributeNS("http://www.w3.org/1999/xlink", "href", "#x");
		console.log("attrNS:", root.getAttributeNS("http://www.w3.org/1999/xlink", "href"));
		root.removeAttributeNS("http://www.w3.org/1999/xlink", "href");
		console.log("attrNSRemoved:", root.getAttributeNS("http://www.w3.org/1999/xlink", "href") === null);

		console.log("cl:", root.classList.length, root.classList.item(0), root.classList.item(1), root.classList.replace("b", "c"), root.className);
	`)
	checkLog(t, rt,
		"ctors: 1 3 8 9 11 1 1 true true true true true true true",
		"doc: HTML Old complete visible false true true 1 1 2 true",
		"title: New Title",
		"active: true",
		"activeAfterBlur: true",
		"ns: 8 #comment hello http://www.w3.org/2000/svg svg",
		"commentData: updated updated",
		"trav: true true true 2 true true false true true",
		"clone: 0 2 root",
		"data: 7 true userId",
		"dataSet: Ada",
		"dataDel: false true true",
		"toggle: true true false false",
		"attrNS: #x",
		"attrNSRemoved: true",
		"cl: 2 a b true a c",
	)
}

func TestDOMManipulationTreeWalkerAndRange(t *testing.T) {
	rt := browserRuntime(t, `<div id="box"><p id="mid">M</p></div>`, Options{})
	runJS(t, rt, `
		const box = document.getElementById("box");
		const mid = document.getElementById("mid");
		mid.insertAdjacentHTML("beforebegin", "<b>B</b>");
		mid.insertAdjacentText("afterend", "!");
		const endEl = document.createElement("i");
		endEl.textContent = "E";
		box.insertAdjacentElement("beforeend", endEl);
		console.log("adj:", box.innerHTML);

		const a = document.createElement("span"); a.textContent = "1";
		const b = document.createElement("span"); b.textContent = "2";
		box.prepend(a, "pre");
		box.append("post", b);
		mid.before("beforeM");
		mid.after("afterM");
		mid.replaceWith("REPLACED");
		console.log("manip:", box.textContent);

		box.replaceChildren(a, b);
		console.log("replaceChildren:", box.outerHTML);

		// TreeWalker
		const tw = document.createTreeWalker(box, NodeFilter.SHOW_ELEMENT);
		const tags = [];
		while (tw.nextNode()) tags.push(tw.currentNode.tagName + ":" + tw.currentNode.textContent);
		console.log("tw:", tags.join(","));

		// Range + Selection
		const r = document.createRange();
		const frag = r.createContextualFragment("<em>x</em><strong>y</strong>");
		box.appendChild(frag);
		r.selectNodeContents(box);
		const sel = window.getSelection();
		sel.removeAllRanges();
		sel.addRange(r);
		console.log("range:", sel === document.getSelection(), sel.rangeCount, box.childElementCount);
	`)
	entries := rt.Console().Entries()
	if len(entries) != 5 {
		t.Fatalf("entries = %q", entries)
	}
	if entries[0] != "adj: <b>B</b><p id=\"mid\">M</p>!<i>E</i>" {
		t.Fatalf("adj = %q", entries[0])
	}
	if entries[1] != "manip: 1preBbeforeMREPLACEDafterM!Epost2" {
		t.Fatalf("manip = %q", entries[1])
	}
	if entries[2] != "replaceChildren: <div id=\"box\"><span>1</span><span>2</span></div>" {
		t.Fatalf("replaceChildren = %q", entries[2])
	}
	if entries[3] != "tw: SPAN:1,SPAN:2" {
		t.Fatalf("tw = %q", entries[3])
	}
	if entries[4] != "range: true 1 4" {
		t.Fatalf("range = %q", entries[4])
	}
}

func TestDocumentCurrentScript(t *testing.T) {
	rt := browserRuntime(t, `<body><script id="s1">console.log(document.currentScript && document.currentScript.id);</script></body>`, Options{})
	diags := rt.RunClassicScripts(t.Context(), "embedded://curr", ExtractScripts(rt.Document()))
	if len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
	runJS(t, rt, `console.log(document.currentScript === null);`)
	got := strings.Join(rt.Console().Entries(), "|")
	if got != "s1|true" {
		t.Fatalf("got %q, want s1|true", got)
	}
}

func TestWebAPIsPrototypesMessageChannelAndImplementation(t *testing.T) {
	rt := browserRuntime(t, `<body><div id="box"></div></body>`, Options{})
	runJS(t, rt, `
		// DOM interface prototypes are defined and extendable
		const ctors = [
			Node, Element, HTMLElement, SVGElement, HTMLTemplateElement,
			HTMLUnknownElement, HTMLCanvasElement, Document, DocumentFragment,
			ShadowRoot, CharacterData, Text, Comment, Window, CustomElementRegistry
		];
		console.log("protos:", ctors.every(c => c && typeof c.prototype === "object" && c.prototype !== null));

		// Performance timing
		console.log("timing:", typeof performance.timing.navigationStart === "number" &&
			typeof performance.timing.responseStart === "number" &&
			performance.timing.responseStart >= performance.timing.navigationStart);

		// Event subclasses
		const me = new MouseEvent("click", {clientX: 12, clientY: 34, bubbles: true});
		const ke = new KeyboardEvent("keydown", {key: "Enter", code: "Enter"});
		const ee = new ErrorEvent("error", {message: "boom"});
		console.log("events:", me.clientX, me.clientY, ke.key, ee.message, me instanceof Event);

		// document.implementation.createHTMLDocument
		const sub = document.implementation.createHTMLDocument("Sub");
		const p = sub.createElement("p");
		p.textContent = "hello";
		sub.body.appendChild(p);
		console.log("impl:", sub.nodeType, sub.title, sub.body.textContent);

		// Canvas 2D context stub
		const c = document.createElement("canvas");
		const ctx = c.getContext("2d");
		const nonCanvas = document.createElement("div").getContext("2d");
		console.log("canvas:", Boolean(ctx && typeof ctx.fillRect === "function"), nonCanvas === null);

		// CustomElementRegistry
		function MyEl() {}
		const pending = customElements.whenDefined("x-demo").then(ctor => console.log("defined:", ctor === MyEl));
		customElements.define("x-demo", MyEl);
		console.log("ce:", customElements.get("x-demo") === MyEl);

		// MessageChannel / MessagePort
		const ch = new MessageChannel();
		ch.port2.onmessage = e => console.log("msg:", e.data);
		ch.port1.postMessage("ping");
	`)
	entries := rt.Console().Entries()
	joined := strings.Join(entries, "\n")
	for _, want := range []string{
		"protos: true",
		"timing: true",
		"events: 12 34 Enter boom true",
		"impl: 9 Sub hello",
		"canvas: true true",
		"ce: true",
		"defined: true",
		"msg: ping",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("console missing %q;\ngot:\n%s", want, joined)
		}
	}
}

func TestReadyStateLocationCookieAnchorAndFile(t *testing.T) {
	src := `<!doctype html><html><head><script>
		console.log("head:", document.readyState, document.querySelector(".late") === null);
		document.addEventListener("DOMContentLoaded", () => {
			console.log("dcl:", document.readyState, document.querySelector(".late") !== null);
		});
	</script></head><body><div class="late">ok</div></body></html>`
	rt := browserRuntime(t, src, Options{})
	rt.StartDocument(t.Context(), ExtractScripts(rt.Document()))
	runJS(t, rt, `
		console.log("done:", document.readyState);
		console.log("loc:", document.location === window.location, typeof document.location.href);
		document.cookie = "a=1; path=/";
		document.cookie = "b=2";
		console.log("cookie:", document.cookie);
		const a = document.createElement("a");
		a.href = "https://sub.example.org:8443/p/q?k=v#h";
		console.log("anchor:", a.protocol, a.hostname, a.port, a.pathname, a.search, a.hash);
		const f = new File(["hello"], "note.txt", {type: "text/plain"});
		console.log("file:", f instanceof Blob, f.name, f.size, f.type);
	`)
	entries := rt.Console().Entries()
	joined := strings.Join(entries, "\n")
	for _, want := range []string{
		"head: loading true",
		"dcl: complete true",
		"done: complete",
		"loc: true string",
		"cookie: a=1; b=2",
		"anchor: https: sub.example.org 8443 /p/q ?k=v #h",
		"file: true note.txt 5 text/plain",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("console missing %q;\ngot:\n%s", want, joined)
		}
	}
}

func TestBinaryResponseAndReadableStream(t *testing.T) {
	rt := browserRuntime(t, `<!doctype html><html><body></body></html>`, Options{})
	runJS(t, rt, `
		const raw = new Uint8Array([0x00, 0xFF, 0x80, 0xD8, 0xD9]);
		const r1 = new Response(raw, {status: 200, headers: {"Content-Type": "video/mp4"}});
		const r2 = r1.clone();
		const r3 = r1.clone();
		const r4 = r1.clone();

		r1.arrayBuffer().then(buf => {
			const u = new Uint8Array(buf);
			console.log("ab:", u.length, u[0], u[1], u[2], u[3], u[4]);
		});
		r2.bytes().then(u => {
			console.log("bytes:", u.length, u[1], u[4]);
		});
		r3.blob().then(b => {
			console.log("blob:", b instanceof Blob, b.size, b.type);
		});
		(async () => {
			const reader = r4.body.getReader();
			console.log("locked:", r4.body.locked);
			const c1 = await reader.read();
			const c2 = await reader.read();
			reader.releaseLock();
			console.log("stream:", c1.done, c1.value.length, c1.value[1], c2.done, r4.body.locked);
		})();
	`)
	entries := rt.Console().Entries()
	joined := strings.Join(entries, "\n")
	for _, want := range []string{
		"ab: 5 0 255 128 216 217",
		"bytes: 5 255 217",
		"blob: true 5 video/mp4",
		"locked: true",
		"stream: false 5 255 true false",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("console missing %q;\ngot:\n%s", want, joined)
		}
	}
}

func TestWebComponentsV1AndShadowDOM(t *testing.T) {
	rt := browserRuntime(t, `<!doctype html><html><body>
		<template id="tpl"><span class="hdr"><slot name="title">DefaultTitle</slot></span><div class="body"><slot>FallbackBody</slot></div></template>
		<my-card id="existing" label="alpha"><b slot="title">Hello</b><p>World</p></my-card>
		<div id="closed-host"></div>
	</body></html>`, Options{})
	runJS(t, rt, `
		const tpl = document.getElementById("tpl");
		console.log("tpl:", tpl.content instanceof DocumentFragment, tpl.content.childNodes.length);

		class MyCard extends HTMLElement {
			static get observedAttributes() { return ["label"]; }
			constructor() {
				super();
				const sr = this.attachShadow({mode: "open"});
				sr.appendChild(tpl.content.cloneNode(true));
			}
			connectedCallback() { console.log("connected:", this.id || this.tagName); }
			disconnectedCallback() { console.log("disconnected:", this.id || this.tagName); }
			attributeChangedCallback(name, oldVal, newVal) {
				console.log("attr:", name, oldVal, "->", newVal);
			}
		}

		customElements.define("my-card", MyCard);

		const existing = document.getElementById("existing");
		console.log("upgraded:", existing instanceof MyCard, existing instanceof HTMLElement, existing.shadowRoot !== null);

		const titleSlot = existing.shadowRoot.querySelector('slot[name="title"]');
		const bodySlot = existing.shadowRoot.querySelector('slot:not([name])');
		console.log("slots:",
			titleSlot.assignedElements().map(e => e.textContent).join(","),
			bodySlot.assignedElements().map(e => e.textContent).join(","),
			existing.firstElementChild.assignedSlot === titleSlot
		);
		console.log("roots:",
			titleSlot.getRootNode() === existing.shadowRoot,
			titleSlot.getRootNode({composed: true}) === document,
			titleSlot.isConnected
		);

		existing.setAttribute("label", "beta");

		// Construct via new MyCard() and test connect/disconnect + slot fallback flatten
		const created = new MyCard();
		created.id = "created";
		document.body.appendChild(created);
		const fallbackSlot = created.shadowRoot.querySelector('slot:not([name])');
		console.log("fallback:", fallbackSlot.assignedNodes().length, fallbackSlot.assignedNodes({flatten: true})[0].textContent);
		document.body.removeChild(created);

		// Closed shadow root
		const closedHost = document.getElementById("closed-host");
		const closedSR = closedHost.attachShadow({mode: "closed"});
		console.log("closed:", closedSR.mode, closedHost.shadowRoot === null, closedSR.host === closedHost);
	`)
	entries := rt.Console().Entries()
	joined := strings.Join(entries, "\n")
	for _, want := range []string{
		"tpl: true 2",
		"attr: label null -> alpha",
		"connected: existing",
		"upgraded: true true true",
		"slots: Hello World true",
		"roots: true true true",
		"attr: label alpha -> beta",
		"connected: created",
		"fallback: 0 FallbackBody",
		"disconnected: created",
		"closed: closed true true",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("console missing %q;\ngot:\n%s", want, joined)
		}
	}
}

func TestHTMLMediaElementAndMSE(t *testing.T) {
	rt := browserRuntime(t, `<body><video id="v" poster="p.png" controls></video><audio id="a"></audio><div id="d"></div></body>`, Options{})
	runJS(t, rt, `
		const v = document.getElementById("v");
		const a = document.getElementById("a");
		const d = document.getElementById("d");

		// Constructors & instanceof
		console.log("ctors:",
			typeof HTMLMediaElement,
			typeof HTMLVideoElement,
			typeof HTMLAudioElement,
			v instanceof HTMLVideoElement,
			v instanceof HTMLMediaElement,
			v instanceof HTMLAudioElement,
			a instanceof HTMLAudioElement,
			a instanceof HTMLMediaElement,
			d instanceof HTMLMediaElement
		);

		// Initial properties & attribute reflection
		console.log("init:",
			v.poster, v.controls, v.autoplay, v.loop, v.muted,
			v.volume, v.paused, v.ended, v.currentTime, Number.isNaN(v.duration),
			v.readyState, v.networkState, v.videoWidth, v.videoHeight,
			v.buffered.length, v.played.length, v.seekable.length
		);

		v.volume = 2.5;
		const volHigh = v.volume;
		v.volume = -1;
		const volLow = v.volume;
		v.volume = 0.5;
		v.autoplay = true;
		v.loop = true;
		v.muted = true;
		v.poster = "next.jpg";
		v.currentTime = 12.5;
		console.log("props:", volHigh, volLow, v.volume, v.hasAttribute("autoplay"), v.hasAttribute("loop"), v.muted, v.getAttribute("poster"), v.currentTime);

		// canPlayType
		console.log("canPlay:",
			v.canPlayType('video/mp4; codecs="avc1.42E01E, mp4a.40.2"'),
			v.canPlayType('video/webm; codecs="vp9, opus"'),
			v.canPlayType('video/webm; codecs="vp8, vorbis"'),
			v.canPlayType('video/mp4; codecs="av01.0.04M.08"'),
			a.canPlayType("audio/mpeg"),
			a.canPlayType('audio/mp4; codecs="mp4a.40.2"'),
			a.canPlayType('audio/ogg; codecs="vorbis"'),
			a.canPlayType('audio/webm; codecs="opus"'),
			v.canPlayType("video/mp4"),
			v.canPlayType("video/webm"),
			v.canPlayType("video/ogg"),
			v.canPlayType("") === "",
			v.canPlayType("video/x-unknown") === "",
			v.canPlayType('video/mp4; codecs="bogus"') === ""
		);

		// play() and pause()
		const playEvents = [];
		v.addEventListener("play", () => playEvents.push("play"));
		v.addEventListener("playing", () => playEvents.push("playing"));
		v.addEventListener("pause", () => playEvents.push("pause"));
		const playPromise = v.play();
		const afterPlayPaused = v.paused;
		v.pause();
		console.log("playback:", playPromise instanceof Promise, afterPlayPaused, v.paused, playEvents.join(","));

		// MediaSource.isTypeSupported
		console.log("mseSupport:",
			MediaSource.isTypeSupported('video/mp4; codecs="avc1.64001F, mp4a.40.2"'),
			MediaSource.isTypeSupported('video/webm; codecs="vp8, vorbis"'),
			MediaSource.isTypeSupported('video/webm; codecs="vp9, opus"'),
			MediaSource.isTypeSupported('video/mp4; codecs="av01.0.04M.08"'),
			MediaSource.isTypeSupported(""),
			MediaSource.isTypeSupported("text/plain"),
			MediaSource.isTypeSupported('video/mp4; codecs="unknown"')
		);

		// URL.createObjectURL for Blob & File
		const blobUrl = URL.createObjectURL(new Blob(["abc"], {type: "text/plain"}));
		const fileUrl = URL.createObjectURL(new File(["xyz"], "f.txt"));
		console.log("blobUrls:", blobUrl.startsWith("blob:"), fileUrl.startsWith("blob:"), blobUrl !== fileUrl);
		URL.revokeObjectURL(blobUrl);
		URL.revokeObjectURL(fileUrl);

		// Full MSE pipeline: createObjectURL -> video.src -> sourceopen -> addSourceBuffer -> appendBuffer -> updateend -> endOfStream
		const ms = new MediaSource();
		const mseLog = [];
		ms.addEventListener("sourceopen", () => {
			mseLog.push("sourceopen:" + ms.readyState);

			// Invalid MIME throws NotSupportedError DOMException
			let badName = "";
			try { ms.addSourceBuffer("text/plain"); }
			catch (e) { badName = e.name + ":" + (e instanceof DOMException); }
			mseLog.push("bad:" + badName);

			const sb = ms.addSourceBuffer('video/mp4; codecs="avc1.42E01E, mp4a.40.2"');
			mseLog.push("sbs:" + ms.sourceBuffers.length + ":" + ms.activeSourceBuffers.length + ":" + sb.mode + ":" + sb.timestampOffset + ":" + sb.appendWindowStart + ":" + (sb.appendWindowEnd === Infinity));

			sb.addEventListener("updatestart", () => mseLog.push("updatestart:" + sb.updating));
			sb.addEventListener("update", () => mseLog.push("update:" + sb.updating));
			sb.onupdateend = () => {
				mseLog.push("updateend:" + sb.updating + ":" + sb.buffered.length + ":" + (sb.buffered.end(0) > sb.buffered.start(0)) + ":" + (v.buffered.length > 0));
				ms.endOfStream();
			};
			sb.appendBuffer(new Uint8Array(32000));
			mseLog.push("appending:" + sb.updating);
		});
		ms.onsourceended = () => {
			mseLog.push("sourceended:" + ms.readyState);
			console.log("mse:", mseLog.join("|"));
		};

		const msUrl = URL.createObjectURL(ms);
		v.src = msUrl;
		console.log("srcAttr:", v.getAttribute("src") === msUrl, v.currentSrc === msUrl);
	`)
	entries := rt.Console().Entries()
	joined := strings.Join(entries, "\n")
	for _, want := range []string{
		"ctors: function function function true true false true true false",
		"init: p.png true false false false 1 true false 0 true 0 0 0 0 0 0 0",
		"props: 1 0 0.5 true true true next.jpg 12.5",
		"canPlay: probably probably probably probably probably probably probably probably maybe maybe maybe true true true",
		"playback: true false true play,playing,pause",
		"mseSupport: true true true true false false false",
		"blobUrls: true true true",
		"srcAttr: true true",
		"mse: sourceopen:open|bad:NotSupportedError:true|sbs:1:1:segments:0:0:true|appending:true|updatestart:true|update:false|updateend:false:1:true:true|sourceended:ended",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("console missing %q;\ngot:\n%s", want, joined)
		}
	}

	// Also test video.load() re-opening a MediaSource via src attribute
	runJS(t, rt, `
		const v2 = document.createElement("video");
		const ms2 = new MediaSource();
		const url2 = URL.createObjectURL(ms2);
		let opened = 0;
		ms2.onsourceopen = () => { opened++; };
		v2.setAttribute("src", url2);
		v2.currentTime = 5;
		v2.load();
		queueMicrotask(() => {
			console.log("load:", v2.readyState, v2.currentTime, opened, ms2.readyState);
		});
	`)
	entries = rt.Console().Entries()
	if !strings.Contains(strings.Join(entries, "\n"), "load: 0 0 1 open") {
		t.Fatalf("load test failed; got:\n%s", strings.Join(entries, "\n"))
	}
}

// Polyfills patch these standard prototypes, so each must exist and be its own.
func TestDOMPrototypesScriptsPatch(t *testing.T) {
	rt := browserRuntime(t, `<div id="d"></div>`, Options{})
	runJS(t, rt, `
		console.log(["Text", "Comment", "CDATASection", "ProcessingInstruction"].every(n => !!window[n].prototype));
		Window.prototype.patched = 1;
		console.log(window.patched, ({}).patched === undefined, window instanceof EventTarget);
		const d = document.getElementById("d");
		let seen = 0;
		for (const target of [window, d, {}]) {
			const fn = () => seen++;
			EventTarget.prototype.addEventListener.call(target, "ping", fn);
			EventTarget.prototype.dispatchEvent.call(target, new Event("ping"));
			EventTarget.prototype.removeEventListener.call(target, "ping", fn);
			EventTarget.prototype.dispatchEvent.call(target, new Event("ping"));
		}
		console.log(seen);
	`)
	checkLog(t, rt, "true", "1 true true", "3")
}

// Scripts keep their own data under names that only some elements reflect.
func TestReflectedPropertiesStayPlainElsewhere(t *testing.T) {
	rt := browserRuntime(t, `<div id="d"></div><a id="a" name="n" href="https://a.test/x">t</a>`, Options{})
	runJS(t, rt, `
		const d = document.getElementById("d"), a = document.getElementById("a");
		console.log([d.host, d.name, d.href, d.content, d.text].every(v => v === undefined));
		d.host = a; d.name = 1; d.href = 2; d.content = 3; d.text = 4;
		console.log(d.host === a, d.name, d.href, d.content, d.text, d.hasAttribute("name"));
		console.log(a.name, a.pathname, a.text);
		class Holder {}
		Object.setPrototypeOf(Holder.prototype, Node.prototype);
		const h = new Holder(); h.host = "kept"; console.log(h.host);
	`)
	checkLog(t, rt, "true", "true 1 2 3 4 false", "n /x t", "kept")
}

func TestConnectedCallbackRunsOncePerConnection(t *testing.T) {
	rt := browserRuntime(t, `<div></div>`, Options{})
	runJS(t, rt, `
		let connected = 0;
		customElements.define('x-child', class extends HTMLElement{connectedCallback(){ connected++ }});
		customElements.define('x-host', class extends HTMLElement{connectedCallback(){ this.attachShadow({mode:'open'}).innerHTML = '<x-child></x-child>' }});
		const host = document.createElement('x-host');
		document.body.appendChild(host);
		console.log(connected);
		host.remove();
		document.body.appendChild(host);
		console.log(connected <= 2);
	`)
	checkLog(t, rt, "1", "true")
}

func TestCustomElementsStartHoweverTheyAreInserted(t *testing.T) {
	rt := browserRuntime(t, `<div id="pre"><x-e id="markup"></x-e></div><div id="h"><p id="p"></p></div><template id="t"><x-e id="tplclone"></x-e></template>`, Options{})
	runJS(t, rt, `
	const seen = [];
	customElements.define('x-e', class extends HTMLElement{connectedCallback(){seen.push(this.id)}});
	const h = document.getElementById('h'), p = () => document.getElementById('p');
	const el = id => { const e = document.createElement('x-e'); e.id = id; return e; };
	const run = (id, f) => { try { f(); console.log(id+' '+(seen.includes(id)?'ok':'MISSING')); } catch (e) { console.log(id+' THREW '+e.message) } };
	console.log('markup '+(seen.includes('markup')?'ok':'MISSING'));
	run('append', () => h.append(el('append')));
	run('prepend', () => h.prepend(el('prepend')));
	run('before', () => p().before(el('before')));
	run('after', () => p().after(el('after')));
	run('insertAdjacentElement', () => h.insertAdjacentElement('beforeend', el('insertAdjacentElement')));
	run('innerHTML', () => { const d = document.createElement('div'); h.appendChild(d); d.innerHTML = '<span><x-e id="innerHTML"></x-e></span>'; });
	run('insertAdjacentHTML', () => h.insertAdjacentHTML('beforeend', '<x-e id="insertAdjacentHTML"></x-e>'));
	run('outerHTML', () => { const d = document.createElement('div'); h.appendChild(d); d.outerHTML = '<x-e id="outerHTML"></x-e>'; });
	run('detachedInner', () => { const d = document.createElement('div'); d.innerHTML = '<x-e id="detachedInner"></x-e>'; h.appendChild(d); });
	run('tplclone', () => h.appendChild(document.getElementById('t').content.cloneNode(true)));
	run('replaceWith', () => { const d = document.createElement('i'); h.appendChild(d); d.replaceWith(el('replaceWith')); });
	run('replaceChildren', () => { const d = document.createElement('div'); h.appendChild(d); d.replaceChildren(el('replaceChildren')); });
	run('lateDefine', () => { h.insertAdjacentHTML('beforeend', '<x-l id="lateDefine"></x-l>'); customElements.define('x-l', class extends HTMLElement{connectedCallback(){seen.push(this.id)}}); });
	`)
	entries := rt.Console().Entries()
	if len(entries) != 14 {
		t.Fatalf("got %d results: %q", len(entries), entries)
	}
	for _, e := range entries {
		if !strings.HasSuffix(e, " ok") {
			t.Error(e)
		}
	}
}

func TestCustomElementUpgradeAndInstanceof(t *testing.T) {
	rt := browserRuntime(t, `<x-mover></x-mover><div id="box"><x-moved></x-moved></div><x-bad></x-bad><x-after></x-after>`, Options{OnDiagnostic: func(Diagnostic) {}})
	runJS(t, rt, `
		class Plain extends HTMLElement {}
		class Target extends EventTarget {}
		const div = document.createElement("div");
		console.log(div instanceof Plain, div instanceof Target, div instanceof HTMLElement, div instanceof EventTarget, div instanceof HTMLDivElement);
		let moved = 0, after = 0;
		customElements.define("x-mover", class extends HTMLElement { constructor() { super(); const m = document.querySelector("x-moved"); if (m) document.body.appendChild(m); } });
		customElements.define("x-moved", class extends HTMLElement { constructor() { super(); moved++; } });
		customElements.define("x-bad", class extends HTMLElement { constructor() { super(); throw new Error("bad"); } });
		customElements.define("x-after", class extends HTMLElement { constructor() { super(); after++; } });
		console.log(moved, after, document.querySelector("x-after") instanceof customElements.get("x-after"));
	`)
	checkLog(t, rt, "false false true true true", "1 1 true")
}

// Polyfills replace tree accessors. The browser's own walk must not use them.
func TestPatchedTreeAccessorsDoNotHideElements(t *testing.T) {
	rt := browserRuntime(t, `<div id="host"></div>`, Options{})
	runJS(t, rt, `
		const host = document.getElementById("host"), box = document.createElement("div");
		box.innerHTML = "<x-hidden></x-hidden>";
		Object.defineProperty(Node.prototype, "childNodes", {configurable: true, get() { return []; }});
		Object.defineProperty(Node.prototype, "parentNode", {configurable: true, get() { return null; }});
		customElements.define("x-hidden", class extends HTMLElement { connectedCallback() { console.log("connected", this.isConnected); } });
		host.appendChild(box);
	`)
	checkLog(t, rt, "connected true")
}

func TestElementConstructors(t *testing.T) {
	rt := browserRuntime(t, `<p></p>`, Options{})
	runJS(t, rt, `
		const a = new Audio("/beep.mp3");
		console.log(a instanceof HTMLAudioElement, a.getAttribute("src"), a.getAttribute("preload"), typeof a.canPlayType);
		const o = new Option("One", "1", true);
		console.log(o.tagName, o.textContent, o.getAttribute("value"), o.hasAttribute("selected"));
	`)
	checkLog(t, rt, "true /beep.mp3 auto function", "OPTION One 1 true")
}

func TestObserversAndPostMessageDeliver(t *testing.T) {
	size := 40.0
	rt := browserRuntime(t, `<div id="d"></div>`, Options{Layout: func(context.Context, *document.Node) (Layout, error) {
		return Layout{Width: size, Height: size}, nil
	}})
	runJS(t, rt, `
		const d = document.getElementById("d");
		new ResizeObserver(e => console.log("size " + e[0].contentRect.width)).observe(d);
		new IntersectionObserver(e => console.log("seen " + e[0].isIntersecting)).observe(d);
		addEventListener("message", e => console.log("message " + e.data));
		postMessage("hi", "*");
	`)
	rt.Loop().Tick()
	checkLog(t, rt, "size 40", "seen true", "message hi")

	// A new layout reports only what changed.
	size = 60
	rt.DidRender(t.Context())
	rt.Loop().Tick()
	checkLog(t, rt, "size 60")
}
