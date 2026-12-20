// 线9（F4）的走查：常驻服务出了问题，叫醒挂着它的 Agent。
//
// 要先起带常驻服务的试用实例：fakeplatform 当 runner 和网关，up.sh 带上
// POGO_WEB_SERVICE_* 起（README“常驻服务”一节）。这个脚本：
//
//   1. 建 Agent“请假助手”（带 web_service 和文件工具），导入两个 Python 服务“请假”“考勤”，
//      建一场“不用问”档的对话并在里面拿一份“请假”的副本（这场对话就是“最近处理过这个服务的”）；
//   2. 让“请假”倒下：通知里带上那场对话，对话里先出现说明，再起一轮，假模型看状态、看日志、
//      拿副本、改文件、提交换版（没人能确认，被拒），最后写结论；
//   3. 页面不在眼前时让“考勤”倒下：它没有处理过的对话，开一场新对话，标题写明出了什么事；
//      系统通知用页面里的替身记下（标题、正文、点开去哪），点开就进那场新对话；
//   4. 截图：对话（桌面、手机）、点卡片上的“打开服务”进面板、配置页“出问题时”一节、通知，
//      每张记下有没有横向滚动。
//
// 用法：node service-wake.cjs <端口基数> <工作目录> [--out 目录] [--parts chat,notify]
// 每让一个服务倒下一次就叫一次 Agent，一天最多三次（服务的设置）；只重拍对话那几张用 --parts chat。
const fs = require("fs");
const os = require("os");
const path = require("path");
const { execFileSync } = require("child_process");
const { findPlaywright, parseArgs } = require("./lib.cjs");

const args = parseArgs(process.argv.slice(2), {});
const [base, work] = args._;
if (!base || !work) { console.error("usage: node service-wake.cjs <port-base> <workdir> [--out dir]"); process.exit(2); }
const out = path.resolve(args.out || path.join(work, "service-wake"));
fs.mkdirSync(out, { recursive: true });
const app = `http://127.0.0.1:${Number(base) + 2}`, runner = `http://127.0.0.1:${Number(base) + 6}`;
const token = fs.readFileSync(path.join(work, "token.txt"), "utf8").trim();
const headers = { Authorization: `Bearer ${token}` };
const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));

async function call(method, route, body, kind = "application/json") {
  const response = await fetch(`${app}${route}`, { method, headers: { ...headers, ...(body !== undefined ? { "Content-Type": kind } : {}) }, body: body === undefined ? undefined : kind === "application/json" ? JSON.stringify(body) : body });
  const text = await response.text();
  if (!response.ok) throw new Error(`${method} ${route}: ${response.status} ${text.slice(0, 300)}`);
  return text ? JSON.parse(text) : null;
}

const APP_PY = `import json
import os
from http.server import BaseHTTPRequestHandler, HTTPServer


class Leave(BaseHTTPRequestHandler):
    def do_GET(self):
        body = b"ok" if self.path == "/health" else json.dumps({"leaves": []}).encode()
        self.send_response(200)
        self.end_headers()
        self.wfile.write(body)

    def do_POST(self):
        # Approving a leave scales its days by the rate the company set.
        rate = float(os.environ["LEAVE_RATE"])
        self.send_response(200)
        self.end_headers()
        self.wfile.write(json.dumps({"rate": rate}).encode())


HTTPServer(("0.0.0.0", int(os.environ.get("PORT", "8080"))), Leave).serve_forever()
`;

function zipped(name) {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), "l9-zip-"));
  fs.writeFileSync(path.join(dir, "pogo-web.json"), JSON.stringify({ schema: 1, name, profile: "python-web", version: "3.11", start: ["python3", "app.py"], health: "/health" }));
  fs.writeFileSync(path.join(dir, "app.py"), APP_PY);
  const file = path.join(dir, "p.zip");
  execFileSync("zip", ["-q", "-j", file, path.join(dir, "pogo-web.json"), path.join(dir, "app.py")]);
  const data = fs.readFileSync(file);
  fs.rmSync(dir, { recursive: true, force: true });
  return data;
}

async function service(agent, name) {
  const units = (await call("GET", `/api/web-units?agent=${agent}`)).units || [];
  const known = units.find((unit) => unit.name === name);
  if (known) return known.id;
  const checked = await call("POST", `/api/web-units/import?agent=${agent}`, zipped(name), "application/zip");
  const made = await call("POST", `/api/web-units/import/${checked.token}/confirm`, { mode: "new", name, start: true });
  for (let i = 0; i < 100; i += 1) {
    const unit = await call("GET", `/api/web-units/${made.id}`);
    if (unit.state === "ready") return made.id;
    await sleep(200);
  }
  throw new Error(`${name} did not start`);
}

