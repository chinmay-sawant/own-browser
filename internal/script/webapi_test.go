package script

import (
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
