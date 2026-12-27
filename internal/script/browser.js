// Called once with private bindings for this VM. Script callbacks and promise
// jobs share Ekuma's FIFO queue, drained at the outermost host call.
((node, host) => {
    const enqueue = Promise.prototype.then.bind(Promise.resolve());
    const schedule = fn => {
        if (typeof fn !== "function") throw TypeError("callback must be a function");
        enqueue(() => {
            try { fn(); }
            catch (error) { host.report(error); }
        });
    };
    globalThis.queueMicrotask = schedule;
    globalThis.window = globalThis;
    globalThis.self = window;
    globalThis.top = window;
    globalThis.parent = window;
    globalThis.frames = window;

    window.addEventListener = (...args) => host.on.apply(window, args);
    window.removeEventListener = (...args) => host.off.apply(window, args);
    window.dispatchEvent = (...args) => host.dispatch.apply(window, args);

    for (const key of ["scrollX", "scrollY", "innerWidth", "innerHeight"]) {
        Object.defineProperty(window, key, {configurable: true, get() { return host.viewport()[key]; }});
    }
    Object.defineProperties(window, {
        pageXOffset: {configurable: true, get() { return window.scrollX; }},
        pageYOffset: {configurable: true, get() { return window.scrollY; }},
        devicePixelRatio: {configurable: true, value: 1},
        screen: {configurable: true, value: Object.freeze({
            get width() { return host.viewport().innerWidth || 1280; },
            get height() { return host.viewport().innerHeight || 720; },
            get availWidth() { return host.viewport().innerWidth || 1280; },
            get availHeight() { return host.viewport().innerHeight || 720; },
            colorDepth: 24,
            pixelDepth: 24
        })},
        navigator: {configurable: true, value: Object.freeze({
            userAgent: "OwnBrowser/0.1",
            language: "en-US",
            languages: Object.freeze(["en-US", "en"]),
            platform: host.platform,
            onLine: true,
            cookieEnabled: true
        })}
    });
    window.scrollTo = () => {};
    window.scrollBy = () => {};
    window.scroll = () => {};

    // --- Event, CustomEvent, EventTarget ---
    class Event {
        constructor(type, init = {}) {
            if (arguments.length < 1) throw TypeError("Event requires a type argument");
            this.type = String(type);
            this.bubbles = Boolean(init?.bubbles);
            this.cancelable = Boolean(init?.cancelable);
            this.composed = Boolean(init?.composed);
            this.timeStamp = host.perfNow();
            this.isTrusted = false;
            this._target = null;
            this._currentTarget = null;
            this._eventPhase = 0;
            this._defaultPrevented = false;
            this._propagationStopped = false;
            this._immediatePropagationStopped = false;
        }
        get target() { return this._target; }
        get currentTarget() { return this._currentTarget; }
        get eventPhase() { return this._eventPhase; }
        get defaultPrevented() { return this._defaultPrevented; }
        preventDefault() {
            if (this.cancelable) this._defaultPrevented = true;
        }
        stopPropagation() {
            this._propagationStopped = true;
        }
        stopImmediatePropagation() {
            this._propagationStopped = true;
            this._immediatePropagationStopped = true;
        }
        initEvent(type, bubbles = false, cancelable = false) {
            this.type = String(type);
            this.bubbles = Boolean(bubbles);
            this.cancelable = Boolean(cancelable);
        }
        initCustomEvent(type, bubbles = false, cancelable = false, detail = null) {
            this.initEvent(type, bubbles, cancelable);
            this.detail = detail;
        }
    }
    Event.NONE = 0;
    Event.CAPTURING_PHASE = 1;
    Event.AT_TARGET = 2;
    Event.BUBBLING_PHASE = 3;

    class CustomEvent extends Event {
        constructor(type, init = {}) {
            super(type, init);
            this.detail = init && "detail" in init ? init.detail : null;
        }
    }

    class UIEvent extends Event {
        constructor(type, init = {}) {
            super(type, init);
            this.view = init?.view ?? null;
            this.detail = Number(init?.detail ?? 0);
        }
    }

    class MouseEvent extends UIEvent {
        constructor(type, init = {}) {
            super(type, init);
            this.clientX = Number(init?.clientX ?? 0);
            this.clientY = Number(init?.clientY ?? 0);
            this.screenX = Number(init?.screenX ?? 0);
            this.screenY = Number(init?.screenY ?? 0);
            this.button = Number(init?.button ?? 0);
            this.buttons = Number(init?.buttons ?? 0);
            this.ctrlKey = Boolean(init?.ctrlKey);
            this.shiftKey = Boolean(init?.shiftKey);
            this.altKey = Boolean(init?.altKey);
            this.metaKey = Boolean(init?.metaKey);
            this.relatedTarget = init?.relatedTarget ?? null;
        }
    }

    class PointerEvent extends MouseEvent {
        constructor(type, init = {}) {
            super(type, init);
            this.pointerId = Number(init?.pointerId ?? 0);
            this.pointerType = String(init?.pointerType ?? "");
            this.isPrimary = Boolean(init?.isPrimary);
        }
    }

    class KeyboardEvent extends UIEvent {
        constructor(type, init = {}) {
            super(type, init);
            this.key = String(init?.key ?? "");
            this.code = String(init?.code ?? "");
            this.keyCode = Number(init?.keyCode ?? 0);
            this.which = Number(init?.which ?? this.keyCode);
            this.ctrlKey = Boolean(init?.ctrlKey);
            this.shiftKey = Boolean(init?.shiftKey);
            this.altKey = Boolean(init?.altKey);
            this.metaKey = Boolean(init?.metaKey);
            this.repeat = Boolean(init?.repeat);
        }
    }

    class FocusEvent extends UIEvent {
        constructor(type, init = {}) {
            super(type, init);
            this.relatedTarget = init?.relatedTarget ?? null;
        }
    }

    class InputEvent extends UIEvent {
        constructor(type, init = {}) {
            super(type, init);
            this.data = init?.data ?? null;
            this.inputType = String(init?.inputType ?? "");
            this.isComposing = Boolean(init?.isComposing);
        }
    }

    class ErrorEvent extends Event {
        constructor(type, init = {}) {
            super(type, init);
            this.message = String(init?.message ?? "");
            this.filename = String(init?.filename ?? "");
            this.lineno = Number(init?.lineno ?? 0);
            this.colno = Number(init?.colno ?? 0);
            this.error = init?.error ?? null;
        }
    }

    class MessageEvent extends Event {
        constructor(type, init = {}) {
            super(type, init);
            this.data = init?.data ?? null;
            this.origin = String(init?.origin ?? "");
            this.lastEventId = String(init?.lastEventId ?? "");
            this.source = init?.source ?? null;
            this.ports = Array.isArray(init?.ports) ? init.ports : [];
        }
    }

    // window and nodes keep their listeners in the host, not in this class.
    const isHostTarget = obj => obj === window || node.isPrototypeOf(obj);

    class EventTarget {
        constructor() {
            this._listeners = new Map();
        }
        addEventListener(type, listener, options) {
            const self = this ?? window;
            if (isHostTarget(self)) return host.on.call(self, type, listener, options);
            if (typeof listener !== "function") return;
            const t = String(type);
            const capture = typeof options === "boolean" ? options : Boolean(options?.capture);
            const once = typeof options === "object" && options !== null ? Boolean(options.once) : false;
            // Scripts borrow this method for objects the constructor never ran on.
            if (!self._listeners) self._listeners = new Map();
            let list = self._listeners.get(t);
            if (!list) { list = []; self._listeners.set(t, list); }
            if (list.some(item => item.fn === listener && item.capture === capture)) return;
            list.push({fn: listener, capture, once});
        }
        removeEventListener(type, listener, options) {
            const self = this ?? window;
            if (isHostTarget(self)) return host.off.call(self, type, listener, options);
            if (typeof listener !== "function") return;
            const t = String(type);
            const capture = typeof options === "boolean" ? options : Boolean(options?.capture);
            const list = self._listeners?.get(t);
            if (!list) return;
            const idx = list.findIndex(item => item.fn === listener && item.capture === capture);
            if (idx >= 0) list.splice(idx, 1);
        }
        dispatchEvent(event) {
            const self = this ?? window;
            if (isHostTarget(self)) return host.dispatch.call(self, event);
            if (!event || typeof event !== "object") throw TypeError("dispatchEvent requires an Event");
            event._target = self;
            event._currentTarget = self;
            event._eventPhase = Event.AT_TARGET;
            event._defaultPrevented = false;
            event._propagationStopped = false;
            event._immediatePropagationStopped = false;
            const list = self._listeners?.get(String(event.type));
            if (list) {
                for (const item of [...list]) {
                    if (event._immediatePropagationStopped) break;
                    if (item.once) {
                        const idx = list.indexOf(item);
                        if (idx >= 0) list.splice(idx, 1);
                    }
                    try { item.fn.call(self, event); }
                    catch (err) { host.report(err); }
                }
            }
            event._currentTarget = null;
            event._eventPhase = Event.NONE;
            return !event.defaultPrevented;
        }
        static [Symbol.hasInstance](obj) {
            if (this !== EventTarget) return Function.prototype[Symbol.hasInstance].call(this, obj);
            if (obj == null || typeof obj !== "object") return false;
            return obj === window || node.isPrototypeOf(obj) || Object.prototype.isPrototypeOf.call(EventTarget.prototype, obj);
        }
    }
    window.Event = Event;
    window.CustomEvent = CustomEvent;
    window.UIEvent = UIEvent;
    window.MouseEvent = MouseEvent;
    window.PointerEvent = PointerEvent;
    window.KeyboardEvent = KeyboardEvent;
    window.FocusEvent = FocusEvent;
    window.InputEvent = InputEvent;
    window.ErrorEvent = ErrorEvent;
    window.MessageEvent = MessageEvent;
    window.EventTarget = EventTarget;
    // Nodes are event targets: polyfills copy the methods from this prototype
    // and expect to find the copies on every node.
    Object.setPrototypeOf(node, EventTarget.prototype);

    // --- DOM Interface Constructors & Constants ---
    const nodeConstants = {
        ELEMENT_NODE: 1,
        ATTRIBUTE_NODE: 2,
        TEXT_NODE: 3,
        CDATA_SECTION_NODE: 4,
        PROCESSING_INSTRUCTION_NODE: 7,
        COMMENT_NODE: 8,
        DOCUMENT_NODE: 9,
        DOCUMENT_TYPE_NODE: 10,
        DOCUMENT_FRAGMENT_NODE: 11,
        DOCUMENT_POSITION_DISCONNECTED: 1,
        DOCUMENT_POSITION_PRECEDING: 2,
        DOCUMENT_POSITION_FOLLOWING: 4,
        DOCUMENT_POSITION_CONTAINS: 8,
        DOCUMENT_POSITION_CONTAINED_BY: 16,
        DOCUMENT_POSITION_IMPLEMENTATION_SPECIFIC: 32
    };
    Object.assign(node, nodeConstants);

    function Node() { throw TypeError("Illegal constructor"); }
    Node.prototype = node;
    Object.assign(Node, nodeConstants);

    class DOMException extends Error {
        constructor(message = "", name = "Error") {
            super(String(message));
            this.name = String(name);
        }
    }
    window.DOMException = DOMException;

    // A class prototype inherits from the node prototype without being a node,
    // and reading nodeType on it throws. instanceof must answer, not throw.
    const nodeTypeOf = obj => { try { return obj.nodeType; } catch { return 0; } };

    // The nodes share one prototype, so built-in interfaces test instances by
    // hand. A script's subclass inherits the hook and needs the ordinary answer.
    function brand(ctor, test) {
        Object.defineProperty(ctor, Symbol.hasInstance, {
            value(obj) { return this === ctor ? test(obj) : Function.prototype[Symbol.hasInstance].call(this, obj); }
        });
    }

    function makeNodeCtor(name, matchType) {
        const fn = function() { throw TypeError("Illegal constructor"); };
        Object.defineProperty(fn, "name", {value: name, configurable: true});
        fn.prototype = node;
        brand(fn, obj => obj != null && typeof obj === "object" && node.isPrototypeOf(obj) && matchType(nodeTypeOf(obj), obj));
        return fn;
    }
    const isMediaTag = obj => {
        const tag = String(obj && obj.tagName || "").toUpperCase();
        return tag === "VIDEO" || tag === "AUDIO";
    };
    let currentUpgradeEl = null;
    let suppressCreateUpgrade = false;
    const customElCtorToName = new Map();
    const upgradedElements = new WeakSet();

    function HTMLElement() {
        if (currentUpgradeEl) {
            const el = currentUpgradeEl;
            currentUpgradeEl = null;
            if (new.target && new.target.prototype) {
                Object.setPrototypeOf(el, new.target.prototype);
            }
            return el;
        }
        if (new.target && new.target !== HTMLElement) {
            const tag = customElCtorToName.get(new.target);
            if (!tag) throw TypeError("Illegal constructor");
            suppressCreateUpgrade = true;
            let el;
            try {
                el = globalThis.document.createElement(tag);
            } finally {
                suppressCreateUpgrade = false;
            }
            Object.setPrototypeOf(el, new.target.prototype);
            upgradedElements.add(el);
            return el;
        }
        throw TypeError("Illegal constructor");
    }
    HTMLElement.prototype = node;
    brand(HTMLElement, obj => obj != null && typeof obj === "object" && node.isPrototypeOf(obj) && nodeTypeOf(obj) === 1);

    window.Node = Node;
    window.Element = makeNodeCtor("Element", t => t === 1);
    window.HTMLElement = HTMLElement;
    window.SVGElement = makeNodeCtor("SVGElement", t => t === 1);
    window.HTMLTemplateElement = makeNodeCtor("HTMLTemplateElement", t => t === 1);
    window.HTMLScriptElement = makeNodeCtor("HTMLScriptElement", t => t === 1);
    window.HTMLStyleElement = makeNodeCtor("HTMLStyleElement", t => t === 1);
    window.HTMLLinkElement = makeNodeCtor("HTMLLinkElement", t => t === 1);
    window.HTMLInputElement = makeNodeCtor("HTMLInputElement", t => t === 1);
    window.HTMLButtonElement = makeNodeCtor("HTMLButtonElement", t => t === 1);
    window.HTMLDivElement = makeNodeCtor("HTMLDivElement", t => t === 1);
    window.HTMLSpanElement = makeNodeCtor("HTMLSpanElement", t => t === 1);
    window.HTMLAnchorElement = makeNodeCtor("HTMLAnchorElement", t => t === 1);
    window.HTMLImageElement = makeNodeCtor("HTMLImageElement", t => t === 1);
    window.HTMLFormElement = makeNodeCtor("HTMLFormElement", t => t === 1);
    window.HTMLIFrameElement = makeNodeCtor("HTMLIFrameElement", t => t === 1);
    window.HTMLSlotElement = makeNodeCtor("HTMLSlotElement", t => t === 1);
    window.HTMLUnknownElement = makeNodeCtor("HTMLUnknownElement", t => t === 1);
    window.HTMLCanvasElement = makeNodeCtor("HTMLCanvasElement", t => t === 1);
    window.HTMLMediaElement = makeNodeCtor("HTMLMediaElement", (t, obj) => t === 1 && isMediaTag(obj));
    window.HTMLVideoElement = makeNodeCtor("HTMLVideoElement", (t, obj) => t === 1 && String(obj && obj.tagName || "").toUpperCase() === "VIDEO");
    window.HTMLAudioElement = makeNodeCtor("HTMLAudioElement", (t, obj) => t === 1 && String(obj && obj.tagName || "").toUpperCase() === "AUDIO");
    Object.assign(window.HTMLMediaElement, {
        NETWORK_EMPTY: 0,
        NETWORK_IDLE: 1,
        NETWORK_LOADING: 2,
        NETWORK_NO_SOURCE: 3,
        HAVE_NOTHING: 0,
        HAVE_METADATA: 1,
        HAVE_CURRENT_DATA: 2,
        HAVE_FUTURE_DATA: 3,
        HAVE_ENOUGH_DATA: 4
    });
    window.Document = makeNodeCtor("Document", t => t === 9);
    window.HTMLDocument = window.Document;
    window.DocumentFragment = makeNodeCtor("DocumentFragment", t => t === 11);
    window.ShadowRoot = makeNodeCtor("ShadowRoot", t => t === 11);
    window.CharacterData = makeNodeCtor("CharacterData", t => t === 3 || t === 4 || t === 7 || t === 8);
    window.Text = makeNodeCtor("Text", t => t === 3);
    window.Comment = makeNodeCtor("Comment", t => t === 8);
    // Scripts patch these prototypes even though HTML documents rarely hold such nodes.
    window.CDATASection = makeNodeCtor("CDATASection", t => t === 4);
    window.ProcessingInstruction = makeNodeCtor("ProcessingInstruction", t => t === 7);
    function Window() { throw TypeError("Illegal constructor"); }
    // Window.prototype must be its own object: scripts patch it, and sharing
    // Object.prototype would put those patches on every object in the page.
    Window.prototype = Object.create(EventTarget.prototype, {constructor: {value: Window, configurable: true, writable: true}});
    Object.setPrototypeOf(window, Window.prototype);
    window.Window = Window;
    window.NodeFilter = Object.freeze({
        SHOW_ALL: 0xFFFFFFFF,
        SHOW_ELEMENT: 0x1,
        SHOW_TEXT: 0x4,
        SHOW_COMMENT: 0x80,
        FILTER_ACCEPT: 1,
        FILTER_REJECT: 2,
        FILTER_SKIP: 3
    });

    // --- URL & URLSearchParams (always available globally) ---
    const encodeQuery = s => encodeURIComponent(s).replace(/%20/g, "+").replace(/[!'()~]/g, c =>
        "%" + c.charCodeAt(0).toString(16).toUpperCase());
    const decodeQuery = s => decodeURIComponent(s.replace(/\+/g, " "));
    class URLSearchParams {
        constructor(init = "") {
            this.pairs = [];
            if (typeof init === "string") {
                for (const field of init.replace(/^\?/, "").split("&")) {
                    if (!field) continue;
                    const [key, ...rest] = field.split("=");
                    this.append(decodeQuery(key), decodeQuery(rest.join("=")));
                }
            } else if (init != null) {
                for (const [key, value] of init[Symbol.iterator] ? init : Object.entries(init))
                    this.append(key, value);
            }
        }
        get size() { return this.pairs.length; }
        append(k, v) { this.pairs.push([String(k), String(v)]); }
        get(k) { return this.pairs.find(([key]) => key === String(k))?.[1] ?? null; }
        getAll(k) { return this.pairs.filter(([key]) => key === String(k)).map(p => p[1]); }
        has(k, v) {
            const ks = String(k);
            if (arguments.length > 1 && v !== undefined) {
                const vs = String(v);
                return this.pairs.some(([key, val]) => key === ks && val === vs);
            }
            return this.get(ks) !== null;
        }
        delete(k, v) {
            const ks = String(k);
            if (arguments.length > 1 && v !== undefined) {
                const vs = String(v);
                this.pairs = this.pairs.filter(([key, val]) => !(key === ks && val === vs));
                return;
            }
            this.pairs = this.pairs.filter(([key]) => key !== ks);
        }
        set(k, v) {
            const ks = String(k);
            const index = this.pairs.findIndex(([key]) => key === ks);
            this.delete(ks);
            this.pairs.splice(index < 0 ? this.pairs.length : index, 0, [ks, String(v)]);
        }
        sort() {
            this.pairs.sort((a, b) => (a[0] < b[0] ? -1 : a[0] > b[0] ? 1 : 0));
        }
        entries() { return this.pairs[Symbol.iterator](); }
        keys() { return this.pairs.map(p => p[0])[Symbol.iterator](); }
        values() { return this.pairs.map(p => p[1])[Symbol.iterator](); }
        forEach(cb, thisArg) {
            for (const [k, v] of this.pairs) cb.call(thisArg, v, k, this);
        }
        [Symbol.iterator]() { return this.entries(); }
        toString() { return this.pairs.map(([k, v]) => encodeQuery(k) + "=" + encodeQuery(v)).join("&"); }
    }
    window.URLSearchParams = URLSearchParams;
    window.URL = class URL {
        constructor(input, base) {
            const {href, search, ...parts} = host.parseURL(String(input), base === undefined ? "" : String(base));
            Object.assign(this, parts);
            this.searchParams = new URLSearchParams(search);
        }
        get search() { const query = this.searchParams.toString(); return query ? "?" + query : ""; }
        get href() { return this.origin + this.pathname + this.search + this.hash; }
        toString() { return this.href; }
        static canParse(input, base) {
            try {
                host.parseURL(String(input), base === undefined ? "" : String(base));
                return true;
            } catch {
                return false;
            }
        }
    };

    // --- AbortSignal & AbortController ---
    const abortError = () => Object.assign(new Error("Request aborted"), {name: "AbortError"});
    class AbortSignal extends EventTarget {
        constructor() {
            super();
            this.aborted = false;
            this.reason = undefined;
            this.onabort = null;
        }
        throwIfAborted() {
            if (this.aborted) throw this.reason;
        }
        static abort(reason) {
            const s = new AbortSignal();
            s.aborted = true;
            s.reason = reason !== undefined ? reason : abortError();
            return s;
        }
        static timeout(ms) {
            const c = new AbortController();
            setTimeout(() => c.abort(Object.assign(new Error("Signal timed out"), {name: "TimeoutError"})), Number(ms));
            return c.signal;
        }
    }
    class AbortController {
        constructor() {
            this.signal = new AbortSignal();
        }
        abort(reason) {
            const s = this.signal;
            if (s.aborted) return;
            s.aborted = true;
            s.reason = reason !== undefined ? reason : abortError();
            const ev = new Event("abort");
            if (typeof s.onabort === "function") {
                try { s.onabort.call(s, ev); }
                catch (err) { host.report(err); }
            }
            s.dispatchEvent(ev);
        }
    }
    window.AbortSignal = AbortSignal;
    window.AbortController = AbortController;

    // --- MessagePort & MessageChannel ---
    class MessagePort extends EventTarget {
        constructor() {
            super();
            this._peer = null;
            this._closed = false;
            this.onmessage = null;
            this.onmessageerror = null;
        }
        start() {}
        close() { this._closed = true; }
        postMessage(data) {
            if (this._closed || !this._peer || this._peer._closed) return;
            const target = this._peer;
            schedule(() => {
                if (target._closed) return;
                const ev = new CustomEvent("message", {detail: data});
                ev.data = data;
                ev.ports = [];
                ev.origin = "";
                ev.source = null;
                if (typeof target.onmessage === "function") {
                    try { target.onmessage.call(target, ev); }
                    catch (err) { host.report(err); }
                }
                target.dispatchEvent(ev);
            });
        }
    }
    class MessageChannel {
        constructor() {
            this.port1 = new MessagePort();
            this.port2 = new MessagePort();
            this.port1._peer = this.port2;
            this.port2._peer = this.port1;
        }
    }
    window.MessagePort = MessagePort;
    window.MessageChannel = MessageChannel;

    // --- CustomElementRegistry (Web Components v1) ---
    const shadowRoots = new WeakMap();
    const shadowHostOf = new WeakMap();
    const templateContents = new WeakMap();

    function getCustomDef(el) {
        if (!el || el.nodeType !== 1) return null;
        const tag = String(el.tagName || "").toLowerCase();
        if (!tag.includes("-")) return null;
        return window.customElements._defs.get(tag) || null;
    }

    // Page scripts may replace these on Node.prototype (shadow DOM polyfills
    // do). Reactions and connectedness follow the real tree, as in a browser.
    const realGetter = name => Object.getOwnPropertyDescriptor(node, name).get;
    const readChildren = realGetter("childNodes"), readParent = realGetter("parentNode");
    const childrenOf = n => readChildren.call(n);
    const parentOfNode = n => readParent.call(n);
    function rootOf(start, composed) {
        let cur = start;
        while (cur) {
            const parent = parentOfNode(cur);
            if (parent) cur = parent;
            else if (composed && shadowHostOf.has(cur)) cur = shadowHostOf.get(cur);
            else return cur;
        }
        return start;
    }
    const reallyConnected = n => rootOf(n, true) === globalThis.document;

    function walkSubtree(root, fn) {
        if (!root) return;
        fn(root);
        const sr = shadowRoots.get(root);
        if (sr) walkSubtree(sr, fn);
        const kids = childrenOf(root);
        if (kids && kids.length) {
            for (let i = 0; i < kids.length; i++) {
                walkSubtree(kids[i], fn);
            }
        }
    }

    // connectedCallback runs once per connection, however many walks see it.
    const connectedElements = new WeakSet();
    function connect(el) {
        if (connectedElements.has(el) || !reallyConnected(el) || typeof el.connectedCallback !== "function") return;
        connectedElements.add(el);
        el.connectedCallback();
    }

    function upgradeElement(el) {
        if (!el || el.nodeType !== 1 || upgradedElements.has(el)) return;
        const def = getCustomDef(el);
        if (!def) return;
        upgradedElements.add(el);
        const ctor = def.ctor;
        const prevUpgrade = currentUpgradeEl;
        currentUpgradeEl = el;
        try {
            if (ctor.prototype && node.isPrototypeOf(ctor.prototype)) {
                new ctor();
            } else {
                Object.setPrototypeOf(el, ctor.prototype || node);
                try { ctor.call(el); } catch (_) {}
            }
        } finally {
            currentUpgradeEl = prevUpgrade;
        }
        if (def.observedAttributes.size > 0 && typeof el.attributeChangedCallback === "function") {
            for (const attr of def.observedAttributes) {
                if (typeof el.hasAttribute === "function" && el.hasAttribute(attr)) {
                    el.attributeChangedCallback(attr, null, el.getAttribute(attr));
                }
            }
        }
        connect(el);
    }

    class CustomElementRegistry {
        constructor() {
            this._defs = new Map();
            this._whenDefined = new Map();
        }
        define(name, ctor) {
            const key = String(name).toLowerCase();
            if (!key.includes("-")) {
                throw new DOMException("Failed to execute 'define' on 'CustomElementRegistry': '" + key + "' is not a valid custom element name", "SyntaxError");
            }
            if (typeof ctor !== "function") {
                throw TypeError("Custom element constructor must be a function");
            }
            if (this._defs.has(key)) {
                throw new DOMException("the name \"" + key + "\" has already been used with this registry", "NotSupportedError");
            }
            const observed = new Set();
            if (Array.isArray(ctor.observedAttributes)) {
                for (const a of ctor.observedAttributes) observed.add(String(a).toLowerCase());
            }
            this._defs.set(key, {ctor, observedAttributes: observed});
            customElCtorToName.set(ctor, key);
            const entry = this._whenDefined.get(key);
            if (entry) {
                entry.resolve(ctor);
                this._whenDefined.delete(key);
            }
            const d = globalThis.document;
            if (d && d.documentElement) {
                this.upgrade(d);
            }
        }
        get(name) {
            const def = this._defs.get(String(name).toLowerCase());
            return def ? def.ctor : undefined;
        }
        whenDefined(name) {
            const key = String(name).toLowerCase();
            if (this._defs.has(key)) return Promise.resolve(this._defs.get(key).ctor);
            let entry = this._whenDefined.get(key);
            if (!entry) {
                let resolve;
                const promise = new Promise(r => { resolve = r; });
                entry = {promise, resolve};
                this._whenDefined.set(key, entry);
            }
            return entry.promise;
        }
        upgrade(root) {
            // Constructors rearrange the tree, so pick the candidates first.
            const candidates = [];
            walkSubtree(root, el => candidates.push(el));
            for (const el of candidates) {
                try { upgradeElement(el); }
                catch (err) { host.report(err); }
            }
        }
    }
    window.CustomElementRegistry = CustomElementRegistry;
    window.customElements = new CustomElementRegistry();

    // --- Shadow DOM, <slot>, <template>.content & lifecycle hooks ---
    node.getRootNode = function getRootNode(options) {
        return rootOf(this, Boolean(options && options.composed));
    };

    Object.defineProperty(node, "isConnected", {
        configurable: true,
        get() {
            return reallyConnected(this);
        }
    });

    node.attachShadow = function attachShadow(init) {
        if (this.nodeType !== 1) {
            throw new DOMException("attachShadow requires an Element", "NotSupportedError");
        }
        if (!init || (init.mode !== "open" && init.mode !== "closed")) {
            throw TypeError("Failed to execute 'attachShadow': mode must be 'open' or 'closed'");
        }
        if (shadowRoots.has(this)) {
            throw new DOMException("Shadow root cannot be created on a host which already hosts a shadow tree.", "NotSupportedError");
        }
        const hostEl = this;
        const sr = typeof host.attachShadow === "function"
            ? host.attachShadow.call(hostEl)
            : globalThis.document.createDocumentFragment();
        shadowRoots.set(hostEl, sr);
        shadowHostOf.set(sr, hostEl);
        Object.defineProperties(sr, {
            host: {value: hostEl, configurable: true},
            mode: {value: init.mode, configurable: true},
            delegatesFocus: {value: Boolean(init.delegatesFocus), configurable: true},
            innerHTML: {
                configurable: true,
                get() {
                    let out = "";
                    const kids = this.childNodes;
                    for (let i = 0; i < kids.length; i++) {
                        const k = kids[i];
                        if (k.nodeType === 1) out += k.outerHTML;
                        else if (k.nodeType === 3) out += k.textContent;
                    }
                    return out;
                },
                set(html) {
                    while (this.firstChild) this.removeChild(this.firstChild);
                    const tmp = globalThis.document.createElement("div");
                    tmp.innerHTML = String(html ?? "");
                    while (tmp.firstChild) this.appendChild(tmp.firstChild);
                }
            },
            getElementById: {
                configurable: true,
                value(id) {
                    const target = String(id);
                    let found = null;
                    walkSubtree(this, n => {
                        if (!found && n.nodeType === 1 && n.getAttribute("id") === target) found = n;
                    });
                    return found;
                }
            }
        });
        return sr;
    };

    Object.defineProperty(node, "shadowRoot", {
        configurable: true,
        get() {
            const sr = shadowRoots.get(this);
            return sr && sr.mode === "open" ? sr : null;
        }
    });

    // Reflected properties belong to particular elements. Every node shares one
    // prototype here, so anywhere else they must act like a plain property that
    // a script (or a class field) can set and read back.
    function reflect(prop, tags, get, set) {
        const applies = obj => nodeTypeOf(obj) === 1 && tags.includes(String(obj.tagName).toUpperCase());
        Object.defineProperty(node, prop, {
            configurable: true,
            get() { return applies(this) ? get.call(this) : undefined; },
            set(v) {
                if (applies(this)) set?.call(this, v);
                else Object.defineProperty(this, prop, {value: v, writable: true, enumerable: true, configurable: true});
            }
        });
    }

    // <template>.content is its fragment; <meta>.content is its attribute.
    reflect("content", ["TEMPLATE", "META"], function () {
        if (this.tagName.toUpperCase() === "META") return this.getAttribute("content") || "";
        let frag = templateContents.get(this);
        if (!frag) {
            frag = globalThis.document.createDocumentFragment();
            templateContents.set(this, frag);
            while (this.firstChild) {
                frag.appendChild(this.firstChild);
            }
        }
        return frag;
    }, function (v) { if (this.tagName.toUpperCase() === "META") this.setAttribute("content", String(v)); });

    // <slot> distribution (HTMLSlotElement)
    function slotAssignedNodes(slotEl, flatten) {
        const root = slotEl.getRootNode();
        const hostEl = shadowHostOf.get(root);
        const slotName = (typeof slotEl.getAttribute === "function" ? slotEl.getAttribute("name") : "") || "";
        const assigned = [];
        if (hostEl) {
            const kids = hostEl.childNodes;
            for (let i = 0; i < kids.length; i++) {
                const child = kids[i];
                const childSlot = (child.nodeType === 1 && typeof child.getAttribute === "function")
                    ? (child.getAttribute("slot") || "")
                    : "";
                if (childSlot === slotName) {
                    assigned.push(child);
                }
            }
        }
        if (assigned.length === 0 && flatten) {
            const fallback = slotEl.childNodes;
            for (let i = 0; i < fallback.length; i++) assigned.push(fallback[i]);
        }
        return assigned;
    }

    reflect("name", ["A", "BUTTON", "DETAILS", "EMBED", "FIELDSET", "FORM", "IFRAME", "IMG", "INPUT", "MAP", "META", "OBJECT", "OUTPUT", "PARAM", "SELECT", "SLOT", "TEXTAREA"],
        function () { return this.getAttribute("name") || ""; },
        function (v) { this.setAttribute("name", String(v ?? "")); });

    node.assignedNodes = function assignedNodes(options) {
        if (String(this.tagName || "").toUpperCase() !== "SLOT") return [];
        return slotAssignedNodes(this, Boolean(options && options.flatten));
    };

    node.assignedElements = function assignedElements(options) {
        return this.assignedNodes(options).filter(n => n && n.nodeType === 1);
    };

    Object.defineProperty(node, "assignedSlot", {
        configurable: true,
        get() {
            const parent = this.parentNode;
            if (!parent) return null;
            const sr = shadowRoots.get(parent);
            if (!sr || sr.mode !== "open") return null;
            const targetName = (this.nodeType === 1 && typeof this.getAttribute === "function")
                ? (this.getAttribute("slot") || "")
                : "";
            let matched = null;
            walkSubtree(sr, n => {
                if (!matched && n.nodeType === 1 && String(n.tagName || "").toUpperCase() === "SLOT") {
                    const sn = (typeof n.getAttribute === "function" ? n.getAttribute("name") : "") || "";
                    if (sn === targetName) matched = n;
                }
            });
            return matched;
        }
    });

    // Hook DOM mutations for custom element upgrade & lifecycle callbacks.
    // The host ignores scripts that have run or came in as markup.
    const isScript = el => el.nodeType === 1 && String(el.tagName).toUpperCase() === "SCRIPT";
    const runScript = el => host.runScript(el, el.async === false);

    function notifyConnected(subtree) {
        const scripts = [];
        walkSubtree(subtree, el => {
            if (el.nodeType !== 1) return;
            if (isScript(el)) scripts.push(el);
            if (!upgradedElements.has(el)) {
                upgradeElement(el);
            } else {
                connect(el);
            }
        });
        scripts.forEach(runScript);
    }

    host.onParsed(child => { if (reallyConnected(child)) notifyConnected(child); });

    // A fragment is emptied by insertion, so remember what it carried.
    const insertedNodes = child => child && child.nodeType === 11 ? Array.from(childrenOf(child)) : [child];

    function notifyDisconnected(subtree) {
        walkSubtree(subtree, el => {
            if (el.nodeType !== 1 || !upgradedElements.has(el)) return;
            connectedElements.delete(el);
            if (typeof el.disconnectedCallback === "function") el.disconnectedCallback();
        });
    }

    const origCreateElement = globalThis.document && globalThis.document.createElement;
    if (typeof origCreateElement === "function") {
        globalThis.document.createElement = function createElement(tagName, options) {
            const el = origCreateElement.call(this, tagName, options);
            if (!suppressCreateUpgrade && el) upgradeElement(el);
            return el;
        };
    }

    const origAppendChild = node.appendChild;
    if (typeof origAppendChild === "function") {
        node.appendChild = function appendChild(child) {
            const wasConnected = child && reallyConnected(child);
            const added = insertedNodes(child);
            const res = origAppendChild.call(this, child);
            if (child && !wasConnected && reallyConnected(this)) {
                added.forEach(notifyConnected);
            }
            return res;
        };
    }

    const origInsertBefore = node.insertBefore;
    if (typeof origInsertBefore === "function") {
        node.insertBefore = function insertBefore(child, ref) {
            const wasConnected = child && reallyConnected(child);
            const added = insertedNodes(child);
            const res = origInsertBefore.call(this, child, ref);
            if (child && !wasConnected && reallyConnected(this)) {
                added.forEach(notifyConnected);
            }
            return res;
        };
    }

    const origReplaceChild = node.replaceChild;
    if (typeof origReplaceChild === "function") {
        node.replaceChild = function replaceChild(child, old) {
            const wasConnected = child && reallyConnected(child);
            const added = insertedNodes(child);
            const res = origReplaceChild.call(this, child, old);
            if (child && !wasConnected && reallyConnected(this)) {
                added.forEach(notifyConnected);
            }
            return res;
        };
    }

    // Markup inserted into the document starts its custom elements too, and
    // whatever it replaces is disconnected. parentOf names the node whose
    // children the operation changes.
    function watchChildren(parentOf, apply) {
        return function (...args) {
            const parent = parentOf(this, args);
            if (!parent || !reallyConnected(parent)) return apply.apply(this, args);
            const before = new Set(childrenOf(parent));
            const result = apply.apply(this, args);
            const after = new Set(childrenOf(parent));
            for (const child of before) if (!after.has(child)) notifyDisconnected(child);
            for (const child of after) if (!before.has(child)) notifyConnected(child);
            return result;
        };
    }
    const self = el => el;
    const adjacent = (el, [position]) => /^(beforebegin|afterend)$/i.test(position) ? parentOfNode(el) : el;
    for (const [prop, parentOf] of [["innerHTML", self], ["outerHTML", parentOfNode]]) {
        const descriptor = Object.getOwnPropertyDescriptor(node, prop);
        if (descriptor?.set) Object.defineProperty(node, prop, {...descriptor, set: watchChildren(parentOf, descriptor.set)});
    }
    for (const name of ["insertAdjacentHTML", "insertAdjacentElement"]) {
        if (typeof node[name] === "function") node[name] = watchChildren(adjacent, node[name]);
    }

    const origRemoveChild = node.removeChild;
    if (typeof origRemoveChild === "function") {
        node.removeChild = function removeChild(child) {
            const wasConnected = child && reallyConnected(child);
            const res = origRemoveChild.call(this, child);
            if (wasConnected && child && !reallyConnected(child)) {
                notifyDisconnected(child);
            }
            return res;
        };
    }

    const origSetAttribute = node.setAttribute;
    if (typeof origSetAttribute === "function") {
        node.setAttribute = function setAttribute(name, value) {
            const attrName = String(name).toLowerCase();
            const def = upgradedElements.has(this) ? getCustomDef(this) : null;
            const observed = def && def.observedAttributes.has(attrName) && typeof this.attributeChangedCallback === "function";
            const oldVal = observed && this.hasAttribute(attrName) ? this.getAttribute(attrName) : null;
            const res = origSetAttribute.call(this, name, value);
            if (observed) {
                const newVal = this.getAttribute(attrName);
                if (oldVal !== newVal) this.attributeChangedCallback(attrName, oldVal, newVal);
            }
            if (attrName === "src" && isScript(this) && reallyConnected(this)) runScript(this);
            return res;
        };
    }

    const origRemoveAttribute = node.removeAttribute;
    if (typeof origRemoveAttribute === "function") {
        node.removeAttribute = function removeAttribute(name) {
            const attrName = String(name).toLowerCase();
            const def = upgradedElements.has(this) ? getCustomDef(this) : null;
            const observed = def && def.observedAttributes.has(attrName) && typeof this.attributeChangedCallback === "function";
            const oldVal = observed && this.hasAttribute(attrName) ? this.getAttribute(attrName) : null;
            const res = origRemoveAttribute.call(this, name);
            if (observed && oldVal !== null) {
                this.attributeChangedCallback(attrName, oldVal, null);
            }
            return res;
        };
    }

    // --- Headers, Request, Response ---
    class Headers {
        constructor(init) {
            this._map = new Map();
            if (init instanceof Headers) {
                for (const [k, v] of init.entries()) this.append(k, v);
            } else if (Array.isArray(init)) {
                for (const [k, v] of init) this.append(k, v);
            } else if (init && typeof init === "object") {
                for (const [k, v] of Object.entries(init)) this.append(k, v);
            }
        }
        append(name, value) {
            const k = String(name).toLowerCase();
            const v = String(value);
            if (this._map.has(k)) this._map.set(k, this._map.get(k) + ", " + v);
            else this._map.set(k, v);
        }
        delete(name) { this._map.delete(String(name).toLowerCase()); }
        get(name) {
            const k = String(name).toLowerCase();
            return this._map.has(k) ? this._map.get(k) : null;
        }
        has(name) { return this._map.has(String(name).toLowerCase()); }
        set(name, value) { this._map.set(String(name).toLowerCase(), String(value)); }
        entries() { return this._map.entries(); }
        keys() { return this._map.keys(); }
        values() { return this._map.values(); }
        forEach(cb, thisArg) {
            for (const [k, v] of this._map.entries()) cb.call(thisArg, v, k, this);
        }
        [Symbol.iterator]() { return this.entries(); }
    }
    class Request {
        constructor(input, init = {}) {
            if (input instanceof Request) {
                this.url = input.url;
                this.method = (init.method || input.method).toUpperCase();
                this.headers = new Headers(init.headers ?? input.headers);
                this._body = init.body !== undefined ? init.body : input._body;
                this.signal = init.signal ?? input.signal;
            } else {
                this.url = String(input);
                this.method = String(init.method || "GET").toUpperCase();
                this.headers = new Headers(init.headers);
                this._body = init.body ?? null;
                this.signal = init.signal ?? null;
            }
            this.mode = init.mode ?? "cors";
            this.credentials = init.credentials ?? "same-origin";
            this.cache = init.cache ?? "default";
            this.redirect = init.redirect ?? "follow";
            this.referrer = init.referrer ?? "about:client";
            this._used = false;
        }
        get body() { return this._body; }
        get bodyUsed() { return this._used; }
        async text() {
            if (this._used) throw TypeError("body already consumed");
            this._used = true;
            return this._body == null ? "" : String(this._body);
        }
        async json() { return JSON.parse(await this.text()); }
        clone() {
            if (this._used) throw TypeError("body already consumed");
            return new Request(this);
        }
    }
    class ReadableStream {
        constructor(underlyingSource = {}) {
            this._queue = [];
            this._closed = false;
            this._errored = false;
            this._error = undefined;
            this._locked = false;
            this._waiters = [];
            const controller = {
                enqueue: chunk => {
                    if (this._closed || this._errored) return;
                    if (this._waiters.length > 0) {
                        const w = this._waiters.shift();
                        w.resolve({value: chunk, done: false});
                    } else {
                        this._queue.push(chunk);
                    }
                },
                close: () => {
                    if (this._closed || this._errored) return;
                    this._closed = true;
                    while (this._waiters.length > 0) {
                        this._waiters.shift().resolve({value: undefined, done: true});
                    }
                },
                error: err => {
                    if (this._closed || this._errored) return;
                    this._errored = true;
                    this._error = err;
                    while (this._waiters.length > 0) {
                        this._waiters.shift().reject(err);
                    }
                }
            };
            this._controller = controller;
            if (underlyingSource && typeof underlyingSource.start === "function") {
                try {
                    underlyingSource.start(controller);
                } catch (err) {
                    controller.error(err);
                }
            }
        }
        get locked() { return this._locked; }
        getReader() {
            if (this._locked) throw TypeError("ReadableStream is locked");
            this._locked = true;
            const stream = this;
            let released = false;
            let closedResolve;
            const closedPromise = new Promise(r => { closedResolve = r; });
            return {
                get closed() { return closedPromise; },
                read() {
                    if (released) return Promise.reject(TypeError("reader released"));
                    if (stream._queue.length > 0) {
                        const val = stream._queue.shift();
                        return Promise.resolve({value: val, done: false});
                    }
                    if (stream._errored) return Promise.reject(stream._error);
                    if (stream._closed) {
                        closedResolve();
                        return Promise.resolve({value: undefined, done: true});
                    }
                    return new Promise((resolve, reject) => {
                        stream._waiters.push({
                            resolve: res => { if (res.done) closedResolve(); resolve(res); },
                            reject
                        });
                    });
                },
                cancel() {
                    stream._closed = true;
                    stream._queue.length = 0;
                    closedResolve();
                    return Promise.resolve();
                },
                releaseLock() {
                    if (!released) {
                        released = true;
                        stream._locked = false;
                    }
                }
            };
        }
        cancel() {
            this._closed = true;
            this._queue.length = 0;
            return Promise.resolve();
        }
    }
    window.ReadableStream = ReadableStream;

    class Response {
        constructor(body = null, init = {}) {
            this._rawBytes = init._buffer instanceof ArrayBuffer ? new Uint8Array(init._buffer) : null;
            if (body instanceof ArrayBuffer) {
                this._rawBytes = new Uint8Array(body.slice(0));
                this._body = null;
            } else if (ArrayBuffer.isView(body)) {
                this._rawBytes = new Uint8Array(body.buffer.slice(body.byteOffset, body.byteOffset + body.byteLength));
                this._body = null;
            } else if (body instanceof Blob) {
                this._body = body._text;
            } else {
                this._body = body == null ? "" : String(body);
            }
            this.status = init.status ?? 200;
            this.statusText = init.statusText ?? "";
            this.ok = this.status >= 200 && this.status < 300;
            this.url = init.url ?? "";
            this.headers = init.headers instanceof Headers ? init.headers : new Headers(init.headers);
            this._used = false;
            this._stream = null;
        }
        _bytes() {
            if (this._rawBytes) return new Uint8Array(this._rawBytes);
            return new TextEncoder().encode(this._body ?? "");
        }
        get body() {
            if (!this._stream) {
                const resp = this;
                this._stream = new ReadableStream({
                    start(controller) {
                        const bytes = resp._bytes();
                        if (bytes.byteLength > 0) controller.enqueue(bytes);
                        controller.close();
                    }
                });
            }
            return this._stream;
        }
        get bodyUsed() { return this._used; }
        async text() {
            if (this._used) throw TypeError("body already consumed");
            this._used = true;
            if (this._body !== null) return this._body;
            return new TextDecoder().decode(this._bytes());
        }
        async json() { return JSON.parse(await this.text()); }
        async arrayBuffer() {
            if (this._used) throw TypeError("body already consumed");
            this._used = true;
            return this._bytes().buffer;
        }
        async bytes() {
            if (this._used) throw TypeError("body already consumed");
            this._used = true;
            return this._bytes();
        }
        async blob() {
            if (this._used) throw TypeError("body already consumed");
            this._used = true;
            const ct = this.headers.get("content-type") || "";
            const raw = this._bytes();
            const b = new globalThis.Blob([], {type: ct});
            b._bytes = raw;
            b._text = new TextDecoder().decode(raw);
            b.size = raw.byteLength;
            return b;
        }
        clone() {
            if (this._used) throw TypeError("body already consumed");
            return new Response(this._body, {
                status: this.status,
                statusText: this.statusText,
                headers: new Headers(this.headers),
                url: this.url,
                _buffer: this._rawBytes?.buffer
            });
        }
        static json(data, init = {}) {
            const headers = new Headers(init.headers);
            if (!headers.has("content-type")) headers.set("content-type", "application/json");
            return new Response(JSON.stringify(data), {...init, headers});
        }
        static error() {
            return new Response(null, {status: 0, statusText: ""});
        }
    }
    window.Headers = Headers;
    window.Request = Request;
    window.Response = Response;

    // --- performance ---
    const perfEntries = [];
    const resolveMarkTime = nameOrTime => {
        if (typeof nameOrTime === "number") return nameOrTime;
        const name = String(nameOrTime);
        for (let i = perfEntries.length - 1; i >= 0; i--) {
            if (perfEntries[i].entryType === "mark" && perfEntries[i].name === name) {
                return perfEntries[i].startTime;
            }
        }
        throw new Error("The mark '" + name + "' does not exist.");
    };
    const navStart = Math.floor(host.timeOrigin);
    window.performance = {
        timeOrigin: host.timeOrigin,
        timing: {
            navigationStart: navStart,
            unloadEventStart: 0,
            unloadEventEnd: 0,
            redirectStart: 0,
            redirectEnd: 0,
            fetchStart: navStart,
            domainLookupStart: navStart,
            domainLookupEnd: navStart,
            connectStart: navStart,
            connectEnd: navStart,
            secureConnectionStart: 0,
            requestStart: navStart,
            responseStart: navStart,
            responseEnd: navStart,
            domLoading: navStart,
            domInteractive: navStart,
            domContentLoadedEventStart: navStart,
            domContentLoadedEventEnd: navStart,
            domComplete: navStart,
            loadEventStart: navStart,
            loadEventEnd: navStart
        },
        navigation: { type: 0, redirectCount: 0 },
        now() { return host.perfNow(); },
        mark(name, options) {
            const entry = {
                name: String(name),
                entryType: "mark",
                startTime: options && typeof options.startTime === "number" ? options.startTime : host.perfNow(),
                duration: 0,
                detail: options && "detail" in options ? options.detail : null
            };
            perfEntries.push(entry);
            return entry;
        },
        measure(name, startOrOptions, endMark) {
            let startTime = 0;
            let endTime = host.perfNow();
            let detail = null;
            if (startOrOptions && typeof startOrOptions === "object") {
                detail = "detail" in startOrOptions ? startOrOptions.detail : null;
                if (startOrOptions.start !== undefined) startTime = resolveMarkTime(startOrOptions.start);
                if (startOrOptions.end !== undefined) endTime = resolveMarkTime(startOrOptions.end);
                else if (typeof startOrOptions.duration === "number") endTime = startTime + startOrOptions.duration;
            } else {
                if (startOrOptions !== undefined) startTime = resolveMarkTime(startOrOptions);
                if (endMark !== undefined) endTime = resolveMarkTime(endMark);
            }
            const entry = {
                name: String(name),
                entryType: "measure",
                startTime,
                duration: endTime - startTime,
                detail
            };
            perfEntries.push(entry);
            return entry;
        },
        getEntries() { return perfEntries.slice(); },
        getEntriesByName(name, type) {
            const n = String(name);
            return perfEntries.filter(e => e.name === n && (type === undefined || e.entryType === String(type)));
        },
        getEntriesByType(type) {
            const t = String(type);
            return perfEntries.filter(e => e.entryType === t);
        },
        clearMarks(name) {
            for (let i = perfEntries.length - 1; i >= 0; i--) {
                if (perfEntries[i].entryType === "mark" && (name === undefined || perfEntries[i].name === String(name))) {
                    perfEntries.splice(i, 1);
                }
            }
        },
        clearMeasures(name) {
            for (let i = perfEntries.length - 1; i >= 0; i--) {
                if (perfEntries[i].entryType === "measure" && (name === undefined || perfEntries[i].name === String(name))) {
                    perfEntries.splice(i, 1);
                }
            }
        }
    };

    // --- crypto ---
    window.crypto = {
        randomUUID() { return host.randomUUID(); },
        getRandomValues(typedArray) {
            if (!ArrayBuffer.isView(typedArray) || typedArray instanceof DataView ||
                typedArray instanceof Float32Array || typedArray instanceof Float64Array) {
                throw TypeError("getRandomValues requires an integer TypedArray");
            }
            const bytes = host.randomBytes(typedArray.byteLength);
            const view = new Uint8Array(typedArray.buffer, typedArray.byteOffset, typedArray.byteLength);
            for (let i = 0; i < bytes.length; i++) view[i] = bytes[i];
            return typedArray;
        }
    };

    // --- TextEncoder & TextDecoder ---
    class TextEncoder {
        get encoding() { return "utf-8"; }
        encode(input = "") {
            const str = String(input);
            const out = [];
            for (let i = 0; i < str.length; i++) {
                let cp = str.charCodeAt(i);
                if (cp >= 0xD800 && cp <= 0xDBFF && i + 1 < str.length) {
                    const lo = str.charCodeAt(i + 1);
                    if (lo >= 0xDC00 && lo <= 0xDFFF) {
                        cp = 0x10000 + ((cp - 0xD800) << 10) + (lo - 0xDC00);
                        i++;
                    }
                }
                if (cp <= 0x7F) {
                    out.push(cp);
                } else if (cp <= 0x7FF) {
                    out.push(0xC0 | (cp >> 6), 0x80 | (cp & 0x3F));
                } else if (cp <= 0xFFFF) {
                    out.push(0xE0 | (cp >> 12), 0x80 | ((cp >> 6) & 0x3F), 0x80 | (cp & 0x3F));
                } else {
                    out.push(
                        0xF0 | (cp >> 18),
                        0x80 | ((cp >> 12) & 0x3F),
                        0x80 | ((cp >> 6) & 0x3F),
                        0x80 | (cp & 0x3F)
                    );
                }
            }
            return new Uint8Array(out);
        }
        encodeInto(source, destination) {
            const str = String(source);
            let read = 0;
            let written = 0;
            for (let i = 0; i < str.length; i++) {
                let cp = str.charCodeAt(i);
                let units = 1;
                if (cp >= 0xD800 && cp <= 0xDBFF && i + 1 < str.length) {
                    const lo = str.charCodeAt(i + 1);
                    if (lo >= 0xDC00 && lo <= 0xDFFF) {
                        cp = 0x10000 + ((cp - 0xD800) << 10) + (lo - 0xDC00);
                        units = 2;
                    }
                }
                const need = cp <= 0x7F ? 1 : cp <= 0x7FF ? 2 : cp <= 0xFFFF ? 3 : 4;
                if (written + need > destination.length) break;
                if (need === 1) {
                    destination[written++] = cp;
                } else if (need === 2) {
                    destination[written++] = 0xC0 | (cp >> 6);
                    destination[written++] = 0x80 | (cp & 0x3F);
                } else if (need === 3) {
                    destination[written++] = 0xE0 | (cp >> 12);
                    destination[written++] = 0x80 | ((cp >> 6) & 0x3F);
                    destination[written++] = 0x80 | (cp & 0x3F);
                } else {
                    destination[written++] = 0xF0 | (cp >> 18);
                    destination[written++] = 0x80 | ((cp >> 12) & 0x3F);
                    destination[written++] = 0x80 | ((cp >> 6) & 0x3F);
                    destination[written++] = 0x80 | (cp & 0x3F);
                }
                read += units;
                if (units === 2) i++;
            }
            return {read, written};
        }
    }
    class TextDecoder {
        constructor(label = "utf-8", options = {}) {
            this.encoding = String(label || "utf-8").trim().toLowerCase();
            this.fatal = Boolean(options?.fatal);
            this.ignoreBOM = Boolean(options?.ignoreBOM);
        }
        decode(input) {
            if (input == null) return "";
            let bytes;
            if (input instanceof Uint8Array) {
                bytes = input;
            } else if (ArrayBuffer.isView(input)) {
                bytes = new Uint8Array(input.buffer, input.byteOffset, input.byteLength);
            } else if (input instanceof ArrayBuffer) {
                bytes = new Uint8Array(input);
            } else {
                throw TypeError("TextDecoder.decode requires an ArrayBuffer or ArrayBufferView");
            }
            let start = 0;
            if (!this.ignoreBOM && bytes.length >= 3 && bytes[0] === 0xEF && bytes[1] === 0xBB && bytes[2] === 0xBF) {
                start = 3;
            }
            let out = "";
            for (let i = start; i < bytes.length; ) {
                const b0 = bytes[i++];
                if (b0 < 0x80) {
                    out += String.fromCharCode(b0);
                } else if ((b0 & 0xE0) === 0xC0 && i < bytes.length) {
                    const b1 = bytes[i++];
                    out += String.fromCharCode(((b0 & 0x1F) << 6) | (b1 & 0x3F));
                } else if ((b0 & 0xF0) === 0xE0 && i + 1 < bytes.length) {
                    const b1 = bytes[i++];
                    const b2 = bytes[i++];
                    out += String.fromCharCode(((b0 & 0x0F) << 12) | ((b1 & 0x3F) << 6) | (b2 & 0x3F));
                } else if ((b0 & 0xF8) === 0xF0 && i + 2 < bytes.length) {
                    const b1 = bytes[i++];
                    const b2 = bytes[i++];
                    const b3 = bytes[i++];
                    const cp = (((b0 & 0x07) << 18) | ((b1 & 0x3F) << 12) | ((b2 & 0x3F) << 6) | (b3 & 0x3F)) - 0x10000;
                    out += String.fromCharCode(0xD800 | (cp >> 10), 0xDC00 | (cp & 0x3FF));
                } else if (this.fatal) {
                    throw TypeError("Invalid UTF-8 sequence");
                } else {
                    out += "\uFFFD";
                }
            }
            return out;
        }
    }
    window.TextEncoder = TextEncoder;
    window.TextDecoder = TextDecoder;

    // --- structuredClone ---
    window.structuredClone = function structuredClone(value) {
        const seen = new Map();
        function clone(v) {
            if (v === null || typeof v !== "object") {
                if (typeof v === "function" || typeof v === "symbol") {
                    throw Object.assign(new Error("Value could not be cloned"), {name: "DataCloneError"});
                }
                return v;
            }
            if (seen.has(v)) return seen.get(v);
            if (v instanceof Date) return new Date(v.getTime());
            if (v instanceof RegExp) return new RegExp(v.source, v.flags);
            if (v instanceof ArrayBuffer) return v.slice(0);
            if (ArrayBuffer.isView(v)) {
                const buf = v.buffer.slice(v.byteOffset, v.byteOffset + v.byteLength);
                if (v instanceof DataView) return new DataView(buf);
                return new v.constructor(buf);
            }
            if (v instanceof Map) {
                const out = new Map();
                seen.set(v, out);
                for (const [k, val] of v.entries()) out.set(clone(k), clone(val));
                return out;
            }
            if (v instanceof Set) {
                const out = new Set();
                seen.set(v, out);
                for (const val of v.values()) out.add(clone(val));
                return out;
            }
            if (v instanceof Error) {
                const out = new v.constructor(v.message);
                out.name = v.name;
                seen.set(v, out);
                return out;
            }
            if (Array.isArray(v)) {
                const out = new Array(v.length);
                seen.set(v, out);
                for (let i = 0; i < v.length; i++) {
                    if (i in v) out[i] = clone(v[i]);
                }
                return out;
            }
            const out = {};
            seen.set(v, out);
            for (const key of Object.keys(v)) {
                out[key] = clone(v[key]);
            }
            return out;
        }
        return clone(value);
    };

    // --- matchMedia ---
    function evalMediaFeature(expr, width) {
        const s = expr.trim().toLowerCase();
        if (s === "" || s === "all" || s === "screen") return true;
        if (s === "print" || s === "speech") return false;
        const inner = s.startsWith("(") && s.endsWith(")") ? s.slice(1, -1).trim() : s;
        let m = inner.match(/^min-width\s*:\s*([0-9.]+)px$/);
        if (m) return width >= parseFloat(m[1]);
        m = inner.match(/^max-width\s*:\s*([0-9.]+)px$/);
        if (m) return width <= parseFloat(m[1]);
        m = inner.match(/^prefers-color-scheme\s*:\s*(light|dark)$/);
        if (m) return m[1] === "light";
        return false;
    }
    function evalMediaQuery(query) {
        const width = host.viewport().innerWidth || 0;
        const parts = String(query).split(",");
        for (const raw of parts) {
            let part = raw.trim();
            if (!part) continue;
            let negate = false;
            if (/^not\s+/i.test(part)) {
                negate = true;
                part = part.replace(/^not\s+/i, "");
            } else if (/^only\s+/i.test(part)) {
                part = part.replace(/^only\s+/i, "");
            }
            const terms = part.split(/\s+and\s+/i);
            let ok = true;
            for (const term of terms) {
                if (!evalMediaFeature(term, width)) { ok = false; break; }
            }
            if (negate) ok = !ok;
            if (ok) return true;
        }
        return false;
    }
    window.matchMedia = function matchMedia(query) {
        const media = String(query);
        const target = new EventTarget();
        return {
            media,
            get matches() { return evalMediaQuery(media); },
            onchange: null,
            addEventListener: target.addEventListener.bind(target),
            removeEventListener: target.removeEventListener.bind(target),
            dispatchEvent: target.dispatchEvent.bind(target),
            addListener(fn) { target.addEventListener("change", fn); },
            removeListener(fn) { target.removeEventListener("change", fn); }
        };
    };

    // --- DOM Node / Element / Document helpers ---
    const doc = document;
    Object.defineProperty(doc, "scripts", {configurable: true, get() { return doc.querySelectorAll("script"); }});
    if (!doc.importNode) Object.defineProperty(doc, "importNode", {configurable: true, writable: true, value: (n, deep) => n.cloneNode(Boolean(deep))});

    reflect("text", ["SCRIPT", "A", "TITLE", "OPTION", "BODY"],
        function () { return this.textContent; },
        function (v) { this.textContent = v; });

    // No performance entries are recorded, so none are advertised or delivered.
    if (!window.PerformanceObserver) {
        window.PerformanceObserver = class PerformanceObserver {
            static supportedEntryTypes = Object.freeze([]);
            observe() {}
            disconnect() {}
            takeRecords() { return []; }
        };
    }

    // Scripts name these interfaces to test types and to patch prototypes. Only
    // DOM types go here: a stub for a capability such as Worker would make
    // feature detection claim something that does not work.
    for (const name of ["Attr", "NamedNodeMap", "DOMTokenList", "DOMStringMap", "CSSStyleDeclaration", "CSSStyleSheet", "CSSRule", "StyleSheet", "Range", "Selection", "TreeWalker", "NodeIterator", "NodeList", "HTMLCollection", "DOMImplementation", "DOMRectReadOnly", "DOMRect", "MutationRecord", "Performance", "Navigator", "Screen", "Location", "History", "Storage", "MediaQueryList",
        ...["Html", "Head", "Body", "Title", "Meta", "Paragraph", "Heading", "UList", "OList", "LI", "Table", "TableRow", "TableCell", "Select", "Option", "TextArea", "Label", "Pre", "BR", "HR", "Source", "Track", "Object", "Embed", "Dialog", "Details", "Picture", "Area", "Map", "Progress", "FieldSet", "Base", "Time", "Data", "Quote", "Mod", "Menu", "DList", "SVGSVG"].map(n => n === "SVGSVG" ? "SVGSVGElement" : "HTML" + n + "Element")]) {
        if (window[name]) continue;
        const stub = {[name]: function () { throw TypeError("Illegal constructor"); }}[name];
        const tag = name.startsWith("HTML") ? name.slice(4, -7).toUpperCase() : "";
        if (tag) {
            const tags = {PARAGRAPH: ["P"], HEADING: ["H1", "H2", "H3", "H4", "H5", "H6"], ULIST: ["UL"], OLIST: ["OL"], TABLEROW: ["TR"], TABLECELL: ["TD", "TH"], QUOTE: ["Q", "BLOCKQUOTE"], MOD: ["INS", "DEL"], DLIST: ["DL"]}[tag] ?? [tag];
            stub.prototype = node;
            brand(stub, obj => obj != null && typeof obj === "object" && node.isPrototypeOf(obj) && nodeTypeOf(obj) === 1 && tags.includes(String(obj.tagName).toUpperCase()));
        }
        window[name] = stub;
    }

    // Event subtypes: an Event carrying the fields of its init dictionary.
    for (const [name, parent] of [["WheelEvent", "MouseEvent"], ["DragEvent", "MouseEvent"], ["TouchEvent", "UIEvent"], ["CompositionEvent", "UIEvent"], ["ClipboardEvent", "Event"], ["AnimationEvent", "Event"], ["TransitionEvent", "Event"], ["ProgressEvent", "Event"], ["PopStateEvent", "Event"], ["HashChangeEvent", "Event"], ["PageTransitionEvent", "Event"], ["StorageEvent", "Event"], ["SubmitEvent", "Event"], ["PromiseRejectionEvent", "Event"]]) {
        if (window[name]) continue;
        const Base = window[parent];
        const Type = {[name]: class extends Base {
            constructor(type, init = {}) {
                super(type, init);
                for (const key of Object.keys(init ?? {})) if (!(key in this)) this[key] = init[key];
            }
        }}[name];
        window[name] = Type;
    }

    // Element.attributes. Each read takes the current names; values stay live.
    Object.defineProperty(node, "attributes", {
        configurable: true,
        get() {
            if (this.nodeType !== 1) return undefined;
            const el = this;
            const list = el.getAttributeNames().map(name => Object.setPrototypeOf({
                name, nodeName: name, localName: name, namespaceURI: null, ownerElement: el, specified: true,
                get value() { return el.getAttribute(name); },
                set value(v) { el.setAttribute(name, v); },
                get nodeValue() { return el.getAttribute(name); },
                get textContent() { return el.getAttribute(name); }
            }, window.Attr.prototype));
            for (const attr of list) if (!(attr.name in list)) Object.defineProperty(list, attr.name, {value: attr, configurable: true});
            list.item = i => list[i] ?? null;
            list.getNamedItem = name => list.find(attr => attr.name === String(name).toLowerCase()) ?? null;
            list.removeNamedItem = name => { const attr = list.getNamedItem(name); el.removeAttribute(name); return attr; };
            return list;
        }
    });

    // on<event> properties on elements and window.
    const handlers = new WeakMap();
    for (const target of [node, window]) {
        for (const type of ["load", "error", "click", "input", "change", "submit", "keydown", "keyup", "message", "scroll", "resize", "readystatechange"]) {
            Object.defineProperty(target, "on" + type, {
                configurable: true,
                get() { return handlers.get(this)?.[type]?.fn ?? null; },
                set(fn) {
                    let own = handlers.get(this);
                    if (!own) handlers.set(this, own = {});
                    if (own[type]) this.removeEventListener(type, own[type].listener);
                    if (typeof fn !== "function") { delete own[type]; return; }
                    const listener = function (event) { if (fn.call(this, event) === false) event.preventDefault(); };
                    own[type] = {fn, listener};
                    this.addEventListener(type, listener);
                }
            });
        }
    }

    if (!window.requestIdleCallback) {
        window.requestIdleCallback = callback => setTimeout(() => {
            const start = performance.now();
            callback({didTimeout: false, timeRemaining: () => Math.max(0, 50 - (performance.now() - start))});
        }, 1);
        window.cancelIdleCallback = id => clearTimeout(id);
    }
    let activeEl = null;

    window.Image = function Image(width, height) {
        const img = doc.createElement("img");
        if (width !== undefined) img.setAttribute("width", String(width));
        if (height !== undefined) img.setAttribute("height", String(height));
        return img;
    };
    window.Audio = function Audio(src) {
        const audio = doc.createElement("audio");
        audio.setAttribute("preload", "auto");
        if (src !== undefined) audio.setAttribute("src", String(src));
        return audio;
    };
    window.Option = function Option(text, value, defaultSelected, selected) {
        const option = doc.createElement("option");
        if (text !== undefined) option.textContent = String(text);
        if (value !== undefined) option.setAttribute("value", String(value));
        if (defaultSelected) option.setAttribute("selected", "");
        if (selected !== undefined) option.selected = Boolean(selected);
        return option;
    };

    const classes = new WeakMap();
    const styles = new WeakMap();
    const datasets = new WeakMap();

    const toDataAttr = prop => "data-" + prop.replace(/[A-Z]/g, c => "-" + c.toLowerCase());
    const fromDataAttr = attr => attr.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase());

    Object.defineProperties(node, {
        ownerDocument: {configurable: true, get() { return this === doc ? null : doc; }},
        className: {
            configurable: true,
            get() { return this.getAttribute("class") ?? ""; },
            set(value) { this.setAttribute("class", String(value)); }
        },
        value: {
            configurable: true,
            get() { return this.getAttribute("value") ?? ""; },
            set(value) { this.setAttribute("value", String(value)); }
        },
        classList: {configurable: true, get() {
            if (!classes.has(this)) {
                const cl = host.classList.call(this);
                Object.defineProperty(cl, "length", {
                    enumerable: true,
                    get() { return cl._length(); }
                });
                classes.set(this, cl);
            }
            return classes.get(this);
        }},
        style: {configurable: true, get() {
            if (!styles.has(this)) {
                const declaration = host.style.call(this);
                Object.defineProperty(declaration, "cssText", {
                    get: () => this.getAttribute("style") ?? "",
                    set: text => this.setAttribute("style", text)
                });
                styles.set(this, cssProperties(declaration));
            }
            return styles.get(this);
        }},
        dataset: {configurable: true, get() {
            if (!datasets.has(this)) {
                const el = this;
                datasets.set(this, new Proxy({}, {
                    get(_, key) {
                        if (typeof key !== "string") return undefined;
                        const val = el.getAttribute(toDataAttr(key));
                        return val === null ? undefined : val;
                    },
                    set(_, key, value) {
                        if (typeof key === "string") el.setAttribute(toDataAttr(key), String(value));
                        return true;
                    },
                    deleteProperty(_, key) {
                        if (typeof key === "string") el.removeAttribute(toDataAttr(key));
                        return true;
                    },
                    has(_, key) {
                        return typeof key === "string" && el.hasAttribute(toDataAttr(key));
                    },
                    ownKeys() {
                        return el.getAttributeNames().filter(a => a.startsWith("data-")).map(fromDataAttr);
                    },
                    getOwnPropertyDescriptor(_, key) {
                        if (typeof key !== "string") return undefined;
                        const attr = toDataAttr(key);
                        if (!el.hasAttribute(attr)) return undefined;
                        return {configurable: true, enumerable: true, writable: true, value: el.getAttribute(attr)};
                    }
                }));
            }
            return datasets.get(this);
        }}
    });

    function toFragment(items) {
        const frag = doc.createDocumentFragment();
        for (const item of items) {
            frag.appendChild(item instanceof Node ? item : doc.createTextNode(String(item)));
        }
        return frag;
    }

    node.click = host.click;
    node.getBoundingClientRect = function () { return host.layout.call(this).rect; };
    for (const [name, axis] of [["clientWidth","width"], ["clientHeight","height"], ["offsetWidth","width"], ["offsetHeight","height"]]) {
        Object.defineProperty(node, name, {configurable:true, get() {
            if (this === document.documentElement) return axis === "width" ? innerWidth : innerHeight;
            try { return Math.round(this.getBoundingClientRect()[axis]); } catch { return 0; }
        }});
    }
    node.focus = function () { activeEl = this; };
    node.blur = function () { if (activeEl === this) activeEl = null; };
    node.scrollIntoView = function () {};
    node.append = function (...nodes) { this.appendChild(toFragment(nodes)); };
    node.prepend = function (...nodes) { this.insertBefore(toFragment(nodes), this.firstChild); };
    node.before = function (...nodes) {
        if (this.parentNode) this.parentNode.insertBefore(toFragment(nodes), this);
    };
    node.after = function (...nodes) {
        if (this.parentNode) this.parentNode.insertBefore(toFragment(nodes), this.nextSibling);
    };
    node.replaceWith = function (...nodes) {
        const parent = this.parentNode;
        if (!parent) return;
        let next = this.nextSibling;
        while (next && nodes.includes(next)) next = next.nextSibling;
        const frag = toFragment(nodes);
        if (this.parentNode === parent) this.remove();
        parent.insertBefore(frag, next);
    };
    node.replaceChildren = function (...nodes) {
        const frag = toFragment(nodes);
        while (this.firstChild) this.removeChild(this.firstChild);
        this.appendChild(frag);
    };

    Object.defineProperty(doc, "activeElement", {
        configurable: true,
        get() {
            if (activeEl && activeEl.isConnected) return activeEl;
            return doc.body ?? doc.documentElement ?? null;
        }
    });

    doc.createEvent = function (type) {
        const t = String(type || "");
        if (t === "CustomEvent") return new CustomEvent("");
        return new Event("");
    };

    doc.createTreeWalker = function (root, whatToShow = 0xFFFFFFFF, filter = null) {
        if (!(root instanceof Node)) throw TypeError("createTreeWalker requires a root Node");
        const mask = whatToShow >>> 0;
        const accept = n => {
            if (((1 << (n.nodeType - 1)) & mask) === 0) return NodeFilter.FILTER_SKIP;
            if (!filter) return NodeFilter.FILTER_ACCEPT;
            if (typeof filter === "function") return filter(n);
            if (typeof filter.acceptNode === "function") return filter.acceptNode(n);
            return NodeFilter.FILTER_ACCEPT;
        };
        const walker = {
            root,
            whatToShow: mask,
            filter,
            currentNode: root,
            parentNode() {
                let n = this.currentNode;
                while (n && n !== root) {
                    n = n.parentNode;
                    if (n && accept(n) === NodeFilter.FILTER_ACCEPT) {
                        this.currentNode = n;
                        return n;
                    }
                }
                return null;
            },
            firstChild() {
                let n = this.currentNode.firstChild;
                while (n) {
                    const res = accept(n);
                    if (res === NodeFilter.FILTER_ACCEPT) { this.currentNode = n; return n; }
                    if (res === NodeFilter.FILTER_SKIP && n.firstChild) { n = n.firstChild; continue; }
                    while (n && !n.nextSibling) {
                        n = n.parentNode;
                        if (n === this.currentNode) return null;
                    }
                    n = n ? n.nextSibling : null;
                }
                return null;
            },
            lastChild() {
                let n = this.currentNode.lastChild;
                while (n) {
                    const res = accept(n);
                    if (res === NodeFilter.FILTER_ACCEPT) { this.currentNode = n; return n; }
                    if (res === NodeFilter.FILTER_SKIP && n.lastChild) { n = n.lastChild; continue; }
                    while (n && !n.previousSibling) {
                        n = n.parentNode;
                        if (n === this.currentNode) return null;
                    }
                    n = n ? n.previousSibling : null;
                }
                return null;
            },
            nextSibling() {
                let n = this.currentNode;
                if (n === root) return null;
                while (n) {
                    let sib = n.nextSibling;
                    while (sib) {
                        const res = accept(sib);
                        if (res === NodeFilter.FILTER_ACCEPT) { this.currentNode = sib; return sib; }
                        if (res === NodeFilter.FILTER_SKIP && sib.firstChild) { sib = sib.firstChild; continue; }
                        sib = sib.nextSibling;
                    }
                    n = n.parentNode;
                    if (!n || n === root || accept(n) === NodeFilter.FILTER_ACCEPT) return null;
                }
                return null;
            },
            previousSibling() {
                let n = this.currentNode;
                if (n === root) return null;
                while (n) {
                    let sib = n.previousSibling;
                    while (sib) {
                        const res = accept(sib);
                        if (res === NodeFilter.FILTER_ACCEPT) { this.currentNode = sib; return sib; }
                        if (res === NodeFilter.FILTER_SKIP && sib.lastChild) { sib = sib.lastChild; continue; }
                        sib = sib.previousSibling;
                    }
                    n = n.parentNode;
                    if (!n || n === root || accept(n) === NodeFilter.FILTER_ACCEPT) return null;
                }
                return null;
            },
            nextNode() {
                let n = this.currentNode;
                let result = NodeFilter.FILTER_ACCEPT;
                while (true) {
                    while (result !== NodeFilter.FILTER_REJECT && n.firstChild) {
                        n = n.firstChild;
                        result = accept(n);
                        if (result === NodeFilter.FILTER_ACCEPT) { this.currentNode = n; return n; }
                    }
                    let temp = n;
                    while (temp && temp !== root) {
                        if (temp.nextSibling) { n = temp.nextSibling; break; }
                        temp = temp.parentNode;
                    }
                    if (!temp || temp === root) return null;
                    result = accept(n);
                    if (result === NodeFilter.FILTER_ACCEPT) { this.currentNode = n; return n; }
                }
            },
            previousNode() {
                let n = this.currentNode;
                while (n !== root) {
                    let sib = n.previousSibling;
                    while (sib) {
                        n = sib;
                        let result = accept(n);
                        while (result !== NodeFilter.FILTER_REJECT && n.lastChild) {
                            n = n.lastChild;
                            result = accept(n);
                        }
                        if (result === NodeFilter.FILTER_ACCEPT) { this.currentNode = n; return n; }
                        sib = n.previousSibling;
                    }
                    if (n === root || !n.parentNode) return null;
                    n = n.parentNode;
                    if (accept(n) === NodeFilter.FILTER_ACCEPT) { this.currentNode = n; return n; }
                }
                return null;
            }
        };
        return walker;
    };

    doc.createRange = function () {
        const range = {
            startContainer: doc,
            startOffset: 0,
            endContainer: doc,
            endOffset: 0,
            get collapsed() {
                return this.startContainer === this.endContainer && this.startOffset === this.endOffset;
            },
            get commonAncestorContainer() {
                let n = this.startContainer;
                while (n) {
                    if (n.contains && n.contains(this.endContainer)) return n;
                    n = n.parentNode;
                }
                return doc;
            },
            setStart(node, offset) { this.startContainer = node; this.startOffset = offset; },
            setEnd(node, offset) { this.endContainer = node; this.endOffset = offset; },
            setStartBefore(n) {
                const p = n.parentNode;
                if (p) this.setStart(p, p.childNodes.indexOf(n));
            },
            setStartAfter(n) {
                const p = n.parentNode;
                if (p) this.setStart(p, p.childNodes.indexOf(n) + 1);
            },
            setEndBefore(n) {
                const p = n.parentNode;
                if (p) this.setEnd(p, p.childNodes.indexOf(n));
            },
            setEndAfter(n) {
                const p = n.parentNode;
                if (p) this.setEnd(p, p.childNodes.indexOf(n) + 1);
            },
            selectNode(n) { this.setStartBefore(n); this.setEndAfter(n); },
            selectNodeContents(n) { this.setStart(n, 0); this.setEnd(n, n.childNodes.length); },
            collapse(toStart) {
                if (toStart) { this.endContainer = this.startContainer; this.endOffset = this.startOffset; }
                else { this.startContainer = this.endContainer; this.startOffset = this.endOffset; }
            },
            cloneRange() {
                const r = doc.createRange();
                r.setStart(this.startContainer, this.startOffset);
                r.setEnd(this.endContainer, this.endOffset);
                return r;
            },
            deleteContents() {},
            extractContents() { return doc.createDocumentFragment(); },
            cloneContents() { return doc.createDocumentFragment(); },
            insertNode(n) {
                const ref = this.startContainer.childNodes[this.startOffset] ?? null;
                this.startContainer.insertBefore(n, ref);
            },
            createContextualFragment(html) {
                const tmp = doc.createElement("div");
                tmp.innerHTML = String(html);
                const frag = doc.createDocumentFragment();
                while (tmp.firstChild) frag.appendChild(tmp.firstChild);
                return frag;
            },
            getBoundingClientRect() {
                return {x: 0, y: 0, width: 0, height: 0, top: 0, left: 0, right: 0, bottom: 0};
            },
            getClientRects() { return []; },
            toString() { return ""; }
        };
        if (window.Range) Object.setPrototypeOf(range, window.Range.prototype);
        return range;
    };

    const selection = {
        anchorNode: null,
        anchorOffset: 0,
        focusNode: null,
        focusOffset: 0,
        isCollapsed: true,
        type: "None",
        _ranges: [],
        get rangeCount() { return this._ranges.length; },
        addRange(r) { this._ranges.push(r); this.type = "Range"; this.isCollapsed = r.collapsed; },
        removeRange(r) {
            const idx = this._ranges.indexOf(r);
            if (idx >= 0) this._ranges.splice(idx, 1);
            if (this._ranges.length === 0) { this.type = "None"; this.isCollapsed = true; }
        },
        removeAllRanges() { this._ranges.length = 0; this.type = "None"; this.isCollapsed = true; },
        getRangeAt(i) { return this._ranges[i]; },
        collapse(n, offset = 0) {
            this.anchorNode = n; this.anchorOffset = offset;
            this.focusNode = n; this.focusOffset = offset;
            this.isCollapsed = true;
        },
        selectAllChildren(n) {
            const r = doc.createRange();
            r.selectNodeContents(n);
            this.removeAllRanges();
            this.addRange(r);
        },
        toString() { return ""; }
    };
    doc.getSelection = () => selection;
    window.getSelection = () => selection;

    function cssProperties(declaration) {
        const cssName = key => key.replace(/[A-Z]/g, c => "-" + c.toLowerCase());
        return new Proxy(declaration, {
            get(obj, key) {
                if (typeof key !== "string" || key in obj) return obj[key];
                return obj.getPropertyValue(cssName(key));
            },
            set(obj, key, value) {
                if (key in obj) obj[key] = value;
                else obj.setProperty(cssName(key), String(value));
                return true;
            }
        });
    }
    window.getComputedStyle = element => cssProperties({
        getPropertyValue(name) { return host.layout.call(element).style[name] ?? ""; },
        setProperty() { throw TypeError("computed style is read-only"); }
    });

    // --- Observers ---
    window.MutationObserver = class MutationObserver {
        constructor(callback) {
            if (typeof callback !== "function") throw TypeError("callback must be a function");
            const observer = host.newObserver(records => callback.call(this, records, this));
            this.observe = observer.observe;
            this.disconnect = observer.disconnect;
            this.takeRecords = observer.takeRecords;
        }
    };
    // Resize and intersection observers report once when a target is observed,
    // then whenever a new layout changes the answer.
    const layoutObservers = new Set();
    let observationQueued = false;
    function deliverObservations() {
        observationQueued = false;
        for (const observer of [...layoutObservers]) {
            try { observer._check(); }
            catch (err) { host.report(err); }
        }
    }
    function queueObservations() {
        if (observationQueued || !layoutObservers.size) return;
        observationQueued = true;
        schedule(deliverObservations);
    }
    host.onRendered(queueObservations);
    const rectOf = target => {
        try { return target.getBoundingClientRect(); }
        catch { return {x: 0, y: 0, width: 0, height: 0, top: 0, left: 0, right: 0, bottom: 0}; }
    };

    class LayoutObserver {
        constructor(callback) {
            if (typeof callback !== "function") throw TypeError("callback must be a function");
            this._callback = callback;
            this._targets = new Map(); // target -> last reported state
        }
        observe(target) {
            this._targets.set(target, undefined);
            layoutObservers.add(this);
            queueObservations();
        }
        unobserve(target) {
            this._targets.delete(target);
            if (!this._targets.size) layoutObservers.delete(this);
        }
        disconnect() {
            this._targets.clear();
            layoutObservers.delete(this);
        }
        _check() {
            const entries = [];
            for (const [target, last] of this._targets) {
                const rect = rectOf(target);
                const [state, entry] = this._measure(target, rect);
                if (state === last) continue;
                this._targets.set(target, state);
                entries.push(entry);
            }
            if (entries.length) this._callback.call(this, entries, this);
        }
    }

    window.ResizeObserver = class ResizeObserver extends LayoutObserver {
        _measure(target, rect) {
            const {width, height} = rect;
            const box = [{inlineSize: width, blockSize: height}];
            const contentRect = {x: 0, y: 0, top: 0, left: 0, width, height, right: width, bottom: height};
            return [width + "x" + height, {target, contentRect, borderBoxSize: box, contentBoxSize: box, devicePixelContentBoxSize: box}];
        }
    };
    window.IntersectionObserver = class IntersectionObserver extends LayoutObserver {
        constructor(callback, options = {}) {
            super(callback);
            this.root = options?.root ?? null;
            this.rootMargin = options?.rootMargin ?? "0px 0px 0px 0px";
            const th = options?.threshold ?? 0;
            this.thresholds = (Array.isArray(th) ? th.slice() : [th]).sort((a, b) => a - b);
        }
        takeRecords() { return []; }
        _measure(target, rect) {
            const m = String(this.rootMargin).trim().split(/\s+/).map(v => parseFloat(v) || 0);
            const top = m[0] ?? 0, right = m[1] ?? top, bottom = m[2] ?? top, left = m[3] ?? right;
            const view = this.root ? rectOf(this.root) : {top: 0, left: 0, right: window.innerWidth, bottom: window.innerHeight};
            const root = {top: view.top - top, left: view.left - left, right: view.right + right, bottom: view.bottom + bottom};
            const w = Math.min(rect.right, root.right) - Math.max(rect.left, root.left);
            const h = Math.min(rect.bottom, root.bottom) - Math.max(rect.top, root.top);
            const isIntersecting = target.isConnected && w >= 0 && h >= 0;
            const area = rect.width * rect.height;
            const ratio = !isIntersecting ? 0 : area ? (w * h) / area : 1;
            const step = isIntersecting ? this.thresholds.filter(t => ratio >= t).length : -1;
            const visible = {top: Math.max(rect.top, root.top), left: Math.max(rect.left, root.left), width: Math.max(0, w), height: Math.max(0, h)};
            return [step, {target, isIntersecting, intersectionRatio: ratio, boundingClientRect: rect, intersectionRect: visible, rootBounds: root, time: performance.now()}];
        }
    };

    window.postMessage = function postMessage(data) {
        schedule(() => {
            const ev = new CustomEvent("message");
            ev.data = data;
            ev.origin = window.location?.origin ?? "";
            ev.source = window;
            ev.ports = [];
            if (typeof window.onmessage === "function") {
                try { window.onmessage.call(window, ev); }
                catch (err) { host.report(err); }
            }
            window.dispatchEvent(ev);
        });
    };

    doc.implementation = {
        hasFeature() { return true; },
        createDocumentType(name, publicId, systemId) {
            return {nodeType: 10, name: String(name ?? ""), publicId: String(publicId ?? ""), systemId: String(systemId ?? "")};
        },
        createHTMLDocument(title) {
            const html = doc.createElement("html");
            const head = doc.createElement("head");
            const body = doc.createElement("body");
            if (title !== undefined) {
                const titleEl = doc.createElement("title");
                titleEl.textContent = String(title);
                head.appendChild(titleEl);
            }
            html.appendChild(head);
            html.appendChild(body);
            const sub = Object.create(node);
            Object.defineProperties(sub, {
                nodeType: {value: 9, configurable: true},
                nodeName: {value: "#document", configurable: true},
                documentElement: {value: html, configurable: true},
                head: {value: head, configurable: true},
                body: {value: body, configurable: true},
                title: {
                    configurable: true,
                    get() { return title !== undefined ? String(title) : ""; },
                    set(v) { title = String(v); }
                },
                implementation: {value: doc.implementation, configurable: true},
                createElement: {value: (...args) => doc.createElement(...args), configurable: true},
                createElementNS: {value: (...args) => doc.createElementNS(...args), configurable: true},
                createTextNode: {value: (...args) => doc.createTextNode(...args), configurable: true},
                createComment: {value: (...args) => doc.createComment(...args), configurable: true},
                createDocumentFragment: {value: () => doc.createDocumentFragment(), configurable: true},
                importNode: {value: (n, deep) => n && typeof n.cloneNode === "function" ? n.cloneNode(Boolean(deep)) : n, configurable: true},
                adoptNode: {value: n => n, configurable: true}
            });
            return sub;
        },
        createDocument(ns, qualifiedName) {
            return doc.implementation.createHTMLDocument();
        }
    };

    node.getContext = function getContext(contextType) {
        if (String(this.tagName || "").toUpperCase() !== "CANVAS") return null;
        if (String(contextType).toLowerCase() !== "2d") return null;
        const canvas = this;
        return {
            canvas,
            fillStyle: "#000000",
            strokeStyle: "#000000",
            font: "10px sans-serif",
            globalAlpha: 1,
            clearRect() {},
            fillRect() {},
            strokeRect() {},
            beginPath() {},
            closePath() {},
            moveTo() {},
            lineTo() {},
            fill() {},
            stroke() {},
            save() {},
            restore() {},
            scale() {},
            translate() {},
            rotate() {},
            transform() {},
            setTransform() {},
            drawImage() {},
            fillText() {},
            strokeText() {},
            measureText(text) { return {width: String(text ?? "").length * 6}; },
            getImageData(x, y, w, h) {
                const width = Math.max(1, Number(w) || 1);
                const height = Math.max(1, Number(h) || 1);
                return {width, height, data: new Uint8ClampedArray(width * height * 4)};
            },
            putImageData() {},
            createImageData(w, h) {
                const width = Math.max(1, Number(w) || 1);
                const height = Math.max(1, Number(h) || 1);
                return {width, height, data: new Uint8ClampedArray(width * height * 4)};
            }
        };
    };

    class Blob {
        constructor(parts = [], options = {}) {
            this._text = Array.isArray(parts) ? parts.map(p => (p instanceof Blob ? p._text : String(p ?? ""))).join("") : "";
            this.type = options && options.type ? String(options.type).toLowerCase() : "";
            this.size = this._text.length;
        }
        text() { return Promise.resolve(this._text); }
        slice(start = 0, end = this.size, contentType = "") {
            return new Blob([this._text.slice(start, end)], {type: contentType});
        }
    }
    class File extends Blob {
        constructor(parts = [], name = "", options = {}) {
            super(parts, options);
            this.name = String(name);
            this.lastModified = options && options.lastModified !== undefined ? Number(options.lastModified) : Date.now();
        }
    }
    globalThis.Blob = Blob;
    globalThis.File = File;

    // --- HTMLMediaElement & MediaSource Extensions (MSE) ---
    const objectURLs = new Map();
    const mediaStates = new WeakMap();

    function makeTimeRanges(ranges) {
        const list = Array.isArray(ranges) ? ranges.map(r => [r[0], r[1]]) : [];
        return {
            get length() { return list.length; },
            start(index) {
                const i = Number(index);
                if (i < 0 || i >= list.length || !Number.isInteger(i)) {
                    throw new DOMException("Index out of range", "IndexSizeError");
                }
                return list[i][0];
            },
            end(index) {
                const i = Number(index);
                if (i < 0 || i >= list.length || !Number.isInteger(i)) {
                    throw new DOMException("Index out of range", "IndexSizeError");
                }
                return list[i][1];
            }
        };
    }

    function parseMime(mime) {
        if (typeof mime !== "string") return null;
        const trimmed = mime.trim().toLowerCase();
        if (!trimmed) return null;
        const parts = trimmed.split(";");
        const type = parts[0].trim();
        let codecs = null;
        for (let i = 1; i < parts.length; i++) {
            const p = parts[i].trim();
            if (p.startsWith("codecs=")) {
                let raw = p.slice(7).trim();
                if ((raw.startsWith('"') && raw.endsWith('"')) || (raw.startsWith("'") && raw.endsWith("'"))) {
                    raw = raw.slice(1, -1);
                }
                codecs = raw.split(",").map(c => c.trim()).filter(Boolean);
            }
        }
        return {type, codecs};
    }

    const supportedCodecs = ["avc1", "avc3", "vp8", "vp9", "vp09", "av01", "mp4a", "opus", "vorbis", "theora", "flac", "mp3"];
    function isCodecSupported(codec) {
        const c = String(codec || "").trim().toLowerCase();
        if (!c) return false;
        return supportedCodecs.some(prefix => c === prefix || c.startsWith(prefix + "."));
    }

    function dispatchWithHandler(target, event) {
        const handler = target["on" + event.type];
        if (typeof handler === "function") {
            try { handler.call(target, event); }
            catch (err) { host.report(err); }
        }
        return EventTarget.prototype.dispatchEvent.call(target, event);
    }

    class SourceBufferList extends EventTarget {
        constructor() {
            super();
            this._items = [];
            this.onaddsourcebuffer = null;
            this.onremovesourcebuffer = null;
        }
        get length() { return this._items.length; }
        dispatchEvent(event) { return dispatchWithHandler(this, event); }
        _add(sb) {
            this[this._items.length] = sb;
            this._items.push(sb);
            this.dispatchEvent(new Event("addsourcebuffer"));
        }
        _remove(sb) {
            const idx = this._items.indexOf(sb);
            if (idx < 0) return false;
            this._items.splice(idx, 1);
            for (let i = idx; i < this._items.length; i++) this[i] = this._items[i];
            delete this[this._items.length];
            this.dispatchEvent(new Event("removesourcebuffer"));
            return true;
        }
        [Symbol.iterator]() { return this._items[Symbol.iterator](); }
    }

    class SourceBuffer extends EventTarget {
        constructor(mediaSource, mimeType) {
            super();
            this._mediaSource = mediaSource || null;
            this._mimeType = String(mimeType || "");
            this._updating = false;
            this._mode = "segments";
            this._buffered = [];
            this._appendedBytes = 0;
            this.timestampOffset = 0;
            this.appendWindowStart = 0;
            this.appendWindowEnd = Infinity;
            this.onupdatestart = null;
            this.onupdate = null;
            this.onupdateend = null;
            this.onerror = null;
            this.onabort = null;
        }
        get updating() { return this._updating; }
        get mode() { return this._mode; }
        set mode(value) {
            const s = String(value);
            if (s === "segments" || s === "sequence") this._mode = s;
        }
        get buffered() { return makeTimeRanges(this._buffered); }
        dispatchEvent(event) { return dispatchWithHandler(this, event); }
        appendBuffer(data) {
            if (this._updating) {
                throw new DOMException("SourceBuffer is currently updating.", "InvalidStateError");
            }
            let byteLength = 0;
            if (data instanceof ArrayBuffer || ArrayBuffer.isView(data)) {
                byteLength = data.byteLength;
            } else if (data && typeof data.length === "number") {
                byteLength = data.length;
            }
            let pending;
            if (byteLength > 0 && this._mediaSource && this._mediaSource._mediaElement && typeof host.mseAppend === "function") {
                const key = mseElementKey(this._mediaSource._mediaElement);
                const bytes = ArrayBuffer.isView(data) ? new Uint8Array(data.buffer, data.byteOffset, data.byteLength) : new Uint8Array(data);
                if (key && host.mseAppend(key, bytes, this._mimeType, bytes.length) === false) {
                    const copy = bytes.slice();
                    pending = () => host.mseAppend(key, copy, this._mimeType, copy.length);
                }
            }
            this._appendedBytes += byteLength;
            if (this._mediaSource && this._mediaSource._readyState === "ended") {
                this._mediaSource._readyState = "open";
                this._mediaSource.dispatchEvent(new Event("sourceopen"));
            }
            this._updating = true;
            schedule(() => {
                if (!this._updating) return;
                this.dispatchEvent(new Event("updatestart"));
                const finish = () => {
                    if (!this._updating || this._pending !== finish) return;
                    if (pending && !pending()) {
                        setTimeout(finish, 100);
                        return;
                    }
                    this._pending = null;
                    if (byteLength > 0) {
                        const added = Math.max(0.1, byteLength / 16000);
                        if (this._buffered.length === 0) {
                            this._buffered.push([this.timestampOffset, this.timestampOffset + added]);
                        } else {
                            const last = this._buffered[this._buffered.length - 1];
                            last[1] += added;
                        }
                    }
                    if (this._mediaSource && this._mediaSource._mediaElement) {
                        const st = getMediaState(this._mediaSource._mediaElement);
                        if (st.readyState < 4) st.readyState = 4;
                    }
                    schedule(() => {
                        if (!this._updating) return;
                        this._updating = false;
                        this.dispatchEvent(new Event("update"));
                        this.dispatchEvent(new Event("updateend"));
                    });
                };
                this._pending = finish;
                finish();
            });
        }
        remove(start, end) {
            if (this._updating) {
                throw new DOMException("SourceBuffer is currently updating.", "InvalidStateError");
            }
            const s = Number(start);
            const e = Number(end);
            this._updating = true;
            schedule(() => {
                if (!this._updating) return;
                this.dispatchEvent(new Event("updatestart"));
                const next = [];
                for (const [rs, re] of this._buffered) {
                    if (re <= s || rs >= e) {
                        next.push([rs, re]);
                    } else {
                        if (rs < s) next.push([rs, s]);
                        if (re > e) next.push([e, re]);
                    }
                }
                this._buffered = next;
                schedule(() => {
                    if (!this._updating) return;
                    this._updating = false;
                    this.dispatchEvent(new Event("update"));
                    this.dispatchEvent(new Event("updateend"));
                });
            });
        }
        abort() {
            if (this._updating) {
                this._updating = false;
                this._pending = null;
                this.dispatchEvent(new Event("abort"));
                this.dispatchEvent(new Event("updateend"));
            }
        }
    }

    let mseKeySeq = 0;
    function mseElementKey(el) {
        if (!el) return "";
        const st = getMediaState(el);
        if (!st.mseKey) {
            const id = typeof el.getAttribute === "function" ? el.getAttribute("id") : "";
            st.mseKey = id ? String(id) : ("ob-mse-" + (++mseKeySeq));
        }
        return st.mseKey;
    }

    const mseMimeTypes = new Set(["video/mp4", "audio/mp4", "video/webm", "audio/webm"]);
    class MediaSource extends EventTarget {
        constructor() {
            super();
            this._readyState = "closed";
            this._duration = NaN;
            this._sourceBuffers = new SourceBufferList();
            this._activeSourceBuffers = new SourceBufferList();
            this._mediaElement = null;
            this.onsourceopen = null;
            this.onsourceended = null;
            this.onsourceclose = null;
        }
        get readyState() { return this._readyState; }
        get duration() { return this._duration; }
        set duration(value) {
            const n = Number(value);
            this._duration = n;
            if (this._mediaElement) {
                getMediaState(this._mediaElement).duration = n;
            }
        }
        get sourceBuffers() { return this._sourceBuffers; }
        get activeSourceBuffers() { return this._activeSourceBuffers; }
        dispatchEvent(event) { return dispatchWithHandler(this, event); }
        addSourceBuffer(mime) {
            if (!MediaSource.isTypeSupported(mime)) {
                throw new DOMException("The type provided ('" + String(mime ?? "") + "') is unsupported.", "NotSupportedError");
            }
            if (this._readyState !== "open") {
                throw new DOMException("MediaSource is not open.", "InvalidStateError");
            }
            const sb = new SourceBuffer(this, String(mime));
            this._sourceBuffers._add(sb);
            this._activeSourceBuffers._add(sb);
            if (this._mediaElement && typeof host.mseOpen === "function") {
                const key = mseElementKey(this._mediaElement);
                if (key) host.mseOpen(key, String(mime));
            }
            return sb;
        }
        removeSourceBuffer(sb) {
            if (!this._sourceBuffers._remove(sb)) {
                throw new DOMException("SourceBuffer was not found in this MediaSource.", "NotFoundError");
            }
            this._activeSourceBuffers._remove(sb);
            sb._mediaSource = null;
        }
        endOfStream() {
            if (this._readyState !== "open") return;
            this._readyState = "ended";
            if (this._mediaElement) {
                const st = getMediaState(this._mediaElement);
                if (Number.isNaN(st.duration)) {
                    let maxEnd = 0;
                    for (const sb of this._sourceBuffers) {
                        if (sb._buffered.length > 0) {
                            maxEnd = Math.max(maxEnd, sb._buffered[sb._buffered.length - 1][1]);
                        }
                    }
                    if (maxEnd > 0) {
                        this._duration = maxEnd;
                        st.duration = maxEnd;
                    }
                }
            }
            if (this._mediaElement && typeof host.mseEnd === "function") {
                const key = mseElementKey(this._mediaElement);
                if (key) host.mseEnd(key);
            }
            this.dispatchEvent(new Event("sourceended"));
        }
        static isTypeSupported(mime) {
            const parsed = parseMime(mime);
            if (!parsed || !mseMimeTypes.has(parsed.type)) return false;
            if (parsed.codecs !== null) {
                if (parsed.codecs.length === 0) return false;
                return parsed.codecs.every(isCodecSupported);
            }
            return true;
        }
    }
    window.SourceBufferList = SourceBufferList;
    window.SourceBuffer = SourceBuffer;
    window.MediaSource = MediaSource;

    window.URL.createObjectURL = function createObjectURL(obj) {
        if (!(obj instanceof Blob) && !(obj instanceof MediaSource)) {
            throw TypeError("URL.createObjectURL requires a Blob, File, or MediaSource");
        }
        const url = "blob:null/" + host.randomUUID();
        objectURLs.set(url, obj);
        return url;
    };
    window.URL.revokeObjectURL = function revokeObjectURL(url) {
        objectURLs.delete(String(url));
    };

    function getMediaState(el) {
        let st = mediaStates.get(el);
        if (!st) {
            st = {
                currentSrc: typeof el.getAttribute === "function" ? (el.getAttribute("src") ?? "") : "",
                muted: typeof el.hasAttribute === "function" ? el.hasAttribute("muted") : false,
                volume: 1,
                paused: true,
                ended: false,
                currentTime: 0,
                duration: NaN,
                readyState: 0,
                networkState: 0,
                videoWidth: 0,
                videoHeight: 0,
                buffered: [],
                played: [],
                seekable: [],
                mediaSource: null
            };
            mediaStates.set(el, st);
        }
        return st;
    }

    function attachMediaSourceIfBlob(el, src) {
        const st = getMediaState(el);
        if (st.mediaSource) {
            const prev = st.mediaSource;
            st.mediaSource = null;
            if (prev._mediaElement === el) {
                prev._mediaElement = null;
                if (prev._readyState !== "closed") {
                    prev._readyState = "closed";
                    prev.dispatchEvent(new Event("sourceclose"));
                }
            }
        }
        if (typeof src === "string" && src.startsWith("blob:")) {
            const target = objectURLs.get(src);
            if (target instanceof MediaSource) {
                st.mediaSource = target;
                target._mediaElement = el;
                schedule(() => {
                    if (st.mediaSource !== target) return;
                    if (target._readyState === "closed") {
                        target._readyState = "open";
                        target.dispatchEvent(new Event("sourceopen"));
                    }
                });
            }
        }
    }

    Object.defineProperties(node, {
        src: {
            configurable: true,
            get() { return typeof this.getAttribute === "function" ? (this.getAttribute("src") ?? "") : ""; },
            set(value) {
                const s = String(value ?? "");
                if (typeof this.setAttribute === "function") this.setAttribute("src", s);
                if (isMediaTag(this)) {
                    const st = getMediaState(this);
                    st.currentSrc = s;
                    attachMediaSourceIfBlob(this, s);
                    if (s && !s.startsWith("blob:") && typeof host.mediaSetSrc === "function") {
                        let resolved = s;
                        try {
                            resolved = new URL(s, (globalThis.location && globalThis.location.href) || "https://a.test/").href;
                        } catch (_) {}
                        host.mediaSetSrc(mseElementKey(this), resolved);
                    }
                }
            }
        },
        currentSrc: {
            configurable: true,
            get() {
                if (!isMediaTag(this)) return "";
                const st = getMediaState(this);
                return st.currentSrc || (this.getAttribute("src") ?? "");
            }
        },
        poster: {
            configurable: true,
            get() { return isMediaTag(this) ? (this.getAttribute("poster") ?? "") : ""; },
            set(value) { if (isMediaTag(this)) this.setAttribute("poster", String(value ?? "")); }
        },
        controls: {
            configurable: true,
            get() { return isMediaTag(this) && this.hasAttribute("controls"); },
            set(value) {
                if (!isMediaTag(this)) return;
                if (value) this.setAttribute("controls", "");
                else this.removeAttribute("controls");
            }
        },
        autoplay: {
            configurable: true,
            get() { return isMediaTag(this) && this.hasAttribute("autoplay"); },
            set(value) {
                if (!isMediaTag(this)) return;
                if (value) this.setAttribute("autoplay", "");
                else this.removeAttribute("autoplay");
            }
        },
        loop: {
            configurable: true,
            get() { return isMediaTag(this) && this.hasAttribute("loop"); },
            set(value) {
                if (!isMediaTag(this)) return;
                if (value) this.setAttribute("loop", "");
                else this.removeAttribute("loop");
            }
        },
        muted: {
            configurable: true,
            get() { return isMediaTag(this) ? getMediaState(this).muted : false; },
            set(value) {
                if (!isMediaTag(this)) return;
                const m = Boolean(value);
                getMediaState(this).muted = m;
                if (typeof host.mediaSetMuted === "function") {
                    host.mediaSetMuted(mseElementKey(this), m);
                }
            }
        },
        volume: {
            configurable: true,
            get() { return isMediaTag(this) ? getMediaState(this).volume : 1; },
            set(value) {
                if (!isMediaTag(this)) return;
                const n = Number(value);
                if (!Number.isNaN(n)) getMediaState(this).volume = Math.max(0, Math.min(1, n));
            }
        },
        paused: {
            configurable: true,
            get() { return isMediaTag(this) ? getMediaState(this).paused : true; }
        },
        ended: {
            configurable: true,
            get() { return isMediaTag(this) ? getMediaState(this).ended : false; }
        },
        currentTime: {
            configurable: true,
            get() {
                if (!isMediaTag(this)) return 0;
                const st = getMediaState(this);
                if (st.mediaSource && typeof host.mediaTime === "function") {
                    const time = host.mediaTime(mseElementKey(this));
                    if (typeof time === "number" && time >= 0) return time;
                }
                return st.currentTime;
            },
            set(value) {
                if (!isMediaTag(this)) return;
                const n = Number(value);
                if (!Number.isNaN(n)) {
                    const t = Math.max(0, n);
                    getMediaState(this).currentTime = t;
                    if (typeof host.mediaSeek === "function") {
                        host.mediaSeek(mseElementKey(this), t);
                    }
                }
            }
        },
        duration: {
            configurable: true,
            get() {
                if (!isMediaTag(this)) return NaN;
                const st = getMediaState(this);
                if (st.mediaSource && !Number.isNaN(st.mediaSource.duration)) return st.mediaSource.duration;
                return st.duration;
            }
        },
        readyState: {
            configurable: true,
            get() { return isMediaTag(this) ? getMediaState(this).readyState : 0; }
        },
        networkState: {
            configurable: true,
            get() { return isMediaTag(this) ? getMediaState(this).networkState : 0; }
        },
        videoWidth: {
            configurable: true,
            get() { return isMediaTag(this) ? getMediaState(this).videoWidth : 0; }
        },
        videoHeight: {
            configurable: true,
            get() { return isMediaTag(this) ? getMediaState(this).videoHeight : 0; }
        },
        buffered: {
            configurable: true,
            get() {
                if (!isMediaTag(this)) return makeTimeRanges([]);
                const st = getMediaState(this);
                if (st.mediaSource && st.mediaSource.sourceBuffers.length > 0) {
                    const ranges = [];
                    for (const sb of st.mediaSource.sourceBuffers) {
                        for (const r of sb._buffered) ranges.push(r);
                    }
                    if (ranges.length > 0) return makeTimeRanges(ranges);
                }
                return makeTimeRanges(st.buffered);
            }
        },
        played: {
            configurable: true,
            get() { return isMediaTag(this) ? makeTimeRanges(getMediaState(this).played) : makeTimeRanges([]); }
        },
        seekable: {
            configurable: true,
            get() { return isMediaTag(this) ? makeTimeRanges(getMediaState(this).seekable) : makeTimeRanges([]); }
        }
    });

    const canPlayTypes = new Set([
        "video/mp4", "video/webm", "video/ogg",
        "audio/mpeg", "audio/mp4", "audio/ogg", "audio/webm"
    ]);
    node.play = function play() {
        if (!isMediaTag(this)) return Promise.resolve();
        const st = getMediaState(this);
        st.paused = false;
        st.ended = false;
        if (typeof host.mediaPlay === "function") {
            host.mediaPlay(mseElementKey(this));
        }
        this.dispatchEvent(new Event("play"));
        this.dispatchEvent(new Event("playing"));
        return Promise.resolve();
    };
    node.pause = function pause() {
        if (!isMediaTag(this)) return;
        const st = getMediaState(this);
        st.paused = true;
        if (typeof host.mediaPause === "function") {
            host.mediaPause(mseElementKey(this));
        }
        this.dispatchEvent(new Event("pause"));
    };
    node.load = function load() {
        if (!isMediaTag(this)) return;
        const st = getMediaState(this);
        st.readyState = 0;
        st.currentTime = 0;
        st.ended = false;
        const src = this.getAttribute("src") ?? "";
        st.currentSrc = src;
        attachMediaSourceIfBlob(this, src);
    };
    node.canPlayType = function canPlayType(mime) {
        if (!isMediaTag(this)) return "";
        const parsed = parseMime(mime);
        if (!parsed || !canPlayTypes.has(parsed.type)) return "";
        if (parsed.codecs !== null) {
            if (parsed.codecs.length === 0) return "";
            return parsed.codecs.every(isCodecSupported) ? "probably" : "";
        }
        if (parsed.type === "audio/mpeg") return "probably";
        return "maybe";
    };

    // window.location and document.location backed by host.location().
    function currentLocationURL() {
        const raw = typeof host.location === "function" ? host.location() : "";
        try {
            return new URL(raw || "https://a.test/");
        } catch {
            return new URL("https://a.test/");
        }
    }
    const locationObj = {
        get href() { return currentLocationURL().href; },
        set href(_) {},
        get origin() { return currentLocationURL().origin; },
        get protocol() { return currentLocationURL().protocol; },
        get host() { return currentLocationURL().host; },
        get hostname() { return currentLocationURL().hostname; },
        get port() { return currentLocationURL().port; },
        get pathname() { return currentLocationURL().pathname; },
        get search() { return currentLocationURL().search; },
        get hash() { return currentLocationURL().hash; },
        assign() {},
        replace() {},
        reload() {},
        toString() { return this.href; }
    };
    Object.defineProperty(globalThis, "location", {
        configurable: true,
        get() { return locationObj; },
        set(v) { locationObj.href = String(v); }
    });
    Object.defineProperty(doc, "location", {
        configurable: true,
        // A page runtime replaces window.location with the one that knows its
        // address, so the document reads that rather than the fallback above.
        get() { return globalThis.location; },
        set(v) { globalThis.location = v; }
    });
    for (const name of ["URL", "documentURI"]) {
        Object.defineProperty(doc, name, { configurable: true, get() { return String(globalThis.location.href ?? globalThis.location); } });
    }

    // In-memory document.cookie store (defaults to "" rather than undefined).
    const cookieJar = new Map();
    Object.defineProperty(doc, "cookie", {
        configurable: true,
        get() {
            const out = [];
            for (const [k, v] of cookieJar.entries()) out.push(k + "=" + v);
            return out.join("; ");
        },
        set(val) {
            const raw = String(val ?? "");
            const first = raw.split(";")[0];
            const eq = first.indexOf("=");
            if (eq < 0) return;
            const k = first.slice(0, eq).trim();
            const v = first.slice(eq + 1).trim();
            if (!k) return;
            if (/max-age\s*=\s*0/i.test(raw) || /expires\s*=\s*thu,\s*01\s+jan\s+1970/i.test(raw)) {
                cookieJar.delete(k);
            } else {
                cookieJar.set(k, v);
            }
        }
    });

    // URL decomposition properties on <a> / <area> elements (HTMLHyperlinkElementUtils).
    function anchorURL(el) {
        const tag = String(el && el.tagName || "").toUpperCase();
        if (tag !== "A" && tag !== "AREA") return null;
        const raw = typeof el.getAttribute === "function" ? el.getAttribute("href") : null;
        if (raw == null) return null;
        try {
            return new URL(String(raw), (globalThis.location && globalThis.location.href) || "https://a.test/");
        } catch {
            return null;
        }
    }
    reflect("href", ["A", "AREA", "LINK", "BASE"], function () {
        const u = anchorURL(this);
        return u ? u.href : (this.getAttribute("href") || "");
    }, function (v) { this.setAttribute("href", String(v)); });
    for (const prop of ["protocol", "host", "hostname", "port", "pathname", "search", "hash", "origin"]) {
        reflect(prop, ["A", "AREA"], function () { return anchorURL(this)?.[prop] ?? ""; });
    }

    return () => schedule(host.flush);
})
