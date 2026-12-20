// Board 41 (workspace files), accepted region by region. The board's sample
// tree is written into the sample Agent's folder of the trial workspace, with
// the times the board shows; the scripted model then changes one file and makes
// another in a conversation ("稿上的文件"), so the two marks are real. Each element
// is measured against the numbers in the board's source. The states the tree
// cannot be put into from outside (nothing yet, a folder of 314) are fed to the
// page as answers to its listing request.
//
// usage: node pogo/scripts/trial/walks/files.cjs <port base> <workdir> <out dir> [theme] [WxH]
// Measure in Paper at 1440x900 (the default): the board's colours are Paper's.
// With another skin or size the pictures are taken, the tree is walked by
// keyboard, and nothing is measured.
//
// It empties the sample Agent's folder of everything but its hidden entries
// first: run it on a trial instance, never on anything kept.
const A = require("./board.cjs");
const [base, work, out, theme = "paper", viewport = "1440x900"] = process.argv.slice(2);
if (!base || !work || !out) { console.error("usage: files.cjs <port base> <workdir> <out dir> [theme] [WxH]"); process.exit(2); }
const lib = A.lib, fs = A.fs, path = A.path;
const inst = lib.instance(base, work);
fs.mkdirSync(out, { recursive: true });
const agent = inst.agentId;
const measuring = theme === "paper" && viewport === "1440x900";
const wide = Number(viewport.split("x")[0]) >= 768;
const root = path.join(path.resolve(work), "workspace", "agents", agent);
const P = "section.panel ";
const row = (rel) => `[data-testid="file-row-agents/${agent}/${rel}"]`;
const MIN = 60_000, HOUR = 60 * MIN, DAY = 24 * HOUR;

// ── the board's files ─────────────────────────────────────────────────────────
const sized = (text, bytes) => { const body = Buffer.from(text); return Buffer.concat([body, Buffer.alloc(Math.max(0, bytes - body.length), "\n")]); };
function seed() {
  fs.mkdirSync(root, { recursive: true });
  for (const name of fs.readdirSync(root)) if (!name.startsWith(".")) fs.rmSync(path.join(root, name), { recursive: true, force: true });
  const put = (rel, body) => { const abs = path.join(root, rel); fs.mkdirSync(path.dirname(abs), { recursive: true }); fs.writeFileSync(abs, body); };
  // 150 B once the scripted model has changed "结论在前。" into "结论在前，细节在后。" (five more characters).
  put("docs/report.md", sized("# 工作区评估\n\n结论在前。\n", 150 - 15));
  put("docs/notes.md", sized("- 待办\n", 2048));
  put("data/2026-10.csv", "month,amount\n2026-10,120\n");
  put("data/archive.zip", Buffer.alloc(Math.round(4.2 * 1024 * 1024), 7));
  put("src/main.go", "package main\n\nfunc main() {}\n");
  put("dashboard.html", sized("<!doctype html><title>看板</title><h1>看板</h1>", 57));
  put("README.md", sized("# 说明\n", 3072));
}
/** A day two to six days back, so the tree names it by its weekday. */
const weekdayAgo = () => { const now = new Date(); const back = ((now.getDay() + 6) % 7) >= 2 ? (now.getDay() + 6) % 7 : 3; return Date.now() - back * DAY; };
const longAgo = () => Date.now() - 9 * DAY;
/** The times the board's rows show, set after the model's run (which touches what it writes). */
function setTimes() {
  const at = (rel, ms) => { const when = new Date(ms); fs.utimesSync(path.join(root, rel), when, when); };
  at("docs/notes.md", Date.now() - DAY);
  at("docs/report.md", Date.now() - 2 * MIN - 20_000);
  at("docs", Date.now() - 2 * MIN - 20_000);
  at("data", weekdayAgo());
  at("dashboard.html", Date.now() - 2 * HOUR - 5 * MIN);
  at("README.md", longAgo());
  at("src/util.go", Date.now());
  at("src", Date.now());
}
const weekdayLabel = (ms) => new Intl.DateTimeFormat("zh-CN", { weekday: "short" }).format(ms);
const dateLabel = (ms) => { const d = new Date(ms); return `${d.getMonth() + 1} 月 ${d.getDate()} 日`; };

const all = [];
const T = (title, rows) => { if (measuring) all.push({ title, rows: A.table(title, rows) }); };
const shot = (page, name, selector = "section.panel", options) => A.shot(page, selector, path.join(out, `${name}-${theme}-${viewport}.png`), options);
const dataTransfer = (page, name) => page.evaluateHandle((file) => { const dt = new DataTransfer(); dt.items.add(new File(["x"], file, { type: "application/pdf" })); return dt; }, name);

const openPanel = A.openFiles;
async function chat(s) {
  await s.page.evaluate((id) => localStorage.setItem(`pogo:files-ratio:${id}`, "0.401"), agent);
  await lib.openChat(s.page, inst);
}

