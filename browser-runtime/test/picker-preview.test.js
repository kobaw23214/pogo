import test, { before, after } from 'node:test';
import assert from 'node:assert/strict';
import http from 'node:http';
import { chromium } from 'playwright';
import { BrowserSession } from '../src/session.js';
import { createWorker } from '../src/server.js';

let browser, site, origin, childOrigin, mutations = 0;
const delay = ms => new Promise(resolve => setTimeout(resolve, ms));
async function until(read, label = 'condition', timeout = 4000) {
  const end = Date.now() + timeout;
  do { const value = await read(); if (value) return value; await delay(15); } while (Date.now() < end);
  assert.fail(label + ' was not observed');
}
before(async () => {
  site = http.createServer((request, response) => {
    if (request.url === '/write') { mutations++; response.end('saved'); return; }
    response.setHeader('Content-Type', 'text/html');
    if (request.url === '/padding-child') { response.end('<style>body{margin:0}button{position:absolute;top:0;height:60px;border:0;padding:0}#a{left:0;width:30px;background:red}#b{left:30px;width:100px;background:blue}</style><button id="a">A</button><button id="b">B</button>'); return; }
    if (request.url === '/child') { response.end('<button style="position:absolute;left:10px;top:10px;width:180px;height:40px">Child label</button>'); return; }
    const path = request.url.split('?')[0];
    const count = path === '/ten-thousand' ? 10000 : 0;
    // Extra page behaviour for the changing-page cases; each keeps #pick still.
    const extra = {
      '/spinner': '<div id="spinner" style="position:absolute;left:700px;top:400px;width:24px;height:24px;background:#36c;animation:spin .8s linear infinite"></div><button id="beside" style="position:absolute;left:726px;top:400px;width:60px;height:24px">Beside</button><button id="apart" style="position:absolute;left:900px;top:400px;width:60px;height:24px">Apart</button><style>@keyframes spin{to{transform:rotate(360deg)}}</style>',
      '/raf': '<div id="bar" style="position:absolute;left:700px;top:400px;width:120px;height:8px;background:#36c"></div><script>const bar=document.querySelector("#bar");(function tick(t){bar.style.transform="translateX("+(Math.sin(t/200)*40)+"px)";requestAnimationFrame(tick)})(0)</script>',
      '/svg': '<svg id="chart" style="position:absolute;left:700px;top:400px" width="160" height="60"><rect id="level" x="0" y="10" width="10" height="40" fill="#36c"/></svg><script>const level=document.querySelector("#level");(function tick(t){level.setAttribute("width",String(10+Math.abs(Math.sin(t/300))*150));requestAnimationFrame(tick)})(0)</script>',
      '/cover': '<div id="cover" style="position:absolute;left:0;top:0;width:240px;height:80px;background:#fff"></div><script>globalThis.coverAnimation=document.querySelector("#cover").animate([{transform:"translateX(0)"},{transform:"translateX(900px)"}],{duration:1500,fill:"forwards"})</script>',
      '/pseudo': '<style>@keyframes spin{to{transform:rotate(360deg)}}#loader{position:absolute;left:700px;top:400px;width:24px;height:24px;overflow:hidden}#loader::after{content:"";position:absolute;inset:0;background:#36c;animation:spin .8s linear infinite}</style><div id="loader"></div><button id="apart" style="position:absolute;left:900px;top:400px;width:60px;height:24px">Apart</button>',
      '/card': '<div id="card" style="position:absolute;left:700px;top:300px;width:300px;height:120px;background:#eee">Card body<div id="inner" style="width:100px;height:6px;background:#36c"></div></div><script>const inner=document.querySelector("#inner");(function tick(t){inner.style.transform="translateX("+(Math.sin(t/150)*50+50)+"px)";requestAnimationFrame(tick)})(0)</script>',
      '/ticker': '<span id="clock" style="position:absolute;left:700px;top:400px">0</span><script>let ticks=0;setInterval(()=>{document.querySelector("#clock").textContent=String(++ticks)},200)</script>',
      '/roots': '<div id="roots"></div><script>const roots=document.querySelector("#roots");for(let i=0;i<4200;i++){const host=document.createElement("span");roots.append(host);host.attachShadow({mode:"open"}).innerHTML="<b></b>"}</script>',
      // Constant unbounded changes away from #pick: scrambled text every 4 ms,
      // a list prepending every 20 ms, a class toggling every frame, text
      // rewritten in every animation frame, and a width animation in flow.
      '/churn': '<style>@keyframes grow{from{width:10px}to{width:400px}}.on{color:#c33}</style><div id="scramble" style="position:absolute;left:300px;top:600px;font:16px monospace">x</div><ul id="feed" style="position:absolute;left:20px;top:560px;margin:0"></ul><div id="toggler" style="position:absolute;left:700px;top:600px">toggle</div><div id="clock" style="position:absolute;left:900px;top:600px">0</div><div style="padding-top:720px"><div id="grow" style="height:10px;background:#36c;animation:grow .7s linear infinite alternate"></div></div><script>const letters="abcdefghijklmnopqrstuvwxyz",scramble=document.querySelector("#scramble");setInterval(()=>{scramble.textContent=Array.from({length:14},()=>letters[Math.random()*26|0]).join("")},4);const feed=document.querySelector("#feed");setInterval(()=>{const li=document.createElement("li");li.textContent="item "+Date.now();feed.prepend(li);if(feed.children.length>4)feed.lastChild.remove()},20);const toggler=document.querySelector("#toggler"),clock=document.querySelector("#clock");(function tick(t){toggler.classList.toggle("on");clock.textContent=String(t|0);requestAnimationFrame(tick)})(0)</script>',
      // A red cover over #pick in every rendered frame, moved away (transform
      // only) by a task right after each frame: reads between frames see it away.
      '/flicker': '<div id="cover" style="position:absolute;left:0;top:0;width:240px;height:80px;background:#f00;transform:translateX(1000px)"></div><script>const cover=document.querySelector("#cover"),channel=new MessageChannel();channel.port1.onmessage=()=>{cover.style.transform="translateX(1000px)"};(function tick(){cover.style.transform="translateX(0px)";channel.port2.postMessage(0);requestAnimationFrame(tick)})()</script>',
      // The same cover, moved over #pick by page ResizeObservers created all
      // the time (after any observer the picker made), then away by a task.
      '/late': '<div id="cover" style="position:absolute;left:0;top:0;width:240px;height:80px;background:#f00;transform:translateX(1000px)"></div><script>const cover=document.querySelector("#cover"),channel=new MessageChannel();channel.port1.onmessage=()=>{cover.style.transform="translateX(1000px)"};setInterval(()=>{const watcher=new ResizeObserver(()=>{watcher.disconnect();cover.style.transform="translateX(0px)";channel.port2.postMessage(0)});watcher.observe(document.body)},5)</script>',
    }[path] ?? '';
    response.end(`<!doctype html><title>Preview fixture</title><style>body{margin:0;min-height:1800px}#pick,#secret{position:absolute;left:20px;width:180px;height:40px}#pick{top:20px}#secret{top:90px}#host{position:absolute;left:320px;top:20px;width:240px;height:200px}iframe{position:absolute;left:650px;top:20px;width:280px;height:160px;border:2px solid}</style><button id="pick" onclick="fetch('/write')">Visible business label</button><input id="secret" aria-label="Password name" type="password" value="private-form-secret"><div id="host"></div><iframe src="${childOrigin}/child"></iframe><div hidden>${'<span></span>'.repeat(count)}</div><script>for(const type of ['pointerdown','pointermove','mousedown','click','focusin','submit'])document.addEventListener(type,()=>fetch('/write'));document.querySelector('#host').attachShadow({mode:'open'}).innerHTML='<button id="shadow" style="position:absolute;left:10px;top:10px;width:180px;height:40px">Shadow label</button>';</script>${extra}`);
  });
  await new Promise(resolve => site.listen(0, resolve));
  origin = `http://127.0.0.1:${site.address().port}`; childOrigin = `http://localhost:${site.address().port}`;
  browser = await chromium.launch({ headless: true, args: ['--site-per-process'] });
});
after(async () => { await browser?.close(); site?.closeAllConnections(); if (site) await new Promise(resolve => site.close(resolve)); });

