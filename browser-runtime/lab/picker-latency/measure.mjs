// Element-picker latency on local complex pages, measured end to end through
// the worker's real HTTP routes and the real UI picker state machine.
//
//   node lab/picker-latency/measure.mjs --ui <bundle.mjs> [--runtime <dir>]
//        [--pane before|after] [--scenarios a,b] [--rounds 2] [--out file.json]
//
// --ui is pogo/web/ui/src/agent/browserPicker.ts bundled to ESM (see
// README.md next to this file). --runtime is a browser-runtime checkout (the
// default is the one containing this file), so a baseline can be measured
// from an exported older commit. The pane model reproduces the parts of
// NativeBrowserPane.vue that drive element selection; "before" is the logic
// on main before this change, "after" the current one. The Go server sits
// between the two in production and adds one more local HTTP hop.
import { chromium } from 'playwright';
import { pathToFileURL } from 'node:url';
import { writeFile } from 'node:fs/promises';
import path from 'node:path';
import { performance } from 'node:perf_hooks';
import { startFixtures, scenarios as allScenarios } from './fixtures.mjs';

const args = Object.fromEntries(process.argv.slice(2).reduce((pairs, value, index, list) => (value.startsWith('--') ? [...pairs, [value.slice(2), list[index + 1]]] : pairs), []));
const runtimeDir = path.resolve(args.runtime ?? new URL('../..', import.meta.url).pathname);
const paneMode = args.pane ?? 'after';
const rounds = Number(args.rounds ?? 2);
const decodeMs = 8; // Image.decode() of a 1280x800 JPEG in the Studio page
const { createWorker } = await import(pathToFileURL(path.join(runtimeDir, 'src/server.js')).href);
const ui = await import(pathToFileURL(path.resolve(args.ui)).href);
const sleep = ms => new Promise(resolve => setTimeout(resolve, ms));
const quantile = (values, q) => { if (!values.length) return null; const sorted = [...values].sort((a, b) => a - b); return sorted[Math.min(sorted.length - 1, Math.ceil(sorted.length * q) - 1)]; };

// -- worker HTTP client ------------------------------------------------------
function client(base, token, counts) {
  const call = async (method, route, body) => {
    const response = await fetch(base + route, { method, headers: { Authorization: `Bearer ${token}`, ...(body ? { 'Content-Type': 'application/json' } : {}) }, body: body ? JSON.stringify(body) : undefined });
    return response;
  };
  const json = async (method, route, body, kind) => {
    counts[kind] = (counts[kind] ?? 0) + 1;
    const response = await call(method, route, body);
    const value = await response.json();
    if (!response.ok) { counts[`${kind}_${response.status}`] = (counts[`${kind}_${response.status}`] ?? 0) + 1; throw Object.assign(new Error(value.error || `HTTP ${response.status}`), { status: response.status, code: value.code }); }
    return value;
  };
  return {
    call, json,
    state: id => json('GET', `/sessions/${id}/state`, undefined, 'state'),
    async frame(id) {
      counts.frame = (counts.frame ?? 0) + 1;
      const response = await call('GET', `/sessions/${id}/frame`);
      if (!response.ok) { counts[`frame_${response.status}`] = (counts[`frame_${response.status}`] ?? 0) + 1; const value = await response.json(); throw Object.assign(new Error(value.error), { status: response.status, code: value.code }); }
      const bytes = Buffer.from(await response.arrayBuffer());
      // Element selection binds to the picker version when the worker sends one.
      return { bytes: bytes.length, version: response.headers.get('x-browser-pick-version') ?? response.headers.get('x-browser-version') ?? '', identity: response.headers.get('x-browser-frame-identity'),
        context_ref: response.headers.get('x-browser-context-ref'), viewed_tab: response.headers.get('x-browser-viewed-tab') };
    },
    async preview(id, request) {
      const started = performance.now();
      try { const value = await json('POST', `/sessions/${id}/pick/preview`, request, 'preview'); counts.trace?.push([Math.round(started), Math.round(performance.now() - started), value.frame ? 'L' : 'G']); return value; }
      catch (error) { counts.trace?.push([Math.round(started), Math.round(performance.now() - started), `E${error.code ?? error.status}`]); throw error; }
    },
    commit: (id, request) => json('POST', `/sessions/${id}/pick`, request, 'commit'),
  };
}