async function mainList() {
  seed();
  const s = await A.openAt(inst, { theme, viewport });
  const { page } = s;
  await chat(s);
  // On a phone the sidebar is a drawer: a new conversation by its shortcut.
  if (wide) await lib.newSession(page);
  else { await lib.composer(page).click().catch(() => {}); await page.keyboard.press("Meta+Shift+O"); await page.waitForTimeout(600); }
  await lib.send(page, "稿上的文件");
  const end = Date.now() + 60_000;
  while (Date.now() < end) {
    await lib.allowOnce(page);
    if (await page.evaluate(() => /改好了：docs\/report\.md/.test(document.body.innerText))) break;
    await page.waitForTimeout(500);
  }
  await page.waitForTimeout(1200);
  setTimes();
  await openPanel(page);
  for (const name of ["docs", "src"]) { await page.locator(row(name)).click(); await page.waitForTimeout(500); }
  // The tree lists once; a refresh reads the times just set.
  await page.locator("[data-testid=files-more]").click();
  await page.getByRole("menuitem", { name: /刷新/ }).click();
  await page.waitForTimeout(1200);
  await page.mouse.move(5, 5);
  const m = (sel, n) => A.measure(page, P + sel, n);
  const panel = await page.locator("section.panel").boundingBox();
  const left = (box) => (box ? Math.round((box.x - panel.x) * 100) / 100 : undefined);
  const rightGap = (box) => (box ? Math.round((panel.x + panel.width - (box.x + box.w)) * 100) / 100 : undefined);
  await shot(page, "list");

  // ── the bar ──
  // The board draws two tabs, 文件 / 改动. The second is there only for a folder whose history is kept
  // (FilesPanel's pills); for any other the bar's name is a title, drawn as the one head the
  // right side's panels share (14/600).
  const head = await m("header.head"), on = await m(".pill.is-on"), off = await m(".pill:not(.is-on)"), barTitle = await m("header.head > strong");
  const buttons = await page.locator(P + "header.head .pg-iconbtn").evaluateAll((els) => els.map((el) => ({ label: el.getAttribute("aria-label"), w: el.offsetWidth, h: el.offsetHeight, radius: getComputedStyle(el).borderRadius, color: getComputedStyle(el).color, icon: el.querySelector("svg")?.getBoundingClientRect().width })));
  T("41 · 顶上一行", [
    ["面板", "宽（稿 420，仅记录）", Math.round(panel.width), Math.round(panel.width)],
    ["顶栏", "h", 44, head.h], ["顶栏", "paddingLeft", 12, head.paddingLeft], ["顶栏", "paddingRight", 8, head.paddingRight], ["顶栏", "gap", 4, head.columnGap], ["顶栏", "borderBottomColor", "#f1eeea", head.borderBottomColor],
    ...(on
      ? [["选中的药丸", "文字", "文件", on.text], ["选中的药丸", "backgroundColor", "#f2efea", on.backgroundColor], ["选中的药丸", "fontWeight", 500, on.fontWeight], ["另一个药丸", "color", "#46423c", off?.color]]
      : [["标题（没留版本记录的文件夹只有它，没有第二个标签）", "文字", "文件", barTitle?.text], ["标题", "fontSize", 14, barTitle?.fontSize], ["标题", "fontWeight", 600, barTitle?.fontWeight], ["标题", "color", "#22201d", barTitle?.color]]),
    ["右边的按钮", "四个：搜索、上传、更多、关闭", 4, buttons.length],
    ...buttons.flatMap((b) => [[b.label, "28×28", "28×28", `${b.w}×${b.h}`], [b.label, "borderRadius", 8, b.radius], [b.label, "color", "#6b655d", b.color], [b.label, "图标", 16, b.icon]]),
  ]);

  // ── the column heads ──
  const col = await m(".colhead"), hname = await m(".hname"), hsize = await m(".hsize"), htime = await m(".htime"), caret = await m(".hname .arrow");
  T("41 · 表头", [
    ["表头", "h", 32, col.h], ["表头", "borderBottomColor", "#f1eeea", col.borderBottomColor],
    ["名称", "离面板左边", 34, left(hname)], ["名称", "文字", "名称", hname.text], ["名称（正按它排序）", "color", "#46423c", hname.color], ["名称（正按它排序）", "fontWeight", 500, hname.fontWeight],
    ["名称", "fontSize", 12, hname.fontSize], ["名称", "和箭头的间距", 4, hname.columnGap], ["排序箭头", "w", 12, caret?.w],
    ["大小", "w", 52, hsize.w], ["大小", "color", "#6b655d", hsize.color], ["大小", "fontSize", 12, hsize.fontSize], ["大小", "fontWeight", 400, hsize.fontWeight],
    ["修改时间", "w", 72, htime.w], ["修改时间", "离面板右边", 12, rightGap(htime)], ["大小和修改时间", "间距", 6, htime.x - (hsize.x + hsize.w)],
  ]);

  // ── rows ──
  const docs = await m(row("docs")), docsRow = await page.locator(P + row("docs")).locator("xpath=..").boundingBox();
  const chev = await m(row("docs") + " .chev"), folder = await m(row("docs") + " .kind"), docsName = await m(row("docs") + " .name"), docsTime = await m(row("docs") + " .time");
  const dash = await m(row("dashboard.html")), dashIcon = await m(row("dashboard.html") + " .kind"), dashSize = await m(row("dashboard.html") + " .size"), dashTime = await m(row("dashboard.html") + " .time");
  const notesIcon = await m(row("docs/notes.md") + " .kind"), notesSize = await m(row("docs/notes.md") + " .size"), notesTime = await m(row("docs/notes.md") + " .time");
  const dataTime = await m(row("data") + " .time"), srcTime = await m(row("src") + " .time");
  T("41 · 行（文件夹、最外层的文件、里面一层的文件）", [
    ["行", "h", 32, docs.h], ["行", "铺满面板的宽", Math.round(panel.width), Math.round(docsRow.width)],
    ["文件夹的箭头", "离面板左边", 8, left(chev)], ["文件夹的箭头", "w", 14, chev.w], ["文件夹的箭头", "color", "#6b655d", chev.color],
    ["文件夹的图标", "离面板左边", 28, left(folder)], ["文件夹的图标", "w", 16, folder.w], ["文件夹的图标", "color", "#46423c", folder.color], ["图标和名字", "间距", 6, docsName.x - (folder.x + folder.w)],
    ["名字", "fontSize", 13, docsName.fontSize], ["名字", "lineHeight", 20, docsName.lineHeight], ["名字", "color", "#22201d", docsName.color],
    ["最外层文件的图标", "离面板左边", 28, left(dashIcon)], ["里面一层文件的图标", "离面板左边（每层多 20）", 48, left(notesIcon)],
    ["大小", "w", 52, dashSize.w], ["大小", "fontSize", 12, dashSize.fontSize], ["大小", "lineHeight", 18, dashSize.lineHeight], ["大小", "color", "#6b655d", dashSize.color], ["大小", "textAlign", "right", dashSize.textAlign],
    ["修改时间", "w", 72, dashTime.w], ["修改时间", "离面板右边", 12, rightGap(dashTime)], ["修改时间", "fontSize", 12, dashTime.fontSize], ["修改时间", "color", "#6b655d", dashTime.color], ["大小和修改时间", "间距", 6, dashTime.x - (dashSize.x + dashSize.w)],
    ["docs", "修改时间", "2 分钟前", docsTime.text], ["docs", "不写大小", "", (await m(row("docs") + " .size")).text],
    ["notes.md", "大小", "2 KB", notesSize.text], ["notes.md", "修改时间", "昨天", notesTime.text],
    ["data", "修改时间（两到六天前写星期几）", weekdayLabel(weekdayAgo()), dataTime.text], ["src", "修改时间", "刚刚", srcTime.text],
    ["dashboard.html", "大小", "57 B", dashSize.text], ["dashboard.html", "修改时间", "2 小时前", dashTime.text],
    ["README.md", "大小", "3 KB", (await m(row("README.md") + " .size")).text], ["README.md", "修改时间（更早的写日期）", dateLabel(longAgo()), (await m(row("README.md") + " .time")).text],
  ]);

  // ── marks ──
  const dot = await m(row("docs/report.md") + " .mark-changed"), reportName = await m(row("docs/report.md") + " .name"), reportSize = await m(row("docs/report.md") + " .size");
  const tag = await m(row("src/util.go") + " .mark-new"), utilName = await m(row("src/util.go") + " .name"), utilSize = await m(row("src/util.go") + " .size");
  T("41 · 记号（这次会话里改过的、新建的）", [
    ["report.md 的圆点", "有", true, !!dot], ["圆点", "w", 6, dot?.w], ["圆点", "h", 6, dot?.h], ["圆点", "backgroundColor", "#bd5f3c", dot?.backgroundColor], ["圆点", "紧跟名字，隔 6", 6, dot && reportName ? dot.x - (reportName.x + reportName.w) : undefined],
    ["report.md", "大小", "150 B", reportSize.text],
    ["util.go 的“新”", "文字", "新", tag?.text], ["“新”", "fontSize", 12, tag?.fontSize], ["“新”", "lineHeight", 18, tag?.lineHeight], ["“新”", "fontWeight", 500, tag?.fontWeight], ["“新”", "color（稿 #256b47；用的是皮肤的成功色文字 #28734d）", "#28734d", tag?.color],
    ["“新”", "backgroundColor", "#ebf5f0", tag?.backgroundColor], ["“新”", "borderRadius", 6, tag?.borderRadius], ["“新”", "paddingLeft", 6, tag?.paddingLeft], ["“新”", "紧跟名字，隔 6", 6, tag && utilName ? tag.x - (utilName.x + utilName.w) : undefined],
    ["util.go", "大小", "1 KB", utilSize.text],
  ]);

  // ── the row under the pointer ──
  await page.locator(P + row("src/main.go")).hover();
  await page.waitForTimeout(450);
  await shot(page, "hover", "section.panel", { keepPointer: true });
  const hoverRow = await page.locator(P + row("src/main.go")).locator("xpath=..").evaluate((el) => ({ bg: getComputedStyle(el).backgroundColor, radius: getComputedStyle(el).borderRadius, x: el.getBoundingClientRect().x, w: el.getBoundingClientRect().width }));
  const acts = await page.locator(P + row("src/main.go")).locator("xpath=..").locator(".acts button").evaluateAll((els) => els.map((el) => { const r = el.getBoundingClientRect(); const cs = getComputedStyle(el); return { label: el.getAttribute("aria-label"), x: r.x, w: r.width, h: r.height, radius: cs.borderRadius, color: cs.color, icon: el.querySelector("svg")?.getBoundingClientRect().width, shown: getComputedStyle(el.parentElement).opacity }; }));
  const [ref, more] = acts.length === 2 ? acts : [undefined, acts[0]];
  T("41 · 鼠标指着的一行（main.go）", [
    ["行", "backgroundColor", "#f2efea", hoverRow.bg], ["行", "底色铺到面板两边", Math.round(panel.width), Math.round(hoverRow.w)], ["行", "没有圆角", "0px", hoverRow.radius],
    ["大小和时间", "让位给两个按钮", "hidden", await page.locator(P + row("src/main.go") + " .time").evaluate((el) => getComputedStyle(el).visibility)],
    ["按钮", "两个：引用到输入框、更多", 2, acts.length], ["按钮", "看得见", "1", more?.shown],
    ["引用到输入框", "24×24", "24×24", ref ? `${ref.w}×${ref.h}` : undefined], ["引用到输入框", "borderRadius", 6, ref?.radius], ["引用到输入框", "color", "#46423c", ref?.color], ["引用到输入框", "图标", 16, ref?.icon],
    ["更多", "24×24", "24×24", more ? `${more.w}×${more.h}` : undefined], ["更多", "borderRadius", 6, more?.radius], ["更多", "图标", 16, more?.icon], ["更多", "离面板右边", 8, more ? Math.round((panel.x + panel.width - (more.x + more.w)) * 100) / 100 : undefined],
    ["两个按钮", "间距", 6, ref && more ? more.x - (ref.x + ref.w) : undefined],
  ]);

  // ── the file that is open ──
  await page.locator(P + row("README.md")).click();
  await page.waitForTimeout(900);
  await page.locator(P + "[data-testid=file-back], " + P + ".bar button").first().click();
  await page.waitForTimeout(700);
  await page.mouse.move(5, 5);
  await page.waitForTimeout(300);
  await shot(page, "selected");
  const sel = await page.locator(P + row("README.md")).locator("xpath=..").evaluate((el) => ({ bg: getComputedStyle(el).backgroundColor, cls: el.className }));
  const selName = await m(row("README.md") + " .name"), selSize = await m(row("README.md") + " .size"), selTime = await m(row("README.md") + " .time"), selIcon = await m(row("README.md") + " .kind");
  T("41 · 打开着的那个文件（README.md）", [
    ["行", "backgroundColor", "#ece8e2", sel.bg], ["名字", "fontWeight", 500, selName.fontWeight], ["大小", "color", "#46423c", selSize.color], ["修改时间", "color", "#46423c", selTime.color], ["图标", "color", "#22201d", selIcon.color],
  ]);

  // ── the last line ──
  const foot = await m("footer.foot"), show = await m("footer.foot .link-btn");
  const footText = (await page.locator(P + "footer.foot").innerText()).replace(/\s+/g, " ").trim();
  T("41 · 底下一行", [
    ["底栏", "h", 36, foot.h], ["底栏", "paddingLeft", 16, foot.paddingLeft], ["底栏", "paddingRight", 12, foot.paddingRight], ["底栏", "gap", 8, foot.columnGap], ["底栏", "borderTopColor", "#f1eeea", foot.borderTopColor],
    ["底栏", "fontSize", 12, foot.fontSize], ["底栏", "lineHeight", 18, foot.lineHeight], ["底栏", "color", "#6b655d", foot.color],
    ["底栏", "文字（稿上数的是画出来的 9 行；页面数最外面一层，展开文件夹不跟着变）", "5 项 · 还有 1 个隐藏的文件夹 显示", footText],
    ["显示", "fontSize", 12, show?.fontSize], ["显示", "color", "#46423c", show?.color], ["显示", "textDecorationLine", "underline", show?.textDecorationLine], ["显示", "textUnderlineOffset", "3px", show?.textUnderlineOffset],
    ["显示", "靠右", 12, rightGap(show)],
  ]);

  // ── the menu ──
  await page.locator(P + row("dashboard.html")).click({ button: "right" });
  await page.waitForTimeout(500);
  const menu = await A.measure(page, ".workspace-file-menu"), item = await A.measure(page, ".workspace-file-menu [role=menuitem]", 0), icon = await A.measure(page, ".workspace-file-menu [role=menuitem] .ico", 0);
  const labels = await page.locator(".workspace-file-menu [role=menuitem], .workspace-file-menu .sep").evaluateAll((els) => els.map((el) => (el.matches(".sep") ? "｜" : el.innerText.trim())));
  const sep = await A.measure(page, ".workspace-file-menu .sep"), del = await A.measure(page, ".workspace-file-menu [role=menuitem].danger");
  await page.locator(".workspace-file-menu [role=menuitem]").nth(1).hover();
  await page.waitForTimeout(250);
  const hovered = await A.measure(page, ".workspace-file-menu [role=menuitem]", 1);
  await A.shot(page, ".workspace-file-menu", path.join(out, `menu-${theme}-${viewport}.png`));
  T("41 · 菜单（右键和“更多”是同一张）", [
    ["菜单", "各项", "打开 引用到输入框 下载 复制路径 ｜ 重命名 删除", labels.join(" ")],
    ["菜单", "w", 224, menu.w], ["菜单", "paddingLeft", 6, menu.paddingLeft], ["菜单", "borderRadius", 12, menu.borderRadius], ["菜单", "borderTopColor", "#e1dcd4", menu.borderTopColor], ["菜单", "backgroundColor", "#ffffff", menu.backgroundColor],
    ["菜单", "boxShadow", "rgba(43, 35, 26, 0.06) 0px 2px 6px 0px, rgba(43, 35, 26, 0.1) 0px 14px 38px 0px", menu.boxShadow],
    ["一项", "h", 36, item.h], ["一项", "paddingLeft", 8, item.paddingLeft], ["一项", "borderRadius", 8, item.borderRadius], ["一项", "gap", 10, item.columnGap], ["一项", "fontSize", 14, item.fontSize], ["一项的图标", "w", 16, icon.w], ["一项的图标", "color", "#46423c", icon.color],
    ["指着的一项", "backgroundColor", "#f7f5f1", hovered.backgroundColor],
    ["分隔线", "h", 1, sep.h], ["分隔线", "backgroundColor", "#f1eeea", sep.backgroundColor], ["分隔线", "上下各 6", 6, sep.marginTop], ["分隔线", "左右各 8", 8, sep.marginLeft],
    ["删除", "color", "#a3271b", del.color],
  ]);
  await page.keyboard.press("Escape");
  await page.waitForTimeout(300);

  // ── dragging a file in ──
  const data = await dataTransfer(page, "report-v2.pdf");
  await page.locator(P + row("docs")).dispatchEvent("dragenter", { dataTransfer: data });
  await page.locator(P + row("docs")).dispatchEvent("dragover", { dataTransfer: data });
  await page.waitForTimeout(400);
  await shot(page, "drop");
  const dropRow = await page.locator(P + row("docs")).locator("xpath=..").evaluate((el) => { const cs = getComputedStyle(el); const r = el.getBoundingClientRect(); return { cls: el.className, bg: cs.backgroundColor, radius: cs.borderRadius, outline: `${cs.outlineStyle} ${cs.outlineWidth} ${cs.outlineColor}`, offset: cs.outlineOffset, x: r.x, w: r.width, h: r.height }; });
  const dropName = await m(row("docs") + " .name"), dropNote = await m(row("docs") + " .drop-note"), dropChev = await m(row("docs") + " .chev"), dropIcon = await m(row("docs") + " .kind"), hint = await m(".drop-root");
  T("41 · 把文件拖到文件夹上", [
    ["那一行", "backgroundColor", "#f9eee8", dropRow.bg], ["那一行", "描边", "solid 2px rgb(189, 95, 60)", dropRow.outline], ["那一行", "描边在里面", "-2px", dropRow.offset], ["那一行", "borderRadius", 8, dropRow.radius],
    ["那一行", "h", 32, dropRow.h], ["那一行", "离面板两边各 6", 6, Math.round((dropRow.x - panel.x) * 100) / 100], ["那一行", "宽", Math.round(panel.width) - 12, Math.round(dropRow.w)],
    ["箭头", "color", "#9c4b2d", dropChev.color], ["图标", "color", "#9c4b2d", dropIcon.color], ["名字", "fontWeight", 500, dropName.fontWeight],
    ["右边的话", "文字", "放开，传到 docs 里", dropNote?.text], ["右边的话", "fontSize", 12, dropNote?.fontSize], ["右边的话", "lineHeight", 18, dropNote?.lineHeight], ["右边的话", "color", "#9c4b2d", dropNote?.color],
    ["列表下面的提示", "文字", "拖到空白处，就放在最外面一层", hint?.text], ["列表下面的提示", "fontSize", 12, hint?.fontSize], ["列表下面的提示", "lineHeight", 18, hint?.lineHeight], ["列表下面的提示", "color", "#6b655d", hint?.color],
    ["列表下面的提示", "没有框", "0px", hint?.borderTopWidth], ["列表下面的提示", "离面板左边", 12, hint ? Math.round((hint.x + Number.parseFloat(hint.paddingLeft) - panel.x) * 100) / 100 : undefined],
  ]);
  await page.locator(P + ".scroll").dispatchEvent("dragleave", { dataTransfer: data });
  await page.locator(P + ".scroll").dispatchEvent("drop", { dataTransfer: await page.evaluateHandle(() => new DataTransfer()) }).catch(() => {});
  await page.waitForTimeout(300);

  // ── files on their way up ──
  let fail = false;
  await page.route("**/api/files/upload**", (route) => { if (fail) return route.fulfill({ status: 500, contentType: "text/plain", body: "连接断开了" }); /* held: the row stays "uploading" */ });
  const input = page.locator(P + "input[type=file]").first();
  await input.setInputFiles([{ name: "report-v2.pdf", mimeType: "application/pdf", buffer: Buffer.alloc(200 * 1024, 1) }]);
  await page.waitForTimeout(700);
  fail = true;
  await input.setInputFiles([{ name: "sales.csv", mimeType: "text/csv", buffer: Buffer.from("a,b\n1,2\n") }]);
  await page.waitForTimeout(1200);
  await shot(page, "uploads");
  const up = (n, sel) => A.measure(page, `${P}.uploads .upload:nth-child(${n}) ${sel}`);
  const going = await A.measure(page, P + ".uploads .upload:not(.failed)"), failed = await A.measure(page, P + ".uploads .upload.failed");
  const goingIndex = (await page.locator(P + ".uploads .upload").evaluateAll((els) => els.findIndex((el) => !el.classList.contains("failed")))) + 1, failedIndex = goingIndex === 1 ? 2 : 1;
  const gName = await up(goingIndex, ".upload-name"), gState = await up(goingIndex, ".upload-state"), gBar = await up(goingIndex, ".bar"), gFill = await up(goingIndex, ".bar > span"), gIcon = await up(goingIndex, ".upload-icon"), gCancel = await up(goingIndex, ".pg-iconbtn");
  const fName = await up(failedIndex, ".upload-name"), fState = await up(failedIndex, ".upload-state"), fIcon = await up(failedIndex, ".upload-icon"), fRetry = await up(failedIndex, ".pg-btn"), fClose = await up(failedIndex, ".pg-iconbtn");
  T("41 · 正在上传的文件、没传上去的文件", [
    ["上传中的一行", "h", 48, going?.h], ["上传中的一行", "paddingLeft", 12, going?.paddingLeft], ["上传中的一行", "paddingRight", 8, going?.paddingRight], ["上传中的一行", "gap", 8, going?.columnGap],
    ["图标", "w", 16, gIcon?.w], ["图标", "color", "#46423c", gIcon?.color], ["名字", "fontSize", 13, gName?.fontSize], ["名字", "lineHeight", 20, gName?.lineHeight],
    ["进度的话", "文字", true, /^正在上传 · \d+%$/.test(gState?.text ?? "")], ["进度的话", "fontSize", 12, gState?.fontSize], ["进度的话", "color", "#6b655d", gState?.color], ["进度的话", "和名字在同一行、靠右", true, !!gState && !!gName && Math.abs(gState.y + gState.h / 2 - (gName.y + gName.h / 2)) <= 2],
    ["进度条", "h", 3, gBar?.h], ["进度条", "borderRadius", 2, gBar?.borderRadius], ["进度条", "底色", "#ece8e2", gBar?.backgroundColor], ["进度条", "走过的部分", "#2b2622", gFill?.backgroundColor], ["进度条", "在名字下面，隔 4", 4, gBar && gName ? Math.round((gBar.y - (gName.y + gName.h)) * 100) / 100 : undefined],
    ["进度条", "和名字一样宽（从名字左边到进度的话右边）", true, !!gBar && !!gName && !!gState && Math.abs(gBar.x - gName.x) <= 1 && Math.abs(gBar.x + gBar.w - (gState.x + gState.w)) <= 1],
    ["取消", "24×24", "24×24", gCancel ? `${gCancel.w}×${gCancel.h}` : undefined], ["取消", "borderRadius", 6, gCancel?.borderRadius], ["取消", "color", "#6b655d", gCancel?.color],
    ["没传上去的一行", "h", 48, failed?.h], ["图标", "color", "#a3271b", fIcon?.color],
    ["原因", "文字", "没传上去：连接断开了", fState?.text], ["原因", "fontSize", 12, fState?.fontSize], ["原因", "lineHeight", 18, fState?.lineHeight], ["原因", "color", "#a3271b", fState?.color], ["原因", "在名字下面", true, !!fState && !!fName && fState.y >= fName.y + fName.h - 1 && Math.abs(fState.x - fName.x) <= 1],
    ["重试", "h", 28, fRetry?.h], ["重试", "paddingLeft", 10, fRetry?.paddingLeft], ["重试", "borderTopColor", "#d3ccc2", fRetry?.borderTopColor], ["重试", "borderRadius", 8, fRetry?.borderRadius], ["重试", "fontSize", 13, fRetry?.fontSize],
    ["移除", "24×24", "24×24", fClose ? `${fClose.w}×${fClose.h}` : undefined],
  ]);

  // ── a file the panel cannot show ──
  await page.unrouteAll({ behavior: "ignoreErrors" }).catch(() => {});
  await page.locator(P + row("data")).click();
  await page.waitForTimeout(600);
  await page.locator(P + row("data/archive.zip")).click();
  await page.waitForTimeout(1500);
  await shot(page, "no-preview");
  const card = await m(".no-preview"), sign = await m(".no-preview-sign"), signIcon = await m(".no-preview-sign svg"), title = await m(".no-preview h3"), p1 = await m(".no-preview p", 0), p2 = await m(".no-preview p", 1), dl = await m(".no-preview-download");
  T("41 · 不能预览的文件", [
    ["这一块", "没有自己的框", "0px", card?.borderTopWidth], ["这一块", "离面板左边 16", 16, sign ? Math.round((sign.x - panel.x) * 100) / 100 : undefined],
    ["图标底", "32×32", "32×32", sign ? `${sign.w}×${sign.h}` : undefined], ["图标底", "borderRadius", 8, sign?.borderRadius], ["图标底", "backgroundColor", "#f2efea", sign?.backgroundColor], ["图标底", "color", "#46423c", sign?.color], ["图标", "w", 16, signIcon?.w],
    ["标题", "文字", "这种文件不能预览", title?.text], ["标题", "fontSize", 14, title?.fontSize], ["标题", "lineHeight", 22, title?.lineHeight], ["标题", "fontWeight", 600, title?.fontWeight], ["标题", "和图标的距离", 10, title && sign ? title.y - (sign.y + sign.h) : undefined],
    ["第一句", "文字", "archive.zip · 4.2 MB", p1?.text], ["第一句", "fontSize", 13, p1?.fontSize], ["第一句", "lineHeight", 20, p1?.lineHeight], ["第一句", "color", "#46423c", p1?.color], ["第一句", "和标题的距离", 4, p1 && title ? p1.y - (title.y + title.h) : undefined],
    ["第二句", "文字", "可以下载到电脑上打开。", p2?.text],
    ["下载", "文字", "下载", dl?.text], ["下载", "h", 32, dl?.h], ["下载", "paddingLeft", 12, dl?.paddingLeft], ["下载", "borderTopColor", "#d3ccc2", dl?.borderTopColor], ["下载", "borderRadius", 8, dl?.borderRadius], ["下载", "backgroundColor", "#ffffff", dl?.backgroundColor],
    ["下载", "和文字的距离", 12, dl && p2 ? dl.y - (p2.y + p2.h) : undefined],
  ]);
  await s.browser.close();
}

