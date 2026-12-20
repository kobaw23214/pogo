// Board 65 (first run with a company's own model), walked on the simulated
// intranet of intranet-model.sh and drawn at desktop and phone width. Run by
// that script's `shots` mode, in two halves; not on its own.
//
//   before-ca  single-user, the installation's placeholder is the default and
//              the company's CA is not mounted: the sign-in page, the first
//              visit, the line above the message box, the placeholder on the
//              models page, and the company's provider meeting its certificate.
//   with-ca    restarted with the CA but no key in the environment, an
//              ordinary account "member" beside the administrator: what the
//              member meets, the key pasted again (lost on the restart), the
//              models found in place, the placeholder taken out, and the
//              first visit and the message box once a model is connected.
//
// Pictures go to <workdir>/shots/65-*.png. Every value is a test value made by
// intranet-model.sh. Usage: node firstrun-shots.cjs <port-base> <workdir> before-ca|with-ca
const fs = require("fs");
const path = require("path");
const lib = require("./lib.cjs");

const [base, work, phase] = process.argv.slice(2);
if (!base || !work || !["before-ca", "with-ca"].includes(phase)) {
  console.error("usage: node firstrun-shots.cjs <port-base> <workdir> before-ca|with-ca");
  process.exit(1);
}
const app = `http://127.0.0.1:${Number(base) + 2}`;
const token = fs.readFileSync(path.join(work, "token.txt"), "utf8").trim();
const key = fs.readFileSync(path.join(work, "corp-key.txt"), "utf8").trim();
const shots = path.join(work, "shots");
fs.mkdirSync(shots, { recursive: true });
const PROVIDER = "公司模型";
// The placeholder the offline package ships (intranet-model.sh writes the same file).
const PLACEHOLDER = "intranet";
const PLACEHOLDER_MODEL = "intranet-model";
const BASE_URL = "https://llm.corp.internal:8443/v1";
const KEY_ENV = "CORP_LLM_KEY";
const DESKTOP = { width: 1440, height: 900 };
const PHONE = { width: 390, height: 844 };

let failed = 0;
function check(ok, what) { console.log(`${ok ? "ok  " : "FAIL"} ${what}`); if (!ok) failed += 1; }
const pause = (page, ms) => page.waitForTimeout(ms);
const visible = (locator) => locator.first().isVisible().catch(() => false);
const textIn = async (locator) => ((await locator.first().innerText().catch(() => "")) || "").replace(/\s+/g, " ").trim();
async function until(what, fn, ms = 15000) {
  const end = Date.now() + ms;
  while (Date.now() < end) { if (await fn()) return true; await new Promise((r) => setTimeout(r, 300)); }
  check(false, `${what} (waited ${ms / 1000} s)`);
  return false;
}
/** Error text without the instance's keys (they are in page addresses). */
const clean = (text) => String(text).split(token).join("<token>");
/** How far the page scrolls sideways: 0 is none. */
const sideways = (page) => page.evaluate(() => {
  const root = document.scrollingElement || document.documentElement;
  return Math.max(0, root.scrollWidth - root.clientWidth);
});

/** One picture at each width: the desktop one first, then the same page at a
 *  phone's width, which must not scroll sideways. The Studio scrolls inside
 *  its main column, so a page longer than the window is scrolled to what the
 *  picture is of (`before`) rather than drawn whole. */
async function both(page, name, { before } = {}) {
  await page.setViewportSize(DESKTOP);
  await pause(page, 700);
  if (before) await before(page, "desktop");
  await page.screenshot({ path: path.join(shots, `${name}-1440.png`) });
  await page.setViewportSize(PHONE);
  await pause(page, 900);
  if (before) await before(page, "phone");
  await page.screenshot({ path: path.join(shots, `${name}-390.png`) });
  check((await sideways(page)) === 0, `${name}：手机宽度（390）下没有横向滚动`);
  await page.setViewportSize(DESKTOP);
  await pause(page, 600);
}

/** The account's own assistant ("我的助理"), opened the way the sidebar does. */
async function openAssistant(page) {
  await page.setViewportSize(DESKTOP);
  await page.goto(`${app}/manage`, { waitUntil: "load" });
  await pause(page, 1500);
  await page.getByTestId("my-assistant").click();
  await until("我的助理的输入框", () => visible(lib.composer(page)), 15000);
  await pause(page, 1500);
}

async function signedIn(browser, bearer) {
  const context = await browser.newContext({ viewport: DESKTOP, locale: "zh-CN" });
  const page = await context.newPage();
  page.setDefaultTimeout(10000);
  // The key is kept per tab: the page is opened with it first.
  await page.goto(`${app}/manage?token=${bearer}`, { waitUntil: "load" });
  await pause(page, 1500);
  return page;
}

