// The Web services' overview with its line of usage, the 资源 pages with the curves and the limits
// (ui-details 51, 58, changed by the user's word on 11-27) and the phone's way to them (66), on a trial
// instance with the panel's requests answered in the page (e2e/web-services-fake.cjs):
//
//   node pogo/scripts/trial/web-service-phone.cjs <port base> <work dir> <out dir> [skin]
//
// A skin's name (src/theme/themes.ts, "graphite" for a dark one) takes the pictures in it.
// At a desktop's width: the overview of a running service and its line of usage, the 资源 page (a
// reading pointed at, the data table, the limits read only and being changed), the settings without
// them, a service near its memory limit, one stopped at it, and a conversation's own service's 资源
// page. At a phone's width: the top bar's button while something waits, the menu's 面板 with Web
// services first, the overview, the 资源 pages, and the menus and dialogs rising from the bottom. Each picture is saved in <out dir>;
// what is checked is printed as PASS or FAIL, and the exit code says whether all passed.
const fs = require("fs");
const path = require("path");
const { findPlaywright, instance, newSession, openChat, send } = require("./lib.cjs");
const F = require("./e2e/web-services-fake.cjs");

const [base, work, out, skin] = process.argv.slice(2);
if (!base || !work || !out) { console.error("usage: web-service-phone.cjs <port base> <work dir> <out dir>"); process.exit(2); }
fs.mkdirSync(out, { recursive: true });
const inst = instance(base, work);
const DESKTOP = { width: 1440, height: 900 }, PHONE = { width: 390, height: 844 };

let failed = 0;
function check(what, ok, detail = "") {
  if (!ok) failed++;
  console.log(`${ok ? "PASS" : "FAIL"} ${what}${detail ? `（${detail}）` : ""}`);
}
/**
 * A picture of the page, or of one part of it as far as it is in the window. Not the element's own
 * screenshot: for a part taller than the window Playwright resizes the window for a moment, and the
 * right panel follows it and comes back with its width transition, 116px at once, back after 400ms.
 */
