((node, host) => {
    const encode = s => encodeURIComponent(s).replace(/%20/g, "+").replace(/[!'()~]/g, c =>
        "%" + c.charCodeAt(0).toString(16).toUpperCase());
    const decode = s => decodeURIComponent(s.replace(/\+/g, " "));
    class Params {
        constructor(init = "") {
            this.pairs = [];
            if (typeof init === "string") {
                for (const field of init.replace(/^\?/, "").split("&")) {
                    if (!field) continue;
                    const [key, ...rest] = field.split("=");
                    this.append(decode(key), decode(rest.join("=")));
                }
            } else {
                for (const [key, value] of init[Symbol.iterator] ? init : Object.entries(init))
                    this.append(key, value);
            }
        }
        append(k, v) { this.pairs.push([String(k), String(v)]); }
        get(k) { return this.pairs.find(([key]) => key === String(k))?.[1] ?? null; }
        getAll(k) { return this.pairs.filter(([key]) => key === String(k)).map(p => p[1]); }
        has(k) { return this.get(k) !== null; }
        delete(k) { this.pairs = this.pairs.filter(([key]) => key !== String(k)); }
        set(k,v) {
            const index = this.pairs.findIndex(([key]) => key === String(k));
            this.delete(k);
            this.pairs.splice(index < 0 ? this.pairs.length : index, 0, [String(k),String(v)]);
        }
        entries() { return this.pairs[Symbol.iterator](); }
        [Symbol.iterator]() { return this.entries(); }
        toString() { return this.pairs.map(([k,v]) => encode(k) + "=" + encode(v)).join("&"); }
    }
    window.URLSearchParams = Params;
    window.URL = class URL {
        constructor(input, base) {
            const {href, search, ...parts} = host.parse(String(input), base === undefined ? "" : String(base));
            Object.assign(this, parts);
            this.searchParams = new Params(search);
        }
        get search() { const query = this.searchParams.toString(); return query ? "?" + query : ""; }
        get href() { return this.origin + this.pathname + this.search + this.hash; }
        toString() { return this.href; }
    };
    const state = () => JSON.parse(host.state() || "null");
    const update = (data, url, replace) =>
        host.change(url == null ? host.location() : String(url), JSON.stringify(data ?? null), replace);
    Object.defineProperties(window, {
        navigator: {value: Object.freeze({userAgent:"OwnBrowser/0.1", language:"en-US"})},
        location: {get: () => Object.freeze({...host.parse(host.location()), toString:host.location})},
        history: {value: Object.freeze({
            get state() { return state(); },
            pushState(data, title, url) { update(data, url, false); },
            replaceState(data, title, url) { update(data, url, true); },
            back() { host.go(-1); },
            forward() { host.go(1); },
            go(delta) { host.go(Number(delta)); }
        })}
    });
    const makeStorage = area => Object.freeze({
        getItem(k) { const v = area.getItem(String(k)); return v === undefined || v === null ? null : String(v); },
        setItem(k, v) { area.setItem(String(k), String(v)); },
        removeItem(k) { area.removeItem(String(k)); },
        clear() { area.clear(); },
        key(i) { const v = area.key(Number(i)); return v === undefined || v === null ? null : String(v); },
        get length() { return area.length(); }
    });
    Object.defineProperties(window, {
        localStorage: {value: makeStorage(host.localStorage)},
        sessionStorage: {value: makeStorage(host.sessionStorage)}
    });
    Object.defineProperty(document, "cookie", {
        get() { return host.getCookie(); },
        set(value) { host.setCookie(String(value)); }
    });
    window.FormData = class FormData extends Params {
        constructor(form, submitter) { super(form === undefined ? [] : host.fields(form, submitter)); }
    };
    Object.defineProperties(node, {
        value: {get: host.value, set:host.write},
        selectedOptions: {get:host.selectedOptions}
    });
    for (const name of ["checked", "selected", "disabled"]) {
        Object.defineProperty(node, name, {
            get() {
                if (name === "selected" && this.parentNode?.tagName === "SELECT")
                    return this.parentNode.selectedOptions.includes(this);
                return this.hasAttribute(name);
            },
            set(value) { host.setFlag.call(this, name, !!value); }
        });
    }

    const abortError = () => Object.assign(new Error("Request aborted"), {name:"AbortError"});
    class Signal {
        aborted = false;
        listeners = new Set();
        addEventListener(name, fn) { if (name === "abort") this.listeners.add(fn); }
        removeEventListener(name, fn) { if (name === "abort") this.listeners.delete(fn); }
    }
    window.AbortController = class AbortController {
        signal = new Signal();
        abort() {
            const s = this.signal;
            if (s.aborted) return;
            s.aborted = true;
            for (const fn of s.listeners) fn();
            s.listeners.clear();
        }
    };
    class Response {
        constructor(data) {
            this.url = data.url;
            this.status = data.status;
            this.ok = this.status >= 200 && this.status < 300;
            this.headers = {get: name => data.headers[String(name).toLowerCase()] ?? null};
            let used = false;
            Object.defineProperty(this, "bodyUsed", {get: () => used});
            this.text = async () => {
                if (used) throw TypeError("body already consumed");
                used = true;
                return data.body;
            };
        }
        async json() { return JSON.parse(await this.text()); }
    }
    window.fetch = (url, options = {}) => new Promise((resolve, reject) => {
        const {signal} = options;
        if (signal?.aborted) return reject(abortError());
        const id = host.request(String(options.method || "GET").toUpperCase(),String(url),
            String(options.body ?? ""), (error, data) => {
                signal?.removeEventListener("abort", abort);
                if (error) reject(TypeError(error));
                else resolve(new Response(data));
            });
        function abort() { host.abort(id); reject(abortError()); }
        signal?.addEventListener("abort", abort);
    });

    window.XMLHttpRequest = class XMLHttpRequest {
        readyState = 0;
        status = 0;
        timeout = 0;
        responseText = "";
        listeners = new Map();
        addEventListener(name,fn) {
            if (!this.listeners.has(name)) this.listeners.set(name,new Set());
            this.listeners.get(name).add(fn);
        }
        removeEventListener(name,fn) { this.listeners.get(name)?.delete(fn); }
        emit(type) {
            const event = {type,target:this};
            this["on"+type]?.(event);
            for (const fn of this.listeners.get(type) ?? []) fn.call(this,event);
        }
        step(n) { this.readyState=n; this.emit("readystatechange"); }
        open(method, url, async = true) {
            if (!async) throw Error("synchronous XHR unsupported");
            this.abort();
            this.method = method;
            this.url = String(url);
            this.status = 0;
            this.responseText = "";
            this.step(1);
        }
        abort() { this.controller?.abort(); }
        send(body = null) {
            if (this.readyState !== 1 || this.controller) throw Error("invalid XHR state");
            const controller = this.controller = new AbortController();
            let timer;
            const finish = type => {
                if (this.controller !== controller) return;
                this.controller = null;
                clearTimeout(timer);
                if (type !== "load") { this.status=0; this.responseText=""; }
                this.step(4);
                this.emit(type);
                this.emit("loadend");
            };
            controller.signal.addEventListener("abort", () => finish("abort"));
            if (this.timeout > 0) timer = setTimeout(() => { finish("timeout"); controller.abort(); }, this.timeout);
            fetch(this.url, {method:this.method,body,signal:controller.signal}).then(async response => {
                if (this.controller !== controller) return;
                this.status = response.status;
                this.step(2);
                if (this.controller !== controller) return;
                const text = await response.text();
                if (this.controller !== controller) return;
                this.responseText = text;
                this.step(3);
                finish("load");
            }, () => finish("error"));
        }
    };
})
