// 版本号的走查：常驻服务的版本按存的那天叫，v26.12.1-rc.2（2026-12-01 存的第 2 版，北京时间），不叫“第 N 版”。
// 下面 L(n) 是今天第 n 版的版本号。
//
// 要先起带常驻服务的试用实例：fakeplatform 当 runner 和网关，up.sh 带上
// POGO_WEB_SERVICE_* 起（README“常驻服务”一节）。这个脚本建 Agent“订单助手”
// （带 web_service 和文件工具；先删掉它上回留下的服务和会话），然后在页面上：
//
//   1. 新建一个 Python 服务：版本号默认 L(1)；
//   2. 在对话的工作副本里改 app.py，存一版：默认 L(2)；
//   3. 再改一次，默认是 L(3)，改填 L(5) 再存；
//   4. 发“演示带版本号提交：<服务名>”：假模型的 Agent 拿副本、补一份说明、不带版本号提交
//      （mock_model.py），服务器叫它 L(6)，确认卡写“换成 L(6) 吗？”，点“换上 L(6)”；
//   5. 面板的“版本”页列出 L(6)、L(5)、L(2)、L(1)。
//
// 每步一张截图，检查打印成 PASS/FAIL，也写进 <截图目录>/report.json。
// 用法：node web-service-versions.cjs <端口基数> <工作目录> <截图目录>
const fs = require("fs");
const path = require("path");
const { findPlaywright } = require("./lib.cjs");

const [base, work, outDir] = process.argv.slice(2);
if (!base || !work || !outDir) { console.error("usage: node web-service-versions.cjs <port-base> <workdir> <out-dir>"); process.exit(2); }
const out = path.resolve(outDir);
fs.mkdirSync(out, { recursive: true });
const app = `http://127.0.0.1:${Number(base) + 2}`;
const token = fs.readFileSync(path.join(work, "token.txt"), "utf8").trim();
const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));
const report = [];
/** What the nth version stored today is called: the day in Beijing time and the count of the day. */
const L = (n) => {
  const p = Object.fromEntries(new Intl.DateTimeFormat("en-US", { timeZone: "Asia/Shanghai", year: "numeric", month: "numeric", day: "numeric" }).formatToParts(new Date()).map((x) => [x.type, x.value]));
  return `v${Number(p.year) % 100}.${Number(p.month)}.${Number(p.day)}-rc.${n}`;
};
const esc = (text) => text.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
const check = (ok, what, seen = "") => { report.push({ ok: !!ok, what, seen }); console.log(`${ok ? "PASS" : "FAIL"} ${what}${seen ? ` — ${seen}` : ""}`); };

async function call(method, route, body) {
  const response = await fetch(`${app}${route}`, { method, headers: { Authorization: `Bearer ${token}`, ...(body !== undefined ? { "Content-Type": "application/json" } : {}) }, body: body === undefined ? undefined : JSON.stringify(body) });
  const text = await response.text();
  if (!response.ok) throw new Error(`${method} ${route}: ${response.status} ${text.slice(0, 300)}`);
  return text ? JSON.parse(text) : null;
}
async function until(what, predicate, ms = 30000) {
  const end = Date.now() + ms;
  while (Date.now() < end) {
    try { if (await predicate()) return true; } catch { /* not yet */ }
    await sleep(300);
  }
  throw new Error(`timed out: ${what}`);
}

async function setup() {
  const listed = await call("GET", "/api/manage/agents");
  let agent = (Array.isArray(listed) ? listed : listed.agents || listed.items || []).find((one) => one.name === "订单助手");
  if (!agent) {
    agent = await call("POST", "/api/manage/agents", {
      name: "订单助手", description: "维护订单接口。", instructions: "帮用户维护他们的服务。",
      model: "demo-model", models: ["demo-model"], status: "ready", color: "teal", icon: "spark", category: "general",
      tools: ["web_service", "read", "write", "edit", "ls", "find", "grep"],
    });
    agent = agent.agent || agent;
  }
  // A clean slate: what earlier runs left of this Agent goes.
  for (const unit of (await call("GET", `/api/web-units?agent=${agent.id}`)).units || []) await call("DELETE", `/api/web-units/${unit.id}`).catch(() => {});
  await until("旧服务删完", async () => !((await call("GET", `/api/web-units?agent=${agent.id}`)).units || []).length, 60000);
  const old = await call("GET", `/api/apps/${agent.id}/sessions`);
  for (const one of (Array.isArray(old) ? old : old.sessions || old.items || [])) await call("DELETE", `/api/sessions/${one.id}`).catch(() => {});
  const session = (await call("POST", `/api/apps/${agent.id}/sessions`, { approval_mode: "auto" })).id;
  return { agent: agent.id, session };
}