async function shot(page, name, locator) {
  if (!locator) return page.screenshot({ path: path.join(out, `${name}.png`) });
  await locator.scrollIntoViewIfNeeded();
  const box = await locator.boundingBox(), view = page.viewportSize();
  const top = Math.max(0, box.y), clip = { x: Math.max(0, box.x), y: top, width: Math.min(box.width, view.width - Math.max(0, box.x)), height: Math.min(box.y + box.height, view.height) - top };
  return page.screenshot({ path: path.join(out, `${name}.png`), clip });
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

/**
 * Nothing that scrolls sideways: the page, or a box that can be scrolled across by hand (one is tried:
 * scrollWidth alone also counts what a box clips), and nothing sticking out of a dialog or a sheet.
 */
const sideways = (page) => page.evaluate(() => {
  const out = [];
  const doc = document.scrollingElement || document.documentElement;
  if (doc.scrollWidth > window.innerWidth) out.push(`page +${doc.scrollWidth - window.innerWidth}`);
  for (const element of document.querySelectorAll("body *")) {
    if (element.offsetParent === null && getComputedStyle(element).position !== "fixed") continue;
    if (!["auto", "scroll"].includes(getComputedStyle(element).overflowX) || element.closest("table, pre, .pills")) continue;
    const before = element.scrollLeft;
    element.scrollLeft = before + 40;
    const moved = element.scrollLeft - before;
    element.scrollLeft = before;
    if (moved > 0) out.push(`${element.className || element.tagName} scrolls ${moved}px (${element.scrollWidth}/${element.clientWidth})`);
  }
  for (const box of document.querySelectorAll(".el-dialog, .el-message-box, .pg-menu")) {
    const edge = box.getBoundingClientRect().right;
    if (!edge) continue;
    if (edge > window.innerWidth + 0.5) out.push(`${box.className} +${Math.round(edge - window.innerWidth)}`);
  }
  return out.slice(0, 6);
});
async function fits(page, label) {
  const found = await sideways(page);
  check(`${label}：没有横向滚动`, found.length === 0, found.join("；"));
}

async function context(browser, viewport, options) {
  const phone = viewport.width < 600;
  const made = await browser.newContext({ viewport, locale: "zh-CN", deviceScaleFactor: 2, isMobile: phone, hasTouch: phone });
  if (skin) await made.addInitScript((id) => { try { localStorage.setItem("pogo:theme", id); } catch { /* private mode */ } }, skin);
  const fake = await F.install(made, options);
  const page = await made.newPage();
  page.setDefaultTimeout(15000);
  await page.goto(`${inst.app}/manage?token=${inst.token}`, { waitUntil: "load" });
  await openChat(page, inst);
  // A conversation of its own, as the panel's services go with one.
  const fresh = page.getByTestId("phone-new");
  if (await visible(fresh)) await fresh.click(); else await newSession(page);
  await page.waitForTimeout(600);
  await send(page, "你好");
  await page.waitForTimeout(2500);
  return { made, page, fake };
}
/** The board's services, with a version of 扩线原料 an Agent made waiting for the owner. */
function waiting(units = F.boardUnits()) {
  const expand = units.find((u) => u.id === "unit-expand");
  expand.latest_version = 8;
  expand.versions.unshift(F.version(8, { source: "agent", note: "修掉上传接口的空指针", ready_at: undefined, outcome: undefined, result: undefined, created_at: F.iso(60000) }));
  return { units, requests: { "unit-expand": [F.request(8)] } };
}
/**
 * The board's services and five more, each in one state of board 58's block: starting, not answering,
 * another version being put in place, its data being put back, and a restore that Pogo cut short.
 */
function states() {
  const backup = (id, ago) => ({ id, kind: "made", generation: 3, files: 12, bytes: 48 * 2 ** 20, digest: "sha256:ab", created_at: F.iso(ago), skipped: 0, skipped_names: [] });
  const python = (id, name, extra) => F.unit(id, name, "python-web", "3.11", { current_version: 7, latest_version: 7, builds: false, ...extra });
  return {
    units: [
      ...F.boardUnits(),
      python("unit-starting", "启动中", { state: "starting", started_at: F.iso(12000) }),
      python("unit-sick", "没响应", { state: "degraded", last_error: { code: "HEALTH_CHECK_FAILED", message: "" }, last_health_check: { checked_at: F.iso(4000), relative_path: "/health", result: "failed" } }),
      python("unit-swap", "换版中", { latest_version: 8, busy: true, activation: { version: 8, state: "activating", at: F.iso(6000) } }),
      python("unit-restoring", "恢复中", { state: "stopping", running: false, phase: "restoring" }),
      python("unit-cut", "恢复被打断", { state: "stopped", running: false, failure: { code: "RESTORE_INTERRUPTED", message: "" }, lately: { id: "n-cut", kind: "restore-interrupted", at: F.iso(60000) } }),
    ],
    backups: { "unit-restoring": [backup("bak_r", 26 * F.HOUR)], "unit-cut": [backup("bak_c", 26 * F.HOUR)] },
    restores: {
      "unit-restoring": { service_id: "ws-unit-restoring", operation_id: "op-r", backup_id: "bak_r", state: "restoring", created_at: F.iso(20000) },
      "unit-cut": { service_id: "ws-unit-cut", operation_id: "op-c", backup_id: "bak_c", previous_id: "bak_p", kept: true, state: "failed", error: { code: "RESTORE_INTERRUPTED", message: "" }, created_at: F.iso(3 * F.MIN), finished_at: F.iso(2 * F.MIN) },
    },
  };
}
/** What the block at the top of a service's overview says, and its buttons in order. */
async function topOf(page) {
  const block = page.locator(".overview .now");
  await block.waitFor();
  await page.waitForTimeout(700);
  const buttons = await block.locator(".acts .pg-btn").evaluateAll((list) => list.map((b) => { const r = b.getBoundingClientRect(); return { text: b.innerText.trim(), solid: b.classList.contains("pg-btn--solid"), disabled: b.disabled, loading: b.classList.contains("is-loading"), w: Math.round(r.width), h: Math.round(r.height), y: Math.round(r.top) }; }));
  return { block, words: await text(block), buttons };
}
/** The panel open, from the rail at a desktop's width, from the menu at a phone's. */
async function openPanel(page) {
  const entry = page.getByTestId("web-services-open");
  if (!(await visible(entry))) {
    await page.getByRole("button", { name: "打开菜单" }).click();
    await page.waitForTimeout(400);
  }
  await entry.click();
  await until("面板", () => visible(page.getByTestId("web-services-panel")));
}
async function openService(page, name) {
  if (!(await visible(page.getByTestId("web-service-row").first()))) await page.getByTestId("web-service-back").click().catch(() => {});
  await page.getByTestId("web-service-row").filter({ hasText: name }).first().locator(".main").click();
  await until(`${name} 的概览`, () => visible(page.getByTestId("web-service-page")));
}
async function usageOf(page) {
  const block = page.getByTestId("web-service-usage");
  await until("用量曲线", () => visible(page.getByTestId("web-service-usage-cpu")), 15000);
  await block.scrollIntoViewIfNeeded();
  await page.waitForTimeout(500);
  return block;
}

/** Board 58's block in each of its states, at a desktop's width and at a phone's (where one under another, 51). */
async function statesAt(browser, viewport, label) {
  const phone = viewport.width < 600;
  const { made, page } = await context(browser, viewport, { sites: [F.boardSite()], ...states() });
  try {
    await openPanel(page);
    const expect = [
      ["启动中", "starting", (t) => /正在启动/.test(t.words) && /v7\.0\.0 · 已等 \d+ 秒，最多等 120 秒/.test(t.words) && t.buttons.map((b) => b.text).join() === "停止"],
      ["没响应", "unresponsive", (t) => /没有响应/.test(t.words) && /v7\.0\.0 · 健康检查 \/health 连续 3 次没过/.test(t.words) && t.buttons[0]?.text === "重启" && t.buttons[0].solid && t.buttons[1]?.text === "看日志" && t.buttons.length === 2],
      ["换版中", "swapping", (t) => /正在运行/.test(t.words) && /v7\.0\.0 · 正在换上 v8\.0\.0，已等/.test(t.words) && t.buttons.length === 3 && t.buttons[0].solid && !t.buttons[0].disabled && t.buttons.slice(1).every((b) => b.disabled && !b.loading)],
      ["恢复中", "restoring", (t) => /正在恢复数据/.test(t.words) && /用的是 .+ 的备份。服务停着，好了会启动 v7\.0\.0/.test(t.words) && t.buttons.length === 0],
      ["恢复被打断", "cut", (t) => /恢复数据被打断，服务停着/.test(t.words) && /上次恢复做到一半时 Pogo 重启了。现在的数据在恢复前自动留了一份/.test(t.words) && t.buttons.map((b) => b.text).join() === "再恢复一次,直接启动" && t.buttons[0].solid && !t.buttons[1].solid],
    ];
    for (const [name, key, ok] of expect) {
      await openService(page, name);
      const top = await topOf(page);
      check(`${label} · ${key}：照 58 的字和按钮`, ok(top), `${top.words.slice(0, 90)} | ${JSON.stringify(top.buttons.map((b) => [b.text, b.solid ? "solid" : "", b.disabled ? "disabled" : ""]))}`);
      if (phone && top.buttons.length) {
        const across = top.buttons.length > 1 && top.buttons.every((b) => b.y === top.buttons[0].y);
        const stacked = top.buttons.every((b, i) => b.h === 44 && (!i || b.y > top.buttons[i - 1].y));
        check(`${label} · ${key}：按钮 ${key === "swapping" ? "并排" : "竖排"}、44 高`, key === "swapping" ? across && top.buttons.every((b) => b.h === 44) : stacked, JSON.stringify(top.buttons.map((b) => [b.w, b.h, b.y])));
      }
      await shot(page, `${phone ? "phone" : "desktop"}-state-${key}`, page.locator(".overview .now"));
      await page.getByTestId("web-service-back").click();
    }
    // 再恢复一次 asks first, as putting a backup back does anywhere (a sheet on a phone).
    await openService(page, "恢复被打断");
    await (await topOf(page)).block.getByTestId("web-service-restore-again").click();
    const box = page.locator(".el-message-box");
    await until("再恢复一次先问", () => visible(box));
    check(`${label} · 再恢复一次先问一句`, /恢复这份备份？/.test(await text(box)), await text(box));
    await page.waitForTimeout(400);
    await shot(page, `${phone ? "phone" : "desktop"}-state-cut-ask`);
    await fits(page, `${label} · 再恢复一次`);
    await box.getByRole("button", { name: "取消" }).click();
  } finally {
    await made.close();
  }
}

/** The overview's line of what a service uses, once it has figures. */
async function summaryOf(page) {
  const block = page.getByTestId("web-service-usage-summary");
  await until("概览的用量一行", async () => (await block.locator(".cell").count()) === 3, 15000);
  await block.scrollIntoViewIfNeeded();
  await page.waitForTimeout(300);
  return block;
}
/** The limits under the curves, read only until 修改. */
async function limitsOf(page) {
  const limits = page.getByTestId("web-service-limits");
  await until("限额", () => visible(limits));
  return limits;
}
const focusIn = (page, id) => page.evaluate((testid) => !!document.activeElement?.closest(`[data-testid="${testid}"]`), id);
/** Buttons as they stand: words, height, top. */
const buttonsOf = (locator) => locator.locator(".pg-btn").evaluateAll((list) => list.map((b) => { const r = b.getBoundingClientRect(); return { text: b.innerText.trim(), w: Math.round(r.width), h: Math.round(r.height), y: Math.round(r.top), solid: b.classList.contains("pg-btn--solid") }; }));

async function desktop(browser) {
  const { made, page } = await context(browser, DESKTOP, { sites: [F.boardSite()] });
  try {
    await openPanel(page);
    await openService(page, "扩线原料");
    // The overview: one line of figures, and the way to the curves (the user's word on 11-27).
    const summary = await summaryOf(page);
    const line = await text(summary);
    check("概览里用量是一行：CPU、内存、线程数各写现在的和上限，右边“看曲线”", line === "用量 看曲线 CPU 0.12 / 1 核 内存 236 / 512 MB 线程数 31 / 128", line);
    check("概览里没有曲线、时间范围和数据表，只有三条小线", !(await visible(page.getByTestId("web-service-usage"))) && (await summary.locator(".spark").count()) === 3);
    const cells = await summary.locator(".cell").evaluateAll((list) => list.map((c) => Math.round(c.getBoundingClientRect().top)));
    check("三项在一行", cells.every((y) => y === cells[0]), cells.join(" "));
    const order = await page.evaluate(() => [...document.querySelectorAll(".overview > *")].map((el) => el.querySelector("h4, h3")?.textContent?.trim() || el.className));
    check("概览的排法：状态、访问地址、用量、健康、运行数据、谁能改（51）", /正在运行.*访问地址.*用量.*健康.*运行数据.*谁能改/.test(order.join(" ")), order.join(" / "));
    await shot(page, "desktop-overview");
    await shot(page, "desktop-overview-usage", summary);

    // 看曲线: the 资源 tab, between 文件 and 配置, the curves on top and the limits under them.
    await summary.getByTestId("web-service-usage-curves").click();
    await until("看曲线到资源页", async () => (await page.getByTestId("web-service-tab-resources").getAttribute("aria-selected")) === "true");
    const tabs = await page.locator('[data-testid^="web-service-tab-"]').allInnerTexts();
    check("常驻服务六个标签，资源在文件和配置之间", tabs.map((t) => t.trim()).join(" ") === "概览 版本 文件 资源 配置 日志", tabs.join(" "));
    const block = await usageOf(page);
    const words = await text(block);
    check("资源页上面是三张曲线，各写现在的和上限", /CPU 0\.12 \/ 1 核/.test(words) && /内存 236 \/ 512 MB/.test(words) && /线程数 31 \/ 128/.test(words), words.slice(0, 160));
    check("时间范围默认 15 分钟，旁边是数据表", /最近 15 分钟 · 每 5 秒读一次/.test(words) && (await block.getByRole("button", { name: "15 分钟" }).getAttribute("aria-pressed")) === "true" && await visible(block.getByRole("button", { name: "数据表" })));
    const limits = await limitsOf(page);
    const table = await text(limits);
    check("下面是只读的限额表：没人设过的标“默认”，右上一个“修改”", table === "限额 修改 CPU 1 核 默认 内存 768 MB 默认 线程数 128 默认 启动等待 120 秒 默认", table);
    check("没点“修改”时没有下拉框", (await limits.locator(".el-select").count()) === 0);
    await page.waitForTimeout(300);
    await shot(page, "desktop-unit-resources");
    await shot(page, "desktop-usage", block);
    const cpu = page.getByTestId("web-service-usage-cpu").locator(".plot");
    const box = await cpu.boundingBox();
    await page.mouse.move(box.x + box.width * 0.62, box.y + box.height / 2);
    await page.waitForTimeout(300);
    check("指着某一刻，三张图的头上都是那一刻的读数", /\d\d:\d\d:\d\d 的读数/.test(await text(block)));
    await shot(page, "desktop-usage-pointed", block);
    await page.mouse.move(5, 5);
    await block.getByRole("button", { name: "数据表" }).click();
    await page.waitForTimeout(300);
    const readings = await text(block.getByTestId("web-service-usage-table"));
    check("数据表：时间、CPU、内存、线程数，说明在表下面", /时间 CPU 内存 线程数/.test(readings) && /最近的 \d+ 条，新的在上面。每 5 秒读一次，最多留一小时；Pogo 重启后从头记。/.test(await text(block)));
    await shot(page, "desktop-usage-table", block);
    await block.getByRole("button", { name: "收起数据表" }).click();
    await fits(page, "桌面 · 资源");

    // 修改: the rows turn into the choices, focus on the first; running, saving restarts it.
    await limits.getByTestId("web-service-limits-edit").click();
    await until("改的样子", () => visible(page.getByTestId("web-service-resource-memory_mib")));
    await page.waitForTimeout(200);
    check("点了“修改”，焦点在第一个下拉框", await focusIn(page, "web-service-resource-cpus"));
    const edit = await text(limits);
    check("在跑：上面一句会断几秒，按钮写“保存并重启”，旁边“取消”", /保存后会重启这个服务，中间会断几秒。/.test(edit) && (await buttonsOf(limits.locator(".acts"))).map((b) => b.text).join() === "取消,保存并重启", edit);
    await page.getByTestId("web-service-resource-memory_mib").click();
    await page.locator(".el-select-dropdown__item:visible", { hasText: "1 GB" }).first().click();
    await until("一处没保存", async () => /1 处修改还没保存/.test(await text(limits)));
    await page.waitForTimeout(300);
    await shot(page, "desktop-unit-resources-edit");
    await limits.getByTestId("web-service-limits-cancel").click();
    await until("取消回到只读", async () => (await limits.locator(".el-select").count()) === 0 && /内存 768 MB 默认/.test(await text(limits)));
    check("取消就回到只读，改的不留", true);

    // 配置: what it may use is not here any more.
    await page.getByTestId("web-service-tab-config").click();
    const config = page.locator("#web-service-panel-config");
    await until("配置页", async () => /环境变量/.test(await text(config)));
    const configWords = await text(config);
    check("配置页没有资源那一组，也没有曲线", !/CPU|内存|线程数|启动等待/.test(configWords) && !(await visible(page.getByTestId("web-service-usage"))) && !(await visible(page.getByTestId("web-service-limits"))), configWords.slice(0, 200));
    await shot(page, "desktop-config");

    // Near a limit: amber in the overview's line; the sentence and 调高内存 are with the curves.
    await page.getByTestId("web-service-back").click();
    await openService(page, "工单看板");
    const nearLine = await summaryOf(page);
    check("接近上限：概览那一行的内存琥珀色", /near/.test(await nearLine.getByTestId("web-service-usage-now-memory").getAttribute("class")) && /内存 440 \/ 512 MB 接近上限/.test(await text(nearLine)), await text(nearLine));
    await shot(page, "desktop-overview-usage-near", nearLine);
    await nearLine.getByTestId("web-service-usage-curves").click();
    const near = await usageOf(page);
    const nearWords = await text(near);
    check("资源页上：读数琥珀色，写出“接近上限”和一句话，给“调高内存”", /内存 接近上限 440 \/ 512 MB/.test(nearWords) && /内存用到八成了，还在涨。到上限会被停掉。/.test(nearWords) && await visible(near.getByRole("button", { name: "调高内存" })), nearWords.slice(0, 200));
    check("上限画成虚线，那一截底色变琥珀", (await near.locator(".limit-line").count()) >= 1 && (await near.locator(".band").count()) === 1);
    await shot(page, "desktop-usage-near", near);
    await near.getByRole("button", { name: "调高内存" }).click();
    await until("限额打开，焦点在内存", () => focusIn(page, "web-service-resource-memory_mib"), 5000);
    check("“调高内存”就在这一页打开限额，焦点在内存上", true);
    await shot(page, "desktop-unit-raise", await limitsOf(page));

    // Stopped at its memory limit: 调高内存 from the overview opens the same, and it says only 保存.
    await page.getByTestId("web-service-back").click();
    await openService(page, "行情抓取");
    await (await topOf(page)).block.getByRole("button", { name: "调高内存" }).click();
    await until("到资源页，限额打开，焦点在内存", async () => (await page.getByTestId("web-service-tab-resources").getAttribute("aria-selected")) === "true" && await focusIn(page, "web-service-resource-memory_mib"), 8000);
    const stoppedLimits = await limitsOf(page);
    check("没在跑：按钮只写“保存”，没有会断几秒那句", (await buttonsOf(stoppedLimits.locator(".acts"))).map((b) => b.text).join() === "取消,保存" && !/会断几秒/.test(await text(stoppedLimits)));
    const stopped = await usageOf(page);
    const stoppedWords = await text(stopped);
    check("到了上限被停掉：头上写“被停掉了”，线停在上限，红点", /内存 被停掉了/.test(stoppedWords) && (await stopped.locator(".end").count()) === 1 && /\d\d:\d\d 内存到了上限，被停掉了。/.test(stoppedWords), stoppedWords.slice(0, 200));
    await shot(page, "desktop-usage-stopped", stopped);
    await stoppedLimits.getByTestId("web-service-limits-cancel").click();

    // A conversation's own service: its 资源 page the same way, the footer as it was.
    await page.getByTestId("web-service-back").click();
    await openService(page, "页面预览");
    await page.getByTestId("web-site-tab-config").click();
    await usageOf(page);
    const siteLimits = await limitsOf(page);
    const siteTable = await text(siteLimits);
    check("只在会话里的服务：资源页也是曲线在上、只读限额在下", siteTable === "限额 修改 CPU 1 核 默认 内存 512 MB 默认 线程数 128 默认 启动等待 60 秒 默认", siteTable);
    check("页脚那句照旧", /只管这一个服务。留下来以后，还能设环境变量和密钥。/.test(await text(page.getByTestId("web-service-resources"))));
    await page.waitForTimeout(300);
    await shot(page, "desktop-site-resources");
    await siteLimits.getByTestId("web-service-limits-edit").click();
    await until("改的样子", () => visible(page.getByTestId("web-service-resource-memory_mib")));
    await page.getByTestId("web-service-resource-memory_mib").click();
    await page.locator(".el-select-dropdown__item:visible", { hasText: "1 GB" }).first().click();
    await until("一处没保存", async () => /1 处修改还没保存/.test(await text(siteLimits)));
    check("会话里的服务在跑：也写“保存并重启”", (await buttonsOf(siteLimits.locator(".acts"))).map((b) => b.text).join() === "取消,保存并重启");
    await page.waitForTimeout(300);
    await shot(page, "desktop-site-resources-edit");
    await siteLimits.getByTestId("web-service-limits-cancel").click();
    await fits(page, "桌面 · 会话里的服务的资源页");

    // Menus and dialogs wider than a phone stay as they were.
    await page.getByTestId("web-service-page-more").click();
    await page.waitForTimeout(300);
    check("桌面上“更多”仍是贴着按钮的菜单", (await page.locator(".pg-menu.is-sheet").count()) === 0 && await visible(page.locator(".pg-menu")));
    await shot(page, "desktop-more-menu");
    await page.keyboard.press("Escape");
  } finally {
    await made.close();
  }
}

async function phone(browser) {
  // One version waits for the owner, and 行情抓取 failed: the top bar has its button.
  const { made, page, fake } = await context(browser, PHONE, { sites: [F.boardSite()], ...waiting() });
  try {
    const top = page.getByTestId("phone-web-services");
    await until("顶栏的 Web 服务按钮", () => visible(top), 15000);
    check("有事时顶栏多一个按钮，名字写着几件", (await top.getAttribute("aria-label")) === "Web 服务，1 个等你确认，1 个出错了", await top.getAttribute("aria-label"));
    check("角标写几件，出错是红点", (await text(top.locator(".phone-web-count"))) === "1" && await visible(top.locator(".phone-web-dot")));
    const order = await page.evaluate(() => [...document.querySelectorAll(".topbar.phone > button, .topbar.phone .pg-menu-anchor > button")].map((b) => b.getAttribute("data-testid") || b.className));
    check("按钮在新会话左边", order.indexOf("phone-web-services") === order.indexOf("phone-new") - 1, order.join(" "));
    await shot(page, "phone-topbar");
    await fits(page, "手机 · 对话页");

    await page.getByRole("button", { name: "打开菜单" }).click();
    await page.waitForTimeout(500);
    const entry = page.getByTestId("web-services-open");
    const rows = await page.evaluate(() => [...document.querySelectorAll("#pg-drawer-panels .rail-btn")].map((b) => ({ id: b.getAttribute("data-testid") || "", top: Math.round(b.getBoundingClientRect().top), width: Math.round(b.getBoundingClientRect().width) })));
    check("菜单的“面板”里 Web 服务在第一行，占满一行", rows[0]?.id === "web-services-open" && rows[0].width > rows[1]?.width * 1.5 && rows[1]?.top > rows[0].top, JSON.stringify(rows.slice(0, 3)));
    check("右边写状态", (await text(entry.getByTestId("web-services-news"))) === "1 个等你确认");
    await shot(page, "phone-menu");
    await page.getByTestId("drawer-scrim").click({ position: { x: 380, y: 400 } }).catch(() => page.keyboard.press("Escape"));
    await page.waitForTimeout(500);

    await top.click();
    await until("两件事：进列表", () => visible(page.getByTestId("web-service-row").first()));
    check("两件事等你：点了进列表", await visible(page.getByTestId("web-service-row").first()));
    await shot(page, "phone-list");

    await openService(page, "扩线原料");
    await page.waitForTimeout(600);
    // The page's head: its name, and under it what it is written in (66).
    const head = await page.locator(".page-head .title").evaluate((el) => { const [name, kind] = [el.querySelector(".name"), el.querySelector(".kind")].map((e) => e.getBoundingClientRect()); return { nameTop: Math.round(name.top), kindTop: Math.round(kind.top), kindLeft: Math.round(kind.left), nameLeft: Math.round(name.left), kind: el.querySelector(".kind").textContent }; });
    check("手机上服务页的标题两行：名字，下面一行“Java 17”", head.kindTop > head.nameTop && Math.abs(head.kindLeft - head.nameLeft) <= 1 && head.kind === "Java 17", JSON.stringify(head));
    // A card waiting for the owner: its two answers side by side, 44 high, 查看改动 under them (66).
    const card = await page.getByTestId("web-service-request").evaluate((el) => {
      const buttons = [...el.querySelectorAll(".acts .pg-btn")].map((b) => { const r = b.getBoundingClientRect(); return { w: Math.round(r.width), h: Math.round(r.height), y: Math.round(r.top) }; });
      const link = el.querySelector(".acts .link").getBoundingClientRect();
      return { buttons, link: { y: Math.round(link.top), center: Math.round(link.left + link.width / 2) }, middle: Math.round(el.getBoundingClientRect().left + el.getBoundingClientRect().width / 2) };
    });
    check("等你确认的卡：两个按钮并排、44 高、一样宽，“查看改动”在下面一行", card.buttons.length === 2 && card.buttons.every((b) => b.h === 44 && b.y === card.buttons[0].y) && Math.abs(card.buttons[0].w - card.buttons[1].w) <= 1 && card.link.y > card.buttons[0].y && Math.abs(card.link.center - card.middle) <= 2, JSON.stringify(card));
    const acts = await page.locator(".now .acts .pg-btn").evaluateAll((list) => list.map((b) => { const r = b.getBoundingClientRect(); return { w: Math.round(r.width), h: Math.round(r.height), y: Math.round(r.top) }; }));
    check("状态块的三个按钮并排、平分宽度、44 高", acts.length === 3 && acts.every((b) => b.h === 44 && Math.abs(b.w - acts[0].w) <= 1 && b.y === acts[0].y), JSON.stringify(acts));
    check("访问地址一行 44 高", Math.round((await page.locator(".overview .address").boundingBox()).height) === 44);
    await shot(page, "phone-overview");
    const summary = await summaryOf(page);
    const cells = await summary.locator(".cell").evaluateAll((list) => list.map((c) => { const r = c.getBoundingClientRect(); return { y: Math.round(r.top), w: Math.round(r.width) }; }));
    check("手机上概览的用量也是一行三项", cells.length === 3 && cells.every((c) => c.y === cells[0].y && c.w >= 90), JSON.stringify(cells));
    await shot(page, "phone-overview-usage", summary);
    await fits(page, "手机 · 概览");

    // 资源: the curves, then the limits a row each, 修改 44 high; changing, the buttons one under another (66).
    await summary.getByTestId("web-service-usage-curves").click();
    await until("看曲线到资源页", async () => (await page.getByTestId("web-service-tab-resources").getAttribute("aria-selected")) === "true");
    const block = await usageOf(page);
    const ranges = await block.getByRole("button", { name: "15 分钟" }).boundingBox();
    const table = await block.getByRole("button", { name: "数据表" }).boundingBox();
    check("手机上时间范围的按钮 36 高，数据表是 44 的图标按钮", Math.round(ranges.height) === 36 && Math.round(table.width) === 44 && Math.round(table.height) === 44, `${Math.round(ranges.height)} ${Math.round(table.width)}×${Math.round(table.height)}`);
    const chart = await page.getByTestId("web-service-usage-memory").boundingBox();
    check("三张图占满宽", chart.width >= PHONE.width - 40, String(Math.round(chart.width)));
    await shot(page, "phone-usage", block);
    const limits = await limitsOf(page);
    const rowsOf = await limits.locator("tr").evaluateAll((list) => list.map((r) => Math.round(r.getBoundingClientRect().height)));
    const change = await limits.getByTestId("web-service-limits-edit").boundingBox();
    check("只读的限额一项一行（52 高），“修改” 44 高", rowsOf.length === 4 && rowsOf.every((h) => h === 52) && Math.round(change.height) === 44, `${rowsOf.join(" ")} ${Math.round(change.height)}`);
    await limits.scrollIntoViewIfNeeded();
    await page.waitForTimeout(300);
    await shot(page, "phone-unit-resources");
    await limits.getByTestId("web-service-limits-edit").click();
    await until("改的样子", () => visible(page.getByTestId("web-service-resource-memory_mib")));
    await page.getByTestId("web-service-resource-memory_mib").click();
    await page.locator(".el-select-dropdown__item:visible", { hasText: "1 GB" }).first().click();
    await until("一处没保存", async () => /1 处修改还没保存/.test(await text(limits)));
    const selects = await limits.locator(".el-select__wrapper").evaluateAll((list) => list.map((w) => Math.round(w.getBoundingClientRect().height)));
    const limitActs = await buttonsOf(limits.locator(".acts"));
    check("改的时候下拉框 44 高", selects.length === 4 && selects.every((h) => h === 44), selects.join(" "));
    check("保存并重启在上、取消在下，竖排 48 高、占满宽", limitActs.map((b) => b.text).join() === "保存并重启,取消" && limitActs.every((b) => b.h === 48 && b.w >= PHONE.width - 40) && limitActs[0].y < limitActs[1].y && limitActs[0].solid, JSON.stringify(limitActs));
    await page.getByTestId("web-service-limits-save").scrollIntoViewIfNeeded();
    await page.waitForTimeout(300);
    await shot(page, "phone-unit-resources-edit");
    await fits(page, "手机 · 资源页");
    await limits.getByTestId("web-service-limits-cancel").click();
    await page.getByTestId("web-service-tab-overview").click();

    // 更多: from the bottom, rows 52 high, 取消 at the foot.
    await page.getByTestId("web-service-page-more").click();
    const sheet = page.locator(".pg-menu.is-sheet");
    await until("从底部升起的菜单", () => visible(sheet));
    await page.waitForTimeout(400);
    const placed = await sheet.boundingBox();
    const row = await sheet.getByRole("menuitem", { name: "重启" }).boundingBox();
    const cancel = await sheet.getByTestId("pg-menu-cancel").boundingBox();
    check("“更多”从底部升起，一行 52 高，最下面一个“取消”", Math.round(placed.y + placed.height) === PHONE.height && Math.round(row.height) === 52 && Math.round(cancel.height) === 48 && cancel.y > row.y, `${Math.round(placed.y + placed.height)} ${Math.round(row.height)} ${Math.round(cancel.height)}`);
    check("上面写着是哪个服务", (await text(sheet.locator(".pg-menu__title"))) === "扩线原料");
    const entries = await sheet.locator(".pg-menu__row").evaluateAll((list) => list.map((row) => row.innerText.trim()));
    check("“在工作区打开”在“用服务包更新…”上面", entries.indexOf("在工作区打开") >= 0 && entries.indexOf("在工作区打开") === entries.indexOf("用服务包更新…") - 1, entries.join(" / "));
    await shot(page, "phone-more-sheet");
    await fits(page, "手机 · 更多");
    await sheet.getByTestId("pg-menu-cancel").click();
    await until("菜单收起", async () => !(await visible(sheet)));

    // Deleting: from the bottom, the one at risk on top, not dark; focus on 取消.
    await page.getByTestId("web-service-page-more").click();
    await page.getByRole("menuitem", { name: "删除…" }).click();
    const dialog = page.locator(".el-dialog.pg-sheet");
    await until("删除的对话框", () => visible(dialog));
    await page.waitForTimeout(500);
    const d = await dialog.boundingBox();
    const buttons = await dialog.locator(".el-dialog__footer .pg-btn").evaluateAll((list) => list.map((b) => ({ text: b.innerText.trim(), h: Math.round(b.getBoundingClientRect().height), y: Math.round(b.getBoundingClientRect().top), focused: b === document.activeElement })));
    check("删除从底部升起", Math.round(d.y + d.height) === PHONE.height && Math.round(d.width) === PHONE.width, `${Math.round(d.y + d.height)} ${Math.round(d.width)}`);
    check("按钮 48 高、竖排：删除、先导出、取消", buttons.map((b) => b.text).join("、") === "删除、先导出、取消" && buttons.every((b) => b.h === 48) && buttons[0].y < buttons[1].y && buttons[1].y < buttons[2].y, JSON.stringify(buttons));
    check("默认焦点在“取消”", buttons[2]?.focused === true);
    await shot(page, "phone-delete-sheet");
    await fits(page, "手机 · 删除");
    await dialog.locator(".el-dialog__footer .pg-btn").last().click();
    await until("对话框收起", async () => !(await visible(dialog)));

    // Renaming: a field 48 high at 16, so the phone does not zoom.
    await page.getByTestId("web-service-page-more").click();
    await page.getByRole("menuitem", { name: "改名…" }).click();
    const rename = page.locator('.el-dialog.pg-sheet[data-testid="web-service-rename"]');
    await until("改名的对话框", () => visible(rename));
    await page.waitForTimeout(500);
    const field = await rename.locator(".el-input__wrapper").evaluate((el) => ({ h: Math.round(el.getBoundingClientRect().height), size: getComputedStyle(el.querySelector("input")).fontSize }));
    check("要填字的框高 48、字号 16", field.h === 48 && field.size === "16px", JSON.stringify(field));
    await shot(page, "phone-rename-sheet");
    await rename.getByRole("button", { name: "取消" }).click();
    await until("对话框收起", async () => !(await visible(rename)));

    // Going back to an earlier version asks the same way, from the bottom.
    await page.getByTestId("web-service-tab-versions").click();
    const fifth = page.getByTestId("web-service-version").filter({ hasText: "v5.0.0" }).first();
    await until("版本列表", () => visible(fifth));
    // A phone has no pointer to show a row's own button: it is in the row's 更多, which rises from the bottom too (52).
    await fifth.locator(".more").click();
    const rowSheet = page.locator(".pg-menu.is-sheet");
    await until("v5.0.0 的“更多”", () => visible(rowSheet));
    await page.waitForTimeout(400);
    check("版本行的“更多”也从底部升起，写着是哪一版", (await text(rowSheet.locator(".pg-menu__title"))) === "v5.0.0");
    await shot(page, "phone-version-sheet");
    await rowSheet.getByRole("menuitem", { name: /^退回/ }).click();
    const box = page.locator(".el-message-box.pg-sheet");
    await until("退回的确认", () => visible(box));
    await page.waitForTimeout(500);
    const b = await box.boundingBox();
    const asks = await box.locator(".el-message-box__btns .el-button").evaluateAll((list) => list.map((x) => ({ text: x.innerText.trim(), h: Math.round(x.getBoundingClientRect().height), y: Math.round(x.getBoundingClientRect().top) })));
    const ordered = [...asks].sort((x, y) => x.y - y.y).map((x) => x.text);
    check("退回从底部升起，按钮竖排：退回 v5.0.0 在上、取消在下", Math.round(b.y + b.height) === PHONE.height && ordered.join("、") === "退回 v5.0.0、取消" && asks.every((x) => x.h === 48), `${Math.round(b.y + b.height)} ${JSON.stringify(asks)}`);
    await shot(page, "phone-rollback-sheet");
    await fits(page, "手机 · 退回");
    await box.getByRole("button", { name: "取消" }).click();
    await until("确认收起", async () => !(await visible(box)));
    // The list of versions at a phone's width: nothing in it can be scrolled sideways (the 更多 at the
    // end of a row used to let it, by 4px, through its touch area).
    await fits(page, "手机 · 版本列表");

    // 在工作区打开 from 更多 goes the way of the 文件 page's button: where there are copies to choose
    // from, that page says so and offers them; chosen, the copy opens in the files panel.
    await page.getByTestId("web-service-tab-overview").click();
    fake.fail(/POST .*\/workspace\/open$/, 409, "WORKSPACE_COPY_CHOICE", { reason: "multiple-copies", project_roots: ["copy-a", "copy-b"] });
    await page.getByTestId("web-service-page-more").click();
    await page.locator(".pg-menu.is-sheet").getByRole("menuitem", { name: "在工作区打开" }).click();
    await until("文件页说要选哪一份", async () => /找到多份已有副本，请选择要共用的文件夹。/.test(await text(page.getByTestId("web-service-page"))), 8000);
    const choices = await page.getByTestId("web-service-page").getByRole("button", { name: /^copy-/ }).allInnerTexts();
    check("“在工作区打开”走文件页那条路：有几份时到文件页，写清要选哪份，给出可选的文件夹", choices.join() === "copy-a,copy-b", choices.join());
    await shot(page, "phone-workspace-choose");
    await page.getByTestId("web-service-page").getByRole("button", { name: "copy-a" }).click();
    await until("选了以后在文件面板里打开", async () => !(await visible(page.getByTestId("web-services-panel"))), 8000);
    check("选了一份就在文件面板里打开", true);
    // The files panel covers a phone's screen: its own 关闭 takes it away.
    await page.locator("aside.dock").getByRole("button", { name: /^关闭( · .+)?$/ }).first().click();
    await page.waitForTimeout(500);
    await openPanel(page);

    // Stopped at its memory limit: the block's buttons one under another, the likeliest on top.
    await page.getByTestId("web-service-back").click();
    await openService(page, "行情抓取");
    await page.waitForTimeout(600);
    const stacked = await page.locator(".now .acts .pg-btn").evaluateAll((list) => list.map((b) => { const r = b.getBoundingClientRect(); return { text: b.innerText.trim(), w: Math.round(r.width), h: Math.round(r.height), y: Math.round(r.top) }; }));
    check("出错时竖排，主按钮在上", stacked.length >= 2 && stacked[0].text === "调高内存" && stacked.every((b, i) => b.h === 44 && (!i || b.y > stacked[i - 1].y)) && stacked[0].w >= PHONE.width - 40, JSON.stringify(stacked));
    await shot(page, "phone-failed");
    await page.locator(".now .acts .pg-btn").first().click();
    await until("调高内存：资源页，限额打开，焦点在内存", async () => (await page.getByTestId("web-service-tab-resources").getAttribute("aria-selected")) === "true" && await focusIn(page, "web-service-resource-memory_mib"), 8000);
    const usage = await usageOf(page);
    check("手机上也看得出到了上限被停掉", /内存 被停掉了/.test(await text(usage)));
    await shot(page, "phone-failed-usage", usage);
    await fits(page, "手机 · 出错的服务");
    await page.getByTestId("web-service-limits-cancel").click();

    // A conversation's own service: the same page, with the footer as it was.
    await page.getByTestId("web-service-back").click();
    await openService(page, "页面预览");
    await page.getByTestId("web-site-tab-config").click();
    await usageOf(page);
    const siteLimits = await limitsOf(page);
    await siteLimits.scrollIntoViewIfNeeded();
    await page.waitForTimeout(300);
    await shot(page, "phone-site-resources");
    await siteLimits.getByTestId("web-service-limits-edit").click();
    await until("改的样子", () => visible(page.getByTestId("web-service-resource-memory_mib")));
    await page.getByTestId("web-service-limits-save").scrollIntoViewIfNeeded();
    await page.waitForTimeout(300);
    await shot(page, "phone-site-resources-edit");
    await fits(page, "手机 · 会话里的服务的资源页");
    await siteLimits.getByTestId("web-service-limits-cancel").click();
  } finally {
    await made.close();
  }

  // Nothing waits: no button in the top bar, and Web services are a row like the others.
  const calm = await context(browser, PHONE, { sites: [F.boardSite()], units: F.boardUnits().filter((u) => u.state !== "failed") });
  try {
    await calm.page.waitForTimeout(2500);
    check("没事时顶栏没有这个按钮", !(await visible(calm.page.getByTestId("phone-web-services"))));
    await calm.page.getByRole("button", { name: "打开菜单" }).click();
    await calm.page.waitForTimeout(500);
    const rows = await calm.page.evaluate(() => [...document.querySelectorAll("#pg-drawer-panels .rail-btn")].map((b) => ({ id: b.getAttribute("data-testid") || "", width: Math.round(b.getBoundingClientRect().width) })));
    check("没事时 Web 服务也在第一个，和别的一样两个一行", rows[0]?.id === "web-services-open" && Math.abs(rows[0].width - rows[1].width) <= 1, JSON.stringify(rows.slice(0, 2)));
    await shot(calm.page, "phone-menu-calm");
  } finally {
    await calm.made.close();
  }

  // One service wants the person: the button goes straight to it.
  const one = await context(browser, PHONE, { sites: [F.boardSite()], ...waiting(F.boardUnits().filter((u) => u.state !== "failed")) });
  try {
    const top = one.page.getByTestId("phone-web-services");
    await until("顶栏的按钮", () => visible(top), 15000);
    await top.click();
    await until("一件事：直接进那个服务", () => visible(one.page.getByTestId("web-service-page")));
    check("一件事等你：点了直接进那个服务", /扩线原料/.test(await text(one.page.getByTestId("web-service-page").locator(".page-head"))));
    await one.page.waitForTimeout(600);
    await shot(one.page, "phone-one-waiting");
  } finally {
    await one.made.close();
  }
}

(async () => {
  const { chromium } = findPlaywright();
  const browser = await chromium.launch();
  try {
    await desktop(browser);
    await statesAt(browser, DESKTOP, "桌面");
    await phone(browser);
    await statesAt(browser, PHONE, "手机");
  } catch (error) {
    failed++;
    console.log(`FAIL ${error.message}`);
  } finally {
    await browser.close();
  }
  console.log(failed ? `${failed} 项没过` : "全部通过");
  process.exit(failed ? 1 : 0);
})();
