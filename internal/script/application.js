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
    window.fetch = (url, options = {}) => new Promise((resolve, reject) => {
        const {signal} = options;
        if (signal?.aborted) return reject(abortError());
        const id = host.request(String(options.method || "GET").toUpperCase(),String(url),
            String(options.body ?? ""), (error, data) => {
                signal?.removeEventListener("abort", abort);
                if (error) reject(TypeError(error));
                else resolve(new window.Response(data.body, {status: data.status, headers: data.headers, url: data.url}));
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