const panelOf = (page, name) => page.locator(".provider").filter({ has: page.getByRole("button", { name: new RegExp(`^${name}`) }) });
async function openPanel(page, name) {
  const row = panelOf(page, name).getByRole("button", { name: new RegExp(`^${name}`) }).first();
  if ((await row.getAttribute("aria-expanded")) !== "true") { await row.click(); await pause(page, 600); }
  return panelOf(page, name);
}
async function save(page) {
  await page.getByRole("button", { name: "保存", exact: true }).click();
  await until("保存完（“还没保存”消失）", async () => !(await visible(page.getByText(/处修改还没保存/))), 10000);
  await pause(page, 600);
}
/** What the message box holds, whichever editor it is. */
const draft = (page) => page.evaluate(() => {
  const el = document.querySelector(".input-card textarea, .input-card [contenteditable=true]");
  return el ? (el.value ?? el.textContent ?? "") : "";
});
const providersFile = () => JSON.parse(fs.readFileSync(path.join(work, "home", ".pogo", "providers.json"), "utf8"));

// ── before the company's CA is mounted ────────────────────────────────────────

async function signInPage(browser) {
  const context = await browser.newContext({ viewport: DESKTOP, locale: "zh-CN" });
  const page = await context.newPage();
  page.setDefaultTimeout(10000);
  await page.goto(`${app}/manage`, { waitUntil: "load" });
  await pause(page, 1500);
  const source = await textIn(page.locator("#studio-login-source"));
  check(/init\/admin-credentials\.txt/.test(source), `登录页说密钥在哪里：“${source}”`);
  await both(page, "65-1-login");
  const field = page.getByLabel("访问密钥", { exact: true });
  await field.fill("this-is-not-the-key");
  await page.getByRole("button", { name: "进入工作空间", exact: true }).click();
  await until("密钥不对的那一句", () => visible(page.locator("#studio-login-problem")), 8000);
  const problem = await textIn(page.locator("#studio-login-problem"));
  check(/这个密钥不对/.test(problem) && /init\/admin-credentials\.txt/.test(problem), `密钥不对：那一句换成可能的原因：“${problem}”`);
  check((await field.inputValue()) === "this-is-not-the-key", "输入的内容留着");
  check(await page.evaluate(() => document.activeElement?.tagName === "INPUT" && (document.activeElement.getAttribute("aria-describedby") || "").includes("studio-login-problem")), "焦点回到输入框，那一句连在它上面");
  await both(page, "65-1-login-wrong");
  await context.close();
}

