// Walks Pogo's pages and features the way a person would, with every request
// to another machine refused as a network that is not there refuses it, and
// writes down which step asked for which outside address. For installations
// without the internet (docs/design/offline-readiness.md).
//
// Usage: node offline-audit.cjs <port-base> <workdir> <out-dir> [--account name]
//                                [--viewport 1440x900] [--only step,step] [--allow-outside]
//
// - Only the trial instance's own addresses (127.0.0.1, localhost, ::1) are let
//   through. Anything else is aborted with "internet disconnected" and listed.
// - --allow-outside lets outside requests go and only lists them (to see what
//   a page would load with a network; not needed for the check itself).
// - Writes <out>/offline-audit.json and one screenshot per step.
// - Puts four small files into the sample Agent's folder for the previews
//   (offline-note.md, main.go, sales.xlsx, note.docx; the last two need
//   openpyxl and python-docx here). Run it on a trial instance only.
// - Exits 2 when any step asked for an outside address, 1 when a step failed.
//
// The steps need a trial instance from up.sh. "web-services" also needs one
// started with POGO_WEB_SERVICE_ENABLED=1 (see offline-audit.sh); it is
// skipped where the panel does not exist. Settings, the group conversation and
// the sign-in page need account mode (`up.sh … --accounts alice`).
const fs = require("fs");
const path = require("path");
const lib = require("./lib.cjs");

const args = lib.parseArgs(process.argv.slice(2), { flags: ["allow-outside"] });
const [base, work, outDir] = args._;
if (!base || !work || !outDir) {
  console.error("usage: node offline-audit.cjs <port-base> <workdir> <out-dir> [--account name] [--viewport WxH] [--only a,b] [--allow-outside]");
  process.exit(1);
}
const out = path.resolve(outDir);
fs.mkdirSync(out, { recursive: true });
const only = args.only ? new Set(String(args.only).split(",")) : null;

const LOCAL_HOSTS = new Set(["127.0.0.1", "localhost", "[::1]", "::1"]);
function outside(url) {
  let u;
  try { u = new URL(url); } catch { return false; }
  if (!/^(https?|wss?):$/.test(u.protocol)) return false; // data:, blob:, about:, chrome-extension:
  return !LOCAL_HOSTS.has(u.hostname);
}

const pause = (page, ms) => page.waitForTimeout(ms);
async function visible(locator) { return locator.first().isVisible().catch(() => false); }
async function clickIf(locator, ms = 900) {
  if (!(await visible(locator))) return false;
  await locator.first().click();
  await locator.page().waitForTimeout(ms);
  return true;
}
async function escape(page, times = 2) { for (let i = 0; i < times; i += 1) { await page.keyboard.press("Escape"); await page.waitForTimeout(250); } }
async function manage(page, inst, route) { await page.goto(`${inst.app}${route}`, { waitUntil: "load" }); await pause(page, 1800); }
async function panel(page, name) {
  const button = page.getByRole("toolbar", { name: "面板切换" }).getByRole("button", { name, exact: true });
  if (!(await visible(button))) return false;
  const expanded = await button.first().getAttribute("aria-expanded").catch(() => null);
  if (expanded !== "true") { await button.first().click(); await pause(page, 1500); }
  return true;
}
async function idle(page, ms = 45000) {
  const end = Date.now() + ms;
  while (Date.now() < end) {
    await lib.allowOnce(page);
    const stop = page.getByRole("region", { name: "输入框" }).getByRole("button", { name: /^停止/ });
    if (!(await visible(stop))) { await pause(page, 900); if (!(await visible(stop))) return true; }
    await pause(page, 500);
  }
  return false;
}
async function session(page, inst) { await lib.openChat(page, inst); await lib.newSession(page); }
async function ask(page, inst, text, wait) { await session(page, inst); await lib.send(page, text); if (wait instanceof RegExp) await lib.waitForText(page, wait, 40000); await idle(page); await pause(page, 1500); }

/** The sample Agent's own folder, which the file panel shows. */
function agentDir(inst) { return path.join(inst.work, "workspace", "agents", inst.agentId); }

/** A note and a Go file in the sample Agent's folder, for the preview and the code editor. */
function placeTextFiles(inst) {
  const dir = agentDir(inst);
  fs.mkdirSync(dir, { recursive: true });
  fs.writeFileSync(path.join(dir, "offline-note.md"), "# 内网检查\n\n这份笔记给文件预览用。\n\n| 项 | 结果 |\n| --- | --- |\n| 字体 | 随包 |\n");
  fs.writeFileSync(path.join(dir, "main.go"), "package main\n\nimport \"fmt\"\n\nfunc main() {\n\tfmt.Println(\"hello\")\n}\n");
}

