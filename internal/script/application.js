((node, host) => {
    const state = () => JSON.parse(host.state() || "null");
    const update = (data, url, replace) =>
        host.change(url == null ? host.location() : String(url), JSON.stringify(data ?? null), replace);
    Object.defineProperties(window, {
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
    window.FormData = class FormData extends window.URLSearchParams {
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
    function encodeBinaryBody(body) {
        let bytes = null;
        if (body instanceof ArrayBuffer) bytes = new Uint8Array(body);
        else if (ArrayBuffer.isView(body)) bytes = new Uint8Array(body.buffer, body.byteOffset, body.byteLength);
        if (!bytes) return {body: String(body ?? ""), isBase64: false};
        const chars = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/";
        let out = "";
        for (let i = 0; i < bytes.length; i += 3) {
            const b0 = bytes[i];
            const h1 = i + 1 < bytes.length;
            const h2 = i + 2 < bytes.length;
            const b1 = h1 ? bytes[i + 1] : 0;
            const b2 = h2 ? bytes[i + 2] : 0;
            out += chars[b0 >> 2] + chars[((b0 & 3) << 4) | (b1 >> 4)] + (h1 ? chars[((b1 & 15) << 2) | (b2 >> 6)] : "=") + (h2 ? chars[b2 & 63] : "=");
        }
        return {body: out, isBase64: true};
    }
    window.fetch = (input, options = {}) => new Promise((resolve, reject) => {
        let reqURL = input;
        let method = options && options.method;
        let body = options && options.body;
        let signal = options && options.signal;
        if (input && typeof input === "object" && typeof input.url === "string") {
            reqURL = input.url;
            if (!method && input.method) method = input.method;
            if (body === undefined && input.body !== undefined) body = input.body;
            if (!signal && input.signal) signal = input.signal;
        }
        if (signal?.aborted) return reject(abortError());
        const encoded = encodeBinaryBody(body);
        const id = host.request(String(method || "GET").toUpperCase(), String(reqURL),
            encoded.body, (error, data) => {
                signal?.removeEventListener("abort", abort);
                if (error) reject(TypeError(error));
                else resolve(new window.Response(data.body, {
                    status: data.status,
                    headers: data.headers,
                    url: data.url,
                    _buffer: data.buffer
                }));
            }, encoded.isBase64);
        function abort() { host.abort(id); reject(abortError()); }
        signal?.addEventListener("abort", abort);
    });

    window.XMLHttpRequest = class XMLHttpRequest {
        readyState = 0;
        status = 0;
        statusText = "";
        timeout = 0;
        responseType = "";
        responseText = "";
        response = "";
        responseURL = "";
        _responseHeaders = null;
        _requestHeaders = {};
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
        setRequestHeader(name, value) { this._requestHeaders[String(name)] = String(value); }
        getResponseHeader(name) { return this._responseHeaders ? this._responseHeaders.get(String(name)) : null; }
        getAllResponseHeaders() {
            if (!this._responseHeaders) return "";
            const lines = [];
            this._responseHeaders.forEach((v, k) => lines.push(k + ": " + v));
            return lines.join("\r\n");
        }
        open(method, url, async = true) {
            if (!async) throw Error("synchronous XHR unsupported");
            this.abort();
            this.method = method;
            this.url = String(url);
            this.status = 0;
            this.statusText = "";
            this.responseText = "";
            this.response = "";
            this.responseURL = "";
            this._responseHeaders = null;
            this._requestHeaders = {};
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
                if (type !== "load") { this.status=0; this.responseText=""; this.response = this.responseType === "arraybuffer" ? null : ""; }
                this.step(4);
                this.emit(type);
                this.emit("loadend");
            };
            controller.signal.addEventListener("abort", () => finish("abort"));
            if (this.timeout > 0) timer = setTimeout(() => { finish("timeout"); controller.abort(); }, this.timeout);
            fetch(this.url, {method:this.method,body,signal:controller.signal}).then(async response => {
                if (this.controller !== controller) return;
                this.status = response.status;
                this.statusText = response.statusText || "";
                this.responseURL = response.url || this.url;
                this._responseHeaders = response.headers;
                this.step(2);
                if (this.controller !== controller) return;
                if (this.responseType === "arraybuffer") {
                    const buf = await response.arrayBuffer();
                    if (this.controller !== controller) return;
                    this.response = buf;
                } else if (this.responseType === "blob") {
                    const b = await response.blob();
                    if (this.controller !== controller) return;
                    this.response = b;
                } else if (this.responseType === "json") {
                    const text = await response.text();
                    if (this.controller !== controller) return;
                    try { this.response = JSON.parse(text); } catch { this.response = null; }
                } else {
                    const text = await response.text();
                    if (this.controller !== controller) return;
                    this.responseText = text;
                    this.response = text;
                }
                this.step(3);
                finish("load");
            }, () => finish("error"));
        }
    };
})
