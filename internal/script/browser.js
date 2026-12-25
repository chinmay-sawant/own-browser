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
    window.addEventListener = (...args) => host.on.apply(window, args);
    window.removeEventListener = (...args) => host.off.apply(window, args);
    for (const key of ["scrollX", "scrollY", "innerWidth", "innerHeight"]) {
        Object.defineProperty(window, key, {get() { return host.viewport()[key]; }});
    }

    const doc = document;
    const classes = new WeakMap();
    const styles = new WeakMap();
    Object.defineProperties(node, {
        ownerDocument: {get() { return this === doc ? null : doc; }},
        className: {
            get() { return this.getAttribute("class") ?? ""; },
            set(value) { this.setAttribute("class", String(value)); }
        },
        value: {
            configurable:true,
            get() { return this.getAttribute("value") ?? ""; },
            set(value) { this.setAttribute("value", String(value)); }
        },
        classList: {get() {
            if (!classes.has(this)) classes.set(this, host.classList.call(this));
            return classes.get(this);
        }},
        style: {get() {
            if (!styles.has(this)) {
                const declaration = host.style.call(this);
                Object.defineProperty(declaration, "cssText", {
                    get: () => this.getAttribute("style") ?? "",
                    set: text => this.setAttribute("style", text)
                });
                styles.set(this, cssProperties(declaration));
            }
            return styles.get(this);
        }}
    });
    node.click = host.click;
    node.getBoundingClientRect = function () { return host.layout.call(this).rect; };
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

    window.MutationObserver = class MutationObserver {
        constructor(callback) {
            if (typeof callback !== "function") throw TypeError("callback must be a function");
            const observer = host.newObserver(records => callback.call(this, records, this));
            this.observe = observer.observe;
            this.disconnect = observer.disconnect;
            this.takeRecords = observer.takeRecords;
        }
    };
    return () => schedule(host.flush);
})