const overflow = (page) => page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
async function shot(page, name, locator) {
  await page.waitForTimeout(400);
  const file = path.join(out, `${name}.png`);
  if (locator) await locator.screenshot({ path: file });
  else await page.screenshot({ path: file });
  report.push({ shot: name, overflow: await overflow(page) });
  console.log(`shot ${name}`);
}

const text = async (locator) => (await locator.innerText()).replace(/\s+/g, " ").trim();
const labelField = (scope) => scope.getByTestId("web-service-version-label");

async function editFile(page, folder, file, marker) {
  const full = `${folder}/${file}`;
  const row = page.getByTestId(`file-row-${full}`);
  if (!(await row.isVisible().catch(() => false))) {
    const dir = page.getByTestId(`file-row-${folder}`);
    if (await dir.isVisible().catch(() => false)) await dir.click();
  }
  await row.waitFor({ timeout: 10000 });
  await row.click();
  await page.getByTestId("file-more").click();
  await page.getByRole("menuitem", { name: /编辑/ }).first().click();
  const field = page.getByRole("textbox", { name: `编辑 ${file}`, exact: true });
  await field.waitFor();
  await field.click();
  await page.keyboard.press("ControlOrMeta+End");
  await page.keyboard.type(`\n# ${marker}\n`);
  const [response] = await Promise.all([
    page.waitForResponse((r) => r.request().method() === "PUT" && new URL(r.url()).pathname === "/api/files/content"),
    page.locator("button.act.primary").click(),
  ]);
  if (!response.ok()) throw new Error(`saving ${full}: ${response.status()}`);
  await field.waitFor({ state: "hidden" });
  // With a file open the copy's bar is the short one; the list has the whole bar.
  await page.getByRole("button", { name: "返回文件列表", exact: true }).first().click();
  await page.getByTestId("workspace-save").waitFor();
}

