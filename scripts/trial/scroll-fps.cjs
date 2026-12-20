// How smoothly a long conversation scrolls: opens it, waits until it is drawn,
// then scrolls it from the bottom to the top and back with the mouse wheel,
// timing every frame. The numbers to compare before and after "only render
// what is on screen" are the frame times, the long tasks and the DOM size.
//
// Usage: node scroll-fps.cjs <port-base> <workdir> [--session sid] [--cpu 4] [--rounds 2] [--out file.json]
//   --session  the conversation; default the one seed-long.cjs wrote to <workdir>/long-session.json
//   --cpu      slow the page's CPU down this many times (Chromium's CPU throttling), to see
//              what a slower machine sees; default 1
// One headless run on a busy machine is noisy: compare medians of a few runs, same --cpu.
// As a module: measure(page, { cpu, rounds }) on a page already showing the conversation.
const fs = require("fs");
const path = require("path");
const lib = require("./lib.cjs");

const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));
function percentile(sorted, p) { return sorted.length ? sorted[Math.min(sorted.length - 1, Math.floor(p * sorted.length))] : 0; }

/** Waits for the conversation's scrolling box to be drawn and its height to settle; marks it data-e2e-scroller. */
async function drawn(page, ms = 50000) {
  let last = -1; let stable = 0;
  const end = Date.now() + ms;
  while (Date.now() < end && stable < 6) {
    const h = await page.evaluate(() => {
      const main = document.querySelector("main"); if (!main) return 0;
      const boxes = [...main.querySelectorAll("*")].filter((el) => /(auto|scroll)/.test(getComputedStyle(el).overflowY) && el.clientHeight > 200);
      boxes.sort((a, b) => b.scrollHeight - a.scrollHeight);
      for (const old of document.querySelectorAll("[data-e2e-scroller]")) old.removeAttribute("data-e2e-scroller");
      if (boxes[0]) boxes[0].setAttribute("data-e2e-scroller", "");
      return boxes[0] ? boxes[0].scrollHeight : 0;
    }).catch(() => 0);
    stable = h > 2000 && h === last ? stable + 1 : 0; last = h;
    await sleep(250);
  }
  return last;
}

/** Scrolls the drawn conversation top to bottom `rounds` times and times every frame. */
async function measure(page, { cpu = 1, rounds = 2 } = {}) {
  const height = await drawn(page);
  if (height < 2000) throw new Error(`the conversation did not draw a long page (height ${height})`);
  const client = await page.context().newCDPSession(page);
  if (cpu > 1) await client.send("Emulation.setCPUThrottlingRate", { rate: cpu });
  try {
    const box = await page.locator("[data-e2e-scroller]").boundingBox();
    await page.mouse.move(box.x + box.width / 2, box.y + box.height / 2);
    await page.evaluate(() => {
      window.__frames = []; window.__long = [];
      const tick = (t) => { window.__frames.push(t); if (window.__recording) requestAnimationFrame(tick); };
      window.__recording = true; requestAnimationFrame(tick);
      try { new PerformanceObserver((list) => { for (const e of list.getEntries()) window.__long.push(e.duration); }).observe({ type: "longtask", buffered: false }); } catch { /* not supported */ }
    });
    // Up to the top and back down, in wheel steps a person would make. Until
    // the top and the bottom are actually reached, not a count worked out from
    // the height at the start: turns that have never been drawn are measured
    // at a guessed height (content-visibility), so the page grows or shrinks as
    // they are scrolled past. Up to three times the steps the start height needs.
    const steps = Math.ceil(height / 400);
    const position = () => page.locator("[data-e2e-scroller]").evaluate((el) => ({ top: el.scrollTop, gap: el.scrollHeight - el.clientHeight - el.scrollTop }));
    let reachedTop = true; let reachedBottom = true;
    for (let r = 0; r < rounds; r += 1) {
      for (let i = 0; i < steps * 3; i += 1) { await page.mouse.wheel(0, -400); await sleep(16); if (i >= steps - 1 && (await position()).top <= 50) break; }
      await sleep(200); if ((await position()).top > 50) reachedTop = false;
      for (let i = 0; i < steps * 3; i += 1) { await page.mouse.wheel(0, 400); await sleep(16); if (i >= steps - 1 && (await position()).gap <= 50) break; }
      await sleep(200); if ((await position()).gap > 50) reachedBottom = false;
    }
    await sleep(300);
    const sample = await page.evaluate(() => { window.__recording = false; return { frames: window.__frames, long: window.__long }; });
    const dom = await page.evaluate(() => ({ nodes: document.querySelectorAll("*").length, inConversation: document.querySelector("[data-e2e-scroller]").querySelectorAll("*").length }));
    const gaps = []; for (let i = 1; i < sample.frames.length; i += 1) gaps.push(sample.frames[i] - sample.frames[i - 1]);
    const sorted = [...gaps].sort((a, b) => a - b);
    const total = (sample.frames[sample.frames.length - 1] - sample.frames[0]) || 1;
    return {
      cpuThrottle: cpu, rounds, scrollHeight: height, dom, reachedTop, reachedBottom,
      frames: gaps.length, fps: Math.round((gaps.length / total) * 1000 * 10) / 10,
      frameMs: { median: Math.round(percentile(sorted, 0.5) * 10) / 10, p95: Math.round(percentile(sorted, 0.95) * 10) / 10, max: Math.round((sorted[sorted.length - 1] || 0) * 10) / 10 },
      framesOver33ms: gaps.filter((g) => g > 33.4).length, framesOver50ms: gaps.filter((g) => g > 50).length,
      longTasks: sample.long.length, longTaskMs: Math.round(sample.long.reduce((a, b) => a + b, 0)),
    };
  } finally {
    if (cpu > 1) await client.send("Emulation.setCPUThrottlingRate", { rate: 1 }).catch(() => {});
  }
}