async function setup() {
  const listed = await call("GET", "/api/manage/agents");
  let agent = (Array.isArray(listed) ? listed : listed.agents || listed.items || []).find((one) => one.name === "请假助手");
  if (!agent) {
    agent = await call("POST", "/api/manage/agents", {
      name: "请假助手", description: "维护公司的请假服务。", instructions: "帮用户维护他们的服务。",
      model: "demo-model", models: ["demo-model"], status: "ready", color: "teal", icon: "spark", category: "general",
      tools: ["web_service", "read", "write", "edit", "ls", "find", "grep"],
    });
    agent = agent.agent || agent;
  }
  const leave = await service(agent.id, "请假"), quiet = await service(agent.id, "考勤");
  const saved = path.join(work, "l9-walk.json");
  let session = fs.existsSync(saved) ? JSON.parse(fs.readFileSync(saved, "utf8")).session : "";
  if (!session) {
    session = (await call("POST", `/api/apps/${agent.id}/sessions`, { approval_mode: "auto" })).id;
    await call("POST", `/api/web-units/${leave}/workspace/open`, { session_id: session, operation_id: "walk-open" });
  }
  const walk = { agent: agent.id, leave, quiet, session };
  fs.writeFileSync(saved, JSON.stringify(walk, null, 1));
  return walk;
}

async function crash(unit) {
  const record = await call("GET", `/api/web-units/${unit}`);
  if (record.state !== "ready") return false;
  const response = await fetch(`${runner}/fake/crash?service=${encodeURIComponent(record.service_id)}`, { method: "POST" });
  if (!response.ok) throw new Error(`the fake platform did not take the crash: ${response.status}`);
  return true;
}

async function noticeOf(unit, want, since = 0, ms = 30000) {
  const end = Date.now() + ms;
  while (Date.now() < end) {
    const notice = ((await call("GET", "/api/web-units/notices")).notices || []).find((one) => one.unit_id === unit && Date.parse(one.at) >= since && want(one));
    if (notice) return notice;
    await sleep(400);
  }
  throw new Error(`no notice of ${unit} as wanted`);
}

/** The fake model's report is written: the run is over. */
const DONE = "我查了原因";

/** The Agent was asked about it in a conversation: it may be at work, or done. */
const asked = (one) => ["asked", "looking", "done"].includes(one.wake?.state) && !!one.wake?.session;

/** Starts a service that stopped, and waits until it runs. */
async function started(unit) {
  const record = await call("GET", `/api/web-units/${unit}`);
  if (record.state !== "ready") await call("POST", `/api/web-units/${unit}/start`, {});
  for (let i = 0; i < 100; i += 1) {
    if ((await call("GET", `/api/web-units/${unit}`)).state === "ready") return;
    await sleep(200);
  }
  throw new Error(`${unit} did not start again`);
}

/** How far the page reaches past its width: 0 is none. */
const overflow = (page) => page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);

async function shot(page, name, report) {
  await page.waitForTimeout(500);
  const file = path.join(out, `${name}.png`);
  await page.screenshot({ path: file });
  report.push({ shot: name, overflow: await overflow(page) });
}

// A notification the page would show, kept instead of shown; and a page that
// can be told it is not being looked at.
function stubs() {
  window.__away = false;
  window.__notified = [];
  try { localStorage.setItem("pogo:notify", JSON.stringify({ on: true, kinds: { waiting: true, finished: true, task: true, mention: true } })); } catch { /* private mode */ }
  class Kept {
    constructor(title, options = {}) { this.title = title; this.body = options.body || ""; this.tag = options.tag || ""; window.__notified.push(this); }
    close() {}
    static get permission() { return "granted"; }
    static requestPermission() { return Promise.resolve("granted"); }
  }
  window.Notification = Kept;
  Object.defineProperty(document, "hidden", { configurable: true, get: () => window.__away });
  Object.defineProperty(document, "visibilityState", { configurable: true, get: () => (window.__away ? "hidden" : "visible") });
  document.hasFocus = () => !window.__away;
}

async function openConversation(page, walk, session) {
  await page.goto(`${app}/manage/agents/${walk.agent}/chat?c=${session}&token=${token}`, { waitUntil: "load" });
  await page.waitForTimeout(1500);
  const tab = page.locator(".ms-option", { hasText: "会话" }).first();
  if (await tab.isVisible().catch(() => false)) { await tab.click(); await page.waitForTimeout(800); }
}