async function beforeCA(browser) {
  await signInPage(browser);
  const page = await signedIn(browser, token);

  // The first visit: one thing to do first, connect the company's model.
  await until("首页清单", () => visible(page.getByTestId("first-steps")), 10000);
  const steps = await textIn(page.getByTestId("first-steps"));
  check(/连接公司的模型/.test(steps) && /只有管理员看得到/.test(steps) && /占位模型，发不出消息/.test(steps), `清单第一步是“连接公司的模型”，说清是占位模型：“${steps.slice(0, 120)}”`);
  await both(page, "65-2-home-admin");

  // The message box: an amber line above it, send off, the draft kept.
  await openAssistant(page);
  await until("输入框上方的说明条", () => visible(page.getByTestId("model-missing")), 10000);
  const bar = await textIn(page.getByTestId("model-missing"));
  check(/还没连接模型/.test(bar) && /去连接模型/.test(bar), `说明条：“${bar}”`);
  await lib.composer(page).click();
  await page.keyboard.type("帮我看看这个仓库的构建为什么失败", { delay: 5 });
  const send = page.locator(".send-btn").first();
  check(await send.isDisabled(), "发送按钮灰着");
  check((await send.getAttribute("aria-label")) === "发送（还没连接模型）", "发送按钮的名字说明原因");
  await page.keyboard.press("Enter");
  await pause(page, 800);
  check(/构建为什么失败/.test(await draft(page)), "按回车也不发，草稿留着");
  await both(page, "65-3-composer-admin");
  await page.getByTestId("model-missing-connect").first().click();
  await until("“去连接模型”到模型页", async () => page.url().endsWith("/manage/models"), 8000);

  // The placeholder on the models page.
  await pause(page, 1500);
  const placeholder = await openPanel(page, PLACEHOLDER);
  const row = await textIn(placeholder.locator(".cfg-row"));
  check(/占位/.test(row) && /安装包带来的，发不出消息/.test(row), `占位的接口单独标出：“${row}”`);
  check(await visible(placeholder.getByTestId("provider-placeholder")), "展开说明它为什么在这里");
  check(!(await visible(placeholder.getByRole("button", { name: "测试连接" }))), "占位的接口不测连接");
  await both(page, "65-4-models-placeholder");

  // The company's provider, from the placeholder's own button; its certificate is not trusted yet.
  await placeholder.getByTestId("provider-placeholder-add").click();
  await pause(page, 700);
  const fresh = page.locator(".provider").last();
  await fresh.getByLabel("名称", { exact: true }).fill(PROVIDER);
  await fresh.getByLabel("接口地址", { exact: true }).fill(BASE_URL);
  await fresh.getByLabel("密钥", { exact: true }).fill(key);
  await fresh.getByLabel("重启以后从哪里读密钥", { exact: true }).fill(KEY_ENV);
  const panel = panelOf(page, PROVIDER);
  await panel.getByRole("button", { name: "测试连接", exact: true }).click();
  await until("测试连接有结果", async () => (await textIn(panel.locator(".provider__verdict"))).length > 0, 20000);
  const verdict = await textIn(panel.locator(".provider__verdict"));
  check(/连不上：公司自己签的证书，这台服务器还不认/.test(verdict), `证书不认，说是哪种：“${verdict}”`);
  const help = await textIn(panel.getByTestId("provider-cert-help"));
  check(/init\/ca\//.test(help) && /bash deploy\.sh restart/.test(help) && /不要跳过证书校验/.test(help), "展开三步：要什么、放哪、怎么重启，不教人跳过校验");
  check(/依赖代理连仓库、Agent 跑的命令、浏览器面板也都认/.test(help), "说明放进 init/ca/ 的证书，依赖代理、Agent 的命令、浏览器面板也都认");
  check((await panel.locator(".provider__help-steps li").count()) === 3, "三步是有序列表");
  await both(page, "65-5-models-cert", { before: async (p) => { await panel.getByTestId("provider-cert-help").scrollIntoViewIfNeeded(); await pause(p, 300); } });
  await save(page);
  const saved = providersFile().providers[PROVIDER];
  check(!!saved && saved.key_env === KEY_ENV && !JSON.stringify(providersFile()).includes(key), "接口存进 providers.json（只有变量名，没有密钥）");
  check(providersFile().providers[PLACEHOLDER]?.placeholder === true, "占位的接口原样留着 placeholder");
}

// ── after the restart: CA mounted, the key nowhere but the page ───────────────

async function withCA(browser) {
  // An ordinary account first: it is told whom to ask.
  const memberToken = fs.readFileSync(path.join(work, "accounts", "member.token"), "utf8").trim();
  const member = await signedIn(browser, memberToken);
  await until("普通账号的卡片", () => visible(member.getByTestId("first-steps-blocked")), 10000);
  const blocked = await textIn(member.getByTestId("first-steps-blocked"));
  check(/请管理员先在“模型”里连一个/.test(blocked), `普通账号：不放清单，说该找谁：“${blocked}”`);
  await both(member, "65-6-home-member");
  await openAssistant(member);
  await until("普通账号的说明条", () => visible(member.getByTestId("model-missing")), 10000);
  const memberBar = await textIn(member.getByTestId("model-missing"));
  check(/请管理员先在“模型”里连一个/.test(memberBar) && !(await visible(member.getByTestId("model-missing-connect"))), `普通账号的说明条只说找管理员：“${memberBar}”`);
  await both(member, "65-6-composer-member");
  await member.context().close();

  // The administrator: the key pasted before the restart is gone.
  const page = await signedIn(browser, token);
  await page.goto(`${app}/manage/models`, { waitUntil: "load" });
  await pause(page, 1800);
  const panel = await openPanel(page, PROVIDER);
  await panel.getByLabel("密钥", { exact: true }).fill(key);
  await panel.getByRole("button", { name: "测试连接", exact: true }).click();
  await until("连接正常", async () => /连接正常，找到 3 个模型/.test(await textIn(panel.locator(".provider__verdict"))), 20000);
  const list = panel.getByTestId("provider-tested-model-list");
  check(await visible(list), "找到的模型就地列出，一行一个“添加”");
  const listed = await textIn(list);
  check(/bge-m3/.test(listed) && /向量，对话用不了/.test(listed), `向量模型写明对话用不了：“${listed.slice(0, 160)}”`);
  await until("服务器上的变量是空的", () => visible(panel.getByTestId("provider-key-lost")), 8000);
  const lost = await textIn(panel.getByTestId("provider-key-lost"));
  check(/服务器上的 CORP_LLM_KEY 现在是空的/.test(lost) && /deploy\.env/.test(lost) && !lost.includes(key), `琥珀色一条：只说空不空、写到哪里、怎么重启：“${lost}”`);
  const described = await panel.getByLabel("密钥", { exact: true }).getAttribute("aria-describedby");
  const lostId = await panel.getByTestId("provider-key-lost").getAttribute("id");
  check(!!described && !!lostId && described.split(" ").includes(lostId), "这条说明用 aria-describedby 连在密钥输入框上");
  await list.getByRole("button", { name: "添加 qwen3-72b-instruct", exact: true }).click();
  await pause(page, 400);
  await list.getByRole("button", { name: "添加 qwen3-32b", exact: true }).click();
  await pause(page, 400);
  check(/已添加/.test(await textIn(list)), "添加以后那一行写“已添加”");
  await both(page, "65-7-models-ok", { before: async (p) => { await list.scrollIntoViewIfNeeded(); await pause(p, 300); } });

  // The company's model the default; the placeholder and its model out; saved.
  const table = page.getByRole("table", { name: "模型列表" });
  await table.getByRole("row", { name: /qwen3-72b-instruct/ }).getByRole("button", { name: "设为默认" }).click();
  await pause(page, 400);
  await page.getByRole("button", { name: `${PLACEHOLDER_MODEL} 的更多操作` }).click();
  await pause(page, 400);
  await page.getByRole("menuitem", { name: "删除" }).click();
  await pause(page, 500);
  const placeholder = await openPanel(page, PLACEHOLDER);
  await placeholder.getByRole("button", { name: "删除这个接口" }).click();
  await pause(page, 500);
  await save(page);
  // The assistant opened on the placeholder moved with the save: nothing left unsynced to warn about.
  check(await visible(page.getByText("已保存，即时生效", { exact: true })), "存完一条轻提示“已保存，即时生效”，没有别的提示");
  const file = providersFile();
  check(file.default === "qwen3-72b-instruct" && !file.providers[PLACEHOLDER] && Object.keys(file.providers).length === 1, "默认模型换成公司的，占位的删除了");
  check(!JSON.stringify(file).includes(key), "密钥没有写进 providers.json");
  await both(page, "65-8-models-done");

  // The first visit and the message box, once a model is connected.
  await page.goto(`${app}/manage`, { waitUntil: "load" });
  await pause(page, 1800);
  const steps = await textIn(page.getByTestId("first-steps"));
  check(/公司模型 已经连上，默认用 qwen3-72b-instruct/.test(steps) && /3 步，做完了 1 步/.test(steps), `首页清单第一步打勾：“${steps.slice(0, 120)}”`);
  await both(page, "65-9-home-done");
  await openAssistant(page);
  check(!(await visible(page.getByTestId("model-missing"))), "接上以后输入框上方没有说明条");
  await lib.composer(page).click();
  await page.keyboard.type("帮我看看这个仓库的构建为什么失败", { delay: 5 });
  check(!(await page.locator(".send-btn").first().isDisabled()), "发送按钮可以按");
  await both(page, "65-9-composer-ready");

  // And it answers. This assistant was first opened on the placeholder; the
  // save that took the placeholder away moved it to the company's model.
  const mockLog = path.join(work, "logs", "mock-requests.jsonl");
  const before = fs.existsSync(mockLog) ? fs.readFileSync(mockLog, "utf8").split("\n").filter(Boolean).length : 0;
  await lib.composer(page).click();
  await page.keyboard.press(process.platform === "darwin" ? "Meta+A" : "Control+A");
  await page.keyboard.press("Backspace");
  await page.keyboard.type("你好", { delay: 5 });
  await page.keyboard.press("Enter");
  // The scripted model answers the assistant in its own way: it hands the
  // greeting to a new conversation.
  check(await lib.waitForText(page, /我把这件事交给一个新会话去做|我是这个工作区的 Agent/, 30000), "占位时打开的“我的助理”，接上公司模型以后回答了");
  const asked = fs.existsSync(mockLog) ? fs.readFileSync(mockLog, "utf8").split("\n").filter(Boolean).slice(before).map((line) => JSON.parse(line)) : [];
  check(asked.some((entry) => entry.model === "qwen3-72b-instruct"), "模型服务收到的请求用的是 qwen3-72b-instruct");
}

(async () => {
  const { chromium } = lib.findPlaywright();
  const browser = await chromium.launch();
  try {
    if (phase === "before-ca") await beforeCA(browser); else await withCA(browser);
  } catch (error) {
    check(false, clean(String(error).split("\n")[0]));
    for (const context of browser.contexts()) {
      for (const p of context.pages()) await p.screenshot({ path: path.join(shots, `65-failed-${phase}-${Date.now()}.png`), fullPage: true }).catch(() => {});
    }
  } finally {
    await browser.close();
  }
  console.log(`${phase}: ${failed ? `${failed} check(s) failed` : "all checks passed"}`);
  process.exit(failed ? 1 : 0);
})();