function summary(r) {
  return `${r.fps} fps, frame median ${r.frameMs.median} ms / p95 ${r.frameMs.p95} ms, ${r.framesOver50ms} frames over 50 ms, ${r.longTasks} long tasks (${r.longTaskMs} ms), ${r.dom.nodes} DOM nodes (${r.dom.inConversation} in the conversation), cpu ×${r.cpuThrottle}${r.reachedTop && r.reachedBottom ? "" : " — the wheel did not reach the " + (r.reachedTop ? "bottom" : "top") + ", the numbers cover less than the whole conversation"}`;
}

module.exports = { measure, drawn, summary };

if (require.main === module) {
  const args = lib.parseArgs(process.argv.slice(2), { flags: [] });
  const [base, work] = args._;
  if (!base || !work) { console.error("usage: node scroll-fps.cjs <port-base> <workdir> [--session sid] [--cpu 4] [--rounds 2] [--out file.json]"); process.exit(1); }
  (async () => {
    const inst = lib.instance(base, work);
    let sid = args.session;
    if (!sid) { try { sid = JSON.parse(fs.readFileSync(path.join(work, "long-session.json"), "utf8")).session; } catch { /* below */ } }
    if (!sid) throw new Error("no conversation: run seed-long.cjs first, or pass --session");
    const { chromium } = lib.findPlaywright();
    const browser = await chromium.launch();
    try {
      const context = await browser.newContext({ viewport: { width: 1440, height: 900 }, deviceScaleFactor: 1, locale: "zh-CN" });
      const page = await context.newPage();
      await page.goto(`${inst.app}/manage?token=${inst.token}`, { waitUntil: "load" });
      const t0 = Date.now();
      await page.goto(`${inst.chat}?c=${encodeURIComponent(sid)}`, { waitUntil: "load" });
      await drawn(page);
      const openMs = Date.now() - t0;
      const result = { at: new Date().toISOString(), session: sid, openMs, ...(await measure(page, { cpu: Number(args.cpu || 1), rounds: Number(args.rounds || 2) })) };
      if (args.out) fs.writeFileSync(args.out, JSON.stringify(result, null, 1));
      console.log(JSON.stringify(result, null, 1));
      console.log(`summary: ${summary(result)}, opened in ${openMs} ms`);
    } finally { await browser.close(); }
  })().catch((error) => { console.error(String(error && error.message || error).split("\n")[0]); process.exit(1); });
}
