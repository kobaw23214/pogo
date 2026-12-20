// Hover-to-outline latency against a running browser worker (the Docker
// image, see README.md), on real pages, through the worker's real HTTP routes
// and the UI's real picker state machine (bundled browserPicker.ts) behind the
// same model of NativeBrowserPane.vue's selection code as measure.mjs.
// Targets are visible elements spread over the first screen, read in the
// worker's own page; a target whose point has no selectable element (for
// example an aria-hidden icon) is counted as "empty", not as a miss.
//
//   POGO_BROWSER_TOKEN=... node measure-remote.mjs --base http://127.0.0.1:17788
//        --ui picker-ui.mjs --sites url1,url2 [--targets 24] [--rounds 2]
//        [--settle 5000] [--timeout 4000] [--out file.json] [--shots dir]
import { readFileSync, writeFileSync } from 'node:fs';
import path from 'node:path';
import { pathToFileURL } from 'node:url';
import { performance } from 'node:perf_hooks';

const args = Object.fromEntries(process.argv.slice(2).reduce((pairs, value, index, list) => (value.startsWith('--') ? [...pairs, [value.slice(2), list[index + 1]]] : pairs), []));
const base = args.base ?? 'http://127.0.0.1:17788';
const token = (process.env.POGO_BROWSER_TOKEN ?? readFileSync(args['token-file'], 'utf8')).trim();
const ui = await import(pathToFileURL(path.resolve(args.ui)).href);
const sites = (args.sites ?? '').split(',').filter(Boolean);
const rounds = Number(args.rounds ?? 1), targetCount = Number(args.targets ?? 24), settle = Number(args.settle ?? 5000), timeout = Number(args.timeout ?? 4000);
const decodeMs = 8;
const sleep = ms => new Promise(resolve => setTimeout(resolve, ms));
const quantile = (values, q) => { if (!values.length) return null; const sorted = [...values].sort((a, b) => a - b); return sorted[Math.min(sorted.length - 1, Math.ceil(sorted.length * q) - 1)]; };
const H = { Authorization: `Bearer ${token}` };

function client(counts) {
  const call = (method, route, body) => fetch(base + route, { method, headers: { ...H, ...(body ? { 'Content-Type': 'application/json' } : {}) }, body: body ? JSON.stringify(body) : undefined });
  const bump = key => { counts[key] = (counts[key] ?? 0) + 1; };
  const json = async (method, route, body, kind) => {
    bump(kind);
    const response = await call(method, route, body);
    const text = await response.text();
    let value; try { value = JSON.parse(text); } catch { value = { error: text.slice(0, 200) }; }
    if (!response.ok) {
      bump(`${kind}_${response.status}`);
      const reason = String(value.error ?? '').replace(/^[A-Z_]+: /, '').slice(0, 70);
      counts.reasons[`${kind} ${response.status} ${reason}`] = (counts.reasons[`${kind} ${response.status} ${reason}`] ?? 0) + 1;
      throw Object.assign(new Error(value.error || `HTTP ${response.status}`), { status: response.status, code: value.code });
    }
    return Object.assign(value, { __bytes: text.length });
  };
  return {
    call, json,
    state: id => json('GET', `/sessions/${id}/state`, undefined, 'state'),
    async frame(id) {
      bump('frame');
      const started = performance.now();
      const response = await call('GET', `/sessions/${id}/frame`);
      if (!response.ok) { bump(`frame_${response.status}`); const value = await response.json(); throw Object.assign(new Error(value.error), { status: response.status, code: value.code }); }
      const bytes = Buffer.from(await response.arrayBuffer());
      counts.frame_ms.push(Math.round(performance.now() - started)); counts.frame_bytes.push(bytes.length);
      return { bytes, version: response.headers.get('x-browser-pick-version') ?? response.headers.get('x-browser-version') ?? '', strict: !!response.headers.get('x-browser-version'), identity: response.headers.get('x-browser-frame-identity') };
    },
    async preview(id, request) {
      const started = performance.now();
      try {
        const value = await json('POST', `/sessions/${id}/pick/preview`, request, 'preview');
        const ms = performance.now() - started;
        counts.preview_ms.push(Math.round(ms));
        if (value.frame) { bump('certified'); counts.cert_bytes.push(value.frame.jpeg.length); counts.cert_ms.push(Math.round(ms)); }
        counts.trace?.push([Math.round(started), Math.round(ms), value.frame ? 'C' : value.element ? 'G' : '0']);
        delete value.__bytes; return value;
      } catch (error) { counts.trace?.push([Math.round(started), Math.round(performance.now() - started), `E${error.code ?? error.status}`]); throw error; }
    },
    commit: (id, request) => json('POST', `/sessions/${id}/pick`, request, 'commit'),
  };
}

