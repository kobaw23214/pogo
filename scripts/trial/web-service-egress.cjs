// Web 服务出站（pogo/docs/design/web-services-egress.md）的截图：常驻服务配置页的“出站网络”一节、
// 设置页的“出站网络”卡片、批准的编辑框。“改之前/改之后”是同一个实例、同一份数据，只换前端包
// （rsync 进 <工作目录>/ui-dist，见 README“前后对比”）。
//
// 要先起账号模式、带常驻服务的试用实例（设置页的 Web 服务只给管理员）：fakeplatform 加 -egress
// 当 runner 和网关（它说自己有出站网关，出站记录是编好的几行），up.sh 带 --accounts 和
// POGO_WEB_SERVICE_*（README“常驻服务”一节）。这个脚本：
//
//   1. 建 Agent“出站示例”，导入服务“天气查询”：清单里申请四个地址（其中一个写法不对）；
//   2. 按 --state 摆好：pending（只申请、没批准）、approved（批准两条、打开总开关、服务重启过）、
//      open（批准“能连外网和局域网”，不带名单）或 openold（12-12 以前的那种：open 带一条局域网地址；
//      12-12 以后的应用存的时候会把名单丢掉，所以先用改之前的后端摆好，改之后加 --keep 不再摆）、
//      hostports（12-12 起：approved 那两条再加本机端口 9100、9200；fakeplatform 的记录多三行：
//      连本机 9100 放行、19770 和 22 拦下）；
//   3. 截图：配置页那一节（桌面、手机）、设置页的卡片；--state approved、hostports 时再拍展开的出站记录和
//      编辑框（有“可连的本机端口”一栏时，空着的再填上 9100、9200 拍一张；写错一行名单、填一个 19770
//      保存，拍逐行的问题）；open、openold 时拍选着这一档的编辑框（改之前、改之后都拍）。
//
// 用法：node web-service-egress.cjs <端口基数> <工作目录> --tag before|after --state pending|approved|open|openold|hostports [--keep] [--out 目录]
const fs = require("fs");
const os = require("os");
const path = require("path");
const { execFileSync } = require("child_process");
const { findPlaywright, parseArgs } = require("./lib.cjs");

const args = parseArgs(process.argv.slice(2), { flags: ["keep"] });
const [base, work] = args._;
const tag = args.tag || "after", state = args.state || "pending";
if (!base || !work) { console.error("usage: node web-service-egress.cjs <port-base> <workdir> --tag before|after --state pending|approved|open|openold|hostports [--keep] [--out dir]"); process.exit(2); }
const out = path.resolve(args.out || path.join(work, "egress-shots"));
fs.mkdirSync(out, { recursive: true });
const app = `http://127.0.0.1:${Number(base) + 2}`;
const token = fs.readFileSync(path.join(work, "token.txt"), "utf8").trim();
const headers = { Authorization: `Bearer ${token}` };
const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));

async function call(method, route, body, kind = "application/json") {
  const response = await fetch(`${app}${route}`, { method, headers: { ...headers, ...(body !== undefined ? { "Content-Type": kind } : {}) }, body: body === undefined ? undefined : kind === "application/json" ? JSON.stringify(body) : body });
  const text = await response.text();
  if (!response.ok) throw new Error(`${method} ${route}: ${response.status} ${text.slice(0, 300)}`);
  return text ? JSON.parse(text) : null;
}

const APP_PY = `import json, os
from http.server import BaseHTTPRequestHandler, HTTPServer
class Weather(BaseHTTPRequestHandler):
    def do_GET(self):
        self.send_response(200)
        self.end_headers()
        self.wfile.write(b"ok" if self.path == "/health" else json.dumps({"city": "上海"}).encode())
HTTPServer(("0.0.0.0", int(os.environ.get("PORT", "8080"))), Weather).serve_forever()
`;
const REQUESTED = ["api.example.com:443", "db.corp:5432", "10.20.1.5:5432", "https://bad.example.com/v1"];
const OTHER = ["api.exchangerate.example:443"];

function zipped(name, requested = REQUESTED) {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), "egress-zip-"));
  fs.writeFileSync(path.join(dir, "pogo-web.json"), JSON.stringify({ schema: 1, name, profile: "python-web", version: "3.11", start: ["python3", "app.py"], health: "/health", network: { egress: requested } }));
  fs.writeFileSync(path.join(dir, "app.py"), APP_PY);
  const file = path.join(dir, "p.zip");
  execFileSync("zip", ["-q", "-j", file, path.join(dir, "pogo-web.json"), path.join(dir, "app.py")]);
  const data = fs.readFileSync(file);
  fs.rmSync(dir, { recursive: true, force: true });
  return data;
}

async function ready(unit) {
  for (let i = 0; i < 150; i += 1) {
    const record = await call("GET", `/api/web-units/${unit}`);
    if (record.state === "ready" && !record.busy) return record;
    await sleep(200);
  }
  throw new Error(`${unit} did not start`);
}