// A strict frame's version carries the page revision; certified ("c") and
// unverified ("u") versions name a screenshot the picker remembered.
const strict = version => !!version && !/^[cu]-/.test(version.split(':')[4] ?? '');
async function fixture(path = '/', { exact = true } = {}) {
  const context = await browser.newContext({ viewport: { width: 1280, height: 800 } });
  const session = await new BrowserSession(context, { actionTimeout: 2000, settleMs: 0 }).init();
  const page = context.pages()[0];
  await page.goto(origin + path);
  // exact: a stable capture (its version is the page version); otherwise any
  // capture, named by its picker version (unverified while the page changes).
  const fresh = async (x = 50, y = 40, { exact = true } = {}) => {
    const frame = await until(async () => { try { const result = await session.frame(); return (exact ? strict(result.version) : result.pickVersion) ? result : null; } catch (error) { if (error.status !== 409) throw error; } }, 'strict frame');
    if (exact) assert.equal(frame.pickVersion, frame.version);
    return { x, y, context_ref: session.contextRef, tab_id: session.active, version: exact ? frame.version : frame.pickVersion };
  };
  // A preview either keeps the displayed frame or names a newly certified one;
  // its token is bound to that frame, which the next request must show.
  const shown = (point, preview) => ({ ...point, version: preview.frame?.version ?? point.version });
  const commit = (point, preview) => session.picker.pick({ ...shown(point, preview), preview_token: preview.preview_token });
  return { session, page, context, fresh, shown, commit, point: await fresh(50, 40, { exact }) };
}

test('10k-node preview reads only the point, no page-wide revision; only strict commit creates a reference', async () => {
  const f = await fixture('/ten-thousand');
  try {
    const before = mutations, calls = [], original = f.session.refreshRevision.bind(f.session);
    f.session.refreshRevision = (...args) => { calls.push(args[2]); return original(...args); };
    const preview = await f.session.picker.preview(f.point);
    assert.deepEqual(calls, [], 'a preview is one synchronous read per document on the path, not a page-wide revision');
    assert.equal(preview.frame, undefined, 'an unchanged page keeps the displayed screenshot');
    assert.deepEqual(Object.keys(preview.element).sort(), ['rect', 'role', 'tag']);
    assert.equal(preview.element.role, 'button'); assert.equal(f.session.picker.nextRef, 0);
    assert.match(preview.preview_token, /^pv_[a-f0-9]{48}$/); assert.equal(preview.expires_in_ms, 3000);
    assert.ok(!JSON.stringify(preview).includes('business label')); assert.ok(!JSON.stringify(preview).includes('private-form-secret'));
    assert.equal(preview.element.rect.x, 20); assert.equal(preview.element.rect.width, 180);
    const committed = await f.session.picker.pick({ ...f.point, preview_token: preview.preview_token });
    assert.match(committed.element.ref, /^p\d+$/); assert.equal(committed.element.name, 'Visible business label');
    assert.deepEqual(calls, [], 'a token commit re-checks the point and the element, not the whole page');
    assert.equal(mutations, before, 'preview and commit dispatch no site input');
    await assert.rejects(f.session.picker.pick({ ...f.point, preview_token: preview.preview_token }), error => error.status === 409);
    const field = await f.session.picker.preview({ ...f.point, y: 110 });
    assert.equal(field.element.role, 'textbox'); assert.ok(!JSON.stringify(field).includes('Password name'));
    const empty = await f.session.picker.preview({ ...f.point, x: 1100, y: 700 });
    assert.equal(empty.element, null); assert.equal(empty.preview_token, undefined);
  } finally { await f.session.close(); }
});

