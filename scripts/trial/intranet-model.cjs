// The page half of intranet-model.sh: an administrator adds the company's own
// model service on the models page, as docs/design/offline-readiness.md (C1)
// describes. Run by that script; not on its own.
// Usage: node intranet-model.cjs <port-base> <workdir> untrusted|trusted
const fs = require("fs");
const path = require("path");
const crypto = require("crypto");
const lib = require("./lib.cjs");

const [base, work, phase] = process.argv.slice(2);
if (!base || !work || !["untrusted", "trusted"].includes(phase)) {
  console.error("usage: node intranet-model.cjs <port-base> <workdir> untrusted|trusted");
  process.exit(1);
}
const app = `http://127.0.0.1:${Number(base) + 2}`;
const token = fs.readFileSync(path.join(work, "token.txt"), "utf8").trim();
const key = fs.readFileSync(path.join(work, "corp-key.txt"), "utf8").trim();
const shots = path.join(work, "shots");
const PROVIDER = "公司模型";
const BASE_URL = "https://llm.corp.internal:8443/v1";
const KEY_ENV = "CORP_LLM_KEY";
let failed = 0;
function check(ok, what) { console.log(`${ok ? "ok  " : "FAIL"} ${what}`); if (!ok) failed += 1; }
const pause = (page, ms) => page.waitForTimeout(ms);
const visible = (locator) => locator.first().isVisible().catch(() => false);
async function until(what, fn, ms = 15000) {
  const end = Date.now() + ms;
  while (Date.now() < end) { if (await fn()) return true; await new Promise((r) => setTimeout(r, 300)); }
  check(false, `${what} (waited ${ms / 1000} s)`);
  return false;
}
const providersFile = () => JSON.parse(fs.readFileSync(path.join(work, "home", ".pogo", "providers.json"), "utf8"));
const noSideScroll = (page) => page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth);
async function save(page) {
  await page.getByRole("button", { name: "保存", exact: true }).click();
  await until("保存完（“还没保存”消失）", async () => !(await visible(page.getByText(/处修改还没保存/))), 10000);
}
/** The models page's panel of one service: its row button, fields and status line. */
const panelOf = (page, name) => page.locator(".provider").filter({ has: page.getByRole("button", { name: new RegExp(`^${name}`) }) });
async function verdict(panel) {
  // The service's own status line, beside its 测试连接 button.
  return (await panel.locator(".provider__verdict").first().innerText().catch(() => "")).trim();
}
/** Error text without the instance's access key (it is in the page's address). */
const clean = (text) => String(text).split(token).join("<token>");

