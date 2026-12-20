// The Web services panel (ui-details 49 to 53): its button in the rail, the list,
// what can be done with a conversation's own service, a standing service's five
// pages, packages in and out, an older platform, and a phone's width. The trial
// instance has no runner, so the requests are answered in the page
// (web-services-fake.cjs); what a real one does is for the acceptance scripts.
const fs = require("fs");
const os = require("os");
const path = require("path");
const { sleep, L, visible, openChat, freshSession, send, idle, composer, tempAgent, api } = require("./page.cjs");
const { confirmAgentRemoval } = require("../lib.cjs");
const F = require("./web-services-fake.cjs");

const cases = [];
const test = (name, title, run, opts = {}) => cases.push({ name, title, run, timeout: 90000, ...opts });

const panel = (page) => page.getByTestId("web-services-panel");
const entry = (page) => page.getByTestId("web-services-open");
const row = (page, name) => page.getByTestId("web-service-row").filter({ hasText: name });
const tab = (page, value) => page.getByTestId(`web-service-tab-${value}`);
const dialog = (page) => page.locator(".el-overlay:visible [role=dialog]").last();
const text = async (locator) => (await locator.innerText()).replace(/\s+/g, " ").trim();
/** What the nth version stored today is called, as the page fills it in: the day in Beijing time and the count of the day. */
const dayLabel = (n) => {
  const p = Object.fromEntries(new Intl.DateTimeFormat("en-US", { timeZone: "Asia/Shanghai", year: "numeric", month: "numeric", day: "numeric" }).formatToParts(new Date()).map((x) => [x.type, x.value]));
  return `v${Number(p.year) % 100}.${Number(p.month)}.${Number(p.day)}-rc.${n}`;
};
const toasts = (page) => page.evaluate(() => [...document.querySelectorAll(".pg-toast, [data-testid=pg-toast], [role=status], [role=alert]")].map((el) => el.innerText).join("\n"));
const focused = (page) => page.evaluate(() => { const el = document.activeElement; return el ? el.getAttribute("data-testid") || el.getAttribute("aria-label") || el.className || el.tagName : ""; });

/** A conversation with the fake behind it, and the panel open. */
async function start(t, options = {}, { session = true, open = true } = {}) {
  const fake = await F.install(t.page, options);
  await openChat(t);
  await freshSession(t);
  if (session) { await send(t, "你好"); await idle(t); }
  if (open) { await t.until("右栏有“Web 服务”按钮", () => visible(entry(t.page)), 10000); await entry(t.page).click(); await t.until("面板打开", () => visible(panel(t.page)), 10000); }
  return fake;
}
async function more(t, name, item) {
  const line = row(t.page, name);
  await line.hover();
  await line.getByTestId("web-service-more").click();
  if (item) await t.page.getByRole("menuitem", { name: item }).first().click();
}
const pick = async (t, name = "expand-mcp.zip") => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), "pg-e2e-zip-"));
  t.after(() => fs.rmSync(dir, { recursive: true, force: true }));
  const file = path.join(dir, name);
  fs.writeFileSync(file, "PK");
  const [chooser] = await Promise.all([t.page.waitForEvent("filechooser"), t.page.getByTestId("web-service-import-pick").click()]);
  await chooser.setFiles(file);
};
const JAVA = { name: "扩线原料", health: "/health", manifest: F.MANIFEST_JAVA, guessed: false, profile: "java-web", profile_version: "17", files: 63, bytes: 1887437, package_bytes: 900000, root: "", skipped: [], warnings: [], secrets: [], runnable: true };

// ---------------------------------------------------------------------------

test("web-services-entry", "右栏在工作流下面多一个“Web 服务”：记号和名字说同一件事，输入框上的旧标签没有了", async (t) => {
  const { page } = t;
  const fake = await start(t, { sites: [F.boardSite()] }, { open: false });
  await t.until("按钮出现", () => visible(entry(page)), 10000);
  const order = await page.evaluate(() => [...document.querySelectorAll("nav.rail button")].map((b) => b.getAttribute("data-testid")));
  t.check(order.indexOf("web-services-open") === order.indexOf("agent-workflows-open") + 1, "排在工作流下面");
  t.check((await entry(page).getAttribute("aria-label")) === "Web 服务，4 个正在运行，1 个正在构建或启动，1 个出错了", `名字带着数：${await entry(page).getAttribute("aria-label")}`);
  t.check(await visible(page.getByTestId("web-services-busy")), "有服务在构建：右下角的呼吸点");
  t.check(!/网站\s*\d|此会话的网站/.test(await page.evaluate(() => document.body.innerText)), "输入框上没有“网站 N”标签");

  t.step("构建完了，只剩出错的：红点");
  Object.assign(fake.unit("unit-report"), { activation: undefined, busy: false, current_version: 4 });
  await t.until("记号换成红点", () => visible(page.getByTestId("web-services-failed-mark")), 20000);
  t.check(!(await visible(page.getByTestId("web-services-busy"))), "呼吸点没有了");

  t.step("面板开着时，侧边区域叫它的名字");
  await entry(page).click();
  await t.until("面板打开", () => visible(panel(page)), 8000);
  t.check(await visible(page.getByRole("complementary", { name: "Web 服务" })), "侧边区域的名字是“Web 服务”");
  t.check((await entry(page).getAttribute("aria-expanded")) === "true", "按钮说它开着");
  await panel(page).getByRole("button", { name: "关闭 Web 服务" }).click();
  // The sheet slides out under the rail (180 ms) before it is gone.
  await t.until("面板滑出去", async () => !(await visible(panel(page))), 3000).catch(() => {});
  t.check(!(await visible(panel(page))), "叉关上面板");
});

test("web-services-list", "列表：一行一句话，常驻的和只在这个会话里的分开；整张列表一个停点，方向键、回车、空格、菜单键都能用", async (t) => {
  const { page } = t;
  await start(t, { sites: [F.boardSite()] });
  await t.until("列表出来", async () => (await page.getByTestId("web-service-row").count()) === 6, 10000);
  const words = {};
  for (const name of ["扩线原料", "报表导出", "行情抓取", "旧版接口", "页面预览"]) words[name] = await text(row(page, name).getByTestId("web-service-state"));
  t.check(words["扩线原料"] === "正在运行" && words["报表导出"] === "正在构建" && words["行情抓取"] === "出错了" && words["旧版接口"] === "已停止", `行尾的词：${JSON.stringify(words)}`);
  t.check(/Python 3\.11 · 随会话删除 · 还剩 23 小时/.test(await text(row(page, "页面预览"))), "会话里的那个写还剩多久");
  t.check(/5 个服务 · 3 个正在运行/.test(await text(page.getByTestId("web-services-footer"))), "底栏只数常驻的");
  const label = await row(page, "行情抓取").locator(".main").getAttribute("aria-label");
  t.check(label === "行情抓取，出错了，Python 3.11 · v2.0.0 · 内存不够，被停掉了", `读屏一句：${label}`);

  t.step("键盘");
  const stops = await page.locator('[data-testid="web-service-row"] button').evaluateAll((all) => all.filter((b) => b.tabIndex === 0).length);
  t.check(stops === 1, `整张列表一个停点（${stops}）`);
  await page.locator('[data-testid="web-service-row"] .main[tabindex="0"]').focus();
  await page.keyboard.press("End");
  t.check(await page.evaluate(() => document.activeElement.closest("[data-key]").dataset.key === "site:preview"), "End 到最后一行");
  await page.keyboard.press("ArrowUp"); await page.keyboard.press("Home");
  t.check(await page.evaluate(() => document.activeElement.closest("[data-key]").dataset.key === "unit:unit-report"), "Home 到第一行");
  await page.keyboard.press("ArrowDown"); await page.keyboard.press("ArrowDown");
  await page.keyboard.press("ArrowRight");
  t.check((await focused(page)) === "web-service-open", "→ 到行尾的“打开”");
  await page.keyboard.press("ArrowRight");
  t.check((await focused(page)) === "web-service-more", "再 → 到“更多”");
  await page.keyboard.press("Escape");
  t.check(await page.evaluate(() => document.activeElement.classList.contains("main")), "Esc 回到这一行");
  await page.keyboard.press("Shift+F10");
  await t.until("“更多”菜单打开", () => visible(page.getByRole("menuitem", { name: "复制访问地址" })), 4000);
  await page.keyboard.press("Escape");
  await sleep(300);

  t.step("进一个服务，再回来");
  await row(page, "扩线原料").locator(".main").focus();
  await page.keyboard.press("Enter");
  await t.until("服务页打开", () => visible(page.getByTestId("web-service-page")), 6000);
  await t.until("焦点到“返回”", async () => (await focused(page)) === "web-service-back", 4000);
  await page.keyboard.press("Escape");
  await t.until("Esc 回到列表，焦点在原来那一行", () => page.evaluate(() => (document.activeElement.closest("[data-key]") || { dataset: {} }).dataset.key === "unit:unit-expand"), 4000);

  t.step("空格打开它的页面：浏览器区的一个标签");
  await page.keyboard.press("Space");
  await t.until("标签开出来", () => visible(page.getByRole("tab", { name: "扩线原料" })), 6000);
  await t.until("页面放出来", () => visible(page.frameLocator("iframe.website-frame").getByText("服务的首页")), 8000);
  t.check(!(await visible(page.locator(".website-deadline"))), "常驻的服务没有时间");
});