/** The tree fed a listing instead of the workspace's: for what the workspace cannot be put into from outside. */
async function fed(name, listing, drive) {
  const s = await A.openAt(inst, { theme, viewport });
  const { page } = s;
  await page.route((url) => url.pathname === "/api/files", (route) => {
    const asked = new URL(route.request().url()).searchParams.get("path") || "";
    const rel = asked.replace(new RegExp(`^agents/${agent}/?`), "");
    const entries = listing[rel];
    return entries ? route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({ path: asked, entries, truncated: false }) }) : route.continue();
  });
  await chat(s);
  await openPanel(page);
  const panel = await page.locator("section.panel").boundingBox();
  await drive(page, panel);
  await shot(page, name);
  await s.browser.close();
}

async function others() {
  // ── nothing yet ──
  await fed("empty", { "": [] }, async (page, panel) => {
    const m = (sel, n) => A.measure(page, P + sel, n);
    // The shared empty place (components/base/PgEmpty.vue), which took this board's drawing.
    const box = await m(".pg-empty"), sign = await m(".pg-empty__mark"), icon = await m(".pg-empty__mark svg"), h = await m(".pg-empty__title"), p = await m(".pg-empty__body"), b = await m(".pg-empty .pg-btn");
    T("41 · 这里还没有文件", [
      ["这一块", "没有自己的框", "0px", box?.borderTopWidth], ["这一块", "离面板左边 16", 16, sign ? Math.round((sign.x - panel.x) * 100) / 100 : undefined],
      ["图标底", "32×32", "32×32", sign ? `${sign.w}×${sign.h}` : undefined], ["图标底", "borderRadius", 8, sign?.borderRadius], ["图标底", "backgroundColor", "#f2efea", sign?.backgroundColor], ["图标底", "color", "#46423c", sign?.color], ["图标", "w", 16, icon?.w],
      ["标题", "文字", "这里还没有文件", h?.text], ["标题", "fontSize", 14, h?.fontSize], ["标题", "fontWeight", 600, h?.fontWeight], ["标题", "和图标的距离", 10, h && sign ? h.y - (sign.y + sign.h) : undefined],
      ["说明", "文字", "Agent 写的文件、你上传的文件，都会出现在这里。", p?.text], ["说明", "fontSize", 13, p?.fontSize], ["说明", "lineHeight", 20, p?.lineHeight], ["说明", "color", "#46423c", p?.color], ["说明", "和标题的距离", 4, p && h ? p.y - (h.y + h.h) : undefined],
      ["上传文件", "文字", "上传文件", b?.text], ["上传文件", "h", 32, b?.h], ["上传文件", "paddingLeft", 12, b?.paddingLeft], ["上传文件", "borderTopColor", "#d3ccc2", b?.borderTopColor], ["上传文件", "borderRadius", 8, b?.borderRadius], ["上传文件", "和说明的距离", 12, b && p ? b.y - (p.y + p.h) : undefined],
    ]);
  });
  // ── a folder of 314 ──
  const many = Array.from({ length: 314 }, (_, i) => ({ name: i === 0 ? "acorn" : i === 1 ? "ansi-styles" : `pkg-${String(i).padStart(3, "0")}`, dir: true, size: 0, mtime_ms: Date.now() - DAY }));
  await fed("many", { "": [{ name: "node_modules", dir: true, size: 0, mtime_ms: Date.now() - DAY }], node_modules: many }, async (page, panel) => {
    await page.locator(P + row("node_modules")).click();
    await page.waitForTimeout(900);
    const m = (sel, n) => A.measure(page, P + sel, n);
    const count = await m(row("node_modules") + " .count"), time = await page.locator(P + row("node_modules") + " .time").count();
    await page.locator(P + ".scroll").evaluate((el) => { el.scrollTop = el.scrollHeight; });
    await page.waitForTimeout(300);
    const line = await m(".hint.page"), words = await m(".hint.page > span"), link = await m(".hint.page .link"), rows = await page.locator(P + ".subtree .row").count();
    T("41 · 很大的文件夹", [
      ["文件夹那一行", "右边写有几项", "314 项", count?.text], ["文件夹那一行", "不再写时间", 0, time], ["“314 项”", "fontSize", 12, count?.fontSize], ["“314 项”", "color", "#6b655d", count?.color], ["“314 项”", "离面板右边", 12, count ? Math.round((panel.x + panel.width - (count.x + count.w)) * 100) / 100 : undefined],
      ["里面", "先列 100 项", 100, rows],
      ["最后一行", "h", 32, line?.h], ["最后一行", "文字从 48 开始（和里面的图标对齐）", 48, words ? Math.round((words.x - panel.x) * 100) / 100 : undefined], ["最后一行", "文字", "只列了前 100 项", words?.text],
      ["最后一行", "fontSize", 13, words?.fontSize], ["最后一行", "lineHeight", 20, words?.lineHeight], ["最后一行", "color", "#6b655d", words?.color],
      ["再列 100 项", "文字", "再列 100 项", link?.text], ["再列 100 项", "fontSize", 13, link?.fontSize], ["再列 100 项", "color", "#46423c", link?.color], ["再列 100 项", "textDecorationLine", "underline", link?.textDecorationLine], ["再列 100 项", "紧跟前面的话，隔 6", 6, link && words ? link.x - (words.x + words.w) : undefined],
    ]);
  });
}