// -- NativeBrowserPane model (selection only), as in lab/picker-latency -------
class Pane {
  constructor(api, id, target, onChange) {
    Object.assign(this, { api, id, target, onChange, picking: false, frame: null, frameReady: false, frameIssue: '', pickPointer: undefined,
      picked: null, pickedPoint: null, state: null, readEpoch: 0, urlSequence: 0, timers: new Set(), viewOnly: 0, adoptions: 0, errors: {} });
    this.picker = ui.createBrowserPicker({
      frame: () => this.pickerFrame(),
      preview: request => this.api.preview(this.id, request),
      commit: request => this.api.commit(this.id, request),
      previewed: (preview, point) => { this.picked = preview; this.pickedPoint = point ?? null; this.onChange(); },
      committed: pick => { this.committedPick = pick; this.onChange(); },
      status: () => {},
      error: cause => this.pickError(cause),
      adopt: frame => this.adopt(frame),
    });
  }
  later(callback, ms) { const timer = setTimeout(() => { this.timers.delete(timer); callback(); }, ms); this.timers.add(timer); return timer; }
  close() { this.closed = true; this.picker.close(); for (const timer of this.timers) clearTimeout(timer); clearInterval(this.poll); }
  pickerFrame() {
    if (!this.picking || !this.frameReady || !this.frame?.version) return null;
    return { context_ref: this.target.context_ref, tab_id: this.target.tab_id, version: this.frame.version, viewport: { ...this.frame.viewport }, pixels: this.frame.url };
  }
  pickRect() {
    const frame = this.pickerFrame();
    return this.picked?.element && ui.pickPreviewMatches(this.picked, frame) ? this.picked.element.rect : null;
  }
  applyState(next) {
    const previous = this.state; this.state = next;
    if (!previous) return;
    const changed = next.frame_identity !== previous.frame_identity || next.generation !== previous.generation || next.control_epoch !== previous.control_epoch ||
      next.viewport.width !== previous.viewport.width || next.viewport.height !== previous.viewport.height || (this.picking && next.document_version !== previous.document_version);
    if (changed) {
      this.picker.invalidate(); this.frameReady = false;
      if (this.picking) { clearTimeout(this.selectionTimer); this.selectionTimer = this.later(() => { if (this.picking && !this.closed) void this.refresh(); }, 200); }
    }
  }
  async refresh(initial) {
    const epoch = ++this.readEpoch;
    try {
      const next = initial ?? await this.api.state(this.id);
      if (epoch !== this.readEpoch || this.closed) return;
      this.applyState(next);
      if (!this.picking) return;
      const frame = await this.api.frame(this.id);
      if (epoch !== this.readEpoch || !this.picking || this.closed) return;
      await sleep(decodeMs);
      if (epoch !== this.readEpoch || !this.picking || this.closed) return;
      this.frameReady = false;
      this.frame = { url: `blob:${++this.urlSequence}`, version: frame.version, identity: frame.identity, viewport: { ...next.viewport }, bytes: frame.bytes };
      this.frameIssue = this.picking && !frame.version ? 'view-only' : '';
      if (this.frameIssue) this.viewOnly++;
      const url = this.frame.url; this.later(() => this.frameLoaded(url), 1);
    } catch (error) {
      if (epoch !== this.readEpoch || this.closed) return;
      this.frameReady = false; this.picker.invalidate();
      this.later(() => void this.refresh(), 2000);
    }
  }
  frameLoaded(url) {
    if (this.closed || url !== this.frame?.url || this.frameIssue) return;
    this.frameReady = true;
    if (this.picking && this.pickPointer) this.queuePick(this.pickPointer);
  }
  async adopt(frame) {
    const epoch = this.readEpoch;
    await sleep(decodeMs + 2);
    if (this.closed || !this.picking || epoch !== this.readEpoch || !this.frame || frame.identity !== this.frame.identity) return null;
    this.adoptions++;
    this.frame = { url: `blob:${++this.urlSequence}`, version: frame.version, identity: frame.identity, viewport: { ...this.frame.viewport }, bytes: Buffer.from(frame.jpeg, 'base64') };
    this.frameIssue = ''; this.frameReady = true;
    return this.pickerFrame();
  }
  pickError(cause) {
    if (this.closed || !this.picking) return;
    this.errors[cause?.code ?? cause?.status ?? 'other'] = (this.errors[cause?.code ?? cause?.status ?? 'other'] ?? 0) + 1;
    if (cause?.code === 'PICK_OBSERVATION_PENDING') return;
    if (cause?.status === 409 && cause.code === 'PICK_FRAME_STALE') void this.refresh();
  }
  queuePick(point) {
    this.pickPointer = point;
    if (!this.pickerFrame()) { this.picker.invalidate(); return; }
    this.picker.hover(point);
  }
  async start() {
    this.picking = true; this.frameReady = false;
    this.poll = setInterval(async () => {
      try { const next = await this.api.state(this.id); const text = JSON.stringify({ ...next, activity: undefined }); if (text !== this.lastPush) { this.lastPush = text; this.applyState(next); } } catch {}
    }, 300);
    await this.refresh();
  }
}