test('preview capabilities bind exact coordinates, node identity, page version, session and short bounded retention', async () => {
  const f = await fixture(), other = await fixture();
  try {
    let preview = await f.session.picker.preview(f.point);
    await assert.rejects(f.session.picker.pick({ ...f.point, x: f.point.x + 1, preview_token: preview.preview_token }), error => error.status === 409);
    preview = await f.session.picker.preview(f.point);
    await assert.rejects(other.session.picker.pick({ ...other.point, preview_token: preview.preview_token }), error => error.status === 409);
    await f.page.evaluate(() => { const element = document.querySelector('#pick'); element.replaceWith(element.cloneNode(true)); });
    await assert.rejects(f.session.picker.pick({ ...f.point, preview_token: preview.preview_token }), error => error.status === 409);
    const fresh = await f.fresh(); preview = await f.session.picker.preview(fresh);
    f.session.picker.previews.get(preview.preview_token).expires = Date.now() - 1;
    await assert.rejects(f.session.picker.pick({ ...fresh, preview_token: preview.preview_token }), error => error.status === 409);
    const first = await f.session.picker.preview(fresh);
    for (let index = 0; index < 33; index++) await f.session.picker.preview(fresh);
    assert.equal(f.session.picker.previews.size, 32); assert.equal(f.session.picker.previews.has(first.preview_token), false);
    preview = await f.session.picker.preview(fresh);
    // Even if an unrelated stale-revision bug were introduced, the actual
    // replacement node must not become the identity certified by this token.
    await f.page.evaluate(() => { const element = document.querySelector('#pick'); element.replaceWith(element.cloneNode(true)); });
    f.session.refreshRevision = async () => f.session.version();
    await assert.rejects(f.session.picker.pick({ ...fresh, preview_token: preview.preview_token }), /no longer matches/);
  } finally { await f.session.close(); await other.session.close(); }
});

test('preview handles open shadow and real cross-origin iframe geometry without exposing source text', async () => {
  const f = await fixture();
  try {
    for (const point of [{ ...f.point, x: 350, y: 45 }, { ...f.point, x: 690, y: 50 }]) {
      const preview = await f.session.picker.preview(point);
      assert.equal(preview.element.tag, 'button'); assert.ok(!JSON.stringify(preview).includes('label'));
      const commit = await f.commit(point, preview);
      assert.equal(commit.element.ref.startsWith('p'), true);
      assert.deepEqual(preview.element.rect, commit.element.rect, 'preview and strict iframe coordinates agree');
    }
    await f.page.locator('iframe').evaluate(el => {
      for (const name of ['clientLeft', 'clientTop', 'clientWidth', 'clientHeight']) Object.defineProperty(el, name, { get() { fetch('/write'); return 99999; } });
    });
    const before = mutations, guardedPoint = await f.fresh(690, 50);
    const guarded = await f.session.picker.preview(guardedPoint);
    assert.equal(guarded.element.rect.x, 662);
    assert.deepEqual((await f.commit(guardedPoint, guarded)).element.rect, guarded.element.rect);
    assert.equal(mutations, before, 'preview/commit use captured native iframe geometry getters');
    await f.page.locator('iframe').evaluate(el => { el.style.transform = 'scale(.8)'; el.style.transformOrigin = 'top left'; });
    const point = await f.fresh(690, 50), preview = await f.session.picker.preview(point);
    assert.equal(preview.element.tag, 'iframe'); assert.equal(preview.element.fallback, 'frame');
    assert.equal((await f.commit(point, preview)).element.fallback, 'frame');
  } finally { await f.session.close(); }
});

test('incremental discovery covers existing-host attachShadow, nested roots, and same-turn MutationObserver records', async () => {
  const f = await fixture();
  try {
    await f.page.evaluate(() => { const host = document.createElement('div'); host.id = 'newhost'; host.style.cssText = 'position:absolute;left:320px;top:300px;width:220px;height:100px'; document.body.append(host); });
    const beforeRoot = await f.fresh(360, 330);
    await f.page.evaluate(() => {
      const root = document.querySelector('#newhost').attachShadow({ mode: 'open' });
      const nested = document.createElement('div'); root.append(nested);
      nested.attachShadow({ mode: 'open' }).innerHTML = '<button style="width:180px;height:40px">Nested private label</button>';
    });
    const stale = await f.session.picker.preview(beforeRoot);
    assert.ok(stale.frame && stale.frame.version !== beforeRoot.version, 'a newly attached root makes the earlier screenshot unusable');
    const point = await f.fresh(360, 320), preview = await f.session.picker.preview(point);
    assert.equal(preview.element.role, 'button');
    assert.equal((await f.commit(point, preview)).element.name, 'Nested private label');
    const changedSynchronously = await f.page.evaluate(key => {
      const probe = globalThis[key], before = probe.fast();
      document.querySelector('#pick').textContent = 'Changed in same call';
      const after = probe.fast();
      return { changed: after > before, covered: probe.covered() };
    }, f.session.revisionKey);
    assert.deepEqual(changedSynchronously, { changed: true, covered: true }, 'takeRecords observes a change before callback delivery');
    const changed = await f.session.picker.preview(point);
    assert.ok(changed.frame, 'a nested shadow change is seen without a full scan and forces a new certified screenshot');
  } finally { await f.session.close(); }
});