// ── by keyboard ───────────────────────────────────────────────────────────────
async function keyboard() {
  const { all: results, check } = A.checks();
  const s = await A.openAt(inst, { theme, viewport });
  const { page } = s;
  await chat(s);
  await openPanel(page);
  const here = () => page.evaluate(() => {
    const el = document.activeElement; if (!el) return null;
    const cs = getComputedStyle(el), r = el.getBoundingClientRect();
    const rowEl = el.closest(".row");
    return { testid: el.getAttribute("data-testid") || "", label: el.getAttribute("aria-label") || "", expanded: el.getAttribute("aria-expanded"), outline: `${cs.outlineStyle} ${cs.outlineWidth}`, w: Math.round(r.width), h: Math.round(r.height),
      acts: rowEl ? getComputedStyle(rowEl.querySelector(".acts")).opacity : "", time: rowEl?.querySelector(".time") ? getComputedStyle(rowEl.querySelector(".time")).visibility : "" };
  });
  const name = (h) => (h ? (h.testid.split("/").pop() || h.label) : "(nothing)");
  // The tree may have been left open by the run before; start from a closed "docs".
  const docs = page.locator(P + row("docs"));
  if ((await docs.getAttribute("aria-expanded")) === "true") await docs.click();
  await page.mouse.move(5, 5);
  await docs.focus();
  await page.keyboard.press("ArrowUp"); await page.keyboard.press("ArrowDown"); // a key press, so the focus counts as the keyboard's
  let h = await here();
  check("一行有了焦点：2px 的焦点环", h?.outline === "solid 2px", h?.outline);
  await page.waitForTimeout(300);
  h = await here();
  check("有焦点的一行露出它的按钮，时间让位", h?.acts === "1" && h?.time === "hidden", JSON.stringify({ acts: h?.acts, time: h?.time }));
  await page.keyboard.press("ArrowRight");
  await page.waitForTimeout(400);
  check("→ 打开文件夹", (await here())?.expanded === "true");
  await page.keyboard.press("ArrowRight");
  const child = await here();
  check("再按 → 进到里面第一项", /docs\//.test(child?.testid ?? ""), name(child));
  await page.keyboard.press("Tab");
  const first = await here();
  await page.keyboard.press("Tab");
  const second = await here();
  const fileButtons = [first, second].map((b) => b?.label ?? "");
  check("Tab 到这一行自己的按钮：先“引用到输入框”，再“更多”", /引用/.test(fileButtons[0]) && /更多/.test(fileButtons[1]), fileButtons.join(" → "));
  // Twenty-four in a row of thirty-two; on a phone the row is 44 and so is the button.
  const side = wide ? 24 : 44;
  check(`按钮 ${side}×${side}，有焦点环`, second?.w === side && second?.h === side && second?.outline === "solid 2px", JSON.stringify({ w: second?.w, h: second?.h, outline: second?.outline }));
  await page.keyboard.press("Enter");
  await page.waitForTimeout(400);
  check("在“更多”上按回车打开菜单", await page.locator(".workspace-file-menu").isVisible().catch(() => false));
  await page.keyboard.press("Escape");
  await page.waitForTimeout(300);
  const back = await here();
  check("Esc 关掉菜单，焦点回到“更多”", /更多/.test(back?.label ?? ""), back?.label);
  await docs.focus();
  await page.keyboard.press("ArrowLeft");
  await page.waitForTimeout(300);
  check("← 收起文件夹", (await docs.getAttribute("aria-expanded")) === "false");
  await page.keyboard.press("ArrowDown");
  const next = await here();
  check("↓ 到下一行", !!next && next.testid !== (await docs.getAttribute("data-testid")), name(next));
  await shot(page, "keys", "section.panel", { keepPointer: true });
  await s.browser.close();
  return results;
}

(async () => {
  await mainList();
  await others();
  console.log("\n## 41 · 只用键盘");
  const keys = await keyboard();
  const failed = keys.filter((k) => !k.ok).length;
  if (!measuring) { console.log(`(${theme} ${viewport}: 只走键盘、拍图；量尺寸用默认的 paper 1440x900)\n键盘 ${keys.length - failed}/${keys.length}`); if (failed) process.exitCode = 1; return; }
  const rows = all.flatMap((t) => t.rows);
  fs.writeFileSync(path.join(out, `files-${theme}-${viewport}.json`), JSON.stringify({ measured: all, keyboard: keys }, null, 1));
  const off = rows.filter((x) => !x.same).length;
  console.log(`\n合计 ${rows.length - off}/${rows.length} 处和稿一致，${off} 处不一样；键盘 ${keys.length - failed}/${keys.length}`);
  if (off || failed) process.exitCode = 1;
})().catch((error) => { console.error(error); process.exit(1); });
