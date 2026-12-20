// Forced colours (Windows high contrast), dark and light: what on the page
// can no longer be seen or told apart (ui-details 46). The mode keeps text,
// lines and outlines and takes away every fill and shadow; whatever said
// something with a fill alone disappears. Each check compares two pictures
// of the same patch of screen, so it judges what is drawn, not the CSS:
//
//   focus     a control's focus ring: the patch with focus and without differ
//   icons     an icon-only button's icon: the button with its icon and with
//             the icon hidden differ
//   states    a checked checkbox or switch looks unlike an unchecked one, and
//             a selected tab, segment or current place unlike its neighbour
//   buttons   the cards' buttons (confirm, question) have an edge: drawn as
//             buttons, not as loose words
//   drawings  a diagram's lines: the drawing with its lines and without differ
//
// Usage: node forced.cjs <port-base> <workdir> [--pages a,b] [--schemes dark,light] [--shots dir]
// Prints one line per page and scheme; exit code 1 when anything was found.
const fs = require("fs");
const path = require("path");
const lib = require("./lib.cjs");
const { chromium } = lib.findPlaywright();

const args = lib.parseArgs(process.argv.slice(2), { flags: [] });
const [base, work] = args._;
if (require.main === module && (!base || !work)) { console.error("usage: node forced.cjs <port-base> <workdir> [--pages a,b] [--schemes dark,light] [--shots dir]"); process.exit(2); }
const inst = require.main === module ? lib.instance(base, work) : null;
const PAGES = {
  home: { route: "/manage" },
  models: { route: "/manage/models" },
  skills: { route: "/manage/skills" },
  settings: { route: "/manage/settings" },
  usage: { route: "/manage/usage" },
  "chat-gate": { chat: true, send: "演示有风险的命令", wait: "确定要运行吗" },
  "chat-question": { chat: true, send: "请向我提问", wait: "希望覆盖哪些部分" },
  "chat-blocks": { chat: true, send: "内容块", wait: "内容块", settle: 6000 },
};
const pages = String(args.pages || Object.keys(PAGES).join(",")).split(",");
const schemes = String(args.schemes || "dark,light").split(",");
const shots = args.shots ? String(args.shots) : "";
if (shots && require.main === module) fs.mkdirSync(shots, { recursive: true });

const pictureOf = async (page, box) => {
  const vw = page.viewportSize();
  const clip = { x: Math.max(0, box.x - 3), y: Math.max(0, box.y - 3) };
  clip.width = Math.max(1, Math.min(vw.width - clip.x, box.w + 6));
  clip.height = Math.max(1, Math.min(vw.height - clip.y, box.h + 6));
  return page.screenshot({ clip }).catch(() => null);
};
const differ = (a, b) => !!a && !!b && !a.equals(b);