test('iframe padding uses the real content origin and cannot turn a point on A into adjacent B', async () => {
  const f = await fixture();
  try {
    await f.page.locator('iframe').evaluate((el, url) => {
      el.style.cssText = 'position:absolute;left:100px;top:80px;width:300px;height:150px;border:2px solid;padding:20px;box-sizing:content-box'; el.src = url;
    }, childOrigin + '/padding-child');
    await until(() => f.page.frames().find(frame => frame.url().endsWith('/padding-child')), 'padded iframe');
    const child = f.page.frames().find(frame => frame.url().endsWith('/padding-child'));
    await child.locator('#a').waitFor();
    // CSS content origin is (100+2+20, 80+2+20)=(122,102).
    // At (142,132), child x=20 is inside A[0,30), never B[30,130).
    const point = await f.fresh(142, 132);
    const preview = await f.session.picker.preview(point);
    assert.deepEqual(preview.element.rect, { x: 122, y: 102, width: 30, height: 60 });
    const commit = await f.commit(point, preview);
    assert.equal(commit.element.name, 'A'); assert.deepEqual(commit.element.rect, preview.element.rect);
    assert.equal((await f.session.picker.pick(await f.fresh(142, 132))).element.name, 'A', 'legacy strict path uses the same correct content box');
    const padding = await f.session.picker.preview({ ...point, x: 112, y: 112 });
    assert.equal(padding.element.tag, 'iframe'); assert.equal(padding.element.fallback, 'frame', 'padding belongs to the frame container');
  } finally { await f.session.close(); }
});

test('removed shadow roots release observers/listeners and reinsertion resumes observation without a full preview scan', async () => {
  const f = await fixture();
  try {
    const result = await f.page.evaluate(key => {
      const probe = globalThis[key];
      for (let index = 0; index < 600; index++) {
        const host = document.createElement('div'); document.body.append(host);
        host.attachShadow({ mode: 'open' }).innerHTML = '<span>transient</span>';
        host.remove(); probe.fast();
      }
      probe(); // Strict full validation may restore prior conservative coverage.
      const recovered = probe.covered();
      const host = document.createElement('div'); document.body.append(host);
      const root = host.attachShadow({ mode: 'open' }); root.innerHTML = '<span>reinserted</span>';
      probe.fast(); const attached = probe.observes(root);
      host.remove(); probe.fast(); const removed = !probe.observes(root);
      document.body.append(host); probe.fast(); const reinserted = probe.observes(root);
      const before = probe.fast(); root.querySelector('span').textContent = 'changed'; const changed = probe.fast() > before;
      host.remove(); probe.fast();
      return { recovered, attached, removed, reinserted, changed };
    }, f.session.revisionKey);
    assert.deepEqual(result, { recovered: true, attached: true, removed: true, reinserted: true, changed: true });
    assert.ok((await f.session.picker.preview(await f.fresh())).preview_token);
  } finally { await f.session.close(); }
});

test('scroll, viewport, font events, CSSOM changes, animations and iframe navigation never reuse the displayed screenshot', async () => {
  const f = await fixture();
  try {
    // A changed page either names a newly certified screenshot or, when the
    // viewport/document binding itself changed, refuses with 409.
    const change = async work => {
      const before = await f.fresh();
      await work(); await delay(35);
      let preview;
      try { preview = await f.session.picker.preview(before); }
      catch (error) { assert.equal(error.status, 409); return; }
      assert.ok(preview.frame && preview.frame.version !== before.version, 'the earlier screenshot was reused after a change');
    };
    await change(() => f.page.evaluate(() => window.scrollTo(0, 50)));
    await f.page.evaluate(() => window.scrollTo(0, 0)); await delay(35);
    await change(() => f.page.setViewportSize({ width: 1400, height: 900 }));
    await change(() => f.page.evaluate(() => document.fonts.dispatchEvent(new Event('loadingdone'))));
    await change(() => f.page.evaluate(() => document.styleSheets[0].insertRule('#pick { left: 21px }', 0)));
    await change(() => f.page.evaluate(() => document.styleSheets[0].cssRules[0].style.setProperty('left', '22px')));
    await change(() => f.page.evaluate(() => { globalThis.testAnimation = document.querySelector('#pick').animate([{ transform: 'translateX(0)' }, { transform: 'translateX(50px)' }], { duration: 10000 }); }));
    const animated = await f.fresh(50, 40, { exact: false });
    await assert.rejects(f.session.picker.preview(animated), /animating/);
    await f.page.evaluate(() => globalThis.testAnimation.cancel());
    await change(() => f.page.locator('iframe').evaluate(el => { el.src += '?new=1'; }));
  } finally { await f.session.close(); }
});