async function setup() {
  const listed = await call("GET", "/api/manage/agents");
  let agent = (Array.isArray(listed) ? listed : listed.agents || listed.items || []).find((one) => one.name === "出站示例");
  if (!agent) {
    agent = await call("POST", "/api/manage/agents", {
      name: "出站示例", description: "维护天气查询服务。", instructions: "帮用户维护他们的服务。",
      model: "demo-model", models: ["demo-model"], status: "ready", color: "teal", icon: "spark", category: "general",
      tools: ["web_service", "read", "write", "edit", "ls", "find", "grep"],
    });
    agent = agent.agent || agent;
  }
  const units = (await call("GET", `/api/web-units?agent=${agent.id}`)).units || [];
  const imported = async (name, requested) => {
    let id = (units.find((one) => one.name === name) || {}).id;
    if (!id) {
      const checked = await call("POST", `/api/web-units/import?agent=${agent.id}`, zipped(name, requested), "application/zip");
      id = (await call("POST", `/api/web-units/import/${checked.token}/confirm`, { mode: "new", name, start: true })).id;
    }
    return id;
  };
  const unit = await imported("天气查询", REQUESTED);
  await ready(await imported("汇率换算", OTHER));
  const record = await ready(unit);
  const session = (await call("POST", `/api/apps/${agent.id}/sessions`, {})).id;
  return { agent: agent.id, unit, service: record.service_id, session };
}

/**
 * pending: asked, not approved, the switch off. approved: two entries, the switch on, started again. open: anywhere,
 * no list, the switch on. openold: open with a local address on its list, as one was approved before 2026-12-12.
 * hostports: approved's two entries and two ports of this machine (2026-12-12).
 */
async function arrange(walk) {
  if (args.keep) {
    // What is there stays: an approval kept by the server from before is what is to be seen.
  } else if (state === "pending") {
    await call("PUT", `/api/web-services/egress/services/${encodeURIComponent(walk.service)}`, { mode: "off", entries: [], restart: false });
    await call("PUT", "/api/web-services/egress", { enabled: false });
  } else if (state === "open" || state === "openold") {
    await call("PUT", "/api/web-services/egress", { enabled: true });
    await call("PUT", `/api/web-services/egress/services/${encodeURIComponent(walk.service)}`, { mode: "open", entries: state === "openold" ? ["10.20.1.5:5432"] : [], restart: true });
  } else {
    await call("PUT", "/api/web-services/egress", { enabled: true });
    await call("PUT", `/api/web-services/egress/services/${encodeURIComponent(walk.service)}`, { mode: "list", entries: ["api.example.com:443", "10.20.1.5:5432"], ...(state === "hostports" ? { host_ports: ["9100", "9200"] } : {}), restart: true });
  }
  await ready(walk.unit);
  await sleep(500);
}

const overflow = (page) => page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);

/**
 * A shot of the window, or of what of an element is in it: Playwright's own shot of an element taller than the window
 * resizes the window for a moment, and the right-hand panel moves with it (the section with the ports and an open
 * log is taller than 900).
 */
async function shot(page, target, name, report) {
  await page.waitForTimeout(600);
  const file = path.join(out, `${name}-${tag}.png`);
  if (target) {
    await target.scrollIntoViewIfNeeded();
    await page.waitForTimeout(200);
    const box = await target.boundingBox(), view = page.viewportSize();
    const left = Math.max(0, box.x), top = Math.max(0, box.y);
    await page.screenshot({ path: file, clip: { x: left, y: top, width: Math.min(box.x + box.width, view.width) - left, height: Math.min(box.y + box.height, view.height) - top } });
  } else await page.screenshot({ path: file });
  report.push({ shot: `${name}-${tag}`, overflow: await overflow(page) });
}

/** Puts the top of an element at the top of what scrolls it. */
const toTop = (locator) => locator.evaluate((el) => el.scrollIntoView({ block: "start" }));

async function openConfig(page, walk) {
  await page.goto(`${app}/manage/agents/${walk.agent}/chat?c=${walk.session}&web_service=${encodeURIComponent(walk.service)}&token=${token}`, { waitUntil: "load" });
  await page.getByTestId("web-service-page").first().waitFor({ timeout: 15000 });
  await page.getByRole("tab", { name: "配置" }).first().click();
  await page.getByTestId("web-service-config").first().waitFor({ timeout: 10000 });
  await page.waitForTimeout(1200);
}

/** The section, or for the page without it, the part of the page where it would be. */
async function egressPart(page) {
  const section = page.getByTestId("web-service-config-reach").first();
  if (await section.isVisible().catch(() => false)) {
    await section.scrollIntoViewIfNeeded();
    return page.getByTestId("web-service-config").first();
  }
  return page.getByTestId("web-service-config").first();
}