async function main() {
  const walk = await setup();
  const name = `订单接口-${Date.now() % 100000}`;
  const browser = await findPlaywright().chromium.launch();
  const context = await browser.newContext({ viewport: { width: 1440, height: 900 }, locale: "zh-CN" });
  const page = await context.newPage();
  page.setDefaultTimeout(15000);
  try {
    await page.goto(`${app}/manage/agents/${walk.agent}/chat?c=${walk.session}&token=${token}`, { waitUntil: "load" });
    await page.waitForTimeout(1500);
    const tab = page.locator(".ms-option", { hasText: "会话" }).first();
    if (await tab.isVisible().catch(() => false)) { await tab.click(); await page.waitForTimeout(800); }

    // 1. A new service: its first version is today's first unless written over.
    await page.getByTestId("web-services-open").click();
    await page.getByTestId("web-services-panel").waitFor();
    const empty = page.getByTestId("web-services-create-empty");
    if (await empty.isVisible().catch(() => false)) await empty.click();
    else await page.getByTestId("web-services-create").click();
    const created = page.getByTestId("web-service-new");
    await created.waitFor();
    await created.getByTestId("web-service-new-name").fill(name);
    check((await labelField(created).inputValue()) === L(1), `新建服务：版本号默认 ${L(1)}`, await labelField(created).inputValue());
    await shot(page, "1-new-service-default");
    await created.getByTestId("web-service-new-create").click();
    await created.waitFor({ state: "hidden" });
    let unit;
    await until("新服务跑起来", async () => {
      unit = ((await call("GET", `/api/web-units?agent=${walk.agent}`)).units || []).find((one) => one.name === name);
      return unit && (await call("GET", `/api/web-units/${unit.id}`)).state === "ready";
    }, 60000);
    let view = await call("GET", `/api/web-units/${unit.id}`);
    check(view.current_version_label === L(1) && view.next_version_label === L(2), `接口：当前 ${L(1)}，下一版默认 ${L(2)}`, `${view.current_version_label} / ${view.next_version_label}`);

    // 2. A version saved from the conversation's copy: today's second by default.
    await page.getByTestId("web-service-tab-files").click();
    const [opened] = await Promise.all([
      page.waitForResponse((r) => r.request().method() === "POST" && new URL(r.url()).pathname === `/api/web-units/${unit.id}/workspace/open`),
      page.getByTestId("web-service-workspace-open").first().click(),
    ]);
    const copy = await opened.json();
    await page.getByTestId("web-service-workspace-bar").waitFor();
    const folder = copy.panel_path;
    await editFile(page, folder, "app.py", "第一处改动");
    await until("可以存", async () => !(await page.getByTestId("workspace-save").getAttribute("aria-disabled")));
    await page.getByTestId("workspace-save").click();
    const saving = page.getByTestId("workspace-save-dialog");
    await saving.waitFor();
    await saving.getByTestId("workspace-save-note").fill("首页多一行说明");
    check((await labelField(saving).inputValue()) === L(2), `存一版：版本号默认 ${L(2)}`, await labelField(saving).inputValue());
    await shot(page, "2-save-default");
    const [stored] = await Promise.all([
      page.waitForResponse((r) => r.request().method() === "POST" && new URL(r.url()).pathname === `/api/web-units/${unit.id}/workspace/versions`),
      saving.getByTestId("workspace-save-yes").click(),
    ]);
    const first = await stored.json();
    check(stored.ok() && (first.label === L(2) || first.version_label === L(2)), `存下的是 ${L(2)}`, JSON.stringify(first).slice(0, 200));
    await saving.waitFor({ state: "hidden" });

    // 3. Once more, written over as today's fifth.
    await until("服务空下来", async () => { const now = await call("GET", `/api/web-units/${unit.id}`); return now.state === "ready" && !now.activation; }, 60000);
    await editFile(page, folder, "app.py", "第二处改动");
    await until("可以再存", async () => !(await page.getByTestId("workspace-save").getAttribute("aria-disabled")));
    await page.getByTestId("workspace-save").click();
    await saving.waitFor();
    check((await labelField(saving).inputValue()) === L(3), `再存一版：默认往上是 ${L(3)}`, await labelField(saving).inputValue());
    await saving.getByTestId("workspace-save-note").fill("加了导出接口");
    await labelField(saving).fill(L(5));
    await page.waitForTimeout(300);
    check((await text(saving.getByTestId("workspace-save-yes"))).includes(L(5)) || (await text(saving)).includes(L(5)), `改填 ${L(5)}：按钮和标题跟着变`, await text(saving));
    await shot(page, "3-save-custom");
    const [again] = await Promise.all([
      page.waitForResponse((r) => r.request().method() === "POST" && new URL(r.url()).pathname === `/api/web-units/${unit.id}/workspace/versions`),
      saving.getByTestId("workspace-save-yes").click(),
    ]);
    const second = await again.json();
    check(again.ok() && (second.label === L(5) || second.version_label === L(5)), `存下的是 ${L(5)}`, JSON.stringify(second).slice(0, 200));
    await saving.waitFor({ state: "hidden" });
    await until("服务又空下来", async () => { const now = await call("GET", `/api/web-units/${unit.id}`); return now.state === "ready" && !now.activation; }, 60000);

    // 4. The fake model's Agent proposes a version without naming it: the host calls it today's sixth.
    const box = page.locator(".input-card textarea, .input-card [contenteditable=true]").first();
    await box.click();
    await page.keyboard.type(`演示带版本号提交：${name}`, { delay: 5 });
    await page.keyboard.press("Enter");
    const card = page.getByText(new RegExp(`换成 ${esc(L(6))} 吗？`)).first();
    await card.waitFor({ timeout: 40000 });
    await page.waitForTimeout(800);
    await card.scrollIntoViewIfNeeded();
    await shot(page, "4-agent-propose-card");
    const yes = page.getByRole("button", { name: new RegExp(`换上 ${esc(L(6))}`) }).first();
    await yes.click();
    await page.getByText(/按今天起的版本号/).first().waitFor({ timeout: 40000 });
    await page.waitForTimeout(1200);
    await page.getByText(/按今天起的版本号/).first().scrollIntoViewIfNeeded();
    await shot(page, "5-agent-answer");
    view = await call("GET", `/api/web-units/${unit.id}`);
    check(view.latest_version_label === L(6), `Agent 提交的是 ${L(6)}`, `${view.latest_version_label}，当前 ${view.current_version_label}`);

    // 5. The versions as the service's page lists them.
    await page.getByTestId("web-services-open").click();
    await page.getByTestId("web-services-panel").waitFor();
    const line = page.getByTestId("web-service-row").filter({ hasText: name });
    if (await line.isVisible().catch(() => false)) await line.locator(".main").click();
    await page.getByTestId("web-service-tab-versions").click();
    await page.getByTestId("web-service-version").first().waitFor();
    await page.waitForTimeout(1200);
    const rows = await page.getByTestId("web-service-version").allInnerTexts().catch(() => []);
    check([L(6), L(5), L(2), L(1)].every((label) => rows.some((row) => row.includes(label))), "版本页列出四版", rows.map((row) => row.replace(/\s+/g, " ").slice(0, 40)).join(" | "));
    await shot(page, "6-versions-list");
  } catch (error) {
    console.error(error.stack || error.message);
    await page.screenshot({ path: path.join(out, "debug-failure.png") }).catch(() => {});
    process.exitCode = 1;
  } finally {
    if (report.some((row) => row.ok === false)) process.exitCode = 1;
    fs.writeFileSync(path.join(out, "report.json"), JSON.stringify(report, null, 1));
    await browser.close();
  }
}
main();