test("web-services-site", "只在这个会话里的服务：打开、重新启动、停止、日志、资源（曲线和只读的限额，点修改才能改）、改名、删除、再留一段时间、留下来", async (t) => {
  const { page } = t;
  const fake = await start(t, { sites: [F.boardSite(), F.site("second", "第二个", { lease_expires_at: F.iso(-2 * F.HOUR) })] });
  await t.until("列表出来", () => visible(row(page, "页面预览")), 10000);

  t.step("重新启动、停止");
  await more(t, "第二个", "重新启动");
  await t.until("发出了重新启动", () => fake.asked(/^POST .*\/second\/restart$/).length === 1, 5000);
  await more(t, "第二个", "停止");
  await t.until("停下来", async () => (await text(row(page, "第二个").getByTestId("web-service-state"))) === "已停止", 6000);

  t.step("改名");
  await more(t, "页面预览", "改名…");
  await page.getByTestId("web-service-rename-name").fill("报表预览");
  await page.getByTestId("web-service-rename-save").click();
  await t.until("列表里换了名字", () => visible(row(page, "报表预览")), 6000);
  t.check(fake.asked(/rename$/)[0].body.display_name === "报表预览", "改的是显示的名字");

  t.step("再留一段时间");
  await more(t, "报表预览", "再留一段时间…");
  t.check(!/续期|期限/.test(await text(dialog(page))), "对话框里没有“续期”“期限”");
  await page.getByTestId("web-service-more-time-amount").locator("input").fill("3");
  await page.getByTestId("web-service-more-time-save").click();
  await t.until("发出了续时", () => fake.asked(/renew$/).length === 1, 5000);
  t.check(fake.asked(/renew$/)[0].body.lease_seconds === 3 * 86400, "从现在起三天");
  await t.until("列表写还剩 3 天", async () => /还剩 [23] 天|还剩 7\d 小时/.test(await text(row(page, "报表预览"))), 6000);

  t.step("日志在服务页里");
  await more(t, "报表预览", "日志");
  await t.until("日志标签", () => visible(page.getByTestId("web-service-logs")), 6000);
  await t.until("有输出", async () => /serving on 8080/.test(await text(page.getByTestId("web-service-logs"))), 6000);

  t.step("资源：曲线在上面，限额只读，点“修改”才能改（照用户 11-27 夜的话）");
  await page.getByTestId("web-site-tab-config").click();
  await t.until("曲线出来", async () => await visible(page.getByTestId("web-service-usage-memory")) && /236 \/ 512 MB/.test(await text(page.getByTestId("web-service-usage"))), 8000);
  const siteLimits = page.getByTestId("web-service-limits");
  await t.until("限额出来", async () => /内存 512 MB 默认/.test(await text(siteLimits)), 5000);
  t.check(!(await visible(page.getByTestId("web-service-resource-memory_mib"))), "没点“修改”时没有下拉框");
  await page.getByTestId("web-service-limits-edit").click();
  await t.until("焦点在第一个下拉框", () => page.evaluate(() => !!document.activeElement?.closest('[data-testid="web-service-resource-cpus"]')), 4000);
  t.check((await text(page.getByTestId("web-service-limits-save"))) === "保存并重启" && /中间会断几秒/.test(await text(siteLimits)), "在跑：保存并重启，先说会断几秒");
  await page.getByTestId("web-service-resource-memory_mib").click();
  await page.locator(".el-select-dropdown__item:visible", { hasText: "1 GB" }).first().click();
  await page.getByTestId("web-service-limits-save").click();
  await t.until("保存了", () => fake.asked(/^PUT .*\/web-services\/[^/]+\/config$/).length === 1, 6000);
  t.check(JSON.stringify(fake.asked(/^PUT .*\/config$/)[0].body) === JSON.stringify({ memory_mib: 1024 }), "四项一起存，没设的不发");
  await t.until("存好回到只读", async () => !(await visible(page.getByTestId("web-service-limits-save"))) && /内存 1 GB/.test(await text(siteLimits)), 6000);
  t.check(/只管这一个服务/.test(await text(page.getByTestId("web-service-resources"))), "页脚那句照旧");
  await page.getByTestId("web-service-back").click();

  t.step("行尾打开");
  const line = row(page, "报表预览");
  await line.hover();
  await line.getByTestId("web-service-open").click();
  await t.until("标签开出来", () => visible(page.getByRole("tab", { name: "报表预览" })), 6000);
  await t.until("会话里的服务写还剩多久", () => visible(page.locator(".website-deadline")), 6000);
  await entry(page).click();

  t.step("删除");
  await more(t, "第二个", "删除…");
  await t.until("问一句", async () => /删除“第二个”？/.test(await text(dialog(page))), 5000);
  await t.until("焦点在“取消”", () => dialog(page).getByRole("button", { name: "取消" }).evaluate((el) => document.activeElement === el), 4000);
  await page.getByTestId("web-service-delete-yes").click();
  await t.until("没有了", async () => !(await visible(row(page, "第二个"))), 6000);

  t.step("留下来：变成常驻的，开着的标签换成它");
  const kept = row(page, "报表预览");
  await kept.hover();
  await kept.getByTestId("web-service-keep").click();
  await t.until("在常驻的里面", async () => /Python 3\.11 · v1\.0\.0/.test(await text(row(page, "报表预览"))), 8000);
  t.check(!(await visible(page.getByText("只在这个会话里", { exact: true }))), "“只在这个会话里”空了就不列");
  await page.getByRole("button", { name: /^浏览器与终端/ }).click();
  await t.until("标签还在", () => visible(page.getByRole("tab", { name: "报表预览" })), 5000);
  await t.until("标签里不再写还剩多久", async () => !(await visible(page.locator(".website-deadline"))), 6000);
});