async function main() {
  const walk = await setup();
  await arrange(walk);
  const { chromium } = findPlaywright();
  const browser = await chromium.launch();
  const report = [];
  try {
    for (const [width, height] of [[1440, 900], [390, 844]]) {
      const phone = width < 600, size = phone ? "phone" : "desktop";
      const context = await browser.newContext({ viewport: { width, height }, deviceScaleFactor: phone ? 2 : 1, locale: "zh-CN", ...(phone ? { isMobile: true, hasTouch: true } : {}) });
      const page = await context.newPage();
      await openConfig(page, walk);
      await shot(page, await egressPart(page), `config-${state}-${size}`, report);
      if (state === "open" || state === "openold") {
        // The dialog as it opens: with what it may reach chosen.
        const edit = page.getByTestId("web-service-reach-edit").first();
        if (await edit.isVisible().catch(() => false)) {
          await edit.click();
          await page.getByTestId("web-service-reach-dialog").first().waitFor({ timeout: 5000 });
          await page.waitForTimeout(800);
          await shot(page, null, `dialog-${state}-${size}`, report);
          await page.keyboard.press("Escape");
          await page.waitForTimeout(400);
        }
      }
      if (!phone && (state === "approved" || state === "hostports")) {
        const reach = page.getByTestId("web-service-config-reach").first();
        await toTop(reach);
        await shot(page, reach, `config-top-${state}-${size}`, report);
        const log = page.getByTestId("web-service-reach-log-toggle").first();
        if (await log.isVisible().catch(() => false)) {
          await log.click();
          await page.getByTestId("web-service-reach-log-row").first().waitFor({ timeout: 10000 }).catch(() => {});
          await page.waitForTimeout(600);
          const rows = page.getByTestId("web-service-reach-log").first();
          await toTop(log);
          await shot(page, rows, `config-log-${state}-${size}`, report);
        }
        const edit = page.getByTestId("web-service-reach-edit").first();
        if (await edit.isVisible().catch(() => false)) {
          await edit.click();
          const dialog = page.getByTestId("web-service-reach-dialog").first();
          await dialog.waitFor({ timeout: 5000 });
          await page.waitForTimeout(800);
          await shot(page, null, `dialog-${size}`, report);
          await shot(page, dialog, `dialog-whole-${state}-${size}`, report);
          // The ports of this machine (2026-12-12), where the dialog has them: filled in where they are empty.
          const ports = page.getByTestId("web-service-reach-ports").first();
          const hasPorts = await ports.isVisible().catch(() => false);
          if (hasPorts && !(await ports.inputValue())) {
            await ports.click();
            await page.keyboard.type("9100\n9200");
            await shot(page, dialog, `dialog-ports-${size}`, report);
          }
          // A line that cannot be read: the dialog says which and how to write it.
          const entries = page.getByTestId("web-service-reach-entries").first();
          await entries.click();
          await page.keyboard.press("End");
          await page.keyboard.press(process.platform === "darwin" ? "Meta+End" : "Control+End");
          await page.keyboard.type("\n10.1.2.3/24:5432");
          if (hasPorts) {
            await ports.click();
            await page.keyboard.press(process.platform === "darwin" ? "Meta+End" : "Control+End");
            await page.keyboard.type("\n19770");
          }
          await page.getByTestId("web-service-reach-restart").first().uncheck().catch(() => {});
          await dialog.getByRole("button", { name: /保存/ }).first().click();
          await page.getByTestId("web-service-reach-problems").first().waitFor({ timeout: 5000 }).catch(() => {});
          await shot(page, null, `dialog-problems-${size}`, report);
          if (hasPorts) {
            // The ports' part of the dialog, scrolled into the window, with what is wrong under them.
            await page.getByTestId("web-service-reach-port-problems").first().waitFor({ timeout: 5000 }).catch(() => {});
            await page.getByTestId("web-service-reach-save").first().scrollIntoViewIfNeeded();
            await shot(page, null, `dialog-port-problems-${state}-${size}`, report);
          }
          await page.keyboard.press("Escape");
        }
      }
      if (!phone) {
        await page.goto(`${app}/manage/settings?tab=general&token=${token}`, { waitUntil: "load" });
        await page.getByTestId("website-settings-open").waitFor({ timeout: 15000 });
        await page.getByTestId("website-settings-open").click();
        await page.getByTestId("ws-admin").waitFor({ timeout: 10000 });
        await page.waitForTimeout(1500);
        // The same place on both: down to the maintenance card, under which
        // the new card goes in after the service limits.
        await page.evaluate(() => document.querySelector('[data-testid="ws-admin-maintenance"]')?.scrollIntoView({ block: "end" }));
        await shot(page, null, `settings-page-${state}-${size}`, report);
        const card = page.getByTestId("ws-admin-reach").first();
        if (await card.isVisible().catch(() => false)) {
          await card.scrollIntoViewIfNeeded();
          await shot(page, card, `settings-${state}-${size}`, report);
        }
      }
      await context.close();
    }
  } finally {
    await browser.close();
  }
  fs.writeFileSync(path.join(out, `report-${state}-${tag}.json`), JSON.stringify(report, null, 1));
  console.log(JSON.stringify(report));
}

main().catch((error) => { console.error(error); process.exit(1); });