/** A small spreadsheet and a Word file in the sample Agent's folder, for the previews. */
function placeOfficeFiles(inst) {
  const dir = agentDir(inst);
  fs.mkdirSync(dir, { recursive: true });
  const { execFileSync } = require("child_process");
  const script = [
    "import sys, openpyxl, docx",
    "d = sys.argv[1]",
    "wb = openpyxl.Workbook(); ws = wb.active; ws.title = '销量'",
    "[ws.append(r) for r in [['月份', '数量'], ['一月', 12], ['二月', 30], ['三月', 21]]]",
    "wb.save(d + '/sales.xlsx')",
    "doc = docx.Document(); doc.add_heading('内网说明', 1); doc.add_paragraph('这是一份测试文档。'); doc.save(d + '/note.docx')",
  ].join("\n");
  try { execFileSync("python3", ["-c", script, dir], { stdio: "pipe" }); return true; } catch { return false; }
}

async function openFile(page, name) {
  await panel(page, "工作区文件");
  const file = page.getByRole("complementary", { name: "工作区文件" }).getByText(name, { exact: true });
  if (!(await visible(file))) return false;
  await file.first().click(); await pause(page, 2500);
  return true;
}

const steps = [
  { name: "studio", async run(page, inst) { await manage(page, inst, "/manage"); } },
  { name: "create-agent", async run(page, inst) {
    await manage(page, inst, "/manage");
    await clickIf(page.getByRole("button", { name: "新建 Agent", exact: true }), 1500);
    await clickIf(page.getByRole("dialog").getByRole("button", { name: "更多" }), 900);
  } },
  { name: "information", async run(page, inst) { await manage(page, inst, "/manage/information"); await clickIf(page.getByRole("button", { name: "新建", exact: true }), 1000); } },
  { name: "models", async run(page, inst) {
    await manage(page, inst, "/manage/models");
    await clickIf(page.getByRole("button", { name: "添加接口", exact: true }), 1200);
    await escape(page);
    await clickIf(page.getByRole("button", { name: /^配置文件/ }), 1200);
  } },
  { name: "mcp", async run(page, inst) {
    await manage(page, inst, "/manage/mcp");
    await clickIf(page.getByRole("button", { name: "添加连接", exact: true }), 1200);
    await escape(page);
    await clickIf(page.getByRole("button", { name: "导入、导出和示例", exact: true }), 1200);
    await escape(page);
    for (const tab of ["对外提供", "调用记录"]) await clickIf(page.getByRole("button", { name: tab, exact: true }), 900);
  } },
  { name: "skills", async run(page, inst) {
    await manage(page, inst, "/manage/skills");
    await clickIf(page.getByRole("button", { name: "办公文档", exact: true }), 1500);
    await escape(page);
    await clickIf(page.getByRole("tab", { name: "调用监控" }), 1500);
  } },
  { name: "skill-upload", async run(page, inst) { await manage(page, inst, "/manage/skills"); await clickIf(page.getByRole("button", { name: "上传技能", exact: true }), 1500); } },
  { name: "memory", async run(page, inst) { await manage(page, inst, "/manage/memory"); } },
  { name: "usage", async run(page, inst) { await manage(page, inst, "/manage/usage"); } },
  { name: "me", async run(page, inst) { await manage(page, inst, "/manage/me"); } },
  { name: "account", async run(page, inst) { await manage(page, inst, "/manage/account"); } },
  { name: "rooms", async run(page, inst) { await manage(page, inst, "/manage/rooms"); } },
  ...["appearance", "notify", "about", "general", "runtime"].map((tab) => ({
    name: `settings-${tab}`, async run(page, inst) { await manage(page, inst, `/manage/settings?tab=${tab}`); await pause(page, 800); },
  })),
  { name: "sign-in-page", async run(page, inst) {
    const context = await page.context().browser().newContext({ viewport: page.viewportSize(), locale: "zh-CN" });
    await routeOutside(context);
    const fresh = await context.newPage();
    try { await fresh.goto(`${inst.app}/manage`, { waitUntil: "load" }); await pause(fresh, 2500); await fresh.screenshot({ path: path.join(out, "sign-in-page.png") }); }
    finally { await context.close(); }
    return "own screenshot";
  } },
  { name: "chat-assistant", async run(page, inst) {
    await page.goto(inst.chat, { waitUntil: "load" }); await pause(page, 1500);
    await clickIf(page.locator(".ms-option", { hasText: "助理" }), 1000);
  } },
  { name: "chat-hello", async run(page, inst) { await ask(page, inst, "你好"); } },
  // Mermaid, KaTeX, highlighted code, a table.
  { name: "chat-rich", async run(page, inst) { await ask(page, inst, "给我一个富文本的回答"); } },
  // A chart (ECharts), a sequence diagram, a data table that pages.
  { name: "chat-blocks", async run(page, inst) { await ask(page, inst, "给我看各种内容块", /列表里的代码/); } },
  // The web page card and its preview.
  { name: "chat-webpage", async run(page, inst) {
    await ask(page, inst, "做一个网页");
    await clickIf(page.getByRole("button", { name: /预览|打开/ }).last(), 2500);
  } },
  // The composer's tools row: a command left running in the background.
  { name: "chat-background", async run(page, inst) { await session(page, inst); await lib.send(page, "后台命令"); await idle(page, 20000); await pause(page, 1500); } },
  { name: "composer-menus", async run(page, inst) {
    await session(page, inst);
    const box = page.getByRole("region", { name: "输入框" });
    await clickIf(box.getByRole("button", { name: "添加文件", exact: true }), 900); await escape(page, 1);
    await clickIf(box.getByRole("button", { name: "demo-model", exact: true }), 900); await escape(page, 1);
    await clickIf(box.getByRole("button", { name: /^什么时候问我/ }), 900); await escape(page, 1);
    await lib.composer(page).click(); await page.keyboard.type("/"); await pause(page, 1200);
    await escape(page, 1);
    await page.keyboard.press(process.platform === "darwin" ? "Meta+K" : "Control+K"); await pause(page, 1200);
  } },
  { name: "files-preview", async run(page, inst) {
    placeTextFiles(inst);
    await session(page, inst);
    if (!(await openFile(page, "offline-note.md"))) return "offline-note.md not in the file panel";
  } },
  { name: "code-editor", async run(page, inst) {
    placeTextFiles(inst);
    await session(page, inst);
    if (!(await openFile(page, "main.go"))) return "main.go not in the file panel";
    await clickIf(page.getByRole("button", { name: /^编辑/ }), 2500);
  } },
  { name: "office-preview", async run(page, inst) {
    if (!placeOfficeFiles(inst)) return "openpyxl / python-docx not available here";
    // Office files open inside a conversation that has begun.
    await ask(page, inst, "你好");
    await openFile(page, "note.docx"); await pause(page, 3000);
    await openFile(page, "sales.xlsx"); await pause(page, 3000);
  } },
  { name: "terminal", async run(page, inst) {
    await session(page, inst);
    await panel(page, "浏览器与终端");
    await clickIf(page.getByRole("button", { name: "终端", exact: true }), 3000);
  } },
  { name: "browser", async run(page, inst) {
    await session(page, inst);
    await panel(page, "浏览器与终端");
    await clickIf(page.getByRole("button", { name: "打开远程浏览器", exact: true }), 3000);
  } },
  { name: "shortcuts", async run(page, inst) {
    await session(page, inst);
    await panel(page, "快捷方式");
    for (const tab of ["信息库", "快捷卡片", "快捷方式"]) await clickIf(page.getByRole("tab", { name: tab }), 900);
  } },
  // The editor's sources panel and the web reference dialog draw named icons.
  { name: "shortcut-editor", async run(page, inst) {
    await session(page, inst);
    await panel(page, "快捷方式");
    if (!(await clickIf(page.getByRole("button", { name: "新建快捷方式", exact: true }), 1500))) return "no 新建快捷方式 button";
    // 插入 → 网页… opens the sources panel; its tabs, then the web reference dialog.
    await clickIf(page.getByRole("dialog", { name: "新建快捷方式" }).getByRole("button", { name: "插入" }), 900);
    await clickIf(page.getByRole("menuitem", { name: "网页…" }), 1500);
    for (const id of ["information", "office", "skill", "element"]) await clickIf(page.getByTestId(`shortcut-source-${id}`), 700);
    await clickIf(page.getByTestId("shortcut-create-web"), 2500);
  } },
  { name: "tasks-workflow", async run(page, inst) {
    await session(page, inst);
    await panel(page, "后台任务");
    await panel(page, "工作流");
  } },
  { name: "web-services", async run(page, inst) {
    await session(page, inst);
    const open = page.getByTestId("web-services-open");
    if (!(await visible(open))) return "skipped: this instance has no web services panel";
    await open.first().click(); await pause(page, 2500);
  } },
];

