// Is the frame a screenshot shows always one the picker observed? The
// certification in src/picker.js relies on it: the page is observed at the
// point in every frame between the reads that bracket a capture
// (startSampling), so the capture must show one of those frames.
//
// A page writes a frame counter into ten black/white squares from its own
// requestAnimationFrame loop. Through the worker's devtools passthrough this
// script opens the same kind of sampling window as the probe (observation in
// the ResizeObserver phase of each frame, a user-blocking task after it to
// catch late writes), captures the page as the picker does, closes the window
// and decodes the counter from the capture. Page noise: a timer writing text
// every 7 ms and requestAnimationFrame callbacks registered from timers;
// --late also adds page ResizeObservers created after the sampler that write
// in their callbacks (those frames must be reported late).
//
//   POGO_BROWSER_TOKEN=... node frame-sync.mjs --base http://127.0.0.1:17788
//        [--rounds 60] [--late] [--page-host host.docker.internal]
import http from 'node:http';
import { readFileSync } from 'node:fs';
import { chromium } from 'playwright';

const args = Object.fromEntries(process.argv.slice(2).reduce((pairs, value, index, list) => (value.startsWith('--') ? [...pairs, [value.slice(2), list[index + 1]?.startsWith('--') ? '1' : list[index + 1] ?? '1']] : pairs), []));
const base = args.base ?? 'http://127.0.0.1:17788', rounds = Number(args.rounds ?? 60), pageHost = args['page-host'] ?? 'host.docker.internal';
const token = (process.env.POGO_BROWSER_TOKEN ?? readFileSync(args['token-file'], 'utf8')).trim();
const H = { Authorization: `Bearer ${token}`, 'Content-Type': 'application/json' };
const html = `<!doctype html><meta charset=utf-8><style>body{margin:0;background:#fff}#bits{display:flex;gap:4px;padding:8px}#bits i{width:56px;height:56px;background:#fff;border:2px solid #888}</style>
<div id=bits>${'<i></i>'.repeat(10)}</div><div id=late>late</div><div id=churn></div>
<script>
let count = 0; const squares = [...document.querySelectorAll('#bits i')];
(function loop() { count++; for (let b = 0; b < 10; b++) squares[b].style.background = (count >> b) & 1 ? '#000' : '#fff'; window.__count = count; requestAnimationFrame(loop); })();
setInterval(() => requestAnimationFrame(() => { document.getElementById('late').textContent = 'late ' + count; }), 37);
setInterval(() => { document.getElementById('churn').textContent = Math.random().toString(36).slice(2, 8); }, 7);
if (location.search.includes('late')) setInterval(() => { const watcher = new ResizeObserver(() => { watcher.disconnect(); document.getElementById('churn').dataset.ro = String(count); }); watcher.observe(document.body); }, 5);
</script>`;
const arm = `(() => {
  const s = window.__sampler = { frames: [], stop: false, seq: 0 };
  s.mo = new MutationObserver(records => { s.seq += records.length; }); s.mo.observe(document, { subtree: true, childList: true, attributes: true, characterData: true });
  const sequence = () => (s.seq += s.mo.takeRecords().length);
  const post = task => globalThis.scheduler?.postTask ? scheduler.postTask(task, { priority: 'user-blocking' }) : setTimeout(task, 0);
  s.ro = new ResizeObserver(() => { if (s.stop) return; const frame = { count: window.__count, seq: sequence(), post: null }; s.frames.push(frame); post(() => { frame.post = sequence(); }); });
  const tick = () => { if (s.stop) return; s.ro.disconnect(); s.ro.observe(document.documentElement); requestAnimationFrame(tick); };
  requestAnimationFrame(tick);
  return window.__count;
})()`;
const collect = `(() => { const s = window.__sampler; s.stop = true; s.ro.disconnect(); const seq = s.seq += s.mo.takeRecords().length; s.mo.disconnect(); return s.frames.map(f => [f.count, (f.post ?? seq) === f.seq ? 1 : 0]); })()`;
const server = http.createServer((request, response) => { response.setHeader('Content-Type', 'text/html'); response.setHeader('Cache-Control', 'no-store'); response.end(html); });
await new Promise(resolve => server.listen(0, '127.0.0.1', resolve));
const session = `fsync-${Date.now()}`;
const exec = async body => (await fetch(`${base}/sessions/${session}/execute`, { method: 'POST', headers: H, body: JSON.stringify({ op_id: `x-${Date.now()}-${Math.random()}`, ...body }) })).json();
const evaluate = async expression => (await exec({ action: 'devtools', method: 'Runtime.evaluate', params: { expression, returnByValue: true } }))?.data?.result?.result?.value;
const browser = await chromium.launch({ headless: true });
await fetch(`${base}/sessions/${session}`, { method: 'PUT', headers: H, body: '{}' });
const tally = { rounds: 0, captured_in_observed: 0, captured_in_late_frame: 0, captured_elsewhere: 0, frames: 0, late_frames: 0 };
try {
  const navigated = await exec({ action: 'navigate', url: `http://${pageHost}:${server.address().port}/${args.late ? '?late' : ''}` });
  if (!navigated.ok) throw new Error(navigated.error);
  await new Promise(resolve => setTimeout(resolve, 1500));
  const decoder = await browser.newPage();
  for (let round = 0; round < rounds; round++) {
    await evaluate(arm);
    const capture = await exec({ action: 'devtools', method: 'Page.captureScreenshot', params: { format: 'png', fromSurface: true, captureBeyondViewport: false, clip: { x: 0, y: 0, width: 660, height: 76, scale: 1 } } });
    const frames = await evaluate(collect), png = capture?.data?.result?.data;
    if (!png || !frames) continue;
    const captured = await decoder.evaluate(async png => {
      const image = new Image(); image.src = 'data:image/png;base64,' + png; await image.decode();
      const canvas = document.createElement('canvas'); canvas.width = image.naturalWidth; canvas.height = image.naturalHeight;
      const context = canvas.getContext('2d'); context.drawImage(image, 0, 0); const scale = image.naturalWidth / 660; let value = 0;
      for (let bit = 0; bit < 10; bit++) if (context.getImageData(Math.round((38 + 64 * bit) * scale), Math.round(38 * scale), 1, 1).data[0] < 128) value |= 1 << bit;
      return value;
    }, png);
    const hit = frames.find(([count]) => (count & 1023) === captured);
    tally.rounds++; tally.frames += frames.length; tally.late_frames += frames.filter(([, vouched]) => !vouched).length;
    if (!hit) tally.captured_elsewhere++; else if (hit[1]) tally.captured_in_observed++; else tally.captured_in_late_frame++;
  }
} finally {
  await fetch(`${base}/sessions/${session}`, { method: 'DELETE', headers: H }).catch(() => {});
  await browser.close(); server.close();
}
console.log(JSON.stringify(tally));
if (tally.captured_elsewhere) process.exitCode = 1;
