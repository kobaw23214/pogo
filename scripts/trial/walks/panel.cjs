// Board 25 (the right panel), accepted region by region. The board's README.md
// is put in the sample Agent's folder and any report.md taken away; the scripted
// model then makes the one and changes the other in a conversation ("稿上的改动"),
// so the file on show and the changes tab are real, at the board's moment (the
// file was changed at 18:05 today). Each element is measured against the numbers
// in the board's source. Then what the board's words promise and a picture
// cannot show: the panel's width (dragged, double-clicked, by keyboard,
// remembered per Agent, over the conversation in a narrow window), the file's
// ⋯, the keyboard's way through both tabs, and taking the round back.
//
// usage: node pogo/scripts/trial/walks/panel.cjs <port base> <workdir> <out dir> [theme] [WxH]
// Measure in Paper at 1440x900 (the default): the board's colours are Paper's.
// With another skin or size the pictures are taken and the rest is walked;
// nothing is measured.
//
// It empties the sample Agent's folder of everything but its hidden entries
// first: run it on a trial instance, never on anything kept.
const A = require("./board.cjs");
const [base, work, out, theme = "paper", viewport = "1440x900"] = process.argv.slice(2);
if (!base || !work || !out) { console.error("usage: panel.cjs <port base> <workdir> <out dir> [theme] [WxH]"); process.exit(2); }
const lib = A.lib, fs = A.fs, path = A.path;
const inst = lib.instance(base, work);
fs.mkdirSync(out, { recursive: true });
const agent = inst.agentId;
// The sample Agent's name: its folder goes by it in the preview's path (first-use list #20 of 11-15).
const agentName = JSON.parse(fs.readFileSync(path.join(path.resolve(work), "agent.json"), "utf8")).name;
const measuring = theme === "paper" && viewport === "1440x900";
const wide = Number(viewport.split("x")[0]) >= 768;
const root = path.join(path.resolve(work), "workspace", "agents", agent);
const P = "section.panel ";
const row = (rel) => `[data-testid="file-row-agents/${agent}/${rel}"]`;

// ── the board's moment and files ───────────────────────────────────────────────
// The page runs in Singapore's time (board.cjs); "今天 18:05" needs an hour or
// more between the change and now, or the line says "25 分钟前".
const SGT = 8 * 3600_000;
const sgToday = (h, m) => { const d = new Date(Date.now() + SGT); return Date.UTC(d.getUTCFullYear(), d.getUTCMonth(), d.getUTCDate(), h, m) - SGT; };
const NOW = sgToday(20, 30), CHANGED = sgToday(18, 5);
function seed() {
  fs.mkdirSync(root, { recursive: true });
  for (const name of fs.readdirSync(root)) if (!name.startsWith(".")) fs.rmSync(path.join(root, name), { recursive: true, force: true });
  // The scripted model turns the two lines into the run steps (+14 −2) and writes report.md (150 B).
  fs.writeFileSync(path.join(root, "README.md"), "# 示例项目\n\n运行方法：待补充。\n测试方法：待补充。\n");
}

const all = [];
const T = (title, rows) => { if (measuring) all.push({ title, rows: A.table(title, rows) }); };
const { all: behaviour, check } = A.checks();
const shot = (page, name, selector = "section.panel", options) => A.shot(page, selector, path.join(out, `${name}-${theme}-${viewport}.png`), options);
const active = (page) => page.evaluate(() => {
  const el = document.activeElement; if (!el) return null;
  const cs = getComputedStyle(el), r = el.getBoundingClientRect();
  return { testid: el.getAttribute("data-testid") || "", label: el.getAttribute("aria-label") || "", text: (el.textContent || "").replace(/\s+/g, " ").trim().slice(0, 30), role: el.getAttribute("role") || "", expanded: el.getAttribute("aria-expanded"), outline: `${cs.outlineStyle} ${cs.outlineWidth}`, w: Math.round(r.width), h: Math.round(r.height) };
});
const said = (h) => (h ? h.testid || h.label || h.text : "(nothing)");

const openPanel = A.openFiles;