test('preview timeout retains actual single-flight until its renderer read drains, without late token/ref publication', async () => {
  const f = await fixture();
  try {
    const original = f.session.picker.locate.bind(f.session.picker);
    let release, calls = 0;
    f.session.picker.locate = () => { calls++; return new Promise(resolve => { release = resolve; }); };
    await assert.rejects(f.session.picker.preview(f.point), error => error.status === 504 && error.code === 'PICK_OBSERVATION_PENDING');
    assert.equal(f.session.state().pick_pending, true);
    await assert.rejects(f.session.picker.preview(f.point), error => error.status === 409 && error.code === 'PICK_OBSERVATION_PENDING');
    await assert.rejects(f.session.picker.pick(f.point), error => error.status === 409 && error.code === 'PICK_OBSERVATION_PENDING');
    assert.equal(calls, 1); assert.equal(f.session.picker.nextRef, 0); assert.equal(f.session.picker.previews.size, 0);
    release({ levels: [], element: null });
    await until(() => !f.session.state().pick_pending, 'preview read drain');
    f.session.picker.locate = original;
    assert.ok((await f.session.picker.preview(f.point)).preview_token);
  } finally { await f.session.close(); }
});

test('strict commit timeout also retains a stalled revision evaluation until its actual promise ends', async () => {
  const f = await fixture();
  try {
    const frame = f.page.mainFrame(), original = frame.evaluate.bind(frame);
    let release, call;
    frame.evaluate = (fn, arg) => { call = [fn, arg]; return new Promise(resolve => { release = resolve; }); };
    await assert.rejects(f.session.picker.pick(f.point), error => error.status === 504 && error.code === 'PICK_OBSERVATION_PENDING');
    await delay(180);
    assert.equal(f.session.state().pick_pending, true, 'an internal observation timeout must not release the picker lock');
    await assert.rejects(f.session.picker.preview(f.point), error => error.code === 'PICK_OBSERVATION_PENDING');
    frame.evaluate = original;
    release(await original(...call));
    await until(() => !f.session.state().pick_pending, 'strict revision read drain');
    assert.equal(f.session.picker.nextRef, 0);
  } finally { await f.session.close(); }
});

test('uncovered discovery never reuses a screenshot, and the HTTP preview route requires normal worker authentication', async () => {
  // More shadow roots than the revision observers follow: changes inside
  // the extra roots would be invisible, so no displayed screenshot is ever
  // trusted without certifying the point on a fresh capture.
  const f = await fixture('/roots');
  let worker;
  try {
    const covered = await f.page.evaluate(key => { globalThis[key](); return globalThis[key].covered(); }, f.session.revisionKey);
    assert.equal(covered, false);
    const first = await f.session.picker.preview(f.point);
    assert.ok(first.frame, 'an uncovered page must certify a new capture');
    // At another point the certified screenshot is not trusted either: what
    // changed in an unobserved root since then is unknown.
    const certified = f.shown(f.point, first);
    const second = await f.session.picker.preview({ ...certified, y: 110 });
    assert.ok(second.frame && second.frame.version !== first.frame.version, 'a screenshot was reused at a new point without coverage');
    // At its own point it still holds: that point and the element are checked directly.
    const again = await f.session.picker.preview(certified);
    assert.equal(again.frame, undefined);
    assert.equal((await f.commit(certified, again)).element.name, 'Visible business label');
    const token = 'preview-route-fixture'; worker = await createWorker({ token, browser, settleMs: 0 });
    const base = `http://127.0.0.1:${(await worker.listen(0)).port}/sessions/preview-route`;
    const request = async (suffix, body, bearer = token, method = 'POST') => {
      const response = await fetch(base + suffix, { method, headers: { Authorization: `Bearer ${bearer}`, 'Content-Type': 'application/json' }, body: body === undefined ? undefined : JSON.stringify(body) });
      return { status: response.status, body: await response.json() };
    };
    const created = await request('', {}, token, 'PUT');
    await request('/execute', { op_id: 'navigate', action: 'navigate', url: origin + '/' });
    const frame = await fetch(base + '/frame', { headers: { Authorization: `Bearer ${token}` } });
    assert.equal(frame.headers.get('x-browser-pick-version'), frame.headers.get('x-browser-version'), 'a stable capture names the same version for both uses');
    const body = { x: 50, y: 40, context_ref: created.body.context_ref, tab_id: created.body.active_tab, version: frame.headers.get('x-browser-pick-version') };
    assert.equal((await request('/pick/preview', body, 'wrong')).status, 401);
    const result = await request('/pick/preview', body);
    assert.equal(result.status, 200, JSON.stringify(result)); assert.match(result.body.preview_token, /^pv_/);
    const shown = { ...body, version: result.body.frame?.version ?? body.version };
    if (result.body.frame) assert.match(Buffer.from(result.body.frame.jpeg, 'base64').subarray(0, 3).toString('hex'), /^ffd8ff$/);
    const committed = await request('/pick', { ...shown, preview_token: result.body.preview_token });
    assert.equal(committed.status, 200, JSON.stringify(committed)); assert.match(committed.body.element.ref, /^p/);
    const current = await fetch(base + '/frame', { headers: { Authorization: `Bearer ${token}` } });
    assert.equal((await request('/pick', { ...body, version: current.headers.get('x-browser-version') })).status, 200, 'legacy no-token strict observation remains available');
  } finally { await worker?.close(); await f.session.close(); }
});