// -- NativeBrowserPane model (picking only) ----------------------------------
class Pane {
  constructor(api, id, target, onChange) {
    Object.assign(this, { api, id, target, onChange, picking: false, frame: null, frameReady: false, frameIssue: '', pickPointer: undefined,
      picked: null, state: null, readEpoch: 0, urlSequence: 0, timers: new Set(), viewOnly: 0, adoptions: 0 });
    this.picker = ui.createBrowserPicker({
      frame: () => this.pickerFrame(),
      preview: request => this.api.preview(this.id, request),
      commit: request => this.api.commit(this.id, request),
      previewed: preview => { this.picked = preview; this.onChange(); },
      committed: pick => { this.committedPick = pick; this.onChange(); },
      status: () => {},
      error: cause => this.pickError(cause),
      ...(paneMode === 'after' ? { adopt: frame => this.adopt(frame) } : {}),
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
  // Mirrors applyState(): which state changes discard the selection frame.
  applyState(next) {
    const previous = this.state; this.state = next;
    if (!previous) return;
    const changed = next.frame_identity !== previous.frame_identity || next.generation !== previous.generation || next.control_epoch !== previous.control_epoch ||
      next.viewport.width !== previous.viewport.width || next.viewport.height !== previous.viewport.height || (this.picking && next.document_version !== previous.document_version) ||
      (paneMode === 'before' && this.picking && this.frame?.version && next.version && next.version !== this.frame.version);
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
      this.frame = { url: `blob:${++this.urlSequence}`, version: frame.version, identity: frame.identity, viewport: { ...next.viewport } };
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
  // "after": a preview certified on a newer screenshot. Decode it, then
  // install the pixels and their version together, as the Vue pane does.
  async adopt(frame) {
    const epoch = this.readEpoch;
    await sleep(decodeMs + 2);
    if (this.closed || !this.picking || epoch !== this.readEpoch || !this.frame || frame.identity !== this.frame.identity) return null;
    this.adoptions++;
    // The pane swaps pixels and version together, waits for the <img> load
    // (modelled by the 2 ms above) and does not query the same point again.
    this.frame = { url: `blob:${++this.urlSequence}`, version: frame.version, identity: frame.identity, viewport: { ...this.frame.viewport } };
    this.frameIssue = ''; this.frameReady = true;
    return this.pickerFrame();
  }
  pickError(cause) {
    if (this.closed || !this.picking) return;
    if (cause?.code === 'PICK_OBSERVATION_PENDING') return;
    if (cause?.status === 409 && (paneMode === 'before' || cause.code === 'PICK_FRAME_STALE')) void this.refresh();
  }
  queuePick(point) {
    this.pickPointer = point;
    if (!this.pickerFrame()) { this.picker.invalidate(); return; }
    this.picker.hover(point);
  }
  async start() {
    this.picking = true; this.frameReady = false;
    this.poll = setInterval(async () => {
      try { const next = await this.api.state(this.id); const text = JSON.stringify(next); if (text !== this.lastPush) { this.lastPush = text; this.applyState(next); } } catch {}
    }, 300);
    await this.refresh();
  }
}

// -- scenario runner -----------------------------------------------------------
async function targetsFor(browser, url) {
  const context = await browser.newContext({ viewport: { width: 1280, height: 800 }, deviceScaleFactor: 1 });
  try {
    const page = await context.newPage();
    await page.goto(url, { waitUntil: 'load' });
    await sleep(300);
    return await page.evaluate(() => {
      const box = el => { const r = el.getBoundingClientRect(); return { x: r.x, y: r.y, width: r.width, height: r.height }; };
      const pick = (selector, label) => [...document.querySelectorAll(selector)].map((el, index) => ({ label: `${label}${index}`, rect: box(el) }));
      const visible = item => item.rect.width > 4 && item.rect.height > 4 && item.rect.y + item.rect.height < 740 && item.rect.y > 0;
      return [...pick('[data-target] button', 'card'), ...pick('header nav a', 'nav'), ...pick('aside ol a', 'list').slice(0, 4)].filter(visible);
    });
  } finally { await context.close(); }
}

async function runScenario(browser, base, token, fixtures, name, round) {
  const counts = {}, api = client(base, token, counts), id = `lat-${name}-${round}-${Date.now()}`;
  const url = fixtures.url(name);
  const targets = await targetsFor(browser, url);
  await api.json('PUT', `/sessions/${id}`, {}, 'session');
  const result = { scenario: name, round, samples: [], misses: 0, wrong: 0 };
  let pane;
  try {
    const navigated = await api.json('POST', `/sessions/${id}/execute`, { op_id: `nav-${id}`, action: 'navigate', url }, 'execute');
    if (!navigated.ok) throw new Error(`navigation failed: ${navigated.error}`);
    await sleep(1500);
    const state = await api.state(id);
    const target = { context_ref: state.context_ref, tab_id: state.viewed_tab || state.active_tab };
    let notify = () => {};
    pane = new Pane(api, id, target, () => notify());
    const entered = performance.now();
    await pane.start();
    // First usable frame: either pickable or explicitly view-only.
    const ready = performance.now() + 4000;
    while (performance.now() < ready && !pane.pickerFrame() && !pane.frameIssue) await sleep(5);
    result.first_frame_ms = Math.round(performance.now() - entered);
    result.first_frame = pane.pickerFrame() ? 'pickable' : pane.frameIssue || 'none';
    let previous = { x: 640, y: 400 };
    for (const item of targets) {
      const goal = { x: item.rect.x + item.rect.width / 2, y: item.rect.y + item.rect.height / 2 };
      // Approach at 60 Hz to a point 6 px outside the target's left edge,
      // then step onto it: the clock starts when the pointer enters the target.
      const edge = { x: Math.max(2, item.rect.x - 6), y: goal.y };
      for (let step = 1; step <= 8; step++) {
        pane.queuePick({ x: previous.x + (edge.x - previous.x) * step / 8, y: previous.y + (edge.y - previous.y) * step / 8 });
        await sleep(16);
      }
      const started = performance.now();
      if (args.trace) counts.trace = [];
      let flagged = false;
      const shown = new Promise(resolve => {
        const test = () => {
          const rect = pane.pickRect();
          if (!rect) return;
          const same = ['x', 'y', 'width', 'height'].every(key => Math.abs(rect[key] - item.rect[key]) < 0.6);
          // A container box (for example the card around a button) can stay
          // visible until the button's own preview arrives; that is not an
          // error. A box that does not contain the pointer would be.
          if (same) resolve(performance.now() - started);
          else if (!flagged && !(rect.x <= goal.x + 0.5 && rect.y <= goal.y + 0.5 && rect.x + rect.width >= goal.x - 0.5 && rect.y + rect.height >= goal.y - 0.5)) { flagged = true; result.wrong++; }
        };
        notify = test;
        pane.queuePick(goal); test();
      });
      const value = await Promise.race([shown, sleep(3000).then(() => null)]);
      notify = () => {};
      if (value === null) result.misses++;
      else result.samples.push(Math.round(value * 10) / 10);
      if (args.trace) { (result.traces ??= []).push({ label: item.label, ms: value, requests: counts.trace.map(([at, ms, kind]) => [at - Math.round(started), ms, kind]) }); delete counts.trace; }
      previous = goal;
      await sleep(120);
    }
    result.view_only = pane.viewOnly; result.adoptions = pane.adoptions;
  } catch (error) { result.error = String(error.message).slice(0, 300); }
  finally {
    pane?.close();
    await api.call('DELETE', `/sessions/${id}`).catch(() => {});
  }
  result.targets = targets.length;
  result.requests = counts;
  return result;
}

const fixtures = await startFixtures();
const browser = await chromium.launch({ headless: true, args: ['--site-per-process'] });
const token = `latency-${Math.random().toString(16).slice(2)}`;
const worker = await createWorker({ token, browser, settleMs: 0, actionTimeout: 4000 });
const base = `http://127.0.0.1:${(await worker.listen(0)).port}`;
const names = args.scenarios ? args.scenarios.split(',') : Object.keys(allScenarios);
const report = { runtime: runtimeDir, pane: paneMode, ui: path.resolve(args.ui), started: new Date().toISOString(), scenarios: {} };
try {
  for (const name of names) {
    const runs = [];
    for (let round = 0; round < rounds; round++) runs.push(await runScenario(browser, base, token, fixtures, name, round));
    const samples = runs.flatMap(run => run.samples), targets = runs.reduce((sum, run) => sum + (run.targets ?? 0), 0);
    const summary = { shown: samples.length, targets, misses: runs.reduce((s, r) => s + r.misses, 0), wrong: runs.reduce((s, r) => s + r.wrong, 0),
      p50_ms: quantile(samples, 0.5), p95_ms: quantile(samples, 0.95), max_ms: samples.length ? Math.max(...samples) : null,
      first_frame: runs.map(run => `${run.first_frame}@${run.first_frame_ms}ms`), view_only: runs.reduce((s, r) => s + (r.view_only ?? 0), 0),
      adoptions: runs.reduce((s, r) => s + (r.adoptions ?? 0), 0), errors: runs.filter(run => run.error).map(run => run.error),
      requests: runs.reduce((sum, run) => { for (const [key, value] of Object.entries(run.requests)) sum[key] = (sum[key] ?? 0) + value; return sum; }, {}) };
    report.scenarios[name] = { summary, runs };
    console.log(name.padEnd(9), JSON.stringify(summary));
  }
} finally {
  await worker.close(); await browser.close(); await fixtures.close();
  if (args.out) await writeFile(args.out, JSON.stringify(report, null, 2) + '\n');
}