let record = () => {};
/** Every request any page, worker or frame of the context makes, the service worker's too. */
async function routeOutside(context) {
  await context.route((url) => outside(url.href), async (route) => {
    const request = route.request();
    let frame = "";
    try { frame = request.frame().url(); } catch { /* a worker's request has no frame */ }
    record({ url: request.url(), type: request.resourceType(), method: request.method(), frame });
    if (args["allow-outside"]) await route.continue(); else await route.abort("internetdisconnected");
  });
  context.on("request", (request) => { if (outside(request.url())) record({ url: request.url(), type: request.resourceType(), method: request.method(), frame: "" }); });
}

(async () => {
  const inst = lib.instance(base, work, args.account);
  const { chromium } = lib.findPlaywright();
  const [width, height] = String(args.viewport || "1440x900").split("x").map(Number);
  const browser = await chromium.launch();
  const report = { started: new Date().toISOString(), base: Number(base), account: inst.account || "operator", viewport: `${width}x${height}`, steps: [] };
  let current = { name: "sign-in", outside: [], failed: [], console: [] };
  record = (entry) => { if (!current.outside.some((e) => e.url === entry.url)) current.outside.push(entry); };
  try {
    const context = await browser.newContext({ viewport: { width, height }, deviceScaleFactor: 1, locale: "zh-CN" });
    await routeOutside(context);
    const page = await context.newPage();
    page.setDefaultTimeout(8000);
    page.on("websocket", (ws) => { if (outside(ws.url())) record({ url: ws.url(), type: "websocket", method: "GET", frame: "" }); });
    page.on("console", (message) => { if (message.type() === "error") current.console.push(message.text().slice(0, 300)); });
    page.on("response", (response) => {
      if (response.status() >= 500 && !outside(response.url())) current.failed.push(`${response.status()} ${response.request().method()} ${new URL(response.url()).pathname}`);
    });
    page.on("requestfailed", (request) => {
      const failure = request.failure()?.errorText || "";
      if (!/ERR_ABORTED/.test(failure) || outside(request.url())) current.failed.push(`${request.url().slice(0, 200)} ${failure}`);
    });
    await page.goto(`${inst.app}/manage?token=${inst.token}`, { waitUntil: "load" });
    await pause(page, 1500);
    report.steps.push(current);
    for (const step of steps) {
      if (only && !only.has(step.name)) continue;
      current = { name: step.name, outside: [], failed: [], console: [] };
      report.steps.push(current);
      const started = Date.now();
      try {
        const note = await step.run(page, inst);
        if (note) current.note = note;
      } catch (error) {
        current.error = String(error).split("\n")[0].split(inst.token).join("<token>");
      }
      current.ms = Date.now() - started;
      // A page that runs off to the side at this width (checked at phone width too).
      current.sideScroll = await page.evaluate(() => document.documentElement.scrollWidth > window.innerWidth).catch(() => false);
      if (current.note !== "own screenshot") await page.screenshot({ path: path.join(out, `${step.name}.png`) }).catch(() => {});
      const flag = current.outside.length ? `OUTSIDE ${current.outside.length}` : current.error ? "ERROR" : "ok";
      console.log(`${flag.padEnd(10)} ${step.name}${current.note ? ` (${current.note})` : ""}${current.error ? ` — ${current.error}` : ""}${current.sideScroll ? " [横向滚动]" : ""}`);
      for (const e of current.outside) console.log(`           ${e.type} ${e.url}`);
    }
  } finally {
    report.finished = new Date().toISOString();
    fs.writeFileSync(path.join(out, "offline-audit.json"), JSON.stringify(report, null, 2));
    await browser.close();
  }
  const outsideCount = report.steps.reduce((n, s) => n + s.outside.length, 0);
  const errors = report.steps.filter((s) => s.error).length;
  console.log(`\n${report.steps.length} steps, ${outsideCount} outside address(es), ${errors} step error(s); report: ${path.join(out, "offline-audit.json")}`);
  process.exit(outsideCount ? 2 : errors ? 1 : 0);
})().catch((error) => { console.error(String(error).split("\n")[0]); process.exit(1); });