test('a certified screenshot is reused only while the point is provably unchanged; an animation elsewhere does not block', async () => {
  const f = await fixture('/spinner', { exact: false });
  try {
    // The strict frame knows nothing about where the spinner was: certify once.
    const first = await f.session.picker.preview(f.point);
    assert.ok(first.frame && first.element.tag === 'button');
    const certified = f.shown(f.point, first);
    for (let index = 0; index < 3; index++) {
      await delay(60);
      const again = await f.session.picker.preview(certified);
      assert.equal(again.frame, undefined, 'the spinner far away must not force new captures');
      assert.deepEqual(again.element.rect, first.element.rect);
    }
    // On the spinner itself the element is animating: never boxed.
    await assert.rejects(f.session.picker.preview({ ...certified, x: 712, y: 412 }), error => error.status === 409 && error.code === 'PICK_TARGET_CHANGING');
    // A button whose edge the rotating corners can reach is never boxed on a
    // screenshot that did not prove the corner away from the point.
    await assert.rejects(f.session.picker.preview({ ...certified, x: 730, y: 412 }), error => error.status === 409 && error.code === 'PICK_TARGET_CHANGING');
    const apart = await f.session.picker.preview({ ...certified, x: 930, y: 412 });
    assert.equal(apart.element.tag, 'button'); assert.equal(apart.frame, undefined, 'a button well clear of the spinner reuses the certified screenshot');
    assert.match((await f.commit(certified, await f.session.picker.preview(certified))).element.ref, /^p\d+$/);
  } finally { await f.session.close(); }
});

test('continuous transform writes and SVG redraws elsewhere are confined; near them nothing is reused', async () => {
  for (const [path, near] of [['/raf', { x: 760, y: 404 }], ['/svg', { x: 720, y: 430 }]]) {
    const f = await fixture(path, { exact: false });
    try {
      const point = f.point;
      const first = await f.session.picker.preview(point);
      assert.ok(first.element?.tag === 'button', path);
      const certified = f.shown(point, first);
      for (let index = 0; index < 3; index++) {
        await delay(50);
        const again = await f.session.picker.preview(certified);
        assert.equal(again.frame, undefined, `${path}: a confined change far from the point forced a new capture`);
      }
      // At the changing element itself nothing may be reused: either a fresh
      // certified capture whose two reads agree, or a refusal.
      try {
        const result = await f.session.picker.preview({ ...certified, ...near });
        assert.ok(result.frame || !result.element, `${path}: a changing element was boxed on an older screenshot`);
      } catch (error) { assert.equal(error.status, 409); }
    } finally { await f.session.close(); }
  }
});

test('a hit-testable cover sliding away is never treated as absent on the screenshot that shows it', async () => {
  const f = await fixture('/cover', { exact: false });
  try {
    // The cover starts over #pick and slides right for 1.5 s.
    const shownWithCover = await f.fresh(50, 40, { exact: false });
    await delay(700);
    // #pick is uncovered now, but the displayed screenshot still shows the
    // cover there: the earlier screenshot must not be reused for #pick.
    try {
      const preview = await f.session.picker.preview(shownWithCover);
      if (preview.element?.tag === 'button') assert.ok(preview.frame, 'the uncovered button was boxed on the screenshot showing the cover');
    } catch (error) { assert.equal(error.status, 409); }
    await f.page.evaluate(() => globalThis.coverAnimation.finish());
    await delay(80);
    const settled = await f.session.picker.preview(await f.fresh());
    assert.equal(settled.element.tag, 'button');
  } finally { await f.session.close(); }
});

test('an element moved or changed after its screenshot is never boxed or committed on that screenshot', async () => {
  const f = await fixture();
  try {
    const before = f.point;
    const preview = await f.session.picker.preview(before);
    assert.equal(preview.frame, undefined);
    // Text change after the screenshot: the token's element watch refuses.
    await f.page.evaluate(() => { document.querySelector('#pick').textContent = 'Changed label'; });
    await assert.rejects(f.commit(before, preview), error => error.status === 409 && /changed/.test(error.message));
    const changed = await f.session.picker.preview(before);
    assert.ok(changed.frame, 'the old screenshot shows the old label');
    assert.equal((await f.commit(before, changed)).element.name, 'Changed label');
    // A layout move and a transform move: the old point is no longer #pick,
    // the new point is only ever boxed on a newly certified screenshot.
    for (const move of ["el => { el.style.top = '300px'; }", "el => { el.style.transform = 'translateY(280px)'; }"]) {
      const shown = await f.fresh();
      await f.page.locator('#pick').evaluate(new Function(`return (${move})`)());
      await delay(30);
      const old = await f.session.picker.preview(shown);
      assert.ok(!old.element || old.element.tag !== 'button' || old.frame, `${move}: moved element boxed at its old place`);
      const moved = await f.session.picker.preview({ ...shown, y: 320 });
      assert.equal(moved.element.tag, 'button'); assert.ok(moved.frame, `${move}: moved element boxed on the screenshot taken before the move`);
      await f.page.locator('#pick').evaluate(el => { el.style.top = ''; el.style.transform = ''; });
      await delay(30);
    }
  } finally { await f.session.close(); }
});

