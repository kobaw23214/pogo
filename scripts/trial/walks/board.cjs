// Measuring a page against a design board (ui-details): open the page at the
// board's moment, read an element the way the board states it — size, spacing,
// type, colour — and print the two side by side. The walks that accept a board
// region by region (tasks.cjs, …) are written with this.
//
// A board's numbers are in its source, pogo/docs/design/ui-details/boards/*.dc.html;
// its colours are the Paper skin's, so measure in Paper (the default here) and
// look at the other skins with your eyes.
const path = require("path");
const fs = require("fs");
const lib = require(path.join(__dirname, "..", "lib.cjs"));

/** A signed-in page in a skin, at a size, at a moment (the board's "now"). */
async function openAt(inst, { theme = "paper", viewport = "1440x900", now, to, account } = {}) {
  const { chromium } = lib.findPlaywright();
  const [width, height] = viewport.split("x").map(Number);
  const browser = await chromium.launch();
  const context = await browser.newContext({ viewport: { width, height }, deviceScaleFactor: 1, locale: "zh-CN", timezoneId: "Asia/Singapore" });
  await context.addInitScript((id) => { try { localStorage.setItem("pogo:theme", id); } catch { /* private mode */ } }, theme);
  const page = await context.newPage();
  // A clock that starts at the board's moment and then runs. Not a frozen one: Vue
  // drops a click whose time stamp equals the moment its listener was attached,
  // so with Date.now() standing still a button with two listeners does nothing.
  if (now) await page.clock.install({ time: new Date(now) });
  await page.goto(`${inst.app}/manage?token=${inst.token}`, { waitUntil: "load" });
  await page.waitForTimeout(1000);
  if (to) { await page.goto(`${inst.app}${to}`, { waitUntil: "load" }); await page.waitForTimeout(1500); }
  return { browser, context, page };
}

const PROPS = ["fontSize", "lineHeight", "fontWeight", "color", "backgroundColor", "borderRadius", "paddingTop", "paddingRight", "paddingBottom", "paddingLeft",
  "marginTop", "marginLeft", "borderTopWidth", "borderTopColor", "borderBottomWidth", "borderBottomColor", "borderLeftWidth", "borderLeftColor", "gap", "columnGap", "rowGap",
  "boxShadow", "textDecorationLine", "textUnderlineOffset", "display", "alignItems", "justifyContent", "opacity", "fontVariantNumeric", "textAlign"];

/** What the browser made of an element: its box and the styles a board states. null when it is not there. */
async function measure(page, selector, nth = 0, within) {
  const root = within ? page.locator(within) : page;
  const loc = root.locator(selector).nth(nth);
  if (!(await loc.count())) return null;
  return loc.evaluate((el, props) => {
    const cs = getComputedStyle(el);
    const r = el.getBoundingClientRect();
    const out = { w: Math.round(r.width * 100) / 100, h: Math.round(r.height * 100) / 100, x: Math.round(r.left * 100) / 100, y: Math.round(r.top * 100) / 100, text: (el.innerText || el.textContent || "").trim().slice(0, 80) };
    for (const p of props) out[p] = cs[p];
    return out;
  }, PROPS);
}

function hex(value) {
  const m = /^#([0-9a-f]{6})$/i.exec(value);
  if (!m) return value;
  const n = parseInt(m[1], 16);
  return `rgb(${n >> 16}, ${(n >> 8) & 255}, ${n & 255})`;
}

/** Rows of [element, property, board value, page value]; a board colour may be given as #rrggbb. */
function table(title, rows) {
  const out = [];
  let off = 0;
  for (const [what, prop, want, got] of rows) {
    const w = typeof want === "string" ? hex(want) : want;
    const same = typeof w === "number" ? Math.abs(Number.parseFloat(got) - w) <= 0.51 : String(got).replace(/\s+/g, " ") === String(w).replace(/\s+/g, " ");
    if (!same) off += 1;
    out.push({ what, prop, want: String(want), got: got === undefined || got === null ? "(没有这个元素)" : String(got), same });
  }
  console.log(`\n## ${title}  — ${rows.length - off}/${rows.length} 一致`);
  for (const r of out) console.log(`${r.same ? "  ✓" : "  ✗"} ${r.what} · ${r.prop}: 稿 ${r.want}${r.same ? "" : `   页面 ${r.got}`}`);
  return out;
}

/**
 * A picture of one element (the panel under test), for setting beside the
 * board. The pointer is moved out of the way first; `keepPointer` leaves it
 * where it is, for a picture of what a row looks like when it is pointed at.
 */
async function shot(page, selector, file, { keepPointer = false } = {}) {
  if (!keepPointer) await page.mouse.move(2, 2);
  await page.locator(selector).first().screenshot({ path: file });
  return file;
}

/**
 * An entry of the rail beside the conversation (工作区文件, 任务, …), given
 * as a locator or a selector. On a phone the rail is in the drawer the page's
 * menu button opens.
 */
async function openRail(page, target) {
  const button = typeof target === "string" ? page.locator(target).first() : target;
  if (!(await button.isVisible().catch(() => false))) {
    await page.getByRole("button", { name: "打开菜单", exact: true }).first().click().catch(() => {});
    await page.waitForTimeout(500);
  }
  await button.click();
  await page.waitForTimeout(1200);
}

/** The workspace files panel, unless it is open already. */
async function openFiles(page) {
  if (await page.locator("section.panel").first().isVisible().catch(() => false)) return;
  await openRail(page, page.getByRole("button", { name: "工作区文件", exact: true }).first());
}

/** Collects checks that are yes or no, and prints each as it is made. */
function checks() {
  const all = [];
  const check = (name, ok, detail = "") => { all.push({ name, ok: !!ok, detail }); console.log(`${ok ? "ok  " : "FAIL"} ${name}${detail ? ` — ${detail}` : ""}`); return !!ok; };
  return { all, check };
}

module.exports = { lib, openAt, measure, table, shot, checks, openRail, openFiles, hex, fs, path };
