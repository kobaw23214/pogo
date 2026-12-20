// The recheck walk's kit (walks/recheck/, first used for the 11-16 recheck of
// docs/ux-walkthrough-20261115.md and the night's new features): one browser,
// a context per look (1440, forced colours, 390), and a t-like object the e2e
// helpers accept. Every shot leaves a PNG and, when asked, an ARIA snapshot
// beside it in OUT. BASE and WORK name an account-mode trial instance
// (up.sh <BASE> <WORK> --accounts alice,bob); seed.cjs fills it first.
const fs = require("fs");
const path = require("path");
const TRIAL = path.resolve(__dirname, "../..");
const lib = require(`${TRIAL}/lib.cjs`);
const P = require(`${TRIAL}/e2e/page.cjs`);
const BASE = Number(process.env.BASE || 5334);
const WORK = process.env.WORK || "/private/tmp/pg-recheck";
const OUT = process.env.OUT || path.join(WORK, "recheck");
/** What seed.cjs made (alice's Agents), kept beside the instance. */
const STATE = path.join(WORK, "recheck-state.json");
function state() { try { return JSON.parse(fs.readFileSync(STATE, "utf8")); } catch { throw new Error(`no ${STATE}: run seed.cjs first`); } }
function saveState(s) { fs.writeFileSync(STATE, JSON.stringify(s, null, 1) + "\n"); }
fs.mkdirSync(OUT, { recursive: true });
const { chromium } = lib.findPlaywright();
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

const VARIANTS = {
  wide: { viewport: { width: 1440, height: 900 } },
  forced: { viewport: { width: 1440, height: 900 }, forcedColors: "active", colorScheme: "dark" },
  forcedLight: { viewport: { width: 1440, height: 900 }, forcedColors: "active", colorScheme: "light" },
  narrow: { viewport: { width: 390, height: 844 } },
};

const browsers = {};
async function browserFor(full) {
  const key = full ? "full" : "shell";
  if (!browsers[key]) browsers[key] = await chromium.launch(full ? { channel: "chromium" } : {});
  return browsers[key];
}

const all = [];
function inst(account) { return lib.instance(BASE, WORK, account === null ? undefined : (account || "alice")); }

/** Opens a signed-in page; prefix names its files in OUT. */
async function open(prefix, opts = {}) {
  const variant = opts.variant || "wide";
  const v = VARIANTS[variant];
  const b = await browserFor(opts.full);
  const context = await b.newContext({
    viewport: opts.viewport || v.viewport, deviceScaleFactor: 1, locale: opts.locale || "zh-CN", reducedMotion: "no-preference",
    forcedColors: v.forcedColors || "none", colorScheme: v.colorScheme || "light",
  });
  context.setDefaultTimeout(10000);
  if (opts.theme) await context.addInitScript((id) => { try { localStorage.setItem("pogo:theme", id); } catch { /* private */ } }, opts.theme);
  if (opts.lang) await context.addInitScript((id) => { try { localStorage.setItem("pogo-locale", id); } catch { /* private */ } }, opts.lang);
  if (opts.init) await context.addInitScript(opts.init.fn, opts.init.arg);
  const page = await context.newPage();
  if (opts.clock) await page.clock.install({ time: opts.clock });
  const errors = [];
  page.on("pageerror", (e) => errors.push("pageerror " + String(e).slice(0, 300)));
  page.on("console", (m) => { if (m.type() === "error") errors.push(m.text().slice(0, 240)); });
  const i = inst(opts.account);
  const name = variant === "wide" ? prefix : `${prefix}-${variant}`;
  const t = {
    page, context, inst: i, name, variant, checks: [], notes: [], metrics: {}, sessions: new Set(), cleanups: [], errors, counts: { click: 0, key: 0 },
    step(label) { t.stepLabel = label; console.log(`  · ${name}: ${label}`); },
    check(ok, message) { t.checks.push({ ok: !!ok, message }); console.log(`    ${ok ? "✓" : "✗"} ${message}`); return !!ok; },
    must(ok, message) { t.check(ok, message); if (!ok) throw new P.Check(message, true); return true; },
    known(id, ok, message) { return t.check(ok, `[${id}] ${message}`); },
    note(text) { t.notes.push(text); console.log(`    — ${text}`); },
    metric(k, v) { t.metrics[k] = v; },
    after(fn) { t.cleanups.push(fn); },
    async until(label, fn, ms = 20000, every = 150) {
      const end = Date.now() + ms;
      while (Date.now() < end) {
        let value; try { value = await fn(); } catch { value = undefined; }
        if (value) return value;
        await sleep(every);
      }
      throw new P.Check(`等了 ${Math.round(ms / 1000)} 秒还没有：${label}`);
    },
    /** A screenshot (and an ARIA snapshot of `aria`, a locator or true for the body). */
    async shot(label, aria) {
      const file = path.join(OUT, `${name}-${label}.png`);
      await page.screenshot({ path: file }).catch((e) => console.log("    shot failed", String(e).slice(0, 100)));
      let snap = "";
      if (aria) {
        const loc = aria === true ? page.locator("body") : aria;
        snap = await loc.first().ariaSnapshot({ timeout: 4000 }).catch((e) => `（没取到：${String(e).slice(0, 80)}）`);
        fs.writeFileSync(file.replace(/\.png$/, ".aria.yml"), snap + "\n");
      }
      console.log(`    📷 ${path.basename(file)}${aria ? " + aria" : ""}`);
      return snap;
    },
    async press(key, n = 1) { for (let k = 0; k < n; k += 1) { await page.keyboard.press(key); t.counts.key += 1; await sleep(60); } },
    async click(locator, o) { await locator.click(o); t.counts.click += 1; },
    async done() {
      for (const fn of t.cleanups.reverse()) await fn().catch(() => {});
      await context.close().catch(() => {});
      all.push({ name, checks: t.checks, notes: t.notes, errors: [...new Set(errors)].slice(0, 12), counts: t.counts, metrics: t.metrics });
    },
  };
  await page.goto(opts.noToken ? `${i.app}/manage` : `${i.app}/manage?token=${i.token}`, { waitUntil: "load" });
  await sleep(900);
  if (opts.url) { await page.goto(opts.url, { waitUntil: "load" }); await sleep(900); }
  return t;
}