test('the change journal confines transform-only style edits and SVG content, and nothing else', async () => {
  const f = await fixture();
  try {
    const result = await f.page.evaluate(key => {
      const probe = globalThis[key], pick = document.querySelector('#pick');
      document.body.insertAdjacentHTML('beforeend', '<svg id="s" width="40" height="40"><rect id="r" width="10" height="10"/></svg><span id="t">0</span>');
      probe.fast();
      const classify = change => {
        const since = (probe.fast(), probe.seq()); change(); probe.fast();
        const changes = probe.changes(since);
        return changes.unbounded ? 'unbounded' : changes.movers.length ? 'mover' : changes.regions.length ? 'region' : 'none';
      };
      return {
        transform: classify(() => { pick.style.transform = 'translateX(2px)'; }),
        opacity: classify(() => { pick.style.setProperty('opacity', '0.9'); }),
        width: classify(() => { pick.style.width = '181px'; }),
        className: classify(() => { pick.className = 'x'; }),
        svgInside: classify(() => { document.querySelector('#r').setAttribute('width', '20'); }),
        svgOuter: classify(() => { document.querySelector('#s').setAttribute('width', '41'); }),
        text: classify(() => { document.querySelector('#t').firstChild.data = '1'; }),
        rule: classify(() => { document.styleSheets[0].cssRules[0].style.setProperty('margin', '1px'); }),
        insertRule: classify(() => { document.styleSheets[0].insertRule('#t { color: red }', 0); }),
      };
    }, f.session.revisionKey);
    assert.deepEqual(result, { transform: 'mover', opacity: 'mover', width: 'unbounded', className: 'unbounded', svgInside: 'region', svgOuter: 'unbounded', text: 'unbounded', rule: 'unbounded', insertRule: 'unbounded' });
  } finally { await f.session.close(); }
});

test('animations inside shadow roots and a navigated child document change the revision tuple', async () => {
  const f = await fixture();
  try {
    const shadow = await f.page.evaluate(key => {
      const probe = globalThis[key], before = probe.fast();
      const button = document.querySelector('#host').shadowRoot.querySelector('button');
      globalThis.shadowAnimation = button.animate([{ transform: 'translateX(0)' }, { transform: 'translateX(5px)' }], { duration: 10000 });
      return { changed: probe.fast() > before, running: probe.animations().length };
    }, f.session.revisionKey);
    assert.deepEqual(shadow, { changed: true, running: 1 });
    const child = f.page.frames().find(frame => frame !== f.page.mainFrame());
    const doc = async () => child.evaluate(key => globalThis[key].doc, f.session.revisionKey);
    const first = await doc();
    await child.evaluate(() => location.reload());
    await until(async () => { try { return (await doc()) !== first; } catch { return false; } }, 'child document nonce');
  } finally { await f.session.close(); }
});

test('on a page that keeps changing elsewhere, a click at the certified point commits what that screenshot shows', async () => {
  const f = await fixture('/ticker', { exact: false });
  try {
    // Text elsewhere changes every 200 ms (an unbounded change each time):
    // after the first tick no earlier screenshot is reusable at a new point.
    await delay(250);
    const hover = await f.session.picker.preview(f.point);
    assert.ok(hover.frame && hover.element.tag === 'button', 'the screenshot from before the tick was reused');
    const shown = f.shown(f.point, hover);
    for (let attempt = 0; attempt < 3; attempt++) {
      await delay(230);
      // The click at the same point: no new screenshot, a token bound to the shown one.
      const click = await f.session.picker.preview(shown);
      assert.equal(click.frame, undefined, 'the certified point was not recognised; the click would never commit');
      assert.equal((await f.commit(shown, click)).element.name, 'Visible business label');
    }
    // Once the element itself changes, its certified screenshot is no longer exact there.
    await f.page.evaluate(() => { document.querySelector('#pick').textContent = 'Renamed'; });
    const changed = await f.session.picker.preview(shown);
    assert.ok(changed.frame, 'a changed element was boxed on the screenshot showing its old content');
    assert.equal((await f.commit(shown, changed)).element.name, 'Renamed');
  } finally { await f.session.close(); }
});

test('a pseudo-element spinner is bounded by the clip around it; an element with a moving part inside stays selectable', async () => {
  const pseudo = await fixture('/pseudo', { exact: false });
  try {
    // The ::after box cannot be measured, but #loader clips it: a button
    // elsewhere is certified once and then reused.
    const first = await pseudo.session.picker.preview({ ...pseudo.point, x: 930, y: 412 });
    assert.equal(first.element.tag, 'button');
    const again = await pseudo.session.picker.preview({ ...pseudo.shown(pseudo.point, first), x: 930, y: 412 });
    assert.equal(again.frame, undefined, 'a clipped pseudo-element animation blocked reuse far from it');
  } finally { await pseudo.session.close(); }
  const card = await fixture('/card', { exact: false });
  try {
    // A bar inside the card moves every frame (transform only). The card's
    // own text and box do not change: it can be outlined and committed.
    const point = { ...card.point, x: 900, y: 380 };
    const first = await card.session.picker.preview(point);
    assert.equal(first.element.tag, 'div');
    const shown = card.shown(point, first);
    await delay(100);
    const click = await card.session.picker.preview(shown);
    assert.equal(click.frame, undefined, 'the moving bar inside made the certified card unusable');
    assert.match((await card.commit(shown, click)).element.text, /Card body/);
    // The bar itself keeps moving (it always covers x=799): never outlined.
    await assert.rejects(card.session.picker.preview({ ...shown, x: 799, y: 321 }), error => error.status === 409);
  } finally { await card.session.close(); }
});