async function walkThrough(browser, walk, viewport, report) {
  const [width, height] = viewport.split("x").map(Number);
  const phone = width < 600, tag = phone ? "phone" : "desktop";
  const context = await browser.newContext({ viewport: { width, height }, deviceScaleFactor: phone ? 2 : 1, locale: "zh-CN", ...(phone ? { isMobile: true, hasTouch: true } : {}) });
  await context.addInitScript(stubs);
  const page = await context.newPage();
  await openConversation(page, walk, walk.session);
  // The note, and the run that answered it.
  const card = page.getByTestId("service-trouble").first();
  await card.waitFor({ timeout: 20000 });
  // The run is over once its answer is written.
  await page.getByText(DONE).first().waitFor({ timeout: 60000 });
  await page.waitForTimeout(1500);
  await card.scrollIntoViewIfNeeded();
  await page.evaluate(() => { const el = document.querySelector('[data-testid="service-trouble"]'); el?.scrollIntoView({ block: "start" }); });
  await shot(page, `chat-note-${tag}`, report);
  await page.evaluate(() => { const scroller = document.querySelector(".conversation-scroll, .scroll, main") || document.scrollingElement; scroller?.scrollTo?.(0, 1e6); });
  await page.getByText(DONE).first().scrollIntoViewIfNeeded().catch(() => {});
  await shot(page, `chat-answer-${tag}`, report);
  // Where to look: the note leads to the service in the panel, whose recent events say what the Agent did.
  await card.scrollIntoViewIfNeeded();
  if (phone) {
    await card.getByRole("button", { name: "更多" }).click();
    await page.getByRole("menuitem", { name: "在面板里看" }).click();
  } else {
    await page.getByTestId("service-trouble-panel").first().click();
  }
  await page.getByTestId("web-service-page").first().waitFor({ timeout: 10000 });
  await page.getByTestId("web-service-recent").first().waitFor({ timeout: 10000 });
  await shot(page, `panel-recent-${tag}`, report);
  await page.getByRole("tab", { name: "配置" }).first().click();
  const wake = page.getByTestId("web-service-config-wake").first();
  await wake.waitFor({ timeout: 10000 });
  await wake.scrollIntoViewIfNeeded();
  await shot(page, `config-wake-${tag}`, report);
  await context.close();
}

async function notification(browser, walk, viewport, report) {
  const [width, height] = viewport.split("x").map(Number);
  const phone = width < 600, tag = phone ? "phone" : "desktop";
  const context = await browser.newContext({ viewport: { width, height }, deviceScaleFactor: phone ? 2 : 1, locale: "zh-CN", ...(phone ? { isMobile: true, hasTouch: true } : {}) });
  await context.addInitScript(stubs);
  const page = await context.newPage();
  await started(walk.quiet);
  await openConversation(page, walk, walk.session);
  // Not looked at: the page asks for its services' notices, and what is there now is no news.
  await page.evaluate(() => { window.__away = true; window.dispatchEvent(new Event("blur")); document.dispatchEvent(new Event("visibilitychange")); });
  await page.waitForTimeout(1500);
  const since = Date.now() - 1000;
  if (!(await crash(walk.quiet))) throw new Error("考勤 did not run");
  const notice = await noticeOf(walk.quiet, asked, since);
  report.push({ notice: { kind: notice.kind, wake: notice.wake } });
  let told = [];
  for (let i = 0; i < 90 && !told.length; i += 1) {
    told = await page.evaluate(() => window.__notified.map((one) => ({ title: one.title, body: one.body, tag: one.tag })));
    if (!told.length) await page.waitForTimeout(500);
  }
  report.push({ notified: told });
  if (!told.length) throw new Error("no notification within 45 seconds");
  // Back in front, the page takes up its stream again; the notification is drawn over it.
  await page.evaluate(() => { window.__away = false; document.dispatchEvent(new Event("visibilitychange")); window.dispatchEvent(new Event("focus")); });
  await page.waitForFunction(() => !document.body.innerText.includes("连接断开"), null, { timeout: 15000 }).catch(() => {});
  await page.waitForTimeout(1500);
  await overlay(page, told);
  await shot(page, `notification-${tag}`, report);
  // Clicked, it opens where the Agent looks: a new conversation named after what happened.
  await page.evaluate(() => { document.querySelector('[data-shot="notification"]')?.remove(); window.__notified.find((one) => one.title.includes("考勤"))?.onclick?.(); });
  await page.locator('[data-testid="service-trouble"]', { hasText: "考勤" }).first().waitFor({ timeout: 20000 });
  await page.waitForFunction(() => !document.body.innerText.includes("连接断开"), null, { timeout: 15000 }).catch(() => {});
  await page.waitForTimeout(2500);
  report.push({ opened: page.url().replace(/token=[^&]+/, "token=…") });
  await shot(page, `new-chat-${tag}`, report);
  await context.close();
  return { told, session: notice.wake.session };
}