/** What has the keyboard focus: tag, role, accessible-ish name, testid, and whether a ring is drawn. */
async function focusInfo(page) {
  return page.evaluate(() => {
    const a = document.activeElement;
    if (!a || a === document.body) return { tag: "body", name: "", ring: false };
    const cs = getComputedStyle(a);
    const ring = (cs.outlineStyle !== "none" && parseFloat(cs.outlineWidth) > 0) || (cs.boxShadow && cs.boxShadow !== "none");
    const r = a.getBoundingClientRect();
    const labelled = a.getAttribute("aria-labelledby");
    const byId = labelled ? labelled.split(/\s+/).map((id) => (document.getElementById(id) || {}).textContent || "").join(" ").trim() : "";
    return {
      tag: a.tagName.toLowerCase(), role: a.getAttribute("role") || "", testid: a.getAttribute("data-testid") || "",
      name: (a.getAttribute("aria-label") || byId || (a.innerText || "").trim() || a.getAttribute("title") || a.getAttribute("placeholder") || "").replace(/\s+/g, " ").slice(0, 60),
      ring: !!ring, shown: r.width > 0 && r.height > 0 && r.bottom > 0 && r.top < innerHeight,
    };
  });
}

/** Presses `key` until the focus matches test(info); the number of presses, or null after `max`. */
async function tabTo(t, test, max = 40, key = "Tab") {
  const path = [];
  for (let n = 1; n <= max; n += 1) {
    await t.press(key);
    const info = await focusInfo(t.page);
    path.push(info.name || info.tag);
    if (test(info)) return { n, info, path };
  }
  return { n: null, path };
}

/** Elements wider than the window, and whether the page scrolls sideways. */
async function sideways(page) {
  return page.evaluate(() => {
    const W = document.documentElement.clientWidth;
    const wide = document.documentElement.scrollWidth > W + 1;
    const over = [];
    for (const el of document.querySelectorAll("button, a, input, textarea, [role=button], [role=region], h1, h2, h3")) {
      const r = el.getBoundingClientRect();
      if (r.width && r.height && ((r.left < -1 && r.right > 1) || (r.left < W - 1 && r.right > W + 1))) {
        let hidden = false;
        for (let e = el.parentElement; e; e = e.parentElement) { const cs = getComputedStyle(e); if (/(hidden|auto|scroll|clip)/.test(cs.overflowX)) { const pr = e.getBoundingClientRect(); if (r.left >= pr.left - 1 && r.right <= pr.right + 1) break; if (pr.right <= W + 1 && pr.left >= -1) { hidden = true; break; } } }
        if (!hidden) over.push((el.getAttribute("aria-label") || el.innerText || el.tagName).trim().slice(0, 24));
      }
    }
    return { pageWider: wide, over: over.slice(0, 8) };
  });
}

/** Buttons and links with no accessible name, among those shown. */
async function nameless(page, scope = "body") {
  return page.evaluate((scope) => {
    const root = document.querySelector(scope) || document.body;
    const out = [];
    for (const el of root.querySelectorAll("button, a[href], [role=button], [role=menuitem], [role=tab], input, textarea, select")) {
      const r = el.getBoundingClientRect();
      if (!r.width || !r.height) continue;
      if (el.closest("[aria-hidden=true], [inert]")) continue;
      const labelled = el.getAttribute("aria-labelledby");
      const byId = labelled ? labelled.split(/\s+/).map((id) => (document.getElementById(id) || {}).textContent || "").join("").trim() : "";
      const own = el.getAttribute("aria-label") || byId || el.getAttribute("title") || (el.textContent || "").trim() || el.getAttribute("placeholder") || (el.labels && el.labels[0] && el.labels[0].textContent.trim()) || "";
      if (!own) out.push(el.outerHTML.slice(0, 120));
    }
    return out.slice(0, 10);
  }, scope);
}

async function finish(file) {
  for (const b of Object.values(browsers)) await b.close().catch(() => {});
  const target = path.join(OUT, file);
  let prior = [];
  try { prior = JSON.parse(fs.readFileSync(target, "utf8")); } catch { /* first */ }
  const names = new Set(all.map((r) => r.name));
  fs.writeFileSync(target, JSON.stringify(prior.filter((r) => !names.has(r.name)).concat(all), null, 1) + "\n");
  const bad = all.flatMap((r) => r.checks.filter((c) => !c.ok).map((c) => `${r.name}: ${c.message}`));
  console.log(`\n${all.length} 段，没过 ${bad.length} 项${bad.length ? "：\n  " + bad.join("\n  ") : ""}`);
  const errs = all.filter((r) => r.errors.length).map((r) => `${r.name}: ${r.errors.join(" | ")}`);
  if (errs.length) console.log("页面报错：\n  " + errs.join("\n  "));
}

/** Runs one walk, recording a thrown check instead of stopping the rest. */
async function walk(fn, t) {
  try { await fn(t); } catch (e) { t.check(false, `走不下去了：${String(e.message || e).split("\n")[0].slice(0, 200)}`); await t.shot("stuck").catch(() => {}); }
  await t.done();
}

module.exports = { lib, P, BASE, WORK, OUT, state, saveState, sleep, open, inst, focusInfo, tabTo, sideways, nameless, finish, walk, VARIANTS };