test("web-services-unit", "常驻服务的六个标签：概览、版本（换上和退回要确认）、文件（已存版本只读，从这里打开工作区）、资源（曲线和只读的限额，点修改才能改）、配置（密钥不回显）、日志", async (t) => {
  const { page } = t;
  const fake = await start(t);
  await t.until("列表出来", () => visible(row(page, "扩线原料")), 10000);
  await row(page, "扩线原料").locator(".main").click();
  const view = page.getByTestId("web-service-page");

  t.step("概览");
  await t.until("用量出来", async () => /236 \/ 512 MB/.test(await text(view)), 8000);
  const overview = await text(view);
  t.check(/正在运行 v7\.0\.0 · 已连续运行 3 天/.test(overview), "现在怎么样");
  t.check(/_pogo\/web\//.test(overview) && /地址是固定的：重启、换版都不变。/.test(overview), "地址和一句说明");
  t.check(/健康检查 \/health 刚刚通过/.test(overview), "健康");
  t.check((await view.locator(".pg-btn.is-solid, button.pg-button--solid").count().catch(() => 0)) <= 1, "只有一个深色按钮");
  t.check(await visible(page.getByTestId("web-service-usage-summary")) && !(await visible(page.getByTestId("web-service-usage"))), "概览里用量是一行数字，没有曲线");
  await page.getByTestId("web-service-usage-curves").click();
  await t.until("“看曲线”到资源页", async () => (await tab(page, "resources").getAttribute("aria-selected")) === "true" && await visible(page.getByTestId("web-service-usage-memory")), 6000);

  t.step("版本：退回要确认，写清会怎样");
  await tab(page, "versions").click();
  await t.until("七版", async () => (await page.getByTestId("web-service-version").count()) === 7, 6000);
  t.check(/没构建成功，没有换上/.test(await text(page.getByTestId("web-service-version").nth(3))), "没成的那一版写明");
  t.check(!(await visible(page.getByTestId("web-service-version").nth(3).getByTestId("web-service-version-activate"))), "没成的那一版退不回去");
  const fifth = page.getByTestId("web-service-version").nth(2);
  await fifth.hover();
  await fifth.getByTestId("web-service-version-activate").click();
  await t.until("问一句", async () => /退回 v5\.0\.0？/.test(await text(dialog(page))), 5000);
  const asked = await text(dialog(page));
  t.check(/会停止 v7\.0\.0/.test(asked) && /中间会断几秒/.test(asked) && /运行数据不退回，还是现在的/.test(asked), `说清三件事：${asked}`);
  await dialog(page).getByRole("button", { name: "退回 v5.0.0" }).click();
  await t.until("发出了退回", () => fake.asked(/versions\/5\/activate$/).length === 1, 5000);
  await t.until("当前是 v5.0.0", async () => /v5\.0\.0 ?当前/.test((await text(page.getByTestId("web-service-version").nth(2)))), 8000);

  t.step("一版的详情和差异");
  await page.getByTestId("web-service-version").nth(0).locator(".main").click();
  await t.until("详情", () => visible(page.getByTestId("web-service-version-page")), 5000);
  await page.locator(".version-diff .file").first().click();
  await t.until("差异打开", async () => /EXPAND_DATA_DIR/.test(await text(page.locator(".version-diff"))), 5000);
  await page.getByTestId("web-service-up").click();

  t.step("文件：查看已存版本，从这里进入工作区编辑");
  await tab(page, "files").click();
  await page.getByTestId("web-service-files-version").click();
  await page.locator(".el-select-dropdown__item:visible").first().click();
  await t.until("树出来", () => visible(page.locator('[data-path="README.md"]')), 5000);
  t.check((await page.getByTestId("web-service-file-row").first().getAttribute("data-path")) === "pogo-web.json", "清单排第一");
  await page.locator('[data-path="README.md"]').click();
  await t.until("文件详情带有工作区入口", () => visible(page.getByTestId("web-service-workspace-open")), 5000);
  t.check(await view.locator("textarea,[contenteditable=true]").count() === 0 && !(await visible(page.getByTestId("web-service-file-edit"))), "已存版本的文件详情是只读的");
  await page.getByTestId("web-service-workspace-open").click();
  const bar = page.getByTestId("web-service-workspace-bar");
  await t.until("文件面板进入该服务的副本", async () => await visible(bar) && /扩线原料/.test(await text(bar)), 8000);
  await t.until("副本的 README 出现在文件工作区的树里", () => visible(page.locator('#files-panel-tree [data-testid$="/README.md"]')), 5000);
  const open = fake.asked(/^POST .*\/workspace\/open$/);
  const sid = open[0]?.body?.session_id;
  const sessionListPath = "/api/sessions/" + sid + "/web-services";
  t.check(open.length === 1 && !!open[0].body.operation_id && fake.calls.some(call => call.method === "GET" && call.path.split("?")[0] === sessionListPath), "用当前对话和操作号打开副本");
  t.check(fake.calls.some(call => call.method === "GET" && call.path.startsWith("/api/sessions/" + sid + "/web-service-copy?") && call.path.includes("copy-unit-")), "文件面板用同一对话和副本路径识别服务");
  await entry(page).click();
  await page.getByTestId("web-service-up").click();
  t.check(fake.asked(/^POST .*\/versions$/).length === 0, "查看旧版不写入任何版本");

  t.step("资源：曲线在上面；限额只读，点“修改”才能改，取消就什么都不发（照用户 11-27 夜的话）");
  await tab(page, "resources").click();
  await t.until("曲线出来", async () => await visible(page.getByTestId("web-service-usage-memory")) && /236 \/ 512 MB/.test(await text(page.getByTestId("web-service-usage"))), 8000);
  const limits = page.getByTestId("web-service-limits");
  await t.until("限额出来", async () => /CPU 1 核 默认 内存 768 MB 默认 线程数 128 默认 启动等待 120 秒 默认/.test(await text(limits)), 5000);
  t.check(!(await visible(page.getByTestId("web-service-resource-memory_mib"))), "没点“修改”时没有下拉框");
  await page.getByTestId("web-service-limits-edit").click();
  await t.until("焦点在第一个下拉框", () => page.evaluate(() => !!document.activeElement?.closest('[data-testid="web-service-resource-cpus"]')), 4000);
  t.check((await text(page.getByTestId("web-service-limits-save"))) === "保存并重启" && /保存后会重启这个服务，中间会断几秒。/.test(await text(limits)), "在跑：保存并重启，先说会断几秒");
  await page.getByTestId("web-service-resource-memory_mib").click();
  await page.locator(".el-select-dropdown__item:visible", { hasText: "1 GB" }).first().click();
  await t.until("一处没保存", async () => /1 处修改还没保存/.test(await text(limits)), 5000);
  await page.getByTestId("web-service-limits-cancel").click();
  await t.until("取消回到只读", async () => !(await visible(page.getByTestId("web-service-resource-memory_mib"))) && /内存 768 MB 默认/.test(await text(limits)), 4000);
  t.check(fake.asked(/^PATCH .*\/config$/).length === 0, "取消什么都不发");
  await page.getByTestId("web-service-limits-edit").click();
  await page.getByTestId("web-service-resource-memory_mib").click();
  await page.locator(".el-select-dropdown__item:visible", { hasText: "1 GB" }).first().click();
  await page.getByTestId("web-service-limits-save").click();
  await t.until("保存了", () => fake.asked(/^PATCH .*\/config$/).length === 1, 6000);
  t.check(JSON.stringify(fake.asked(/^PATCH .*\/config$/)[0].body) === JSON.stringify({ resources: { memory_mib: 1024 } }), "资源只发改过的那一项");
  await t.until("存好回到只读", async () => !(await visible(page.getByTestId("web-service-limits-save"))) && /内存 1 GB/.test(await text(limits)), 6000);

  t.step("配置：改了才有保存；密钥不回显，也不出现在页面上；资源那一组不在这里了");
  await tab(page, "config").click();
  await t.until("配置出来", () => visible(page.getByTestId("web-service-config")), 5000);
  t.check(!(await visible(page.getByTestId("web-service-config-save"))), "没改时没有保存");
  t.check(!(await visible(page.getByTestId("web-service-resource-memory_mib"))) && !/内存/.test(await text(page.getByTestId("web-service-config"))), "配置页里没有资源");
  await t.until("要而没填的标出来", async () => /清单里要的，还没填/.test(await text(page.getByTestId("web-service-config"))), 6000);
  await page.getByRole("button", { name: "填写 GEO_API_KEY" }).click();
  const field = page.getByLabel("GEO_API_KEY 的值");
  t.check((await field.getAttribute("type")) === "password", "填的时候不显示");
  await field.fill("only-for-this-test");
  await field.press("Enter");
  await t.until("一处没保存", async () => /1 处修改还没保存/.test(await text(page.getByTestId("web-service-config"))), 5000);
  t.check(!(await page.content()).includes("only-for-this-test"), "值不在页面上");
  await page.getByTestId("web-service-config-save").click();
  await t.until("保存了", () => fake.asked(/^PUT .*\/secrets\/GEO_API_KEY$/).length === 1, 6000);
  t.check(fake.asked(/^PATCH .*\/config$/).length === 1, "密钥单独存，配置不再发一次");
  await t.until("存好以后没有底条", async () => !(await visible(page.getByTestId("web-service-config-save"))), 5000);

  t.step("日志：级别的词加粗上色，普通的行不上色；查找");
  await tab(page, "logs").click();
  await t.until("有输出", async () => /Started ExpandMcpApplication/.test(await text(page.getByTestId("web-service-logs"))), 6000);
  // Coloured the way an IDE's console colours a log (12-04, logHighlight.ts): the level word is bold in
  // its colour and the rest of that line in the same colour; a line with no level stays plain.
  const said = async (selector) => (await page.locator(selector).allInnerTexts()).join("|");
  t.check(await said(".logs .c-warn.b") === "WARN" && await said(".logs .c-err.b") === "ERROR", "WARN、ERROR 两个词加粗上色");
  // The two request lines are there to look at, so that the check after them cannot pass on lines it does not find.
  const plain = page.locator(".logs .line", { hasText: "exp_enrich" });
  t.check(await plain.count() === 2, `两行普通的请求行都在（${await plain.count()}）`);
  t.check(await plain.locator(".c-warn, .c-err").count() === 0, "普通的请求行不上色");
  await page.getByTestId("web-service-logs-search").click();
  await page.keyboard.type("exp_enrich");
  await page.keyboard.press("Enter");
  await t.until("找到两处", async () => /1 \/ 2/.test(await text(page.getByTestId("web-service-logs"))), 4000);
  await page.keyboard.press("Escape");
});

// The user on 12-05: "日志默认加载最新的200行就行 如果用户向上翻再进行动态加载".
test("web-services-log-tail", "日志先只读最后 200 行；往上翻到头再读更早的，看着的那行不动；读到开头说一句；查找说只在读到的里找，可以全部读进来", async (t) => {
  const { page } = t;
  const fake = await start(t, { log: F.longLog(1000) });
  await row(page, "扩线原料").locator(".main").click();
  await tab(page, "logs").click();
  const logs = page.getByTestId("web-service-logs"), box = logs.locator(".output");
  const asked = () => fake.calls.filter((c) => /\/web-units\/[^/]+\/logs/.test(c.path)).map((c) => new URL(c.path, "http://x").searchParams);
  await t.until("最后一行", async () => /#1000/.test(await text(logs)), 8000);
  const first = asked()[0];
  t.check(first.get("tail") === "200" && !first.get("before") && !first.get("cursor"), `第一次只要最后 200 行：${first}`);
  t.check(!/#0700 /.test(await text(logs)) && /#0810 /.test(await text(logs)), "更早的没有读");

  t.step("往上翻到头：读更早的，看着的那行不动");
  // The first line read, and where it is in the box once the box is at its top: it stays there as earlier lines come.
  const anchor = await box.evaluate((el) => { el.scrollTop = 0; const line = el.querySelector("[data-line]"); return { id: line.getAttribute("data-line"), text: line.textContent, y: Math.round(line.getBoundingClientRect().top - el.getBoundingClientRect().top) }; });
  await t.until("读了更早的", () => asked().some((q) => q.get("before")), 6000);
  await t.until("更早的出来了", async () => /#0700 /.test(await text(logs)), 6000);
  await page.waitForTimeout(300);
  const kept = await box.evaluate((el, id) => { const line = el.querySelector(`[data-line="${id}"]`); return line ? Math.round(line.getBoundingClientRect().top - el.getBoundingClientRect().top) : null; }, anchor.id);
  t.check(/#080\d$/.test(anchor.text) && kept !== null && Math.abs(kept - anchor.y) <= 2, `原来最上面那行（${anchor.text.slice(-6)}）还在原处：${anchor.y} → ${kept}`);
  t.check(!(await box.evaluate((el) => el.scrollTop === 0)), "没有跳到新读的最上面");
  for (let i = 0; i < 8 && !(await visible(page.getByText("已经是这次运行的开头"))); i++) { await box.evaluate((el) => { el.scrollTop = 0; }); await page.waitForTimeout(500); }
  t.check(await visible(page.getByText("已经是这次运行的开头")), "读到开头说一句");
  t.check(/#0001 /.test(await text(logs)), "第一行在");
  const befores = asked().filter((q) => q.get("before"));
  t.check(befores.length >= 4 && befores.length <= 6 && befores.every((q) => q.get("tail") === "200"), `每次 200 行，${befores.length} 次读完`);

  t.step("查找：只在读到的里找，可以全部读进来");
  await page.getByTestId("web-service-tab-overview").click();
  await tab(page, "logs").click();
  await t.until("又是最后 200 行", async () => /#1000/.test(await text(logs)) && !/#0700 /.test(await text(logs)), 8000);
  await page.getByTestId("web-service-logs-search").click();
  await page.keyboard.type("#0042 ");
  await t.until("说只在读到的里找", () => visible(page.getByTestId("web-service-logs-part")), 4000);
  t.check(/没有找到/.test(await text(logs)), "读到的里没有");
  await page.getByTestId("web-service-logs-part").getByRole("button", { name: "全部加载" }).click();
  // Found, and not yet gone to (Enter goes to it).
  await t.until("全部读进来以后找到了", async () => (await text(logs.locator(".search .count"))) === "0 / 1", 8000);
  t.check(!(await visible(page.getByTestId("web-service-logs-part"))), "读完了就不再说");
  t.check(asked().some((q) => q.get("tail") === "2000"), "全部读时一次读得多");
  await page.keyboard.press("Escape");
});

test("web-services-log-tail-old-runner", "runner 不会从末尾读时：和以前一样从头读完，不说“开头”", async (t) => {
  const { page } = t;
  const fake = await start(t, { log: F.longLog(400), logTail: false });
  await row(page, "扩线原料").locator(".main").click();
  await tab(page, "logs").click();
  const logs = page.getByTestId("web-service-logs");
  await t.until("最后一行", async () => /#0400/.test(await text(logs)), 8000);
  t.check(/#0001 /.test(await text(logs)), "从头全读了");
  t.check(!(await visible(page.getByTestId("web-service-logs-head"))), "上面不说什么");
  t.check(fake.calls.filter((c) => /\/logs\?/.test(c.path) && /before=/.test(c.path)).length === 0, "不往前读");
});

test("web-services-build", "构建没过、没启动起来：写清旧版照常跑、出错的几行、退回了哪一版", async (t) => {
  const { page } = t;
  const failed = F.version(8, { note: "修掉上传接口的空指针", ready_at: undefined, result: undefined, outcome: { state: "failed", at: F.iso(60000), error: { code: "BUILD_FAILED", message: "x" }, build_id: "b8", excerpt: "[INFO] Scanning\nUploadController.java:42: 错误: 找不到符号\n  String suffix = FileNames.suffixOf(name);\n  符号: 变量 FileNames" } });
  const units = F.boardUnits();
  units[0].latest_version = 8; units[0].versions.unshift(failed);
  const fake = await start(t, { units });
  await row(page, "扩线原料").locator(".main").click();
  await tab(page, "versions").click();
  const block = page.getByTestId("web-service-build");
  await t.until("没构建成功的一块", async () => /v8\.0\.0 没构建成功/.test(await text(block)), 6000);
  const said = await text(block);
  t.check(/v7\.0\.0 照常在跑，没有受影响。/.test(said), "旧版照常跑");
  t.check(/UploadController\.java:42: 错误: 找不到符号/.test(said) && !/Scanning/.test(said), "直接给出错的几行");

  t.step("没启动起来，已退回");
  fake.unit("unit-expand").versions[0].outcome = { state: "rolled-back", at: F.iso(30000), error: { code: "HEALTH_CHECK_FAILED", message: "x" }, restored: 7, waited_seconds: 120, down_seconds: 124 };
  fake.unit("unit-expand").updated_at = F.iso(0);
  await t.until("换成退回的说明", async () => /v8\.0\.0 没启动起来，已退回 v7\.0\.0/.test(await text(page.getByTestId("web-service-build"))), 25000);
  t.check(/健康检查没过。启动后等了 2 分，中间断了大约 2 分 4 秒/.test(await text(page.getByTestId("web-service-build"))), `等了多久、断了多久：${await text(page.getByTestId("web-service-build"))}`);

  t.step("换上新的一版：先构建，一步一行");
  fake.unit("unit-expand").versions[0].outcome = undefined;
  fake.unit("unit-expand").updated_at = F.iso(-1);
  await t.until("没有说明了", async () => !(await visible(page.getByTestId("web-service-build"))), 25000);
  const first = page.getByTestId("web-service-version").first();
  await first.hover();
  await first.getByTestId("web-service-version-activate").click();
  t.check(/会先构建 v8\.0\.0，过了才停止 v7\.0\.0 换上/.test(await text(dialog(page))), "先说会先构建");
  await dialog(page).getByRole("button", { name: "换上 v8.0.0" }).click();
  await t.until("正在构建 v8.0.0", async () => /正在构建 v8\.0\.0/.test(await text(page.getByTestId("web-service-build"))), 8000);
  t.check(!(await visible(page.getByTestId("web-service-build-output"))), "还没印出东西，没有“看输出”");
  fake.advance("unit-expand", 1);
  await t.until("一步一行，正在做的写命令", async () => /取源码/.test(await text(page.getByTestId("web-service-build"))) && /mvn -B -DskipTests package/.test(await text(page.getByTestId("web-service-build"))), 8000);

  t.step("看输出：构建详情（59），没有推送也跟得上，走到哪一步写到哪一步；一层一层回得去");
  await page.getByTestId("web-service-build-output").click();
  const output = page.getByTestId("web-service-build-log");
  await t.until("构建的输出", async () => /Building expand-mcp/.test(await text(output)), 8000);
  // 59: the build's page is under the version it builds, "版本 / v8.0.0 / 构建".
  t.check(/版本 \/ v8\.0\.0 \/ 构建(?!输出)/.test(await text(page.getByTestId("web-service-page"))), `写着在哪：${(await text(page.getByTestId("web-service-page"))).slice(0, 80)}`);
  fake.advance("unit-expand", 2);
  await t.until("到了测试这一步", async () => /Tests run: 14/.test(await text(output)), 8000);
  // Its way back goes up a level, to the version, which shows the build too; and from there to the versions.
  await page.getByTestId("web-service-up").click();
  await t.until("回到 v8.0.0", async () => (await visible(page.getByTestId("web-service-version-page"))) && /版本 \/ v8\.0\.0/.test(await text(page.getByTestId("web-service-page"))), 4000);
  t.check(/正在构建 v8\.0\.0/.test(await text(page.getByTestId("web-service-build"))), "那一版的页上也是正在构建的那一块");
  await page.getByTestId("web-service-up").click();
  await t.until("回到版本", async () => (await visible(page.getByTestId("web-service-build"))) && (await visible(tab(page, "versions"))), 4000);

  t.step("取消：没有换，v7.0.0 照常跑，不当成出错");
  await page.getByTestId("web-service-build-cancel").click();
  await t.until("构建那一块收起", async () => !(await visible(page.getByTestId("web-service-build"))) || /已取消/.test(await text(page.getByTestId("web-service-build"))), 8000);
  t.check(fake.asked(/^POST .*\/builds\/.*\/cancel$/).length === 1, "取消的是这一次构建");
  await tab(page, "overview").click();
  await t.until("还是 v7.0.0 在跑", async () => /正在运行 v7\.0\.0/.test(await text(page.getByTestId("web-service-page"))), 8000);
  t.check(!/上一次操作没成/.test(await text(page.getByTestId("web-service-page"))), "人取消的不算没做成");

  t.step("一版的详情：构建的每一步、测试、输出");
  await tab(page, "versions").click();
  await t.until("行里写构建多久、测试几个", async () => /构建 14 秒 · 测试 14 \/ 14/.test(await text(page.getByTestId("web-service-version").nth(1))), 8000);
  await page.getByTestId("web-service-version").nth(1).locator(".main").click();
  const built = page.getByTestId("web-service-version-build");
  await t.until("构建的每一步", async () => /取源码 .*1 秒 构建 .*14 秒 测试 .*4 秒 启动并检查 .*3 秒/.test(await text(built)), 6000);
  t.check(/14 个通过，0 个没过，0 个跳过/.test(await text(built)), `测试的结果：${await text(built)}`);
  await built.getByTestId("web-service-build-output").click();
  await t.until("这一版的输出", async () => /Tests run: 14/.test(await text(output)), 6000);
});

test("web-services-builds-absent", "没有构建接口的服务端：看输出、取消、每一步都不出现，别的照常", async (t) => {
  const { page } = t;
  const fake = await start(t, { builds: false });
  await row(page, "报表导出").locator(".main").click();
  await tab(page, "versions").click();
  const block = page.getByTestId("web-service-build");
  await t.until("正在构建的一块", async () => /正在构建 v4\.0\.0/.test(await text(block)), 6000);
  await sleep(600);
  t.check(!(await visible(page.getByTestId("web-service-build-output"))) && !(await visible(page.getByTestId("web-service-build-cancel"))), "看输出、取消不出现");
  await page.getByTestId("web-service-version").nth(1).locator(".main").click();
  await t.until("详情", () => visible(page.getByTestId("web-service-version-page")), 5000);
  t.check(!(await visible(page.getByTestId("web-service-version-build"))), "没有每一步");
  t.check(fake.asked(/^GET .*\/builds$/).length === 1, `只问过一次：${fake.asked(/\/builds/).length}`);
});

test("web-services-requests", "Agent 提交的一版等你确认：图标栏和行上写着，概览最上面一张卡；看改动、先不换、换上；测试没过时反过来；配置里自动换上", async (t) => {
  const { page } = t;
  const units = F.boardUnits(), expand = units.find((u) => u.id === "unit-expand");
  expand.latest_version = 8; expand.versions.unshift(F.version(8, { source: "agent", note: "修掉上传接口的空指针", ready_at: undefined, outcome: undefined, result: undefined, created_at: F.iso(60000) }));
  const fake = await start(t, { units, requests: { "unit-expand": [F.request(8)] } });
  await t.until("行尾写着等你确认", async () => /等你确认/.test(await text(row(page, "扩线原料"))), 10000);
  t.check(/1 个等你确认/.test(await entry(page).getAttribute("aria-label")), `图标栏的名字说有一件：${await entry(page).getAttribute("aria-label")}`);
  await row(page, "扩线原料").locator(".main").click();
  const card = page.getByTestId("web-service-request");
  await t.until("概览最上面一张卡", () => visible(card), 6000);
  t.check(/^把“扩线原料”换成 v8\.0\.0 吗？ 等你确认 修掉上传接口的空指针 改了 3 个文件 构建通过 测试 14 \/ 14 通过 查看改动 先不换 换上 v8\.0\.0$/.test(await text(card)), `卡上写的：${await text(card)}`);

  t.step("查看改动：和正在用的 v7.0.0 比");
  await card.getByTestId("web-service-request-changes").click();
  await t.until("一版的页面", () => visible(page.getByTestId("web-service-version-page")), 6000);
  await t.until("改了哪些、和哪一版比", async () => /改了2个文件和v7\.0\.0比/.test((await text(page.getByTestId("web-service-version-page"))).replace(/ /g, "")), 6000);
  t.check(fake.asked(/versions\/8\/diff\?base=7$/).length === 1, "问的是和 v7.0.0 的差别");
  t.check(await visible(page.getByTestId("web-service-version-page").getByTestId("web-service-request")), "这一页上也能定");
  await page.getByTestId("web-service-up").click();

  t.step("先不换：卡走了，说一声，图标栏上的数没了");
  await tab(page, "overview").click();
  await page.getByTestId("web-service-request-decline").click();
  await t.until("发出了先不换", () => fake.asked(/^POST .*\/requests\/wr_8\/decline$/).length === 1, 5000);
  await t.until("卡走了", async () => !(await visible(card)), 5000);
  await t.until("一句话", async () => /v8\.0\.0 先不换，留在“版本”里/.test(await toasts(page)), 5000);
  await t.until("图标栏上没有等你确认", async () => !/等你确认/.test(await entry(page).getAttribute("aria-label")), 8000);

  t.step("测试没过的一版：主按钮是先不换，要换得点仍然换上");
  fake.propose("unit-expand", 9, { message: "加上重试", tests: { state: "failed", passed: 12, failed: 2, skipped: 0 } });
  await t.until("新的一张卡", async () => /把“扩线原料”换成 v9\.0\.0 吗？/.test(await text(page.getByTestId("web-service-page"))), 25000);
  t.check(/测试有 2 个没过 查看改动 仍然换上 先不换$/.test(await text(card)), `反过来：${await text(card)}`);
  t.check(/pg-btn--solid/.test(await page.getByTestId("web-service-request-decline").getAttribute("class")), "先不换是深色的那个");
  await page.getByTestId("web-service-request-accept").click();
  await t.until("发出了换上", () => fake.asked(/^POST .*\/requests\/wr_9\/accept$/).length === 1, 5000);
  await t.until("卡走了，说正在换上 v9.0.0", async () => !(await visible(card)) && /正在换上 v9\.0\.0/.test(await toasts(page)), 8000);

  t.step("配置：测试全过就自动换上");
  await tab(page, "config").click();
  const swap = page.getByTestId("web-service-config-swap");
  await t.until("开关", () => visible(swap), 6000);
  t.check(/关着时，每一版都等你确认。/.test(await text(page.getByTestId("web-service-config"))), "关着时说清楚");
  await swap.click();
  await t.until("存了，不重启", () => fake.asked(/^PATCH .*\/config$/).some((call) => JSON.stringify(call.body) === JSON.stringify({ swap_when_tested: true })), 5000);
  await t.until("开着时的话", async () => /开着时，Agent 提交的一版测试全过/.test(await text(page.getByTestId("web-service-config"))), 5000);
});

// The unit line's 10.1: what an earlier version holds, stored again as the newest one to go on from.
test("web-services-copy", "以这一版为准再存一版：一版的页面和版本列表的“更多”里有，最新的一版没有；先问存成什么版本号（默认今天的下一版，旧写法不收）；存好就看新的一版，没有换上；和最新的一样就说不用再存", async (t) => {
  const { page } = t;
  const fake = await start(t);
  await row(page, "扩线原料").locator(".main").click();
  await tab(page, "versions").click();
  const version = (n) => page.locator(`[data-testid="web-service-version"][data-version="${n}"]`);
  await t.until("七版", async () => (await page.getByTestId("web-service-version").count()) === 7, 6000);
  const more = page.getByTestId("web-service-version-more");

  t.step("最新的一版没有");
  await version(7).locator(".main").click();
  await t.until("v7.0.0 的页面", async () => /给富化接口加上超时/.test(await text(page.getByTestId("web-service-version-page"))), 5000);
  t.check(!(await visible(more)), "最新的一版：页脚没有“更多”");
  await page.getByTestId("web-service-up").click();

  t.step("从 v5.0.0 的页面再存一版：先问存成什么版本号");
  await version(5).locator(".main").click();
  await t.until("v5.0.0 的页面", async () => /把数据目录改成读环境变量/.test(await text(page.getByTestId("web-service-version-page"))), 5000);
  t.check(/^v5\.0\.0 的更多操作$|更多/.test(await more.getAttribute("aria-label")), `“更多”有名字：${await more.getAttribute("aria-label")}`);
  await more.click();
  await page.getByRole("menuitem", { name: "以这一版为准再存一版" }).click();
  const asking = page.getByTestId("web-service-copy-version"), field = page.getByTestId("web-service-version-label"), yes = page.getByTestId("web-service-copy-version-yes");
  await t.until("先问存成什么版本号", () => visible(asking), 5000);
  // The fake server gives numbers only (versions from before labels): the page calls the next one today's first.
  const today = dayLabel(1), custom = dayLabel(3);
  t.check((await field.inputValue()) === today, `默认是今天的第一版：${await field.inputValue()}`);
  t.check(/以 v5\.0\.0 为准/.test(await text(asking)) && (await text(yes)).includes(`存成 ${today}`), `说从哪一版来、存成什么：${await text(asking)}`);
  t.check(fake.asked(/\/versions\/5\/copy$/).length === 0, "没按就什么都没发");
  await field.fill("v6.1.0");
  await t.until("旧写法存不了", async () => (await yes.isDisabled()) && /写成 v26\.11\.30-rc\.1 这样/.test(await text(asking)), 3000);
  await field.fill(custom);
  await yes.click();
  await t.until("发出了再存一版", () => fake.asked(/^POST .*\/versions\/5\/copy$/).length === 1, 5000);
  t.check(JSON.stringify(fake.asked(/\/versions\/5\/copy$/)[0].body) === JSON.stringify({ base: 7, note: "以 v5.0.0 为准", label: custom }), "带着看到的最新一版、一句说明和改填的版本号");
  await t.until("说一声", async () => (await toasts(page)).includes(`已存成 ${custom}，还没有换上。`), 5000);
  await t.until("对话框关了", async () => !(await visible(asking)), 3000);
  await t.until(`到了 ${custom} 的页面`, async () => /以 v5\.0\.0 为准/.test(await text(page.getByTestId("web-service-version-page"))), 5000);
  t.check(fake.asked(/\/activate$/).length === 0, "没有换上");
  t.check(/换上这一版/.test(await text(page.getByTestId("web-service-version-activate"))), "页脚就是“换上这一版”");
  t.check(!(await visible(more)), "它是最新的一版了：没有“更多”");

  t.step("版本列表的菜单里也有；和最新的一样就说不用再存");
  await page.getByTestId("web-service-up").click();
  await t.until("八版", async () => (await page.getByTestId("web-service-version").count()) === 8, 6000);
  await version(5).hover();
  await version(5).locator(".more").click();
  await page.getByRole("menuitem", { name: "以这一版为准再存一版" }).click();
  await t.until("又问存成什么", () => visible(asking), 5000);
  t.check((await field.inputValue()) === dayLabel(4), `默认接着今天的往下数（刚存的是今天第 3 版）：${await field.inputValue()}`);
  await yes.click();
  await t.until("又问了一次", () => fake.asked(/^POST .*\/versions\/5\/copy$/).length === 2, 5000);
  t.check(fake.asked(/\/versions\/5\/copy$/)[1].body.base === 8, "这次看到的最新是 v8.0.0");
  await t.until("说不用再存", async () => /v5\.0\.0 和最新的一版一样，不用再存。/.test(await toasts(page)), 5000);
  await t.until("对话框关了", async () => !(await visible(asking)), 3000);
  t.check((await page.getByTestId("web-service-version").count()) === 8, "没有多出一版");
});

// The unit line's 2.2: a service's data apart from its versions.
test("web-services-backups", "运行数据的备份：现在备份、上传 tar（不收 tar.gz）、下载、恢复要确认（期间写“正在恢复数据”）、删除要确认；留满了不能再备份；没启动过的、老服务端各说一句", async (t) => {
  const { page } = t;
  const units = [...F.boardUnits(), F.unit("unit-fresh", "新的接口", "python-web", "3.11", { state: "stopped", running: false, generation: 0, builds: false, started_at: undefined })];
  const fake = await start(t, { units, backups: { "unit-expand": [{ id: "bak_1", kind: "made", generation: 8, files: 12, bytes: 3456, digest: "d", created_at: F.iso(3 * F.HOUR), skipped: 0, skipped_names: [] }] } });
  await row(page, "扩线原料").locator(".main").click();
  const block = page.getByTestId("web-service-backups"), rows = block.getByTestId("web-service-backup");
  await t.until("备份那一块", async () => (await rows.count()) === 1, 8000);
  t.check(/留着 1 份，最多 5 份/.test(await text(block)), `留着几份：${await text(block)}`);
  t.check(/^手动备份 今天 \d\d:\d\d · 12 个文件 · 3\.4 KB$/.test(await text(rows.first())), `一行：${await text(rows.first())}`);

  t.step("现在备份");
  await block.getByTestId("web-service-backup-make").click();
  await t.until("发出了备份", () => fake.asked(/^POST .*\/data\/backup$/).length === 1, 5000);
  await t.until("两份", async () => (await rows.count()) === 2, 5000);
  await t.until("说一声", async () => /已备份。/.test(await toasts(page)), 5000);

  t.step("上传：只收 tar");
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), "pg-e2e-tar-"));
  t.after(() => fs.rmSync(dir, { recursive: true, force: true }));
  fs.writeFileSync(path.join(dir, "data.tar.gz"), "x"); fs.writeFileSync(path.join(dir, "data.tar"), "x");
  await block.getByTestId("web-service-backup-file").setInputFiles(path.join(dir, "data.tar.gz"));
  await t.until("不收 tar.gz", async () => /只收 \.tar 文件（不收 \.tar\.gz）。/.test(await toasts(page)), 5000);
  t.check(fake.asked(/^POST .*\/data\/backups/).length === 0, "tar.gz 没有发出去");
  await block.getByTestId("web-service-backup-file").setInputFiles(path.join(dir, "data.tar"));
  await t.until("发出了上传", () => fake.asked(/^POST .*\/data\/backups\?operation_id=upload-/).length === 1, 5000);
  await t.until("三份", async () => (await rows.count()) === 3, 5000);
  t.check(/^上传的备份/.test(await text(rows.first())), "最新的是上传的那份");

  t.step("下载");
  await rows.first().getByTestId("web-service-backup-more").click();
  const [download] = await Promise.all([page.waitForEvent("download"), page.getByRole("menuitem", { name: "下载" }).click()]);
  t.check(download.suggestedFilename() === "扩线原料-data-20261126.tar", `文件名：${download.suggestedFilename()}`);

  t.step("恢复最早的那份：先问，期间写正在恢复数据，好了说留了一份");
  await rows.last().getByTestId("web-service-backup-more").click();
  await page.getByRole("menuitem", { name: "恢复…" }).click();
  await t.until("问一句", async () => /恢复这份备份？/.test(await text(dialog(page))), 5000);
  const asked = await text(dialog(page));
  t.check(/会换掉现在的运行数据/.test(asked) && /把现在的数据自动留一份/.test(asked) && /再启动 v7\.0\.0/.test(asked) && /版本不跟着变/.test(asked), `说清会怎样：${asked}`);
  await dialog(page).getByRole("button", { name: "恢复", exact: true }).click();
  await t.until("发出了恢复", () => fake.asked(/^POST .*\/data\/restore$/).some((call) => call.body.backup_id === "bak_1"), 5000);
  await t.until("大字是正在恢复数据", async () => /正在恢复数据/.test(await text(page.locator(".overview .headline"))), 5000)
    .then(() => t.check(true, "期间大字写“正在恢复数据”，不写“正在停止”"), () => t.check(false, "期间大字写“正在恢复数据”，不写“正在停止”"));
  await t.until("好了", async () => /已恢复备份（今天 \d\d:\d\d）。恢复前的数据自动留了一份。/.test(await text(block)), 10000)
    .then(() => t.check(true, "好了说恢复了哪份、留了一份"), () => t.check(false, "好了说恢复了哪份、留了一份"));
  await t.until("大字回到正在运行", async () => /正在运行/.test(await text(page.locator(".overview .headline"))), 10000)
    .then(() => t.check(true, "恢复完大字回到“正在运行”"), () => t.check(false, "恢复完大字回到“正在运行”"));
  t.check((await rows.count()) === 4 && /^恢复前自动留的/.test(await text(rows.first())), "恢复前的数据成了一份备份");

  t.step("留满五份：不能再备份");
  await block.getByTestId("web-service-backup-make").click();
  await t.until("五份", async () => (await rows.count()) === 5, 5000);
  t.check(await block.getByTestId("web-service-backup-make").isDisabled(), "现在备份按不了");
  t.check(/已经留了 5 份，先删一份再备份/.test(await text(block)), "写明为什么");

  t.step("删除要确认");
  await rows.last().getByTestId("web-service-backup-more").click();
  await page.getByRole("menuitem", { name: "删除…" }).click();
  await t.until("问一句", async () => /删除这份备份？/.test(await text(dialog(page))), 5000);
  t.check(/删了就找不回来/.test(await text(dialog(page))), "说删了找不回来");
  await dialog(page).getByRole("button", { name: "删除", exact: true }).click();
  await t.until("发出了删除", () => fake.asked(/^DELETE .*\/data\/backups\/bak_1$/).length === 1, 5000);
  await t.until("四份", async () => (await rows.count()) === 4, 5000);
  t.check(!(await block.getByTestId("web-service-backup-make").isDisabled()), "又能备份了");

  t.step("没启动过的服务；老服务端");
  await page.getByTestId("web-service-back").click();
  await row(page, "新的接口").locator(".main").click();
  await t.until("没启动过", async () => /服务还没启动过，没有运行数据可以备份；可以上传一份。/.test(await text(page.getByTestId("web-service-backups"))), 8000)
    .then(() => t.check(true, "没启动过的说没有数据，可以上传"), () => t.check(false, "没启动过的说没有数据，可以上传"));
  t.check(await page.getByTestId("web-service-backup-make").isDisabled(), "现在备份按不了");
  fake.state.data = false;
  await page.getByTestId("web-service-back").click();
  await row(page, "扩线原料").locator(".main").click();
  await t.until("老服务端", async () => /这里的平台还不能备份运行数据。/.test(await text(page.getByTestId("web-service-backups"))), 8000)
    .then(() => t.check(true, "没有这几条路由的服务端：说一句，没有按钮"), () => t.check(false, "没有这几条路由的服务端：说一句，没有按钮"));
  t.check(!(await visible(page.getByTestId("web-service-backup-make"))), "没有“现在备份”");
});

test("web-services-detached", "原来的 Agent 已删除的服务：默认收起，能打开、管理、移到这个 Agent", async (t) => {
  const { page } = t;
  const fake = await start(t, { units: [...F.boardUnits(), F.leftOver("unit-left", "旧报表", { state: "failed", running: false, started_at: undefined, last_error: { code: "SERVICE_OUT_OF_MEMORY", message: "x", details: { memory_mib: 512 } } }), F.leftOver("unit-left-2", "旧看板")] });
  await t.until("列表出来", () => visible(row(page, "扩线原料")), 10000);
  const group = page.getByTestId("web-services-detached"), fold = group.getByRole("button", { name: /原来的 Agent 已删除/ });
  t.check(/原来的 Agent 已删除 2/.test(await text(group)) && !(await visible(row(page, "旧看板"))), "收着，写有几个");
  t.check((await fold.getAttribute("aria-expanded")) === "false", "读屏知道它收着");
  t.check(/5 个服务 · 3 个正在运行/.test(await text(page.getByTestId("web-services-footer"))), "底栏只数这个 Agent 的");
  t.check(!(await visible(page.getByTestId("web-services-failed-mark"))) || /1 个出错/.test(await entry(page).getAttribute("aria-label")), "别的 Agent 留下的出错不算在按钮上");
  const at = () => page.evaluate(() => { const line = document.activeElement && document.activeElement.closest("[data-testid=web-service-row]"); return line ? line.innerText.split("\n")[0] : ""; });
  await panel(page).locator(".main[tabindex='0']").focus();
  await page.keyboard.press("End");
  t.check((await at()) === "旧版接口", `收着的不在方向键里，End 停在看得见的最后一行：${await at()}`);
  await fold.focus();
  await page.keyboard.press("Enter");
  await t.until("展开", () => visible(row(page, "旧看板")), 3000);
  await panel(page).locator(".main[tabindex='0']").focus();
  await page.keyboard.press("End");
  t.check((await at()) === "旧看板" || (await at()) === "旧报表", `展开以后 End 到它们里面：${await at()}`);
  t.check((await panel(page).locator(".main[tabindex='0']").count()) === 1, "还是一个停点");

  t.step("对它们开的对话框，列表再读一遍也还开着");
  await more(t, "旧看板", "改名…");
  await t.until("改名的对话框", () => visible(dialog(page)), 6000);
  const asked = fake.asked(/^GET \/api\/web-units$/).length;
  await t.until("列表又读了一遍", () => fake.asked(/^GET \/api\/web-units$/).length > asked, 20000);
  await sleep(300);
  t.check(await visible(dialog(page)), "对话框没有自己关掉");
  await page.keyboard.press("Escape");

  t.step("从“更多”移过来");
  await more(t, "旧看板", "移到这个 Agent");
  await t.until("移到了上面", async () => fake.asked(/^PATCH \/api\/web-units\/unit-left-2$/).length === 1 && /6 个服务/.test(await text(page.getByTestId("web-services-footer"))), 6000);
  t.check(/原来的 Agent 已删除 1/.test(await text(group)), "这一组少了一个");
  t.check(/“旧看板”已移到这个 Agent/.test(await toasts(page)), "说一声");

  t.step("从概览移过来，最后一个走了这一组就没有了");
  await row(page, "旧报表").locator(".main").click();
  await t.until("概览写明", async () => /原来的 Agent 已删除，服务照常运行。/.test(await text(page.getByTestId("web-service-page"))), 6000);
  await page.getByTestId("web-service-move").click();
  await t.until("是这个 Agent 的了", async () => !/原来的 Agent 已删除/.test(await text(page.getByTestId("web-service-page"))), 6000);
  await page.getByTestId("web-service-back").click();
  await t.until("没有这一组了", async () => !(await visible(group)), 4000);
});

test("web-services-package", "导入三种结果、拖到列表上、导出源码包和交付包；先检查再确认，取消就什么都不留", async (t) => {
  const { page } = t;
  let found = null;
  const fake = await start(t, { check: () => found });
  await t.until("列表出来", () => visible(row(page, "扩线原料")), 10000);

  t.step("不能导入：写到具体的文件，什么都没改");
  await page.getByTestId("web-services-import").click();
  await pick(t);
  await t.until("原因", async () => /路径跑到包外面去了/.test(await text(dialog(page))), 6000);
  t.check(/\.\.\/\.\.\/etc\/passwd/.test(await text(dialog(page))) && /什么都没有改/.test(await text(dialog(page))), "写了哪个文件");
  await dialog(page).getByRole("button", { name: "关闭" }).click();

  t.step("更新：列出改了哪些，提醒别的版本也改过，看差异");
  found = { ...JAVA, mode: "update", unit: { id: "unit-expand", name: "扩线原料", current_version: 7, latest_version: 7 }, base: 5, latest: 7, unchanged: false, changes: [{ path: "README.md", status: "modified" }, { path: "web/RetryPolicy.java", status: "added" }], behind: ["web/src/main/java/app/store/DataDir.java"], conflicts: [] };
  await page.getByTestId("web-services-import").click();
  await pick(t);
  await t.until("标题是更新", async () => /更新“扩线原料”/.test(await text(dialog(page))), 6000);
  t.check(/这个包是从 v5\.0\.0 导出的，现在用的是 v7\.0\.0。/.test(await text(dialog(page))), "从哪一版来");
  t.check(/那些改动会被盖掉/.test(await text(dialog(page))), "冲突说清后果");
  await dialog(page).getByRole("button", { name: "看差异" }).click();
  await t.until("差异当场打开", async () => /EXPAND_DATA_DIR/.test(await text(dialog(page))), 5000);
  await dialog(page).getByRole("button", { name: "取消" }).click();
  await t.until("取消就忘掉", () => fake.asked(/^DELETE .*\/import\//).length === 1, 5000);
  t.check(fake.asked(/confirm$/).length === 0, "没有存");

  t.step("更新：包是在外面做的，没有“从哪一版来”，和上一版比");
  found = { ...JAVA, mode: "update", unit: { id: "unit-expand", name: "扩线原料", current_version: 7, latest_version: 7 }, base: 0, latest: 7, unchanged: false, changes: [{ path: "web/src/main/java/app/store/DataDir.java", status: "modified" }], behind: [], conflicts: [] };
  await page.getByTestId("web-services-import").click();
  await pick(t);
  await t.until("标题是更新", async () => /更新“扩线原料”/.test(await text(dialog(page))), 6000);
  await page.getByTestId("web-service-import-yes").click();
  await t.until("进了它的版本页", () => visible(page.locator('[data-version="8"]')), 8000);
  await page.locator('[data-version="8"] .main').click();
  await t.until("列出改了的那一个", async () => /改了 1 个文件/.test(await text(page.getByTestId("web-service-version-page"))), 6000);
  t.check(!/这是第一版|基于 v/.test(await text(page.getByTestId("web-service-version-page"))), "不是第一版，也没说基于哪一版");
  await page.locator(".version-diff .file").first().click();
  await t.until("和上一版比的差异", async () => /EXPAND_DATA_DIR/.test(await text(page.locator(".version-diff"))), 5000);
  t.check(fake.asked(/versions\/8\/diff/).length > 0, "问的是 v8.0.0 的差异");
  await page.getByTestId("web-service-up").click();
  await page.locator('[data-version="1"] .main').click();
  await t.until("第一版", async () => /这是第一版。/.test(await text(page.getByTestId("web-service-version-page"))), 6000);
  await page.getByTestId("web-service-up").click();
  await page.getByTestId("web-service-back").click();

  t.step("新的：拖到列表上");
  found = { ...JAVA, mode: "new", guessed: true, secrets: ["EXPAND_MCP_TOKEN"], skipped: [{ path: "node_modules", reason: "dependencies", files: 1204 }] };
  const data = await page.evaluateHandle(() => { const d = new DataTransfer(); d.items.add(new File(["PK"], "another.zip", { type: "application/zip" })); return d; });
  const list = panel(page).locator(".service-list");
  await list.dispatchEvent("dragenter", { dataTransfer: data });
  await t.until("整块列表亮起来", () => visible(panel(page).locator(".drop")), 3000);
  await list.dispatchEvent("drop", { dataTransfer: data });
  await t.until("检查结果", async () => /认出是 Java 17/.test(await text(dialog(page))), 6000);
  const said = await text(dialog(page));
  t.check(/包里没有清单，已经按文件生成了一份/.test(said) && /跳过了 1 处，共 1,204 个文件/.test(said) && /有 1 个密钥要填/.test(said), "认出了什么、补了什么、跳过了什么");
  await page.getByTestId("web-service-import-name").fill("另一个");
  // What the first version will be called is shown and can be written over. Left as proposed it is not
  // sent: the server calls the version after the day it stores it on (versionLabel.ts, labelToSend).
  const proposedNew = await dialog(page).getByTestId("web-service-version-label").inputValue();
  await page.getByTestId("web-service-import-yes").click();
  await t.until("进了它的版本页", async () => (await visible(page.getByTestId("web-service-page"))) && /另一个/.test(await text(page.getByTestId("web-service-page"))), 8000);
  t.check(proposedNew === dayLabel(1), `新服务的第一版默认叫今天的第一版：${proposedNew}`);
  t.check(JSON.stringify(fake.asked(/confirm$/).at(-1).body) === JSON.stringify({ mode: "new", start: true, label: "", name: "另一个" }), `按了导入并构建才存；版本号没改就不发，由服务端按存的那天起（发出的是 ${JSON.stringify(fake.asked(/confirm$/).at(-1).body)}）`);
  t.check((await tab(page, "versions").getAttribute("aria-selected")) === "true", "停在“版本”看构建");
  await page.getByTestId("web-service-back").click();

  t.step("导出");
  await more(t, "扩线原料", "导出…");
  await t.until("说不带什么", async () => /不带密钥的值和运行数据。/.test(await text(dialog(page))), 5000);
  const [download] = await Promise.all([page.waitForEvent("download"), page.getByTestId("web-service-export-yes").click()]);
  t.check(download.suggestedFilename() === "扩线原料-v7.0.0-source.zip", `文件名：${download.suggestedFilename()}`);
  await t.until("一条轻提示", async () => /已导出/.test(await toasts(page)), 5000);

  t.step("交付包：没留构建结果的那一版选不了；搜到密钥的值说清楚；导出");
  await t.until("对话框关了", async () => !(await visible(dialog(page))), 5000);
  await more(t, "扩线原料", "导出…");
  await t.until("两种", async () => (await dialog(page).locator("label.card").count()) === 2, 5000);
  t.check(await page.getByTestId("web-service-export-source").isChecked(), "默认是源码包");
  const pickVersion = async (label) => { await page.getByTestId("web-service-export-version").click(); await page.locator(".el-select-dropdown__item:visible").filter({ hasText: label }).first().click(); };
  await pickVersion(/^v4\.0\.0$/);
  await t.until("v4.0.0", async () => /这一版没有留着构建结果：先换上它（会构建），再导出。/.test(await text(dialog(page))), 5000)
    .then(() => t.check(true, "v4.0.0 没留构建结果：写明先换上再导出"), () => t.check(false, "v4.0.0 没留构建结果：写明先换上再导出"));
  t.check(await page.getByTestId("web-service-export-delivery").isDisabled(), "交付包选不了");
  await pickVersion(/^v7\.0\.0/);
  await dialog(page).locator("label.card").filter({ hasText: "交付包" }).click();
  t.check(await page.getByTestId("web-service-export-delivery").isChecked(), "点卡片就选上交付包");
  fake.fail(/^GET .*\/export$/, 409, "SECRET_IN_SOURCE", { files: ["web/.env"], secrets: ["API_TOKEN"] });
  await page.getByTestId("web-service-export-yes").click();
  await t.until("说搜到密钥", async () => /源码或构建结果里有密钥的值（API_TOKEN，在 web\/\.env），不能导出交付包。/.test(await text(dialog(page))), 5000)
    .then(() => t.check(true, "搜到密钥的值：说是哪个、在哪"), () => t.check(false, "搜到密钥的值：说是哪个、在哪"));
  const [delivery] = await Promise.all([page.waitForEvent("download"), page.getByTestId("web-service-export-yes").click()]);
  t.check(delivery.suggestedFilename() === "扩线原料-v7.0.0-delivery.zip", `文件名：${delivery.suggestedFilename()}`);
  t.check(fake.asked(/\/export\?kind=delivery&version=7$/).length === 2, "两次问的都是 v7.0.0 的交付包");
});

test("web-services-create", "新建：两项，没装的灰着写明原因；建好直接看它启动", async (t) => {
  const { page } = t;
  const fake = await start(t, { units: [], sites: [] }, { session: false });
  await t.until("空状态", () => visible(page.getByTestId("web-services-empty")), 10000);
  await page.getByTestId("web-services-create-empty").click();
  await t.until("对话框", () => visible(dialog(page)), 5000);
  t.check(await dialog(page).getByRole("radio", { name: /Java 21/ }).isDisabled(), "Java 21 没装构建环境，选不了");
  await page.getByTestId("web-service-new-name").fill("工单看板");
  await dialog(page).getByRole("radio", { name: /Node\.js 24/ }).check({ force: true });
  const proposed = await dialog(page).getByTestId("web-service-version-label").inputValue();
  await page.getByTestId("web-service-new-create").click();
  await t.until("到了它的页", () => visible(page.getByTestId("web-service-page")), 8000);
  const made = Object.fromEntries(Object.entries(fake.asked(/^POST \/api\/web-units$/)[0].body).filter(([k]) => k !== "agent"));
  t.check(proposed === dayLabel(1), `第一版默认叫今天的第一版：${proposed}`);
  t.check(JSON.stringify(made) === JSON.stringify({ name: "工单看板", profile: "node-web", version: "24", label: "" }), `问名称和用什么写；版本号没改就不发，由服务端按存的那天起（发出的是 ${JSON.stringify(made)}）`);
  await t.until("接着启动", () => fake.asked(/\/start$/).length === 1, 5000);
});

test("web-services-first", "在已打开的对话里新建第一个常驻服务，查看详情后继续原对话", async (t) => {
  const { page } = t;
  await start(t, { units: [], sites: [] });
  const sid = t.lastSend.sid;
  await t.until("空状态", () => visible(page.getByTestId("web-services-empty")), 10000);
  await page.getByTestId("web-services-create-empty").click();
  await t.until("对话框", () => visible(dialog(page)), 5000);
  await page.getByTestId("web-service-new-name").fill("工单看板");
  await dialog(page).getByRole("radio", { name: /Node\.js 24/ }).check({ force: true });
  await page.getByTestId("web-service-new-create").click();
  await t.until("到了它的页", () => visible(page.getByTestId("web-service-page")), 8000);
  t.check(!(await visible(page.getByTestId("web-service-new-conversation"))), "服务详情没有要求开新对话");
  await tab(page, "overview").click();
  await page.getByTestId("web-service-back").click();
  await t.until("新服务出现在列表", () => visible(row(page, "工单看板")), 5000);
  t.check(!(await visible(page.getByTestId("web-services-new-conversation"))), "列表没有要求开新对话");
  await page.getByTestId("web-services-close").click();
  const continued = await send(t, "你好");
  await idle(t);
  t.check(continued === sid, "下一条消息仍然在创建服务前的对话里");
});

test("web-services-agent-removal", "删除 Agent 时列出常驻 Web 服务，取消后清空密钥，输错能重试，验证通过才删除", async (t) => {
  const { page } = t;
  const agent = await tempAgent(t, { name: "删除确认走查" });
  // Since 12-05 the dialog lists what goes as the server counts it (GET /api/manage/agents/{id}/delete-preview,
  // AgentDeleteSummary.vue). The trial instance has no runner, so the Agent's Web services are put into the
  // server's own answer here; the rest of it is as the server counted.
  let services = [{ id: "unit-expand", name: "扩线原料" }];
  const previews = [];
  const agentPath = `/api/manage/agents/${encodeURIComponent(agent.id)}`;
  const previewPath = `${agentPath}/delete-preview`;
  const isDelete = (req) => req.method() === "DELETE" && new URL(req.url()).pathname === agentPath;
  let deletes = 0;
  page.on("request", (req) => { if (isDelete(req)) deletes++; });
  await page.route((url) => url.pathname === previewPath, async (route) => {
    const counted = await route.fetch();
    previews.push(counted.status());
    if (!counted.ok()) return route.fulfill({ response: counted });
    return route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({ ...(await counted.json()), web_services: services, web_services_others: 0 }) });
  });
  await page.goto(`${t.inst.app}/manage`, { waitUntil: "load" });
  const card = page.locator(`article[data-agent-id="${agent.id}"]`);
  const ask = async () => {
    await t.until("Agent 的卡片", () => visible(card), 20000);
    const before = previews.length;
    await card.hover();
    await card.getByRole("button", { name: /更多/ }).click();
    await page.getByRole("menuitem", { name: "删除", exact: true }).click();
    const box = page.locator("dialog.delete-dialog");
    await t.until("确认框", () => visible(box), 5000);
    await t.until("问过删它会删掉什么", () => previews.length > before, 5000);
    t.must(previews[previews.length - 1] === 200, `服务端数了删它会删掉什么（${previews[previews.length - 1]}）`);
    await t.until("数完后显示清单或空状态", async () => await visible(box.getByTestId("agent-delete-summary")) ||
      await visible(box.getByText("它还没有会话、工作流和文件。", { exact: true })), 5000);
    const input = box.getByTestId("remove-agent-credential");
    t.must(await input.getAttribute("type") === "password", "密钥框隐藏输入内容");
    t.must(await input.inputValue() === "" && await box.getByTestId("remove-agent-confirm").isDisabled(), "每次打开都要重新输入，空着不能删");
    return box;
  };
  const note = page.getByTestId("remove-agent-services");
  const listed = (box) => box.locator('[data-testid="agent-delete-summary"] [data-row="webServices"]');
  let box = await ask();
  t.check(/扩线原料/.test(await text(listed(box)).catch(() => "")), `清单里列出它的 Web 服务（${await text(listed(box)).catch(() => "没有这一行")}）`);
  t.check((await text(note).catch(() => "")) === "它的 Web 服务会连同数据一起删掉。想留下的，先在 Web 服务面板里移到别的 Agent。", "有常驻服务：多一句会连同数据一起删掉、想留下的先移到别的 Agent");
  await box.getByTestId("remove-agent-credential").fill("cancel-this-attempt");
  await box.getByRole("button", { name: "保留 Agent" }).click();
  await t.until("确认框关上", async () => !(await visible(box)), 5000);
  t.must(deletes === 0 && await visible(card), "取消没有发删除请求，卡片还在");

  t.step("没有常驻服务");
  services = [];
  box = await ask();
  t.check(!(await visible(listed(box))), "没有常驻服务：清单里没有这一行");
  t.check(!(await visible(note)), "没有常驻服务：不说");
  t.step("输错密钥");
  const input = box.getByTestId("remove-agent-credential");
  const confirm = box.getByTestId("remove-agent-confirm");
  await input.fill(t.inst.token).catch(() => { throw new Error("没能输入测试账号密钥"); });
  const [denied] = await Promise.all([
    page.waitForResponse((res) => isDelete(res.request())),
    confirm.click(),
  ]);
  const problem = await denied.json();
  t.must(denied.status() === 403 && (problem.code || problem.error?.code) === "invalid_credential", "服务端拒绝登录访问密钥");
  await t.until("确认框内显示密钥错误", () => visible(box.getByTestId("remove-agent-credential-error")), 5000);
  t.must(await visible(box) && await input.inputValue() === "" && await confirm.isDisabled(), "输错不关闭，清空输入后禁止直接重试");
  const agentExists = async () => (await api(t.inst, "GET", "/api/manage/agents")).agents.some((a) => a.id === agent.id);
  t.must(await agentExists(), "输错后服务端仍有这个 Agent");

  t.step("输入专用删除密钥");
  const [done] = await Promise.all([
    page.waitForResponse((res) => isDelete(res.request())),
    confirmAgentRemoval(box, t.inst),
  ]);
  t.must(done.ok() && deletes === 2, "输入正确后只重试一次，删除请求成功");
  await t.until("确认框关闭，临时 Agent 的卡片消失", async () => !await visible(box) && !await visible(card), 10000);
  t.must(!await agentExists(), "服务端的列表里也没有这个临时 Agent");
  agent.markRemoved();
});

test("web-services-older", "老平台和没开通：照样管会话里的服务，新建、导入、留下来不出现；没开通时没有按钮", async (t) => {
  const { page } = t;
  await start(t, { units: [], sites: [F.boardSite()], ready: false });
  await t.until("会话里的服务在", () => visible(row(page, "页面预览")), 10000);
  t.check(!(await visible(page.getByTestId("web-services-create"))) && !(await visible(page.getByTestId("web-services-import"))), "没有新建、导入");
  t.check(/这里的平台还不支持新建、导入和留下来/.test(await text(panel(page))), "写明原因");
  await row(page, "页面预览").hover();
  t.check(!(await visible(row(page, "页面预览").getByTestId("web-service-keep"))), "没有“留下来”");
  await more(t, "页面预览");
  const items = (await page.getByRole("menuitem").allInnerTexts()).map((s) => s.split("\n")[0]);
  t.check(JSON.stringify(items) === JSON.stringify(["打开", "复制访问地址", "重新启动", "停止", "日志", "再留一段时间…", "改名…", "删除…"]), `六个操作加再留一段时间都在：${items.join("、")}`);
  await page.keyboard.press("Escape");

  t.step("没开通");
  const other = await t.newPage({ token: t.inst.token });
  await F.install(other, { off: true });
  await other.goto(t.inst.chat, { waitUntil: "load" });
  await t.until("输入框出现", async () => (await composer(other)).isVisible(), 20000);
  await sleep(1500);
  t.check(!(await visible(entry(other))), "右栏没有这个按钮");
});

test("web-services-errors", "列表没加载出来、操作没成、断了再连上", async (t) => {
  const { page } = t;
  const fake = await start(t, { sites: [] });
  await t.until("列表出来", () => visible(row(page, "旧版接口")), 10000);

  t.step("操作被拒绝：一句人话，不是服务器的英文");
  fake.fail(/POST .*unit-legacy\/start$/, 409, "PROFILE_UNAVAILABLE");
  await more(t, "旧版接口", "启动");
  await t.until("说原因", async () => /旧版接口：这台 Pogo 没有装这种语言的环境/.test(await page.evaluate(() => document.body.innerText)), 6000);

  t.step("取列表失败：上一次看到的还在，写明没更新成功");
  for (let i = 0; i < 3; i += 1) fake.cut(/GET \/api\/web-units$/);
  await t.until("写明没更新", async () => /服务列表没有更新成功/.test(await text(panel(page))), 20000);
  t.check(await visible(row(page, "扩线原料")), "上一次看到的还在");
  fake.state.failures.length = 0;
  await panel(page).getByRole("button", { name: "重试" }).click();
  await t.until("重试以后好了", async () => !/服务列表没有更新成功/.test(await text(panel(page))), 8000);
}, { timeout: 120000 });

test("web-services-phone", "手机宽度：从抽屉进面板，行高 64，“更多”常显、点的范围 44，面板占满屏", async (t) => {
  const { page } = t;
  await page.setViewportSize({ width: 390, height: 844 });
  await F.install(page, { sites: [F.boardSite()] });
  await page.goto(t.inst.chat, { waitUntil: "load" });
  await t.until("输入框出现", async () => (await composer(page)).isVisible(), 20000);
  const menu = page.getByRole("button", { name: "打开菜单" });
  if (!(await visible(menu))) {
    await page.getByRole("button", { name: /更多操作$/ }).click();
    await page.getByRole("menuitemradio", { name: "会话", exact: true }).click();
  }
  await t.until("会话模式", () => visible(menu), 10000);
  await freshSession(t);
  await send(t, "你好"); await idle(t);
  await menu.click();
  await t.until("抽屉里有这个按钮", () => visible(entry(page)), 8000);
  const own = await entry(page).evaluate((el) => getComputedStyle(el, "::after").content);
  t.check(own === '"Web 服务"', `抽屉里写着它的名字（${own}）`);
  await entry(page).click();
  await t.until("面板打开", () => visible(panel(page)), 8000);
  const size = await panel(page).evaluate((el) => { const r = el.getBoundingClientRect(); return [Math.round(r.width), Math.round(r.height)]; });
  t.check(size[0] >= 380 && size[1] >= 840, `面板占满屏（${size.join("×")}）`);
  const first = page.getByTestId("web-service-row").first();
  const heights = await first.evaluate((el) => { const b = el.querySelector(".acts .more").getBoundingClientRect(); return [Math.round(el.getBoundingClientRect().height), Math.round(b.width), Math.round(b.height)]; });
  t.check(heights[0] === 64 && heights[1] === 44 && heights[2] === 44, `行高 64，“更多” 44×44（${heights.join("、")}）`);
  t.check(/Java 17 · v7\.0\.0/.test(await text(row(page, "扩线原料"))), "一行只写语言和哪一版");
  await row(page, "扩线原料").locator(".main").click();
  await t.until("服务页", () => visible(page.getByTestId("web-service-page")), 6000);
  t.check(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth), "没有比窗口宽的东西");
  await page.getByTestId("web-service-back").click();
  await panel(page).getByRole("button", { name: "返回会话" }).click();
  await t.until("回到会话", async () => !(await visible(panel(page))), 5000);
  t.check(await visible(await composer(page)), "输入框在");
}, { viewport: { width: 390, height: 844 } });

module.exports = cases;
void L;