/** What the system would show, drawn where it would be. */
async function overlay(page, told) {
  await page.evaluate((list) => {
    const box = document.createElement("div");
    box.setAttribute("data-shot", "notification");
    box.style.cssText = "position:fixed;top:12px;right:12px;left:auto;z-index:99999;display:flex;flex-direction:column;gap:8px;max-width:360px;width:calc(100% - 24px);font:13px/1.4 -apple-system,BlinkMacSystemFont,sans-serif";
    for (const one of list) {
      const card = document.createElement("div");
      card.style.cssText = "padding:10px 12px;border-radius:12px;background:rgba(246,246,246,.96);box-shadow:0 6px 24px rgba(0,0,0,.18);color:#1d1d1f";
      card.innerHTML = `<div style="font-size:11px;color:#6e6e73;margin-bottom:2px">Pogo · 系统通知（页面里的替身）</div><div style="font-weight:600"></div><div></div>`;
      card.children[1].textContent = one.title; card.children[2].textContent = one.body;
      box.appendChild(card);
    }
    document.body.appendChild(box);
  }, told);
}

/** The new conversation and the notification, at a phone's width. */
async function onPhone(browser, walk, seen, report) {
  const context = await browser.newContext({ viewport: { width: 390, height: 844 }, deviceScaleFactor: 2, locale: "zh-CN", isMobile: true, hasTouch: true });
  await context.addInitScript(stubs);
  const page = await context.newPage();
  await openConversation(page, walk, seen.session);
  await page.locator('[data-testid="service-trouble"]', { hasText: "考勤" }).first().waitFor({ timeout: 20000 });
  await page.waitForTimeout(1500);
  await shot(page, "new-chat-phone", report);
  await overlay(page, seen.told);
  await shot(page, "notification-phone", report);
  await context.close();
}

/** The service's page, opened from a link: its overview. */
async function openService(page, walk, unit) {
  const record = await call("GET", `/api/web-units/${unit}`);
  await page.goto(`${app}/manage/agents/${walk.agent}/chat?c=${walk.session}&web_service=${encodeURIComponent(record.service_id)}&token=${token}`, { waitUntil: "load" });
  await page.getByTestId("web-service-page").first().waitFor({ timeout: 15000 });
  await page.waitForTimeout(1000);
}

/** The recent event of a service, once it says this of its Agent: the one of that notice. */
async function recentSays(page, wake, notice, ms = 60000) {
  const item = page.locator(`[data-testid="web-service-recent"] li[data-notice="${notice}"][data-wake="${wake}"]`).first();
  await item.waitFor({ timeout: ms });
  await item.scrollIntoViewIfNeeded();
  return item;
}

/**
 * 58's "最近的事" and the switch: asking switched off, the owner asks all the
 * same (not counted); then one a day, used up.
 */