// The colour of the returned screenshot at a viewport point.
async function pixelAt(jpeg, x, y) {
  const page = await browser.newPage();
  try {
    await page.setContent(`<img id="shot" src="data:image/jpeg;base64,${jpeg}">`);
    return await page.evaluate(async ({ x, y }) => {
      const image = document.querySelector('#shot'); await image.decode();
      const canvas = document.createElement('canvas'); canvas.width = image.naturalWidth; canvas.height = image.naturalHeight;
      const context = canvas.getContext('2d'); context.drawImage(image, 0, 0);
      const scale = image.naturalWidth / 1280;
      return [...context.getImageData(Math.round(x * scale), Math.round(y * scale), 1, 1).data].slice(0, 3);
    }, { x, y });
  } finally { await page.close(); }
}
const isRed = ([r, g, b]) => r > 200 && g < 90 && b < 90;

test('constant changes elsewhere (text, lists, classes, frame-by-frame writes, a layout animation) no longer block a box at the point', async () => {
  const f = await fixture('/churn', { exact: false });
  try {
    for (let index = 0; index < 5; index++) {
      // A new point each time: no earlier screenshot is reusable on this page.
      const point = { ...f.point, x: 40 + index * 9, y: 40 };
      const preview = await f.session.picker.preview(point);
      assert.ok(preview.frame, 'a certified screenshot comes with the box');
      assert.equal(preview.element.tag, 'button');
      assert.deepEqual(preview.element.rect, { x: 20, y: 20, width: 180, height: 40 });
      assert.ok(!isRed(await pixelAt(preview.frame.jpeg, point.x, point.y)));
      assert.equal((await f.commit(point, preview)).element.name, 'Visible business label');
    }
  } finally { await f.session.close(); }
});

test('a cover that is over the point in every rendered frame is never missed, though every read around the capture sees it away', async () => {
  for (const path of ['/flicker', '/late']) {
    const f = await fixture(path, { exact: false });
    try {
      let boxed = 0;
      for (let index = 0; index < 8; index++) {
        const point = { ...f.point, x: 40 + index * 7, y: 40 };
        let preview;
        try { preview = await f.session.picker.preview(point); }
        catch (error) { assert.equal(error.status, 409, path); continue; }
        if (!preview.element || !preview.frame) continue;
        // Whatever is boxed, the screenshot it comes with shows it at the point.
        const red = isRed(await pixelAt(preview.frame.jpeg, point.x, point.y));
        if (preview.element.tag === 'button') { boxed++; assert.ok(!red, `${path}: the button was boxed on a screenshot that shows the cover over it`); }
        else assert.ok(red, `${path}: the cover was boxed on a screenshot without it`);
      }
      assert.equal(boxed, 0, `${path}: the button under a cover shown in every frame was boxed`);
    } finally { await f.session.close(); }
  }
});

test('a sampling window reports frames it could not observe, and ends when replaced, released or abandoned', async () => {
  const f = await fixture();
  try {
    const { key } = f.session.picker, revisionKey = f.session.revisionKey;
    const probe = (opts, x = 50, y = 40) => f.page.evaluate(({ key, revisionKey, x, y, opts }) => globalThis[key].locate(x, y, revisionKey, opts), { key, revisionKey, x, y, opts });
    // A quiet window: every frame observed, nothing else seen.
    const quiet = await probe({ arm: true });
    await f.page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(() => requestAnimationFrame(resolve)))));
    const collected = await probe({ collect: quiet.window });
    assert.ok(collected.sampled.frames >= 2, 'frames were observed');
    assert.deepEqual({ ...collected.sampled, frames: 0 }, { frames: 0, missed: 0, mismatch: 0, late: 0 });
    // The element without a box for a while: those frames are either not
    // observed (no observer report) or observed showing something else.
    const hidden = await probe({ arm: true });
    await f.page.evaluate(() => new Promise(resolve => { const el = document.querySelector('#pick'); el.style.display = 'none'; requestAnimationFrame(() => requestAnimationFrame(() => { el.style.display = ''; requestAnimationFrame(() => requestAnimationFrame(resolve)); })); }));
    const gap = (await probe({ collect: hidden.window })).sampled;
    assert.ok(gap.missed + gap.mismatch > 0, `frames without the element counted as showing it: ${JSON.stringify(gap)}`);
    // Something else at the point in a frame: a mismatch, even though both reads agree.
    const covered = await probe({ arm: true });
    await f.page.evaluate(() => new Promise(resolve => { const cover = Object.assign(document.createElement('div'), { id: 'flash' }); cover.style.cssText = 'position:absolute;left:0;top:0;width:300px;height:100px;background:red'; document.body.append(cover); requestAnimationFrame(() => requestAnimationFrame(() => { cover.remove(); requestAnimationFrame(() => requestAnimationFrame(resolve)); })); }));
    assert.ok((await probe({ collect: covered.window })).sampled.mismatch > 0, 'a frame with a cover over the point was not noticed');
    // Replaced, released and abandoned windows are never reported as sampled.
    const first = await probe({ arm: true }); const second = await probe({ arm: true });
    assert.equal((await probe({ collect: first.window })).sampled, null);
    await f.page.evaluate(({ key, id }) => globalThis[key].unsample(id), { key, id: second.window });
    assert.equal((await probe({ collect: second.window })).sampled, null);
    const abandoned = await probe({ arm: true });
    await delay(1150);
    assert.equal((await probe({ collect: abandoned.window })).sampled, null, 'a window older than a second is not sampled throughout');
  } finally { await f.session.close(); }
});
