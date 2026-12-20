// This script runs at Pogo's origin. Application HTML, CSS and JavaScript
// are consumed only by the opaque renderer, never parsed or executed here.
(() => {
  "use strict";
  const root = location.pathname;
  const stateURL = root + "state";
  const rendererURL = root + "frame";
  const status = document.getElementById("status");
  const zh = navigator.language.toLowerCase().startsWith("zh");
  const unavailable = zh ? "预览已停止或你已没有访问权限。" : "This preview has stopped or you no longer have access.";
  let viewer, generation = "", poll, pending = false;

  function resourcePath(path) {
    if (typeof path !== "string" || !path.startsWith("/") || path.startsWith("//") || path.length > 16384) throw Error("Invalid path");
    // Parse only at the private, synthetic application origin. Normalize a
    // path before adding the fixed prefix; never accept a Pogo destination.
    const u = new URL(path, "https://app.invalid");
    if (u.origin !== "https://app.invalid" || u.username || u.password || /%2f|%5c|%25/i.test(u.pathname)) throw Error("Invalid path");
    return root + "content" + u.pathname + u.search;
  }
  function clear() {
    if (!viewer) return;
    viewer.port?.close();
    viewer.frame.remove();
    for (const ctl of viewer.calls.values()) ctl.abort();
    viewer = null;
    generation = "";
  }
  function deny() {
    clear();
    status.hidden = false;
    status.textContent = unavailable;
  }
  function openSocket(v, message, id) {
    const address = new URL(resourcePath(message.path).replace(root + "content/", root + "socket/"), location.origin);
    address.protocol = location.protocol === "https:" ? "wss:" : "ws:";
    const ws = new WebSocket(address, message.protocols);
    const ctl = new AbortController();
    const channel = new MessageChannel();
    v.calls.set(id, ctl);
    ws.binaryType = "arraybuffer";
    const cleanup = () => { v.calls.delete(id); channel.port1.close(); };
    ctl.signal.addEventListener("abort", () => { ws.close(); cleanup(); }, { once: true });
    ws.onopen = () => { channel.port1.postMessage({ kind: "open", protocol: ws.protocol }); };
    ws.onmessage = event => {
      const data = event.data;
      channel.port1.postMessage({kind:"message", data}, data instanceof ArrayBuffer ? [data] : []);
    };
    ws.onerror = () => channel.port1.postMessage({kind:"error"});
    ws.onclose = e => { channel.port1.postMessage({kind:"close", code:e.code, reason:e.reason, clean:e.wasClean}); cleanup(); };
    channel.port1.onmessage = event => {
      if (v !== viewer) return;
      const {kind, data, code, reason} = event.data ?? {};
      try {
        if (kind === "close") { ws.close(code,reason); }
        else if (kind === "send" && ws.readyState === WebSocket.OPEN && (typeof data === "string" || data instanceof ArrayBuffer)) ws.send(data);
      } catch { ws.close(); }
    };
    v.port.postMessage({id, socket:true}, [channel.port2]);
  }
  async function relay(v, message) {
    if (v !== viewer || !message || !Number.isSafeInteger(message.id)) return;
    const id = message.id;
    if (message.kind === "abort") { v.calls.get(id)?.abort(); return; }
    if (!["fetch","socket"].includes(message.kind) || v.calls.has(id)) return;
    const ctl = new AbortController();
    try {
      if (v.calls.size >= 128) throw Error("Preview request limit reached");
      if (message.kind === "socket") { openSocket(v,message,id); return; }
      v.calls.set(id, ctl);
      const method = message.method;
      if (!["GET", "HEAD", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"].includes(method)) throw Error("Unsupported method");
      const headers = new Headers({ "X-Pogo-Preview-Resource": "1" });
      if (document.visibilityState === "visible") headers.set("X-Pogo-Preview-Active", "1");
      for (const name of ["accept", "content-type", "range", "last-event-id"]) {
        const value = message.headers?.[name];
        if (typeof value === "string") headers.set(name, value);
      }
      const address = resourcePath(message.path);
      const body = message.body instanceof ArrayBuffer && method !== "GET" && method !== "HEAD" ? message.body : undefined;
      const response = await fetch(address, { method, headers, body, credentials: "same-origin", redirect: "error", signal: ctl.signal });
      if (v !== viewer) return;
      if (response.status === 403 || response.status === 404) { deny(); return; }
      if (!response.ok) throw Error("Preview temporarily unavailable");
      const appStatus = Number(response.headers.get("X-Pogo-App-Status"));
      if (appStatus < 200 || appStatus > 599) throw Error("Invalid preview response");
      const metadata = {};
      for (const name of ["Content-Type", "Content-Range", "Accept-Ranges", "Location"]) {
        const value = response.headers.get("X-Pogo-App-" + name);
        if (value !== null) metadata[name.toLowerCase()] = value;
      }
      const reply = { id, status: appStatus, headers: metadata };
      if ([204, 205, 304].includes(appStatus) || method === "HEAD" || !response.body) {
        await response.body?.cancel();
        v.port.postMessage(reply);
        v.calls.delete(id);
        return;
      }
      // Send chunks through a port on demand. This works on browsers that
      // cannot transfer ReadableStreams and bounds buffering for a slow reader.
      const reader = response.body.getReader();
      const channel = new MessageChannel();
      const cancel = () => { void reader.cancel().catch(() => {}); channel.port1.close(); v.calls.delete(id); };
      ctl.signal.addEventListener("abort", cancel, { once: true });
      channel.port1.onmessage = async event => {
        if (event.data !== "read") { cancel(); return; }
        try {
          const chunk = await reader.read();
          if (chunk.done) { channel.port1.postMessage({ done: true }); cancel(); }
          else channel.port1.postMessage({ bytes: chunk.value }, [chunk.value.buffer]);
        } catch { channel.port1.postMessage({ error: true }); cancel(); }
      };
      v.port.postMessage(reply, [channel.port2]);
      return;
    } catch {
      if (v === viewer) v.port.postMessage({ id, error: "Preview request failed" });
    }
    v.calls.delete(id);
  }
  function render(next) {
    clear();
    generation = next;
    const frame = document.createElement("iframe");
    frame.title = zh ? "工作区预览" : "Workspace preview";
    frame.setAttribute("sandbox", "allow-scripts allow-forms");
    frame.setAttribute("referrerpolicy", "no-referrer");
    frame.src = rendererURL;
    viewer = { frame, port: null, calls: new Map() };
    status.hidden = true;
    document.body.append(frame);
  }
  window.addEventListener("message", event => {
    const v = viewer;
    if (!v || v.port || event.source !== v.frame.contentWindow || event.origin !== "null" || event.data !== "pogo-preview-ready") return;
    const channel = new MessageChannel();
    v.port = channel.port1;
    v.port.onmessage = event => { void relay(v, event.data); };
    v.frame.contentWindow.postMessage("pogo-preview-connect", "*", [channel.port2]);
  });
  async function check() {
    if (pending) return;
    pending = true;
    try {
      const url = stateURL + (document.visibilityState === "visible" ? "?touch=1" : "");
      const response = await fetch(url, { credentials: "same-origin", cache: "no-store", redirect: "error" });
      if (response.status !== 204) { deny(); return; }
      const next = response.headers.get("X-Pogo-Preview-Generation");
      if (!next) { deny(); return; }
      if (next !== generation) render(next);
    } catch { deny(); }
    finally {
      pending = false;
      clearTimeout(poll);
      poll = setTimeout(check, document.visibilityState === "visible" ? 1500 : 5000);
    }
  }
  document.addEventListener("visibilitychange", () => { clearTimeout(poll); void check(); });
  window.addEventListener("pagehide", () => { clearTimeout(poll); clear(); });
  window.addEventListener("pageshow", () => { clearTimeout(poll); void check(); });
  void check();
})();