async function recent(browser, walk, report) {
  await started(walk.quiet);
  await call("PATCH", `/api/web-units/${walk.quiet}/config`, { wake_agent: false, wakes_per_day: 3 });
  const since = Date.now() - 1000;
  await crash(walk.quiet);
  const off = await noticeOf(walk.quiet, (one) => one.wake?.state === "off", since);
  // The phone first: on the desktop the owner then asks, and it is "off" no more.
  for (const viewport of ["390x844", "1440x900"]) {
    const [width, height] = viewport.split("x").map(Number), phone = width < 600, tag = phone ? "phone" : "desktop";
    const context = await browser.newContext({ viewport: { width, height }, deviceScaleFactor: phone ? 2 : 1, locale: "zh-CN", ...(phone ? { isMobile: true, hasTouch: true } : {}) });
    await context.addInitScript(stubs);
    const page = await context.newPage();
    await openService(page, walk, walk.quiet);
    await recentSays(page, "off", off.id);
    await shot(page, `recent-off-${tag}`, report);
    if (!phone) {
      // The owner asks: not counted against the day's.
      await page.locator(`li[data-notice="${off.id}"]`).getByTestId("web-service-recent-wake").click();
      await recentSays(page, "looking", off.id, 30000).catch(() => recentSays(page, "asked", off.id, 1000));
      await shot(page, "recent-looking-desktop", report);
      await recentSays(page, "done", off.id);
      await shot(page, "recent-done-desktop", report);
      const config = await call("GET", `/api/web-units/${walk.quiet}/config`);
      report.push({ askedByHand: { wakes_used: config.wakes_used } });
    }
    await context.close();
  }
  // One a day: what was asked today used it up.
  await call("PATCH", `/api/web-units/${walk.quiet}/config`, { wake_agent: true, wakes_per_day: 1 });
  await started(walk.quiet);
  const later = Date.now() - 1000;
  await crash(walk.quiet);
  const capped = await noticeOf(walk.quiet, (one) => one.wake?.state === "capped", later);
  for (const viewport of ["1440x900", "390x844"]) {
    const [width, height] = viewport.split("x").map(Number), phone = width < 600, tag = phone ? "phone" : "desktop";
    const context = await browser.newContext({ viewport: { width, height }, deviceScaleFactor: phone ? 2 : 1, locale: "zh-CN", ...(phone ? { isMobile: true, hasTouch: true } : {}) });
    await context.addInitScript(stubs);
    const page = await context.newPage();
    await openService(page, walk, walk.quiet);
    await recentSays(page, "capped", capped.id);
    await shot(page, `recent-capped-${tag}`, report);
    await page.getByRole("tab", { name: "配置" }).first().click();
    const wake = page.getByTestId("web-service-config-wake").first();
    await wake.waitFor({ timeout: 10000 });
    await wake.scrollIntoViewIfNeeded();
    await shot(page, `config-capped-${tag}`, report);
    await context.close();
  }
  await call("PATCH", `/api/web-units/${walk.quiet}/config`, { wakes_per_day: 3 });
}

/** 61: its owner has the conversation open: the Agent asks on a card, and waits. */
async function present(browser, walk, report) {
  // Earlier rounds may have used up the day's: this one is to be asked.
  await call("PATCH", `/api/web-units/${walk.leave}/config`, { wake_agent: true, wakes_per_day: 10 });
  await started(walk.leave);
  const context = await browser.newContext({ viewport: { width: 1440, height: 900 }, locale: "zh-CN" });
  await context.addInitScript(stubs);
  const page = await context.newPage();
  await openConversation(page, walk, walk.session);
  await page.waitForTimeout(1500);
  const since = Date.now() - 1000;
  await crash(walk.leave);
  await noticeOf(walk.leave, asked, since);
  await page.getByText("换成第").last().waitFor({ timeout: 60000 });
  await page.waitForTimeout(1200);
  await shot(page, "present-card-desktop", report);
  await page.getByRole("button", { name: /先不换/ }).last().click();
  await page.getByText("你没有换").last().waitFor({ timeout: 30000 });
  await page.waitForTimeout(1200);
  await shot(page, "present-answer-desktop", report);
  await context.close();
  await call("PATCH", `/api/web-units/${walk.leave}/config`, { wakes_per_day: 3 });
}

(async () => {
  const walk = await setup();
  const report = [{ walk }];
  const parts = (args.parts || "chat,notify,recent,present").split(",");
  const since = Date.now() - 1000;
  const crashed = await crash(walk.leave);
  if (crashed) report.push({ crashed: "请假" });
  const notice = await noticeOf(walk.leave, asked, crashed ? since : 0);
  report.push({ notice: { kind: notice.kind, version: notice.version, reason: notice.reason?.code, wake: notice.wake } });
  const { chromium } = findPlaywright();
  const browser = await chromium.launch();
  try {
    if (parts.includes("chat")) for (const viewport of ["1440x900", "390x844"]) await walkThrough(browser, walk, viewport, report);
    if (parts.includes("notify")) {
      const seen = await notification(browser, walk, "1440x900", report);
      await onPhone(browser, walk, seen, report);
    }
    if (parts.includes("recent")) await recent(browser, walk, report);
    if (parts.includes("present")) await present(browser, walk, report);
  } finally {
    await browser.close();
  }
  fs.writeFileSync(path.join(out, "report.json"), JSON.stringify(report, null, 1));
  console.log(JSON.stringify(report, null, 1));
})().catch((error) => { console.error(error.stack || String(error)); process.exit(1); });