async function evaluate(id, expression) {
  const response = await fetch(`${base}/sessions/${id}/execute`, { method: 'POST', headers: { ...H, 'Content-Type': 'application/json' }, body: JSON.stringify({ op_id: `ev-${Date.now()}-${Math.random()}`, action: 'devtools', method: 'Runtime.evaluate', params: { expression, returnByValue: true, awaitPromise: true, timeout: 8000 } }) });
  const value = await response.json();
  return value?.data?.result?.result?.value;
}

// Visible, hit-testable elements spread over the viewport (one per cell).
const targetExpression = count => `(() => {
  const vw = innerWidth, vh = innerHeight, cols = 6, rows = Math.max(3, Math.ceil(${count} / 6)), cells = new Map();
  for (const el of document.querySelectorAll('a,button,img,h1,h2,h3,h4,p,span,li,input,video,canvas,svg,[role=button],[role=tab],label,em,strong,i')) {
    const r = el.getBoundingClientRect();
    if (r.width < 14 || r.height < 12 || r.width > vw * 0.6 || r.height > vh * 0.45) continue;
    const cx = Math.round(r.x + r.width / 2), cy = Math.round(r.y + r.height / 2);
    if (cx < 24 || cy < 10 || cx > vw - 24 || cy > vh - 10 || r.x < 8) continue;
    const top = document.elementFromPoint(cx, cy);
    if (!top || !(top === el || el.contains(top))) continue;
    const key = Math.floor(cx / (vw / cols)) + ':' + Math.floor(cy / (vh / rows));
    const area = r.width * r.height, prior = cells.get(key);
    if (!prior || area < prior.area) cells.set(key, { x: r.x, y: r.y, width: r.width, height: r.height, cx, cy, area, tag: el.localName });
  }
  return [...cells.values()].sort((a, b) => a.cy - b.cy || a.cx - b.cx);
})()`;

async function runSite(url, round) {
  const counts = { reasons: {}, frame_ms: [], frame_bytes: [], preview_ms: [], cert_ms: [], cert_bytes: [] }, api = client(counts), id = `rm-${round}-${Date.now()}`;
  const result = { url, round, samples: [], misses: 0, empty: 0, wrong: 0, perTarget: [] };
  let pane;
  try {
    await api.json('PUT', `/sessions/${id}`, {}, 'session');
    const navigated = await api.json('POST', `/sessions/${id}/execute`, { op_id: `nav-${id}`, action: 'navigate', url }, 'execute');
    if (!navigated.ok) throw new Error(`navigation failed: ${navigated.error}`);
    await sleep(settle);
    const targets = (await evaluate(id, targetExpression(targetCount))).slice(0, targetCount);
    await sleep(500);
    const state = await api.state(id);
    const target = { context_ref: state.context_ref, tab_id: state.viewed_tab || state.active_tab };
    let notify = () => {};
    pane = new Pane(api, id, target, () => notify());
    const entered = performance.now();
    await pane.start();
    const ready = performance.now() + 5000;
    while (performance.now() < ready && !pane.pickerFrame() && !pane.frameIssue) await sleep(5);
    result.first_frame_ms = Math.round(performance.now() - entered);
    result.first_frame = pane.pickerFrame() ? 'pickable' : pane.frameIssue || 'none';
    result.first_frame_strict = !!pane.frame && /:[0-9a-f]{20}:/.test(pane.frame.version);
    let previous = { x: 640, y: 400 };
    for (const item of targets) {
      const goal = { x: item.cx, y: item.cy };
      const edge = { x: Math.max(2, item.x - 6), y: goal.y };
      for (let step = 1; step <= 8; step++) {
        pane.queuePick({ x: previous.x + (edge.x - previous.x) * step / 8, y: previous.y + (edge.y - previous.y) * step / 8 });
        await sleep(16);
      }
      const started = performance.now();
      counts.trace = [];
      const errorsBefore = { ...pane.errors };
      const shown = new Promise(resolve => {
        const test = () => {
          const rect = pane.pickRect();
          if (pane.picked && pane.picked.element === null && pane.pickedPoint && pane.pickedPoint.x === goal.x && pane.pickedPoint.y === goal.y) { resolve('empty'); return; }
          if (!rect) return;
          const contains = rect.x <= goal.x + 0.5 && rect.y <= goal.y + 0.5 && rect.x + rect.width >= goal.x - 0.5 && rect.y + rect.height >= goal.y - 0.5;
          if (!contains) { result.wrong++; return; }
          if (pane.pickedPoint && pane.pickedPoint.x === goal.x && pane.pickedPoint.y === goal.y) resolve(performance.now() - started);
        };
        notify = test;
      });
      pane.queuePick(goal);
      const value = await Promise.race([shown, sleep(timeout).then(() => null)]);
      notify = () => {};
      const errors = Object.fromEntries(Object.entries(pane.errors).map(([k, v]) => [k, v - (errorsBefore[k] ?? 0)]).filter(([, v]) => v));
      if (value === null) result.misses++;
      else if (value === 'empty') result.empty++;
      else result.samples.push(Math.round(value));
      result.perTarget.push({ tag: item.tag, at: [goal.x, goal.y], ms: value === null ? null : value === 'empty' ? 'empty' : Math.round(value), errors, requests: counts.trace.map(([at, ms, kind]) => [at - Math.round(started), ms, kind]) });
      delete counts.trace;
      previous = goal;
      await sleep(150);
    }
    result.view_only = pane.viewOnly; result.adoptions = pane.adoptions; result.targets = targets.length;
    if (pane.frame?.bytes) result.lastFrame = pane.frame.bytes;
  } catch (error) { result.error = String(error.message).slice(0, 300); }
  finally {
    pane?.close();
    await api.call('DELETE', `/sessions/${id}`).catch(() => {});
  }
  result.requests = counts;
  return result;
}

