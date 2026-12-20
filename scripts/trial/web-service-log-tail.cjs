// A service's log read from its end (12-05, the user: "日志默认加载最新的200行就行 如果用户向上翻再进行动态加载"), on a
// trial instance with the panel's requests answered in the page (e2e/web-services-fake.cjs):
//
//   node pogo/scripts/trial/web-service-log-tail.cjs <port base> <work dir> <out dir> [skin] [--before]
//
// A skin's name (src/theme/themes.ts, "graphite" for a dark one) takes the pictures in it. At a desktop's width and a
// phone's: the log just opened (its newest lines), its top while earlier lines are read, and its beginning once they all
// were. What the page asked the server for on opening is written to <out dir>/requests-<width>.json. With --before (a
// build from before the change in <work dir>/ui-dist) the same places are taken as they were, and nothing is checked.
// Each picture is saved in <out dir>; what is checked is printed as PASS or FAIL, and the exit code says whether all passed.
const fs = require("fs");
const path = require("path");
const { findPlaywright, instance, newSession, openChat, send } = require("./lib.cjs");
const F = require("./e2e/web-services-fake.cjs");

const args = process.argv.slice(2), before = args.includes("--before");
const [base, work, out, skin] = args.filter((a) => a !== "--before");
if (!base || !work || !out) { console.error("usage: web-service-log-tail.cjs <port base> <work dir> <out dir> [skin] [--before]"); process.exit(2); }
fs.mkdirSync(out, { recursive: true });
const inst = instance(base, work);
const DESKTOP = { width: 1440, height: 900 }, PHONE = { width: 390, height: 844 };
const ENTRIES = 3000;

let failed = 0;
function check(what, ok, detail = "") {
  if (before) return;
  if (!ok) failed++;
  console.log(`${ok ? "PASS" : "FAIL"} ${what}${detail ? `（${detail}）` : ""}`);
}
const text = async (locator) => (await locator.innerText()).replace(/\s+/g, " ").trim();
const visible = (locator) => locator.isVisible().catch(() => false);
async function until(what, test, ms = 10000) {
  const end = Date.now() + ms;
  for (;;) {
    const found = await test().catch(() => false);
    if (found) return found;
    if (Date.now() > end) throw new Error(`waited too long: ${what}`);
    await new Promise((resolve) => setTimeout(resolve, 150));
  }
}
/** The panel's part of the page, as far as it is in the window. */
async function shot(page, name, locator) {
  const box = await locator.boundingBox(), view = page.viewportSize();
  const top = Math.max(0, box.y), clip = { x: Math.max(0, box.x), y: top, width: Math.min(box.width, view.width - Math.max(0, box.x)), height: Math.min(box.y + box.height, view.height) - top };
  await page.screenshot({ path: path.join(out, `${name}.png`), clip });
}