async function untrusted(page) {
  await page.goto(`${app}/manage/models`, { waitUntil: "load" });
  await pause(page, 1500);
  await page.getByRole("button", { name: "添加接口", exact: true }).click();
  await pause(page, 800);
  // The new service is the last panel, unnamed until the name is typed.
  const fresh = page.locator(".provider").last();
  await fresh.getByLabel("名称", { exact: true }).fill(PROVIDER);
  await fresh.getByLabel("接口地址", { exact: true }).fill(BASE_URL);
  await fresh.getByLabel("密钥", { exact: true }).fill(key);
  // Beside the key since board 65, out of "Advanced".
  await fresh.getByLabel("重启以后从哪里读密钥", { exact: true }).fill(KEY_ENV);
  const panel = panelOf(page, PROVIDER);
  await panel.getByRole("button", { name: "测试连接", exact: true }).click();
  await until("测试连接有结果", async () => (await verdict(panel)).length > 0, 20000);
  const said = await verdict(panel);
  check(/公司自己签的证书，这台服务器还不认/.test(said), `没给公司 CA 时，测试连接说的是公司自签的证书：“${said.slice(0, 160)}”`);
  const help = (await panel.getByTestId("provider-cert-help").innerText().catch(() => "")).replace(/\s+/g, " ");
  check(/init\/ca\//.test(help) && /deploy\.sh restart/.test(help), "下面展开了“怎么让 Pogo 认”：CA 放进 init/ca/，再重启");
  await page.screenshot({ path: path.join(shots, "c1-1-untrusted-1440.png") });
  await save(page);
  const file = providersFile();
  const saved = file.providers && file.providers[PROVIDER];
  check(!!saved && saved.base_url === BASE_URL && saved.key_env === KEY_ENV, "保存后 providers.json 里有这个接口：地址和密钥的环境变量名");
  check(!JSON.stringify(file).includes(key), "密钥本身没有写进 providers.json");
}

let step = "";
async function trusted(page) {
  await page.goto(`${app}/manage/models`, { waitUntil: "load" });
  await pause(page, 1500);
  const panel = panelOf(page, PROVIDER);
  const row = panel.getByRole("button", { name: new RegExp(`^${PROVIDER}`) }).first();
  if ((await row.getAttribute("aria-expanded")) !== "true") { await row.click(); await pause(page, 600); }
  check(/已保存/.test(await panel.getByRole("group", { name: /密钥/ }).first().innerText().catch(() => "")), "重启后密钥显示“已保存”（来自环境变量 CORP_LLM_KEY）");
  await panel.getByRole("button", { name: "测试连接", exact: true }).click();
  await until("连接正常", async () => /连接正常，找到 \d+ 个模型/.test(await verdict(panel)), 20000);
  await page.screenshot({ path: path.join(shots, "c1-2-trusted-1440.png") });
  const hash = crypto.createHash("sha256").update(`Bearer ${key}`).digest("hex").slice(0, 16);
  let seen = "";
  try { seen = fs.readFileSync(path.join(work, "logs", "mock-requests.jsonl.auth"), "utf8").trim().split("\n").pop(); } catch { /* none yet */ }
  check(seen === hash, "模型服务收到的密钥就是环境变量里的那个（只比对散列）");

  // The key came from the environment pogo was started with: nothing to warn about.
  check(!(await visible(panel.getByTestId("provider-key-lost"))), "密钥来自环境变量，没有“重启以后就用不了”的提醒");

  // Add the model the service lists, in place under the test (board 65), make it the default, save.
  const list = panel.getByTestId("provider-tested-model-list");
  await until("找到的模型就地列出", () => visible(list), 5000);
  await page.screenshot({ path: path.join(shots, "c1-3-listed-1440.png") });
  await list.getByRole("button", { name: "添加 demo-model", exact: true }).click();
  await pause(page, 400);
  const modelRow = page.getByRole("table", { name: "模型列表" }).getByRole("row", { name: /demo-model/ });
  if (await visible(modelRow.getByRole("button", { name: "设为默认" }))) await modelRow.getByRole("button", { name: "设为默认" }).click();
  await save(page);
  const file = providersFile();
  check(file.models && file.models.some((m) => m.id === "demo-model" && m.provider === PROVIDER) && file.default === "demo-model", "模型 demo-model 挂在“公司模型”下，并且是默认模型");
  await page.screenshot({ path: path.join(shots, "c1-4-models-1440.png"), fullPage: true });

  // The same page at a phone's width: nothing runs off to the side.
  await page.setViewportSize({ width: 390, height: 844 });
  await pause(page, 800);
  check(await noSideScroll(page), "手机宽度（390）下模型页没有横向滚动");
  await page.screenshot({ path: path.join(shots, "c1-5-models-390.png") });
  await page.setViewportSize({ width: 1440, height: 900 });
  await pause(page, 600);

  // An Agent on that model, and one round of conversation.
  const created = await fetch(`${app}/api/manage/agents`, {
    method: "POST", headers: { Authorization: `Bearer ${token}`, "Content-Type": "application/json" },
    body: JSON.stringify({ name: "内网助手", description: "用公司自己的模型服务回答。", instructions: "简短回答。", model: "demo-model", models: ["demo-model"], status: "ready", color: "indigo", icon: "spark", category: "general" }),
  });
  check(created.ok, `建一个用 demo-model 的 Agent（${created.status}）`);
  const reply = await created.json().catch(() => ({}));
  const agent = reply.agent || reply;
  const agentId = agent.id || agent.ID;
  const inst = { app, chat: `${app}/manage/agents/${agentId}/chat` };
  // A page of its own for the conversation, as someone opening the Agent would.
  // (The key is kept per tab, so the new one is opened with it first.)
  page = await page.context().newPage();
  page.setDefaultTimeout(10000);
  step = "打开会话页";
  await page.goto(`${app}/manage?token=${token}`, { waitUntil: "load" });
  await pause(page, 1000);
  await lib.openChat(page, inst);
  step = "发消息";
  const before = fs.existsSync(path.join(work, "logs", "mock-requests.jsonl")) ? fs.readFileSync(path.join(work, "logs", "mock-requests.jsonl"), "utf8").split("\n").length : 0;
  await lib.send(page, "你好");
  const answered = await lib.waitForText(page, /我是这个工作区的 Agent/, 30000);
  check(answered, "对话走通：回答来自内网地址上的模型服务");
  await pause(page, 1500);
  await page.screenshot({ path: path.join(shots, "c1-6-chat-1440.png") });
  const log = fs.readFileSync(path.join(work, "logs", "mock-requests.jsonl"), "utf8").split("\n").slice(Math.max(0, before - 1)).filter(Boolean).map((line) => JSON.parse(line));
  check(log.some((entry) => entry.model === "demo-model" && (entry.users || []).some((u) => /你好/.test(u))), "模型服务的请求记录里有这一轮（model=demo-model）");
  await page.setViewportSize({ width: 390, height: 844 });
  await pause(page, 900);
  check(await noSideScroll(page), "手机宽度（390）下会话页没有横向滚动");
  await page.screenshot({ path: path.join(shots, "c1-7-chat-390.png") });
}

(async () => {
  const { chromium } = lib.findPlaywright();
  const browser = await chromium.launch();
  try {
    const context = await browser.newContext({ viewport: { width: 1440, height: 900 }, locale: "zh-CN" });
    const page = await context.newPage();
    page.setDefaultTimeout(10000);
    await page.goto(`${app}/manage?token=${token}`, { waitUntil: "load" });
    await pause(page, 1200);
    if (phase === "untrusted") await untrusted(page); else await trusted(page);
  } catch (error) {
    check(false, `${step ? `${step}：` : ""}${clean(String(error).split("\n")[0])}`);
    for (const p of (await browser.contexts()[0]?.pages()) || []) await p.screenshot({ path: path.join(shots, `c1-failed-${phase}-${Date.now()}.png`) }).catch(() => {});
  } finally {
    await browser.close();
  }
  console.log(`${phase}: ${failed ? `${failed} check(s) failed` : "all checks passed"}`);
  process.exit(failed ? 1 : 0);
})();