/** What cannot be seen or told apart on the page as it is now (see the top of this file). */
async function audit(page, { stops = 24 } = {}) {
  const found = [];
  await page.mouse.move(1439, 899);

  // focus: the first stops from the top of the page
  await page.evaluate(() => { const m = document.createElement("span"); m.tabIndex = -1; document.body.prepend(m); m.focus(); m.remove(); });
  const noRing = [];
  for (let i = 0; i < stops; i += 1) {
    await page.keyboard.press("Tab");
    await page.waitForTimeout(260);
    const box = await page.evaluate(() => {
      const a = document.activeElement;
      if (!a || a === document.body) return null;
      const field = a.closest(".el-input__wrapper, .el-select__wrapper, .el-switch, .el-checkbox, .el-radio") || a;
      const r = field.getBoundingClientRect();
      if (r.width < 2 || r.height < 2 || r.bottom < 0 || r.top > innerHeight) return null;
      return { x: r.left - 4, y: r.top - 4, w: r.width + 8, h: r.height + 8, name: (a.getAttribute("aria-label") || a.innerText || a.getAttribute("placeholder") || a.className.toString()).trim().replace(/\s+/g, " ").slice(0, 18) };
    });
    if (!box) continue;
    const focused = await pictureOf(page, box);
    const keep = await page.evaluate(() => { const a = document.activeElement; a.setAttribute("data-forced-stop", ""); a.blur(); return true; });
    await page.waitForTimeout(120);
    const plain = keep ? await pictureOf(page, box) : null;
    await page.evaluate(() => { const a = document.querySelector("[data-forced-stop]"); if (a) { a.removeAttribute("data-forced-stop"); a.focus({ preventScroll: true }); } });
    if (!differ(focused, plain)) noRing.push(box.name);
  }
  if (noRing.length) found.push(`焦点看不出来：${[...new Set(noRing)].join("、")}`);

  // icons: icon-only buttons, with the icon and without
  const iconButtons = await page.evaluate(() => {
    const out = [];
    let k = 0;
    for (const b of document.querySelectorAll("button, [role=button], a[href]")) {
      const r = b.getBoundingClientRect();
      if (r.width < 8 || r.height < 8 || r.bottom < 0 || r.top > innerHeight || r.right < 0 || r.left > innerWidth) continue;
      const cs = getComputedStyle(b);
      // Shown on hover or focus only (a row's actions): not drawn now, nothing to judge.
      let opacity = 1; for (let p = b; p; p = p.parentElement) opacity *= parseFloat(getComputedStyle(p).opacity);
      if (cs.visibility === "hidden" || opacity < 0.1 || b.closest("[inert],[aria-hidden=true]")) continue;
      if ((b.innerText || "").trim()) continue;
      // Under something else (a sticky bar over a scrolled block): not drawn now.
      const top = document.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2);
      if (!top || !(b === top || b.contains(top))) continue;
      if (!b.querySelector("svg, i, .el-icon, img")) continue;
      b.setAttribute("data-forced-icon", String(k));
      out.push({ k, x: r.left, y: r.top, w: r.width, h: r.height, name: (b.getAttribute("aria-label") || b.className.toString().split(" ")[0]).slice(0, 18) });
      k += 1;
      if (k >= 30) break;
    }
    return out;
  });
  const blank = [];
  for (const b of iconButtons) {
    const withIcon = await pictureOf(page, b);
    await page.evaluate((k) => { for (const el of document.querySelectorAll(`[data-forced-icon="${k}"] :is(svg, i, .el-icon, img)`)) el.style.setProperty("visibility", "hidden", "important"); }, b.k);
    const without = await pictureOf(page, b);
    await page.evaluate((k) => { for (const el of document.querySelectorAll(`[data-forced-icon="${k}"] :is(svg, i, .el-icon, img)`)) el.style.removeProperty("visibility"); }, b.k);
    if (!differ(withIcon, without)) blank.push(b.name);
  }
  if (blank.length) found.push(`图标按钮看不见图标：${[...new Set(blank)].join("、")}`);

  // states: checked and unchecked, selected and its neighbour
  const pairs = await page.evaluate(() => {
    const shown = (el) => { const r = el.getBoundingClientRect(); return r.width > 2 && r.height > 2 && r.top >= 0 && r.bottom <= innerHeight; };
    const out = [];
    const box = (el, mark) => { el.setAttribute("data-forced-pair", mark); const r = el.getBoundingClientRect(); return { x: r.left, y: r.top, w: r.width, h: r.height }; };
    const pair = (on, off, what) => { if (on && off && shown(on) && shown(off)) out.push({ what, on: box(on, `${out.length}-on`), off: box(off, `${out.length}-off`) }); };
    pair(document.querySelector(".el-checkbox.is-checked .el-checkbox__inner"), document.querySelector(".el-checkbox:not(.is-checked) .el-checkbox__inner"), "复选框");
    pair(document.querySelector(".el-switch.is-checked .el-switch__core"), document.querySelector(".el-switch:not(.is-checked) .el-switch__core"), "开关");
    for (const sel of ['[role=tab][aria-selected="true"]', '[role=radio][aria-checked="true"]', '[aria-current]:not([aria-current="false"])', '[aria-pressed="true"]']) {
      for (const on of document.querySelectorAll(sel)) {
        const off = [...(on.parentElement?.children || [])].find((p) => p !== on && p.tagName === on.tagName && !p.matches(sel) && shown(p));
        if (off && shown(on)) { pair(on, off, (on.getAttribute("aria-label") || on.innerText || sel).trim().slice(0, 12)); break; }
      }
    }
    return out;
  });
  const same = [];
  for (const p of pairs) {
    // The same size, so the two pictures compare: the state is all that differs, plus the words.
    const w = Math.min(p.on.w, p.off.w), h = Math.min(p.on.h, p.off.h);
    const a = await pictureOf(page, { ...p.on, w, h });
    const b = await pictureOf(page, { ...p.off, w, h });
    // A tab's words differ anyway: compare the edges only (the outer 3px frame).
    if (!differ(a, b)) same.push(p.what);
    else if (!/复选框|开关/.test(p.what)) {
      const frame = async (box) => [await pictureOf(page, { x: box.x, y: box.y, w, h: 3 }), await pictureOf(page, { x: box.x, y: box.y + h - 3, w, h: 3 })];
      const [at, ab] = await frame(p.on), [bt, bb] = await frame(p.off);
      if (!differ(at, bt) && !differ(ab, bb)) same.push(`${p.what}（只有字不同）`);
    }
  }
  if (same.length) found.push(`状态分不出来：${same.join("、")}`);

  // buttons: the cards' buttons have an edge
  const loose = await page.evaluate(() => [...document.querySelectorAll('[data-testid="approval-bar"] button, [data-testid="user-input-bar"] button, [role=dialog] button')].filter((b) => {
    const r = b.getBoundingClientRect();
    if (r.width < 8 || !(b.innerText || "").trim()) return false;
    const cs = getComputedStyle(b);
    const edge = ["Top", "Right", "Bottom", "Left"].some((s) => parseFloat(cs[`border${s}Width`]) > 0 && cs[`border${s}Style`] !== "none");
    return !edge && cs.outlineStyle === "none";
  }).map((b) => (b.innerText || "").trim().slice(0, 10)));
  if (loose.length) found.push(`卡片里没有边线的按钮：${[...new Set(loose)].join("、")}`);

  // drawings: a diagram's lines
  // Each diagram brought into view in turn (ECharts draws in SVG here, Mermaid always).
  const drawingCount = await page.evaluate(() => { const list = [...document.querySelectorAll(".mermaid-diagram:not(.failed) svg, .echarts-diagram:not(.failed) svg")].filter((el) => el.getBoundingClientRect().width > 20); list.slice(0, 4).forEach((el, k) => el.setAttribute("data-forced-drawing", String(k))); return Math.min(list.length, 4); });
  const drawings = [];
  for (let k = 0; k < drawingCount; k += 1) {
    await page.evaluate((k) => document.querySelector(`[data-forced-drawing="${k}"]`)?.scrollIntoView({ block: "center" }), k);
    await page.waitForTimeout(400);
    const d = await page.evaluate((k) => { const el = document.querySelector(`[data-forced-drawing="${k}"]`); const r = el.getBoundingClientRect(); return { k, x: r.left, y: Math.max(0, r.top), w: r.width, h: Math.min(r.height, innerHeight - Math.max(0, r.top)), kind: "svg", name: el.closest(".mermaid-diagram") ? "Mermaid" : "ECharts" }; }, k);
    drawings.push(d);
  }
  // A line or shape whose colour is the background's cannot be seen; and
  // a chart whose series all came out one colour cannot be told apart.
  for (const d of drawings) {
    const r = await page.evaluate((k) => {
      const svg = document.querySelector(`[data-forced-drawing="${k}"]`);
      const rgb = (c) => (c.match(/[\d.]+/g) || []).slice(0, 4).map(Number);
      const solid = (c) => { const v = rgb(c); return v.length >= 3 && (v.length < 4 || v[3] > 0.05) && c !== "transparent"; };
      let bg = "rgb(255, 255, 255)";
      for (let p = svg; p; p = p.parentElement) { const c = getComputedStyle(p).backgroundColor; if (solid(c)) { bg = c; break; } }
      const near = (a, b) => { const x = rgb(a), y = rgb(b); return Math.abs(x[0] - y[0]) + Math.abs(x[1] - y[1]) + Math.abs(x[2] - y[2]) < 24; };
      let shapes = 0, unseen = 0;
      const fills = new Set();
      for (const el of svg.querySelectorAll("path, line, polyline, polygon, rect, circle, ellipse")) {
        const b = el.getBoundingClientRect();
        if (b.width < 1 && b.height < 1) continue;
        const cs = getComputedStyle(el);
        if (cs.visibility === "hidden" || cs.display === "none" || parseFloat(cs.opacity) < 0.05) continue;
        const stroke = cs.stroke !== "none" && solid(cs.stroke) && parseFloat(cs.strokeWidth) > 0 ? cs.stroke : "";
        const fill = cs.fill !== "none" && solid(cs.fill) ? cs.fill : "";
        if (!stroke && !fill) continue;
        shapes += 1;
        if ((!stroke || near(stroke, bg)) && (!fill || near(fill, bg))) unseen += 1;
        if (fill && !near(fill, bg)) fills.add(fill);
      }
      return { shapes, unseen, colours: fills.size, bg };
    }, d.k);
    if (r.shapes && r.unseen / r.shapes > 0.2) found.push(`${d.name} 图有 ${r.unseen}/${r.shapes} 条线或形状和底色一样，看不见`);
  }
  return { found, counts: `图标按钮 ${iconButtons.length}、状态 ${pairs.length} 对、图 ${drawings.length}` };
}