const report = { base, started: new Date().toISOString(), sites: {} };
for (const url of sites) {
  const runs = [];
  for (let round = 0; round < rounds; round++) runs.push(await runSite(url, round));
  const samples = runs.flatMap(run => run.samples), targets = runs.reduce((sum, run) => sum + (run.targets ?? 0), 0);
  const all = key => runs.flatMap(run => run.requests[key] ?? []);
  const sum = key => runs.reduce((total, run) => total + (run.requests[key] ?? 0), 0);
  const reasons = {}; for (const run of runs) for (const [k, v] of Object.entries(run.requests.reasons)) reasons[k] = (reasons[k] ?? 0) + v;
  const summary = { shown: samples.length, targets, empty: runs.reduce((s, r) => s + r.empty, 0), misses: runs.reduce((s, r) => s + r.misses, 0), wrong: runs.reduce((s, r) => s + r.wrong, 0),
    p50_ms: quantile(samples, 0.5), p95_ms: quantile(samples, 0.95), max_ms: samples.length ? Math.max(...samples) : null,
    first_frame: runs.map(run => `${run.first_frame}${run.first_frame_strict ? '(strict)' : ''}@${run.first_frame_ms}ms`),
    frames: sum('frame'), frame_ms_p50: quantile(all('frame_ms'), 0.5), frame_kb_p50: Math.round((quantile(all('frame_bytes'), 0.5) ?? 0) / 1024),
    previews: sum('preview'), preview_409: sum('preview_409'), preview_ms_p50: quantile(all('preview_ms'), 0.5), preview_ms_p95: quantile(all('preview_ms'), 0.95),
    certified: sum('certified'), cert_ms_p50: quantile(all('cert_ms'), 0.5), cert_kb_p50: Math.round((quantile(all('cert_bytes'), 0.5) ?? 0) / 1024), cert_kb_total: Math.round(all('cert_bytes').reduce((a, b) => a + b, 0) / 1024),
    adoptions: runs.reduce((s, r) => s + (r.adoptions ?? 0), 0), view_only: runs.reduce((s, r) => s + (r.view_only ?? 0), 0), reasons, errors: runs.filter(run => run.error).map(run => run.error) };
  report.sites[url] = { summary, runs: runs.map(({ lastFrame, ...run }) => run) };
  if (args.shots) for (const run of runs) if (run.lastFrame) writeFileSync(path.join(args.shots, `${new URL(url).hostname}-${run.round}.jpg`), run.lastFrame);
  console.log(new URL(url).hostname.padEnd(18), JSON.stringify(summary));
}
if (args.out) writeFileSync(args.out, JSON.stringify(report, null, 2) + '\n');