async function walk(browser, viewport) {
  const phone = viewport.width < 600, label = phone ? "phone" : "desktop";
  const made = await browser.newContext({ viewport, locale: "zh-CN", deviceScaleFactor: 2, isMobile: phone, hasTouch: phone });
  try {
    if (skin) await made.addInitScript((id) => { try { localStorage.setItem("pogo:theme", id); } catch { /* private mode */ } }, skin);
    const fake = await F.install(made, { log: F.longLog(ENTRIES) });
    // Earlier lines are held back until the picture of their being read is taken; asked for before the reader went up,
    // they are counted (opening reads the last lines only).
    let release = () => {}, up = false, early = 0;
    const held = new Promise((resolve) => { release = resolve; });
    await made.route(/\/api\/web-units\/[^/]+\/logs\?.*before=/, async (route) => { if (!up) early++; await held; await route.fallback(); });
    const page = await made.newPage();
    page.setDefaultTimeout(15000);
    await page.goto(`${inst.app}/manage?token=${inst.token}`, { waitUntil: "load" });
    await openChat(page, inst);
    const fresh = page.getByTestId("phone-new");
    if (await visible(fresh)) await fresh.click(); else await newSession(page);
    await page.waitForTimeout(600);
    await send(page, "你好");
    await page.waitForTimeout(2500);
    const entry = page.getByTestId("web-services-open");
    if (!(await visible(entry))) { await page.getByRole("button", { name: "打开菜单" }).click(); await page.waitForTimeout(400); }
    await entry.click();
    await until("面板", () => visible(page.getByTestId("web-services-panel")));
    await page.getByTestId("web-service-row").filter({ hasText: "扩线原料" }).first().locator(".main").click();
    await until("服务页", () => visible(page.getByTestId("web-service-page")));
    await page.getByTestId("web-service-tab-logs").click();
    const logs = page.getByTestId("web-service-logs"), box = logs.locator(".output");
    await until("最新的一行", async () => /#3000/.test(await text(logs)), 15000);
    await page.waitForTimeout(800);

    // What opening it asked of the server, and how much came back.
    const reads = fake.calls.filter((c) => /\/web-units\/[^/]+\/logs/.test(c.path)).map((c) => Object.fromEntries(new URL(c.path, "http://x").searchParams));
    const drawn = await box.locator("[data-line]").count();
    fs.writeFileSync(path.join(out, `requests-${label}.json`), JSON.stringify({ reads, drawn }, null, 2));
    console.log(`${label}: ${reads.length} 次读日志，画了 ${drawn} 行`);
    check(`${label}：打开时只读最后 200 行`, reads.length === 1 && reads[0].tail === "200" && !reads[0].before && early === 0, `${JSON.stringify(reads)}，没往上翻就往前读了 ${early} 次`);
    check(`${label}：画出来的不超过 200 行`, drawn <= 200, `${drawn}`);
    await shot(page, `${label}-1-open`, logs);

    // Up to the top: earlier lines are being read (held), or, before, the top of what was read at once.
    up = true;
    await box.evaluate((el) => { el.scrollTop = 0; });
    await page.waitForTimeout(400);
    if (!before) await until("正在加载", () => visible(page.getByText("正在加载更早的日志…")), 6000);
    await shot(page, `${label}-2-top`, logs);
    const anchor = await box.evaluate((el) => { const top = el.getBoundingClientRect().top; const line = [...el.querySelectorAll("[data-line]")].find((l) => l.getBoundingClientRect().bottom > top + 1); return { id: line?.getAttribute("data-line"), y: Math.round((line?.getBoundingClientRect().top ?? 0) - top) }; });
    release();
    if (!before) {
      await until("更早的读到了", async () => (await box.locator("[data-line]").count()) > 300, 8000);
      await page.waitForTimeout(400);
      const kept = await box.evaluate((el, id) => { const line = el.querySelector(`[data-line="${id}"]`); return line ? Math.round(line.getBoundingClientRect().top - el.getBoundingClientRect().top) : null; }, anchor.id);
      check(`${label}：读进来以后看着的那行不动`, kept !== null && Math.abs(kept - anchor.y) <= 2, `${anchor.y} → ${kept}`);
      await shot(page, `${label}-3-after-load`, logs);
      for (let i = 0; i < 40 && !(await visible(page.getByText("已经是这次运行的开头"))); i++) { await box.evaluate((el) => { el.scrollTop = 0; }); await page.waitForTimeout(350); }
      check(`${label}：到开头说一句`, await visible(page.getByText("已经是这次运行的开头")));
      check(`${label}：第一条在`, /#0001 /.test(await text(logs)));
      await box.evaluate((el) => { el.scrollTop = 0; });
      await page.waitForTimeout(300);
      await shot(page, `${label}-4-start`, logs);
    }
  } finally {
    await made.close();
  }
}

(async () => {
  const { chromium } = findPlaywright();
  const browser = await chromium.launch();
  try {
    await walk(browser, DESKTOP);
    await walk(browser, PHONE);
  } finally {
    await browser.close();
  }
  if (!before) console.log(failed ? `${failed} 项没过` : "全部通过");
  process.exit(failed ? 1 : 0);
})().catch((error) => { console.error(error); process.exit(1); });