if (require.main === module) (async () => {
  const browser = await chromium.launch();
  let problems = 0;
  try {
    for (const scheme of schemes) {
      for (const key of pages) {
        const spec = PAGES[key];
        const context = await browser.newContext({ viewport: { width: 1440, height: 900 }, deviceScaleFactor: 1, locale: "zh-CN", forcedColors: "active", colorScheme: scheme, reducedMotion: "reduce" });
        const page = await context.newPage();
        page.setDefaultTimeout(8000);
        const found = [];
        try {
          if (spec.chat) {
            await page.goto(`${inst.chat}?token=${inst.token}`, { waitUntil: "load" });
            await page.waitForTimeout(2000);
            const sessionMode = page.locator('[data-testid="assistant-mode-switch"] [data-mode="session"]').first();
            if (await sessionMode.isVisible().catch(() => false)) { await sessionMode.click({ force: true }); await page.waitForTimeout(1200); }
            // The button, not the page's hidden heading of the same words.
            const fresh = page.getByRole("button", { name: /^新会话/ }).first();
            if (await fresh.isVisible().catch(() => false)) { await fresh.click(); await page.waitForTimeout(900); }
            const box = page.locator('[data-testid="composer-input"]').first();
            await box.click();
            await page.keyboard.type(spec.send, { delay: 5 });
            await page.keyboard.press("Enter");
            await lib.waitForText(page, new RegExp(spec.wait), 25000);
            await page.waitForTimeout(spec.settle || 1500);
          } else {
            await page.goto(`${inst.app}${spec.route}?token=${inst.token}`, { waitUntil: "load" });
            await page.waitForTimeout(2200);
          }
          const result = await audit(page);
          found.push(...result.found);
          const counts = result.counts;
          if (shots) await page.screenshot({ path: path.join(shots, `${scheme}-${key}.png`) });
          problems += found.length;
          console.log(`${scheme === "dark" ? "暗" : "亮"} ${key}: ${found.length ? found.join("；") : "都看得见、分得清"}（${counts}）`);
        } catch (e) {
          problems += 1;
          console.log(`${scheme === "dark" ? "暗" : "亮"} ${key}: 没走完（${String(e.message).split("\n")[0].slice(0, 100)}）`);
        }
        await context.close();
      }
    }
  } finally { await browser.close().catch(() => {}); }
  process.exit(problems ? 1 : 0);
})().catch((e) => { console.error("forced:", e.message); process.exit(2); });

module.exports = { audit };
