// This bootstrap and all preview application code run in a sandbox with an
// opaque origin. Browsing credentials stay in the trusted parent. The bridge
// understands only this application's paths, methods and response bytes.
(() => {
  "use strict";
  if (parent === window) return;
  const app = "https://workspace.invalid";
  let current = new URL("/", app), seq = 0, port, load = 0;
  const outstanding = new Map(), assets = new Map();
  let watching;
  function appURL(input, base = current) {
    const u = new URL(input, base);
    // Native Request and element properties resolve relative URLs against
    // the renderer's actual document URL. Map only their paths to the app.
    if (u.origin === location.origin) {
      const dir = location.pathname.slice(0, location.pathname.lastIndexOf("/") + 1);
      return new URL(u.pathname.startsWith(dir) ? "/" + u.pathname.slice(dir.length) + u.search + u.hash : u.pathname + u.search + u.hash, app);
    }
    if (u.origin !== app || u.username || u.password) throw new TypeError("A preview can only load application resources");
    return u;
  }
  function take(response, rights) {
    if (response.error) { rights.teardown(); rights.reject(new TypeError(response.error)); return; }
    const streamPort = rights.streamPort;
    let stream = null;
    if (!streamPort) rights.teardown();
    if (streamPort) {
      let pulling;
      stream = new ReadableStream({
        start(ctrl) {
          streamPort.onmessage = e => {
            if (e.data.error) { ctrl.error(new TypeError("Preview stream closed")); rights.teardown(); streamPort.close(); }
            else if (e.data.done) { ctrl.close(); rights.teardown(); streamPort.close(); }
            else ctrl.enqueue(e.data.bytes);
            pulling?.(); pulling = null;
          };
        },
        pull() { return new Promise(done => { pulling = done; streamPort.postMessage("read"); }); },
        cancel() { rights.teardown(); streamPort.postMessage("cancel"); streamPort.close(); },
      });
    }
    const result = new Response(stream, { status: response.status, headers: response.headers });
    Object.defineProperty(result, "url", { value: rights.url.href });
    rights.resolve(result);
  }
  async function request(input, init, redirects = 0) {
    let url = appURL(input instanceof Request ? input.url : input);
    let req = input instanceof Request ? new Request(input, init) : new Request(url, init);
    req.signal.throwIfAborted();
    const id = ++seq;
    const body = req.body ? await req.arrayBuffer() : null;
    const headers = {};
    for (const n of ["accept", "content-type", "range", "last-event-id"]) if (req.headers.has(n)) headers[n] = req.headers.get(n);
    const abort = () => {
      port.postMessage({ kind: "abort", id });
      outstanding.get(id)?.reject(new DOMException("Request aborted", "AbortError"));
      outstanding.delete(id);
    };
    const response = await new Promise((resolve, reject) => {
      req.signal.throwIfAborted();
      req.signal.addEventListener("abort", abort, { once: true });
      outstanding.set(id, { resolve, reject, url, teardown: () => req.signal.removeEventListener("abort", abort) });
      port.postMessage({ kind: "fetch", id, path: url.pathname + url.search, method: req.method, headers, body }, body ? [body] : []);
    });
    const locationHeader = response.headers.get("location");
    if (locationHeader && [301, 302, 303, 307, 308].includes(response.status) && req.redirect !== "manual") {
      await response.body?.cancel();
      if (req.redirect === "error" || redirects >= 10) throw new TypeError("Preview redirect limit");
      const next = appURL(locationHeader, url);
      if (response.status === 303 || [301, 302].includes(response.status) && req.method === "POST") {
        return request(next, { method: "GET", signal: req.signal }, redirects + 1);
      }
      // Read-only redirects retain their method. A write cannot be sent twice
      // from a transferred body without an explicit new request.
      if (body) throw new TypeError("Confirm the redirected upload in the application");
      return request(next, { method: req.method, headers, signal: req.signal }, redirects + 1);
    }
    return response;
  }
  window.fetch = request;
  // Libraries using async XMLHttpRequest use the same account-checked
  // transport as fetch. Synchronous XHR cannot cross a MessagePort.
  class PreviewXHR extends EventTarget {
    constructor() {
      super();
      this.readyState = 0; this.status = 0; this.statusText = ""; this.response = null;
      this.responseText = ""; this.responseType = ""; this.timeout = 0;
      this.upload = new EventTarget(); this.withCredentials = false;
    }
    notify(type) {
      const event = new Event(type);
      this.dispatchEvent(event);
      if (typeof this["on" + type] === "function") this["on" + type].call(this, event);
    }
    state(n) { this.readyState = n; this.notify("readystatechange"); }
    open(method, url, async = true) {
      if (!async) throw new DOMException("Use asynchronous requests in a preview", "NotSupportedError");
      this.abort(); this.method = method; this.target = appURL(url); this.headers = new Headers();
      this.responseHeaders = new Headers(); this.status = 0; this.response = null; this.responseText = "";
      this.state(1);
    }
    abort() { this.controller?.abort(); }
    overrideMimeType(type) { this.mimeType = type; }
    setRequestHeader(name, value) { this.headers.append(name, value); }
    getResponseHeader(name) { return this.responseHeaders?.get(name) ?? null; }
    getAllResponseHeaders() { return [...(this.responseHeaders ?? [])].map(([k,v])=>k+": "+v+"\r\n").join(""); }
    send(body) {
      const ctl = new AbortController(); this.controller = ctl;
      let timedOut = false;
      const timer = this.timeout > 0 && setTimeout(() => { timedOut = true; ctl.abort(); }, this.timeout);
      this.notify("loadstart");
      (async () => {
        try {
          const res = await request(this.target, { method: this.method, body: ["GET","HEAD"].includes(this.method.toUpperCase()) ? undefined : body, headers: this.headers, signal: ctl.signal });
          if (ctl !== this.controller) return;
          this.status = res.status; this.responseURL = res.url; this.responseHeaders = res.headers;
          this.state(2); this.state(3);
          if (this.responseType === "arraybuffer") this.response = await res.arrayBuffer();
          else if (this.responseType === "blob") this.response = await res.blob();
          else {
            const text = await res.text();
            if (!this.responseType || this.responseType === "text") this.response = this.responseText = text;
            else if (this.responseType === "json") { try { this.response = JSON.parse(text); } catch { this.response = null; } }
            else if (this.responseType === "document") this.response = new DOMParser().parseFromString(text, "text/html");
          }
          if (ctl === this.controller) { this.state(4); this.notify("load"); }
        } catch {
          if (ctl === this.controller) { this.status = 0; this.state(4); this.notify(timedOut ? "timeout" : ctl.signal.aborted ? "abort" : "error"); }
        } finally {
          clearTimeout(timer);
          if (ctl === this.controller) { this.controller = null; this.notify("loadend"); }
        }
      })();
    }
  }
  for (const [n,k] of ["UNSENT","OPENED","HEADERS_RECEIVED","LOADING","DONE"].entries()) {
    Object.defineProperty(PreviewXHR, k, { value: n });
    Object.defineProperty(PreviewXHR.prototype, k, { value: n });
  }
  window.XMLHttpRequest = PreviewXHR;
  function dispatch(target, event) {
    target.dispatchEvent(event);
    if (typeof target["on" + event.type] === "function") target["on"+event.type].call(target,event);
  }
  class PreviewSocket extends EventTarget {
    constructor(input, protocols = []) {
      super();
      const supplied = new URL(input,current);
      if (supplied.protocol === "wss:") supplied.protocol = "https:";
      else if (supplied.protocol === "ws:") supplied.protocol = "http:";
      const address = appURL(supplied);
      this.url = address.href.replace(/^http/,"ws"); this.protocol = ""; this.extensions = "";
      this.readyState = 0; this.binaryType = "blob"; this.bufferedAmount = 0;
      this.queue = Promise.resolve();
      const id = ++seq;
      outstanding.set(id,{ connect: channel => {
        if (!channel) { dispatch(this,new Event("error")); this.closed(1006,"",false); return; }
        this.channel = channel;
        if (this.readyState === 2) channel.postMessage({kind:"close"});
        channel.onmessage = e => {
          const m = e.data;
          if (m.kind === "open" && this.readyState === 0) {
            this.protocol = m.protocol; this.readyState = 1; dispatch(this,new Event("open"));
          } else if (m.kind === "message") {
            const data = m.data instanceof ArrayBuffer && this.binaryType !== "arraybuffer" ? new Blob([m.data]) : m.data;
            dispatch(this,new MessageEvent("message",{data,origin:app}));
          } else if (m.kind === "close") this.closed(m.code,m.reason,m.clean);
          else if (m.kind === "error") dispatch(this,new Event("error"));
        };
      } });
      port.postMessage({kind:"socket",id,path:address.pathname+address.search,protocols});
    }
    closed(code,reason,wasClean) {
      this.readyState=3; this.channel?.close(); dispatch(this,new CloseEvent("close",{code,reason,wasClean}));
    }
    send(data) {
      if (this.readyState === 0) throw new DOMException("The socket is not open","InvalidStateError");
      if (this.readyState !== 1) return;
      const bytes = typeof data === "string" ? new TextEncoder().encode(data).length : (data.size ?? data.byteLength ?? 0);
      this.bufferedAmount += bytes;
      this.queue = this.queue.then(async () => {
        const value = data instanceof Blob ? await data.arrayBuffer() : ArrayBuffer.isView(data) ? data.buffer.slice(data.byteOffset,data.byteOffset+data.byteLength) : data;
        // Structured clone, not transfer: sending a caller's buffer does not detach it.
        this.channel.postMessage({kind:"send",data:typeof value === "string" || value instanceof ArrayBuffer ? value : String(value)});
      }).finally(()=>{ this.bufferedAmount -= bytes; });
    }
    close(code,reason="") {
      if (this.readyState >= 2) return;
      if (code !== undefined && code !== 1000 && !(code >= 3000 && code <= 4999)) throw new DOMException("Invalid close code","InvalidAccessError");
      this.readyState=2; this.queue.then(()=>this.channel?.postMessage({kind:"close",code,reason}));
    }
  }
  for (const [n,k] of ["CONNECTING","OPEN","CLOSING","CLOSED"].entries()) {
    Object.defineProperty(PreviewSocket,k,{value:n}); Object.defineProperty(PreviewSocket.prototype,k,{value:n});
  }
  window.WebSocket = PreviewSocket;

  class PreviewEvents extends EventTarget {
    constructor(input, options = {}) {
      super();
      this.url = appURL(input).href; this.withCredentials = !!options.withCredentials;
      this.readyState=0; this.delay=3000; this.lastID=""; this.controller=new AbortController();
      void this.listen();
    }
    close() { this.readyState=2; clearTimeout(this.timer); this.controller.abort(); }
    async listen() {
      try {
        const headers = {accept:"text/event-stream"};
        if (this.lastID) headers["last-event-id"] = this.lastID;
        const res = await request(this.url,{headers,signal:this.controller.signal});
        if (res.status === 204) { this.close(); return; }
        if (!res.ok || !/^text\/event-stream(?:;|$)/i.test(res.headers.get("content-type") || "")) {
          await res.body?.cancel(); throw Error("Invalid event stream");
        }
        this.readyState=1; dispatch(this,new Event("open"));
        const reader = res.body.pipeThrough(new TextDecoderStream()).getReader();
        let pending="", type="", lines=[];
        const line = s => {
          if (s === "") {
            if (lines.length) dispatch(this,new MessageEvent(type || "message",{data:lines.join("\n"),origin:app,lastEventId:this.lastID}));
            type=""; lines=[]; return;
          }
          const cut=s.indexOf(":"), key=cut < 0?s:s.slice(0,cut), value=cut<0?"":s.slice(cut+1).replace(/^ /,"");
          if (key==="data") lines.push(value);
          else if (key==="event") type=value;
          else if (key==="id" && !value.includes("\0")) this.lastID=value;
          else if (key==="retry" && /^\d+$/.test(value)) this.delay=Number(value);
        };
        for (;;) {
          const {value,done}=await reader.read(); if(done)break;
          pending+=value;
          let match;
          while ((match=/\r\n|\n|\r(?!$)/.exec(pending))) {
            line(pending.slice(0,match.index)); pending=pending.slice(match.index+match[0].length);
          }
        }
      } catch { /* A dropped stream reconnects at its last event ID. */ }
      if (this.readyState !== 2) {
        this.readyState=0; dispatch(this,new Event("error")); this.timer=setTimeout(()=>void this.listen(),this.delay);
      }
    }
  }
  for (const [n,k] of ["CONNECTING","OPEN","CLOSED"].entries()) {
    Object.defineProperty(PreviewEvents,k,{value:n}); Object.defineProperty(PreviewEvents.prototype,k,{value:n});
  }
  window.EventSource = PreviewEvents;
  function blobAddress(blob) {
    return URL.createObjectURL(blob);
  }
  function asset(input, base) {
    if (/^(?:data:|blob:|#)/i.test(input)) return Promise.resolve(input);
    const url = appURL(input, base);
    let pending = assets.get(url.href);
    if (!pending) {
      pending = request(url).then(async r => { if (!r.ok) throw Error("Resource " + r.status); return blobAddress(await r.blob()); });
      assets.set(url.href, pending);
    }
    return pending;
  }
  async function replaceAsync(text, re, fn) {
    const found = Array.from(text.matchAll(re));
    const values = await Promise.all(found.map(fn));
    let out = "", i = 0;
    for (let n = 0; n < found.length; n++) {
      const m = found[n];
      out += text.slice(i, m.index) + values[n];
      i = m.index + m[0].length;
    }
    return out + text.slice(i);
  }
  async function css(source, base, depth = 0) {
    if (depth > 8) throw Error("Stylesheet import limit");
    const imports = await replaceAsync(source, /@import\s+(?:url\(\s*)?["']([^"']+)["']\s*\)?\s*([^;]*);/gi, async m => {
      const url = appURL(m[1], base);
      const res = await request(url);
      const body = await css(await res.text(), url, depth + 1);
      return m[2].trim() ? "@media " + m[2] + "{" + body + "}" : body;
    });
    return replaceAsync(imports, /url\(\s*(['"]?)([^'")]+)\1\s*\)/gi, async m => {
      try { return "url(" + JSON.stringify(await asset(m[2].trim(), base)) + ")"; } catch { return "url(data:,)"; }
    });
  }
  // Resolve static, re-exported and literal dynamic ES-module imports to
  // application paths. An import map lets circular modules keep their identity.
  async function modules(doc, base) {
    const map = Object.create(null), queued = new Set(), jobs = [];
    function rewrite(source, at) {
      return source.replace(/(\b(?:import|export)\s+(?:(?:[^;'"()]*?)\s+from\s*)?|\bimport\s*\(\s*)(["'])([^"'\n]+)\2/g, (all, lead, quote, name) => {
        if (!/^\.{0,2}\//.test(name)) return all;
        const url = appURL(name, at);
        enqueue(url);
        return lead + JSON.stringify(url.href);
      }).replace(/\bimport\.meta\.url\b/g, JSON.stringify(at.href));
    }
    function enqueue(url) {
      if (queued.has(url.href)) return;
      if (queued.size >= 512) throw Error("Module graph limit");
      queued.add(url.href);
      jobs.push((async () => {
        const res = await request(url);
        if (!res.ok) throw Error("Module " + res.status);
        const code = rewrite(await res.text(), url);
        map[url.href] = blobAddress(new Blob([code], { type: "text/javascript" }));
      })());
    }
    const scripts = [...doc.querySelectorAll('script[type="module"]')];
    for (const script of scripts) {
      if (script.hasAttribute("src")) enqueue(appURL(script.getAttribute("src"), base));
      else script.textContent = rewrite(script.textContent, base);
    }
    for (let i = 0; i < jobs.length;) {
      const batch = jobs.slice(i); i += batch.length; await Promise.all(batch);
    }
    for (const script of scripts) {
      if (script.hasAttribute("src")) script.src = map[appURL(script.getAttribute("src"), base).href];
      script.removeAttribute("integrity");
    }
    if (Object.keys(map).length) {
      const elm = doc.createElement("script");
      elm.type = "importmap";
      elm.textContent = JSON.stringify({ imports: map }).replace(/</g, "\\u003c");
      doc.head.prepend(elm);
    }
  }
  async function translate(doc, base) {
    const firstBase = doc.querySelector("base[href]");
    if (firstBase) base = appURL(firstBase.getAttribute("href"), base);
    doc.querySelectorAll("base,iframe,object,embed,meta[http-equiv],link[rel~=preload],link[rel~=modulepreload],link[rel~=prefetch]").forEach(el => el.remove());
    await modules(doc, base);
    const jobs = [];
    for (const el of doc.querySelectorAll("script[src]:not([type=module]),img[src],source[src],video[src],video[poster],audio[src],input[type=image][src],link[rel~=icon][href]")) {
      for (const attr of ["src", "poster", "href"]) if (el.hasAttribute(attr)) jobs.push((async() => {
        try { el.setAttribute(attr, await asset(el.getAttribute(attr), base)); }
        catch { el.removeAttribute(attr); }
      })());
    }
    for (const el of doc.querySelectorAll("img[srcset], source[srcset]")) {
      const raw = el.getAttribute("srcset");
      if (!raw.includes("data:")) jobs.push((async() => {
        const parts = await Promise.all(raw.split(",").map(async item => {
          const [url, descriptor] = item.trim().split(/\s+/, 2);
          return (await asset(url, base)) + (descriptor ? " " + descriptor : "");
        }));
        el.setAttribute("srcset", parts.join(", "));
      })());
    }
    for (const el of doc.querySelectorAll("link[rel~=stylesheet][href]")) jobs.push((async() => {
      const href = appURL(el.getAttribute("href"), base);
      const res = await request(href);
      const value = await css(await res.text(), href);
      el.href = blobAddress(new Blob([value], { type: "text/css" }));
      el.removeAttribute("integrity");
    })());
    for (const el of doc.querySelectorAll("style")) jobs.push(css(el.textContent, base).then(result => { el.textContent = result; }));
    for (const el of doc.querySelectorAll("[style]")) jobs.push(css(el.getAttribute("style"), base).then(result => el.setAttribute("style", result)));
    await Promise.all(jobs);
    return base;
  }
  // React/Vue often create images after the initial document has rendered.
  // The raw URL is blocked by CSP until its private bytes arrive.
  function watchMedia() {
    watching?.disconnect();
    function resolve(el) {
      if (!el.matches?.("img,source,audio,video,input[type=image]")) return;
      for (const attr of ["src", "poster"]) {
        const raw = el.getAttribute(attr);
        if (!raw || /^(?:data:|blob:|#)/i.test(raw)) continue;
        void asset(raw,current).then(value => { if (el.isConnected && el.getAttribute(attr) === raw) el.setAttribute(attr,value); }).catch(()=>{});
      }
    }
    watching = new MutationObserver(records => {
      for (const mutation of records) {
        if (mutation.type === "attributes") resolve(mutation.target);
        for (const node of mutation.addedNodes) {
          resolve(node); node.querySelectorAll?.("img,source,audio,video,input[type=image]").forEach(resolve);
        }
      }
    });
    watching.observe(document.documentElement,{subtree:true, childList:true, attributes:true,attributeFilter:["src","poster"]});
    document.querySelectorAll("img,source,audio,video,input[type=image]").forEach(resolve);
  }
  function bindNavigation() {
    document.addEventListener("click", event => {
      const anchor = event.target.closest?.("a[href]");
      if (!anchor || event.defaultPrevented || anchor.getAttribute("href").startsWith("#")) return;
      event.preventDefault();
      void navigate(anchor.getAttribute("href")).catch(showError);
    });
    document.addEventListener("submit", event => {
      if (event.defaultPrevented) return;
      event.preventDefault();
      const form = event.target, submitter = event.submitter;
      const dest = appURL(submitter?.getAttribute("formaction") || form.getAttribute("action") || current.href);
      const method = String(submitter?.getAttribute("formmethod") || form.method || "GET").toUpperCase();
      const fields = new FormData(form, submitter);
      const params = new URLSearchParams();
      for (const [k,v] of fields) params.append(k, typeof v === "string" ? v : v.name);
      if (method === "GET") { dest.search = params.toString(); void navigate(dest).catch(showError); }
      else void navigate(dest, { method, body: form.enctype === "multipart/form-data" ? fields : params }).catch(showError);
    });
  }
  function showError(error) {
    const el = document.createElement("pre");
    el.textContent = String(error?.message || "Unable to display the preview");
    document.body?.replaceChildren(el);
  }
  async function navigate(input, init) {
    const epoch = ++load;
    const address = appURL(input), response = await request(address, init);
    if (epoch !== load) return;
    const type = (response.headers.get("content-type") || "text/plain").toLowerCase();
    if (!type.startsWith("text/html") && !type.startsWith("application/xhtml+xml")) {
      current = address;
      const el = document.createElement(type.startsWith("image/") ? "img" : "pre");
      if (el.tagName === "IMG") el.src = blobAddress(await response.blob());
      else el.textContent = await response.text();
      if (epoch === load) document.body.replaceChildren(el);
      return;
    }
    const source = await response.text();
    const doc = new DOMParser().parseFromString(source, "text/html");
    const base = await translate(doc, new URL(response.url));
    if (epoch !== load) return;
    current = base;
    document.open();
    document.write("<!doctype html>" + doc.documentElement.outerHTML);
    document.close();
    bindNavigation();
    watchMedia();
  }
  function connect(e) {
    if (e.source !== parent || e.data !== "pogo-preview-connect" || e.ports.length !== 1) return;
    removeEventListener("message", connect);
    port = e.ports[0];
    port.onmessage = event => {
      const item = outstanding.get(event.data?.id);
      if (!item) { event.ports[0]?.postMessage("cancel"); return; }
      outstanding.delete(event.data.id);
      if (item.connect) { item.connect(event.ports[0]); return; }
      item.streamPort = event.ports[0];
      take(event.data, item);
    };
    void navigate("/").catch(showError);
  }
  addEventListener("message", connect);
  parent.postMessage("pogo-preview-ready", "*");
})();
