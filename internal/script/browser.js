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
            platform: "Linux x86_64",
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

    class EventTarget {
        constructor() {
            this._listeners = new Map();
        }
        addEventListener(type, listener, options) {
            if (typeof listener !== "function") return;
            const t = String(type);
            const capture = typeof options === "boolean" ? options : Boolean(options?.capture);
            const once = typeof options === "object" && options !== null ? Boolean(options.once) : false;
            let list = this._listeners.get(t);
            if (!list) { list = []; this._listeners.set(t, list); }
            if (list.some(item => item.fn === listener && item.capture === capture)) return;
            list.push({fn: listener, capture, once});
        }
        removeEventListener(type, listener, options) {
            if (typeof listener !== "function") return;
            const t = String(type);
            const capture = typeof options === "boolean" ? options : Boolean(options?.capture);
            const list = this._listeners.get(t);
            if (!list) return;
            const idx = list.findIndex(item => item.fn === listener && item.capture === capture);
            if (idx >= 0) list.splice(idx, 1);
        }
        dispatchEvent(event) {
            if (!event || typeof event !== "object") throw TypeError("dispatchEvent requires an Event");
            event._target = this;
            event._currentTarget = this;
            event._eventPhase = Event.AT_TARGET;
            event._defaultPrevented = false;
            event._propagationStopped = false;
            event._immediatePropagationStopped = false;
            const list = this._listeners.get(String(event.type));
            if (list) {
                for (const item of [...list]) {
                    if (event._immediatePropagationStopped) break;
                    if (item.once) {
                        const idx = list.indexOf(item);
                        if (idx >= 0) list.splice(idx, 1);
                    }
                    try { item.fn.call(this, event); }
                    catch (err) { host.report(err); }
                }
            }
            event._currentTarget = null;
            event._eventPhase = Event.NONE;
            return !event.defaultPrevented;
        }
        static [Symbol.hasInstance](obj) {
            if (obj == null || typeof obj !== "object") return false;
            return obj === window || node.isPrototypeOf(obj) || Object.prototype.isPrototypeOf.call(EventTarget.prototype, obj);
        }
    }
    window.Event = Event;
    window.CustomEvent = CustomEvent;
    window.EventTarget = EventTarget;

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

    function makeNodeCtor(name, matchType) {
        const fn = {[name]() { throw TypeError("Illegal constructor"); }}[name];
        Object.defineProperty(fn, Symbol.hasInstance, {
            value(obj) { return obj != null && typeof obj === "object" && node.isPrototypeOf(obj) && matchType(obj.nodeType); }
        });
        return fn;
    }
    window.Node = Node;
    window.Element = makeNodeCtor("Element", t => t === 1);
    window.HTMLElement = makeNodeCtor("HTMLElement", t => t === 1);
    window.Document = makeNodeCtor("Document", t => t === 9);
    window.DocumentFragment = makeNodeCtor("DocumentFragment", t => t === 11);
    window.Text = makeNodeCtor("Text", t => t === 3);
    window.Comment = makeNodeCtor("Comment", t => t === 8);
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
    class Response {
        constructor(body = null, init = {}) {
            this._body = body == null ? "" : String(body);
            this.status = init.status ?? 200;
            this.statusText = init.statusText ?? "";
            this.ok = this.status >= 200 && this.status < 300;
            this.url = init.url ?? "";
            this.headers = init.headers instanceof Headers ? init.headers : new Headers(init.headers);
            this._used = false;
        }
        get bodyUsed() { return this._used; }
        async text() {
            if (this._used) throw TypeError("body already consumed");
            this._used = true;
            return this._body;
        }
        async json() { return JSON.parse(await this.text()); }
        async arrayBuffer() { return new TextEncoder().encode(await this.text()).buffer; }
        clone() {
            if (this._used) throw TypeError("body already consumed");
            return new Response(this._body, {status: this.status, statusText: this.statusText, headers: new Headers(this.headers), url: this.url});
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
    window.performance = {
        timeOrigin: host.timeOrigin,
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
    let activeEl = null;

    window.Image = function Image(width, height) {
        const img = doc.createElement("img");
        if (width !== undefined) img.setAttribute("width", String(width));
        if (height !== undefined) img.setAttribute("height", String(height));
        return img;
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
    window.ResizeObserver = class ResizeObserver {
        constructor(callback) {
            if (typeof callback !== "function") throw TypeError("callback must be a function");
            this._callback = callback;
            this._targets = new Set();
        }
        observe(target) { this._targets.add(target); }
        unobserve(target) { this._targets.delete(target); }
        disconnect() { this._targets.clear(); }
    };
    window.IntersectionObserver = class IntersectionObserver {
        constructor(callback, options = {}) {
            if (typeof callback !== "function") throw TypeError("callback must be a function");
            this._callback = callback;
            this.root = options?.root ?? null;
            this.rootMargin = options?.rootMargin ?? "0px 0px 0px 0px";
            const th = options?.threshold ?? 0;
            this.thresholds = Array.isArray(th) ? th.slice() : [th];
            this._targets = new Set();
        }
        observe(target) { this._targets.add(target); }
        unobserve(target) { this._targets.delete(target); }
        disconnect() { this._targets.clear(); }
        takeRecords() { return []; }
    };

    return () => schedule(host.flush);
})