/** A conversation whose one round made report.md and changed README.md, the panel open on its files. */
async function setUp() {
  seed();
  const s = await A.openAt(inst, { theme, viewport, now: NOW });
  const { page } = s;
  // The panel about as wide as the board's (560) on a 1440 window.
  await page.evaluate((id) => localStorage.setItem(`pogo:files-ratio:${id}`, "0.535"), agent);
  await lib.openChat(page, inst);
  if (wide) await lib.newSession(page);
  else { await lib.composer(page).click().catch(() => {}); await page.keyboard.press("Meta+Shift+O"); await page.waitForTimeout(600); }
  await lib.send(page, "稿上的改动");
  const end = Date.now() + 60_000;
  while (Date.now() < end) {
    await lib.allowOnce(page);
    if (await page.evaluate(() => /改好了：新建了 report\.md/.test(document.body.innerText))) break;
    await page.waitForTimeout(500);
  }
  await page.waitForTimeout(1200);
  const when = new Date(CHANGED);
  fs.utimesSync(path.join(root, "report.md"), when, when);
  await openPanel(page);
  return s;
}

// ── looking at a file ─────────────────────────────────────────────────────────
async function fileView(page) {
  await page.locator(P + row("report.md")).click();
  await page.waitForTimeout(1500);
  // The pointer was over where the title now is: let its "#" fade before the picture.
  await page.mouse.move(5, 5);
  await page.waitForTimeout(400);
  const m = (sel, n) => A.measure(page, P + sel, n);
  const panel = await A.measure(page, "section.panel");
  check("the file is on show", !!(await m(".preview .bar")));
  await shot(page, "file");
  if (!measuring) return;
  const inner = panel.x + parseFloat(panel.borderLeftWidth), right = panel.x + panel.w - parseFloat(panel.borderRightWidth || "0");
  const left = (b) => (b ? Math.round((b.x - inner) * 100) / 100 : undefined);
  const rightGap = (b) => (b ? Math.round((right - (b.x + b.w)) * 100) / 100 : undefined);
  const after = (a, b) => (a && b ? Math.round((b.x - (a.x + a.w)) * 100) / 100 : undefined);
  const below = (a, b) => (a && b ? Math.round((b.y - (a.y + a.h)) * 100) / 100 : undefined);

  const head = await m("header.head"), on = await m(".pill.is-on"), off = await m(".pill:not(.is-on)"), count = await m(".pill:not(.is-on) .pill-count");
  const buttons = await page.locator(P + "header.head .pg-iconbtn").evaluateAll((els) => els.filter((el) => el.offsetParent).map((el) => { const r = el.getBoundingClientRect(), cs = getComputedStyle(el); return { label: el.getAttribute("aria-label"), x: r.x, w: r.width, h: r.height, radius: cs.borderRadius, color: cs.color, icon: el.querySelector("svg")?.getBoundingClientRect().width }; }));
  T("25 · 看文件 · 第一行", [
    ["面板", "宽（稿 560，仅记录）", Math.round(panel.w), Math.round(panel.w)],
    ["第一行", "h", 44, head.h], ["第一行", "paddingLeft", 12, head.paddingLeft], ["第一行", "paddingRight", 8, head.paddingRight], ["第一行", "gap", 4, head.columnGap],
    ["第一行", "borderBottomWidth", 1, head.borderBottomWidth], ["第一行", "borderBottomColor", "#f1eeea", head.borderBottomColor],
    ["“文件”（选中）", "离面板左边", 12, left(on)], ["“文件”", "h", 28, on.h], ["“文件”", "paddingLeft", 10, on.paddingLeft], ["“文件”", "borderRadius", 8, on.borderRadius],
    ["“文件”", "backgroundColor", "#f2efea", on.backgroundColor], ["“文件”", "fontSize", 13, on.fontSize], ["“文件”", "lineHeight", 20, on.lineHeight], ["“文件”", "fontWeight", 500, on.fontWeight], ["“文件”", "color", "#22201d", on.color],
    ["“改动”", "和“文件”的间距", 4, after(on, off)], ["“改动”", "color", "#46423c", off.color], ["“改动”", "fontWeight", 400, off.fontWeight], ["“改动”", "字和数字的间距", 6, off.columnGap],
    ["“改动”的数字", "fontSize", 12, count?.fontSize], ["“改动”的数字", "lineHeight", 18, count?.lineHeight], ["“改动”的数字", "color", "#6b655d", count?.color],
    ["右边的按钮", "看着文件时只有搜索和关闭", "在文件里搜索|关闭面板", buttons.map((b) => (/搜索/.test(b.label) ? "在文件里搜索" : /关闭/.test(b.label) ? "关闭面板" : b.label)).join("|")],
    ...buttons.flatMap((b) => [[b.label, "28×28", "28×28", `${b.w}×${b.h}`], [b.label, "borderRadius", 8, b.radius], [b.label, "color", "#6b655d", b.color], [b.label, "图标", 16, b.icon]]),
    ["搜索和关闭", "间距", 4, buttons.length === 2 ? Math.round((buttons[1].x - (buttons[0].x + buttons[0].w)) * 100) / 100 : undefined],
    ["关闭", "离面板右边", 8, buttons.length ? Math.round((right - (buttons[buttons.length - 1].x + buttons[buttons.length - 1].w)) * 100) / 100 : undefined],
  ]);

  const bar = await m(".preview .bar"), back = await m(".preview .bar .back"), backIcon = await m(".preview .bar .back svg");
  const folder = await m(".preview .path-folder"), sep = await m(".preview .path-sep"), name = await m(".preview .path-name");
  const seg = await m("[data-testid=file-view-mode]"), segOn = await m("[data-testid=file-view-mode] .is-on"), segOff = await m("[data-testid=file-view-mode] [role=radio]:not(.is-on)");
  const more = await m("[data-testid=file-more]"), moreIcon = await m("[data-testid=file-more] svg");
  T("25 · 看文件 · 第二行", [
    ["第二行", "h", 40, bar.h], ["第二行", "paddingLeft", 6, bar.paddingLeft], ["第二行", "paddingRight", 8, bar.paddingRight], ["第二行", "gap", 6, bar.columnGap],
    ["第二行", "borderBottomWidth", 1, bar.borderBottomWidth], ["第二行", "borderBottomColor", "#f1eeea", bar.borderBottomColor], ["第二行", "紧接第一行", 0, below(head, bar)],
    ["返回", "离面板左边", 6, left(back)], ["返回", "28×28", "28×28", `${back?.w}×${back?.h}`], ["返回", "borderRadius", 8, back?.borderRadius], ["返回", "color", "#6b655d", back?.color], ["返回", "图标", 16, backIcon?.w],
    ["工作区名", "离返回", 6, after(back, folder)], ["工作区名", "文字（稿上写 workspace；Agent 自己的文件夹叫 Agent 的名字，走查清单 20）", agentName, folder?.text],
    ["工作区名", "fontSize", 13, folder?.fontSize], ["工作区名", "lineHeight", 20, folder?.lineHeight], ["工作区名", "fontWeight", 400, folder?.fontWeight], ["工作区名", "color", "#6b655d", folder?.color],
    ["“/”", "离工作区名", 6, after(folder, sep)], ["“/”", "color", "#6b655d", sep?.color],
    ["文件名", "离“/”", 6, after(sep, name)], ["文件名", "文字", "report.md", name?.text], ["文件名", "fontWeight", 500, name?.fontWeight], ["文件名", "color", "#22201d", name?.color], ["文件名", "fontSize", 13, name?.fontSize],
    ["预览 / 源码", "h（稿 26；a11y 的 a3240261 让能点的东西不小于 24，外框跟着 28）", 28, seg?.h], ["预览 / 源码", "paddingLeft", 2, seg?.paddingLeft], ["预览 / 源码", "borderRadius", 8, seg?.borderRadius], ["预览 / 源码", "backgroundColor", "#f2efea", seg?.backgroundColor],
    ["预览 / 源码", "离右边（更多 28 + 6 + 8）", 42, rightGap(seg)],
    ["“预览”（选中）", "h（稿 22；不小于 24，a3240261）", 24, segOn?.h], ["“预览”", "paddingLeft", 8, segOn?.paddingLeft], ["“预览”", "borderRadius", 6, segOn?.borderRadius], ["“预览”", "fontSize", 12, segOn?.fontSize], ["“预览”", "fontWeight", 500, segOn?.fontWeight],
    ["“预览”", "backgroundColor", "#ffffff", segOn?.backgroundColor], ["“预览”", "boxShadow", "rgba(43, 35, 26, 0.08) 0px 1px 2px 0px", segOn?.boxShadow], ["“预览”", "color", "#22201d", segOn?.color],
    ["“源码”", "h（稿 22；不小于 24，a3240261）", 24, segOff?.h], ["“源码”", "paddingLeft", 8, segOff?.paddingLeft], ["“源码”", "fontSize", 12, segOff?.fontSize], ["“源码”", "fontWeight", 400, segOff?.fontWeight], ["“源码”", "color", "#6b655d", segOff?.color],
    ["更多", "离预览 / 源码", 6, after(seg, more)], ["更多", "28×28", "28×28", `${more?.w}×${more?.h}`], ["更多", "borderRadius", 8, more?.borderRadius], ["更多", "color", "#6b655d", more?.color], ["更多", "图标", 16, moreIcon?.w], ["更多", "离面板右边", 8, rightGap(more)],
  ]);

  // The document: the title, then each line of the list, its bullet and where its words start.
  const title = await m(".preview > .body :is(h1, h2, h3)");
  const items = await page.locator(P + ".preview > .body li").evaluateAll((els) => els.map((li) => {
    const r = li.getBoundingClientRect(), cs = getComputedStyle(li);
    const walker = document.createTreeWalker(li, NodeFilter.SHOW_TEXT, { acceptNode: (n) => (n.textContent.trim() ? NodeFilter.FILTER_ACCEPT : NodeFilter.FILTER_SKIP) });
    const text = walker.nextNode(); const range = document.createRange(); if (text) range.selectNodeContents(text);
    const words = text ? range.getClientRects()[0] : null;
    const bullet = getComputedStyle(li, "::before"), marker = getComputedStyle(li, "::marker");
    return { x: r.x, y: r.y, w: r.width, h: r.height, fontSize: cs.fontSize, lineHeight: cs.lineHeight, color: cs.color, wordsX: words ? words.x : null,
      bullet: bullet.content && bullet.content !== "none" && bullet.content !== "normal" ? bullet.content : cs.listStyleType, bulletColor: bullet.content && bullet.content !== "none" && bullet.content !== "normal" ? bullet.color : marker.color };
  }));
  const [i1, i2] = items;
  T("25 · 看文件 · 文件本身（Markdown 预览）", [
    ["标题", "离面板左边", 28, left(title)], ["标题", "离第二行", 24, below(bar, title)], ["标题", "离面板右边", 28, rightGap(title)],
    ["标题", "fontSize", 20, title?.fontSize], ["标题", "lineHeight", 30, title?.lineHeight], ["标题", "fontWeight", 600, title?.fontWeight], ["标题", "color", "#22201d", title?.color],
    ["列表", "三行", 3, items.length], ["第一行", "离标题", 12, i1 && title ? Math.round((i1.y - (title.y + title.h)) * 100) / 100 : undefined],
    ["每行", "fontSize", 15, i1?.fontSize], ["每行", "lineHeight", 26, i1?.lineHeight], ["每行", "h", 26, i1?.h], ["每行", "color", "#22201d", i1?.color], ["行与行", "间距", 4, i1 && i2 ? Math.round((i2.y - (i1.y + i1.h)) * 100) / 100 : undefined],
    ["圆点", "和标题对齐（离面板左边）", 28, i1 ? Math.round((i1.x - inner) * 100) / 100 : undefined], ["圆点", "是“·”", '"·"', i1?.bullet], ["圆点", "color", "#6b655d", i1?.bulletColor],
    ["每行的字", "离面板左边（圆点 4.22 + 8）", 40.22, i1?.wordsX != null ? Math.round((i1.wordsX - inner) * 100) / 100 : undefined],
  ]);

  const meta = await m("[data-testid=file-meta]");
  T("25 · 看文件 · 底下一行", [
    ["底下一行", "h", 28, meta?.h], ["底下一行", "paddingLeft", 14, meta?.paddingLeft], ["底下一行", "paddingRight", 14, meta?.paddingRight],
    ["底下一行", "borderTopWidth", 1, meta?.borderTopWidth], ["底下一行", "borderTopColor", "#f1eeea", meta?.borderTopColor],
    ["底下一行", "fontSize", 12, meta?.fontSize], ["底下一行", "lineHeight", 18, meta?.lineHeight], ["底下一行", "color", "#6b655d", meta?.color],
    ["底下一行", "文字", "150 B · 今天 18:05 修改", (meta?.text || "").replace(/\s+/g, " ")], ["底下一行", "贴着面板底边", 0, meta ? Math.round((panel.y + panel.h - (meta.y + meta.h)) * 100) / 100 : undefined],
  ]);
}

// ── the file's own ways: how it is shown, ⋯, back ───────────────────────────────
async function fileWays(page) {
  const panel = page.locator("section.panel").first();
  const modes = panel.locator("[data-testid=file-view-mode]");
  if (await modes.isVisible().catch(() => false)) {
    await modes.getByText("源码").click();
    await page.waitForTimeout(400);
    check("源码 shows the file as written", /# 工作区评估记录/.test(await panel.locator(".preview > .body").first().innerText().catch(() => "")));
    await modes.getByText("预览").click();
    await page.waitForTimeout(300);
  } else check("预览 / 源码 is there for a Markdown file", false);
  const more = panel.locator("[data-testid=file-more]");
  await more.focus();
  await page.keyboard.press("Enter");
  await page.waitForTimeout(300);
  const menuText = (await page.locator(".pg-menu[role=menu]").innerText().catch(() => "")).replace(/\s+/g, " ").trim();
  check("⋯ holds edit, copy path and download", /编辑/.test(menuText) && /复制路径/.test(menuText) && /下载/.test(menuText), menuText);
  await shot(page, "file-more", "body");
  await page.keyboard.press("Escape");
  await page.waitForTimeout(250);
  check("Esc closes it and focus returns to ⋯", said(await active(page)) === "file-more", said(await active(page)));
  // The bar by keyboard: back, then the two ways of showing it, then ⋯.
  const back = panel.locator(".preview .back").first();
  await back.focus();
  await page.keyboard.press("Shift+Tab"); await page.keyboard.press("Tab"); // a key press, so the focus counts as the keyboard's
  const b = await active(page);
  check("返回 takes the focus with a 2px ring", /返回/.test(b?.label ?? "") && b?.outline === "solid 2px", JSON.stringify(b));
  await page.keyboard.press("Tab");
  const seg = await active(page);
  check("Tab goes from 返回 to the way it is shown", seg?.role === "radio" && /预览/.test(seg?.text ?? ""), said(seg));
  await page.keyboard.press("ArrowRight");
  await page.waitForTimeout(300);
  check("→ shows the source", /# 工作区评估记录/.test(await panel.locator(".preview > .body").first().innerText().catch(() => "")));
  await page.keyboard.press("ArrowLeft");
  await page.waitForTimeout(300);
  await page.keyboard.press("Tab");
  check("Tab goes on to ⋯", said(await active(page)) === "file-more", said(await active(page)));
  await back.click();
  await page.waitForTimeout(600);
  check("返回 goes back to the list", await panel.locator("[data-testid^=file-row-]").first().isVisible().catch(() => false));
}

// ── the changes ────────────────────────────────────────────────────────────────
async function turnChanges(page) {
  const panel = page.locator("section.panel").first();
  check("the files panel has no duplicate session changes tab", (await panel.getByRole("tab", { name: /本会话的改动/ }).count()) === 0);
  await panel.getByRole("button", { name: "关闭", exact: true }).click();
  const card = page.locator(".turn-review").last();
  const file = card.locator('.preview-row[data-path="report.md"]');
  await file.focus();
  await page.keyboard.press("Enter");
  const selected = card.locator('.file-row[data-selected="true"]');
  await selected.locator("[data-testid=change-diff]").waitFor();
  check("Enter on a turn file opens its own patch", /report\.md/.test(await selected.innerText()));
  await shot(page, "changes", ".turn-review");
  await openPanel(page);
}

// ── the width ──────────────────────────────────────────────────────────────────
async function width(page) {
  if (!wide) return;
  const dock = page.locator("aside.dock").first();
  const grip = page.locator("[data-testid=dock-grip]");
  const dockW = () => dock.evaluate((el) => Math.round(el.getBoundingClientRect().width));
  const room = await page.evaluate(() => { const shell = document.querySelector("aside.dock").parentElement; const side = shell.querySelector(".sidebar"); return shell.clientWidth - (side ? side.clientWidth : 0); });
  const info = await grip.evaluate((el) => ({ w: Math.round(el.getBoundingClientRect().width), role: el.getAttribute("role"), label: el.getAttribute("aria-label"), cursor: getComputedStyle(el).cursor, line: getComputedStyle(el, "::after").width, idle: getComputedStyle(el, "::after").backgroundColor }));
  check("the left edge is a 6px handle, named, with a 2px line inside that does not show until pointed at", info.w === 6 && info.role === "separator" && info.label === "调整面板宽度" && info.cursor === "col-resize" && info.line === "2px" && info.idle === "rgba(0, 0, 0, 0)", JSON.stringify(info));
  await grip.hover();
  await page.waitForTimeout(300);
  const shown = await grip.evaluate((el) => getComputedStyle(el, "::after").backgroundColor);
  if (measuring) T("25 · 左边缘", [["悬停时的线", "颜色", "#bd5f3c", shown], ["线", "宽", 2, info.line]]);
  else check("the line shows while the pointer is on the edge", shown !== "rgba(0, 0, 0, 0)", shown);
  await shot(page, "edge", "aside.dock", { keepPointer: true });
  const start = await dockW();
  await grip.focus();
  await page.keyboard.press("End");
  await page.waitForTimeout(300);
  const min = await dockW();
  await page.keyboard.press("ArrowLeft"); await page.keyboard.press("ArrowLeft");
  await page.waitForTimeout(300);
  const stepped = await dockW();
  check("by keyboard: End is the narrowest (240), ← widens by 24 a press", min === 240 && stepped === 288, JSON.stringify({ start, min, stepped }));
  const box = await grip.boundingBox();
  await page.mouse.move(box.x + 3, box.y + 200);
  await page.mouse.down();
  await page.mouse.move(box.x - 117, box.y + 200, { steps: 6 });
  await page.mouse.up();
  await page.waitForTimeout(300);
  const dragged = await dockW();
  check("dragging the edge left widens the panel by as much", Math.abs(dragged - (stepped + 120)) <= 2, JSON.stringify({ stepped, dragged }));
  const key = `pogo:files-ratio:${agent}`;
  const stored = await page.evaluate((k) => localStorage.getItem(k), key);
  check("the width is remembered for this Agent", !!stored && Math.abs(Number(stored) - dragged / room) < 0.01, JSON.stringify({ key, stored, share: dragged / room }));
  await page.reload({ waitUntil: "load" });
  await page.waitForTimeout(2200);
  await openPanel(page);
  check("it is the same after a reload", Math.abs((await dockW()) - dragged) <= 2, String(await dockW()));
  await page.locator("[data-testid=dock-grip]").dblclick();
  await page.waitForTimeout(350);
  check("a double click goes back to the even split", Math.abs((await dockW()) - Math.round(room / 2)) <= 2, JSON.stringify({ now: await dockW(), half: Math.round(room / 2) }));
  // A narrower window: beside the panel the conversation would have under 480.
  await page.setViewportSize({ width: 1100, height: 800 });
  await page.waitForTimeout(700);
  const over = await page.evaluate(() => { const d = document.querySelector("aside.dock"); const main = document.querySelector(".main"); const sheet = d.querySelector(".dock-inner"); const m = main.getBoundingClientRect(), s = sheet.getBoundingClientRect(); return { overlay: d.classList.contains("overlay"), mainW: Math.round(m.width), covers: s.left < m.right - 1, sheetRight: Math.round(s.right), railLeft: Math.round(d.getBoundingClientRect().left) }; });
  check("in a narrower window the panel lies over the conversation, which keeps its width", over.overlay && over.covers && over.mainW >= 480 && Math.abs(over.sheetRight - over.railLeft) <= 1, JSON.stringify(over));
  await shot(page, "overlay", "body");
  await page.locator("[data-testid=dock-grip]").focus();
  await page.keyboard.press("End");
  await page.waitForTimeout(400);
  const beside = await page.evaluate(() => { const d = document.querySelector("aside.dock"); return { overlay: d.classList.contains("overlay"), dockW: Math.round(d.getBoundingClientRect().width), mainW: Math.round(document.querySelector(".main").getBoundingClientRect().width) }; });
  check("made narrow enough, it stands beside the conversation again", !beside.overlay && beside.dockW === 240 && beside.mainW >= 480, JSON.stringify(beside));
  await page.locator("[data-testid=dock-grip]").dblclick();
  await page.setViewportSize({ width: Number(viewport.split("x")[0]), height: Number(viewport.split("x")[1]) });
  await page.waitForTimeout(600);
  await page.evaluate((id) => localStorage.setItem(`pogo:files-ratio:${id}`, "0.535"), agent);
}

// ── taking the round back ───────────────────────────────────────────────────────
async function undo(page) {
  const panel = page.locator("section.panel").first();
  if (await panel.isVisible()) await panel.getByRole("button", { name: "关闭", exact: true }).click();
  const card = page.locator(".turn-review").last();
  const readme = path.join(root, "README.md"), report = path.join(root, "report.md");
  const before = fs.readFileSync(readme, "utf8");
  await card.getByTestId("turn-undo").click();
  await page.waitForTimeout(400);
  const box = page.locator(".pg-confirm");
  const boxText = (await box.innerText().catch(() => "")).replace(/\s+/g, " ").trim();
  check("it asks first, saying what comes back and that the conversation stays", /撤销这一轮的改动？/.test(boxText) && /恢复到这一轮开始之前的样子。对话不受影响。/.test(boxText), boxText);
  check("focus starts on 取消", /取消/.test((await active(page))?.text ?? ""), said(await active(page)));
  await shot(page, "undo-ask", "body");
  await page.keyboard.press("Escape");
  await page.waitForTimeout(300);
  check("Esc changes nothing and focus returns to the button", said(await active(page)) === "turn-undo" && fs.readFileSync(readme, "utf8") === before, said(await active(page)));
  await card.getByTestId("turn-undo").click();
  await page.waitForTimeout(300);
  await box.locator("button").filter({ hasText: "撤销改动" }).click();
  await page.waitForTimeout(2500);
  check("the restored turn offers redo", await card.getByTestId("turn-redo").isVisible());
  check("on disk: README.md is as it was before the round, and report.md is gone", /运行方法：待补充。/.test(fs.readFileSync(readme, "utf8")) && !fs.existsSync(report), JSON.stringify({ readme: fs.readFileSync(readme, "utf8").slice(0, 40), report: fs.existsSync(report) }));
  await shot(page, "undone", ".turn-review");
}

(async () => {
  const s = await setUp();
  const { page } = s;
  await fileView(page);
  await fileWays(page);
  await turnChanges(page);
  await width(page);
  await undo(page);
  await s.browser.close();
  const failed = behaviour.filter((k) => !k.ok).length;
  const rows = all.flatMap((t) => t.rows), off = rows.filter((x) => !x.same).length;
  fs.writeFileSync(path.join(out, `panel-${theme}-${viewport}.json`), JSON.stringify({ measured: all, checks: behaviour }, null, 1));
  if (measuring) console.log(`\n合计 ${rows.length - off}/${rows.length} 处和稿一致，${off} 处不一样；其余检查 ${behaviour.length - failed}/${behaviour.length}`);
  else console.log(`(${theme} ${viewport}: 只走一遍、拍图；量尺寸用默认的 paper 1440x900)\n检查 ${behaviour.length - failed}/${behaviour.length}`);
  if (off || failed) process.exitCode = 1;
})().catch((error) => { console.error(error); process.exit(1); });
