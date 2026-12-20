// Account mode: what only exists with accounts — each account's Agents are
// its own, and group conversations. Needs a second trial instance started
// with `up.sh <base> <workdir> --accounts alice,bob` (e2e.sh starts one), passed
// as `--accounts <base>:<workdir>`.
//
// The account-mode trial scripts (accounts.cjs, rooms.cjs, lib.instance with
// an account) come from the ui-rooms-assistant lane; until they are merged
// these cases are skipped and say so.
const fs = require("fs");
const path = require("path");
const crypto = require("crypto");
const { sleep, visible, composer, api } = require("./page.cjs");

const TRIAL = path.resolve(__dirname, "..");
const lib = require("../lib.cjs");

function missing(inst, run) {
  if (!fs.existsSync(path.join(TRIAL, "accounts.cjs")) || !fs.existsSync(path.join(TRIAL, "rooms.cjs")) || lib.instance.length < 3) {
    return "账号模式的试用脚本（accounts.cjs、rooms.cjs，up.sh --accounts）在 ui-rooms-assistant 泳道的分支上，还没合并进来；合并之后这一组自动跑。";
  }
  // The main instance itself may have been started with --accounts.
  if (!run.accounts && lib.accounts && lib.accounts(inst.work).length >= 2) run.accounts = { base: inst.base, work: inst.work };
  const where = run.accounts;
  if (!where) return "没有账号模式的实例：用 e2e.sh 跑会自动起一个，或者加 --accounts <端口基数>:<工作目录>（那个实例要用 up.sh … --accounts alice,bob 起）。";
  if (lib.accounts(where.work).length < 2) return `${where.work} 不是用 --accounts 起的实例（要两个账号）。`;
  return null;
}

/** The two test accounts of the account-mode instance, as instances of their own. */
function people(t) {
  const where = t.accounts;
  const [a, b] = lib.accounts(where.work);
  return { where, a: lib.instance(where.base, where.work, a), b: lib.instance(where.base, where.work, b) };
}

const cases = [];
const test = (name, title, run, opts = {}) => cases.push({ name, title, run, skip: missing, noSignIn: true, ...opts });

test("accounts-agents", "两个账号各自的 Agent 互相看不到", async (t) => {
  const { a, b } = people(t);
  const name = `走查 ${a.account} 的 Agent ${crypto.randomBytes(2).toString("hex")}`;
  const made = await api(a, "POST", "/api/manage/agents", {
    name, description: "e2e 走查建的，跑完删掉。", instructions: "简短回答。", model: "demo-model", status: "ready", color: "indigo", icon: "spark", category: "general",
  });
  const id = (made.agent || made).id;
  let removed = false;
  t.after(() => removed ? undefined : lib.removeAgent(a, id).catch(() => {}));
  const list = async (who) => { const body = await api(who, "GET", "/api/manage/agents"); return (Array.isArray(body) ? body : body.agents || body.items || []).map((x) => x.id); };
  t.check((await list(a)).includes(id), `${a.account} 的列表里有自己的 Agent`);
  t.check(!(await list(b)).includes(id), `${b.account} 的列表里没有 ${a.account} 的 Agent`);
  // Give B the valid deletion key. A missing credential must not make this ownership check pass.
  const status = await lib.removeAgent(b, id).catch((error) => error.status);
  t.check(status === 404, `${b.account} 有专用删除密钥也看不到、删不了 ${a.account} 的 Agent（${status}）`);
  t.step("两个人的页面");
  const pageA = await t.newPage({ token: a.token, app: a.app });
  const pageB = await t.newPage({ token: b.token, app: b.app });
  await t.until(`${a.account} 的页面上有这个 Agent`, () => visible(pageA.getByText(name, { exact: true })), 15000)
    .then(() => t.check(true, `${a.account} 的 Studio 里看得到`), () => t.check(false, `${a.account} 的 Studio 里看得到`));
  await t.until(`${b.account} 的 Studio 打开`, () => visible(pageB.getByRole("button", { name: /^我的 Agent/ })), 15000);
  await sleep(800);
  t.check(!(await visible(pageB.getByText(name, { exact: true }))), `${b.account} 的 Studio 里看不到`);

  t.step("登录密码不能删除，专用密钥可以");
  const card = pageA.locator(`article[data-agent-id="${id}"]`);
  await card.hover();
  await card.getByRole("button", { name: /更多/ }).click();
  await pageA.getByRole("menuitem", { name: "删除", exact: true }).click();
  const dialog = pageA.locator("dialog.delete-dialog");
  const password = fs.readFileSync(path.join(a.work, "accounts", `${a.account}.password`), "utf8").trim();
  const input = dialog.getByTestId("remove-agent-credential");
  await input.fill(password).catch(() => { throw new Error("没能输入测试密码"); });
  await dialog.getByTestId("remove-agent-confirm").click();
  await t.until("登录密码无法确认删除", () => visible(dialog.getByTestId("remove-agent-credential-error")), 5000);
  t.must((await list(a)).includes(id) && await input.inputValue() === "", "密码被拒绝，Agent 仍在，输入框已清空");
  await lib.confirmAgentRemoval(dialog, a);
  await t.until("密钥确认后弹窗和临时 Agent 卡片消失", async () => !await visible(dialog) && !await visible(card), 10000);
  removed = !(await list(a)).includes(id);
  t.must(removed, "用专用删除密钥确认后才删除");
});

test("accounts-signin", "账号模式的登录：账号密码错了说明原因，对了进入自己的工作空间", async (t) => {
  const { where, a } = people(t);
  // A test password for this throwaway account, made and kept by accounts.cjs.
  const passwordFile = path.join(where.work, "accounts", `${a.account}.password`);
  t.must(fs.existsSync(passwordFile), "accounts.cjs 留下了测试账号的密码");
  const password = fs.readFileSync(passwordFile, "utf8").trim();
  const page = await t.newPage();
  await page.goto(`${a.app}/manage`, { waitUntil: "load" });
  const heading = page.getByRole("heading", { name: /回到你的\s*工作空间/ });
  await t.until("落地页或登录框", async () => (await visible(heading)) || (await visible(page.getByRole("button", { name: /^进入工作空间/ }))), 15000);
  if (!(await visible(heading))) await page.getByRole("button", { name: /^进入工作空间/ }).first().click();
  await t.until("登录框出现", () => visible(heading), 10000);
  const door = page.getByRole("dialog").filter({ has: heading });
  const byAccount = door.getByRole("button", { name: "账号密码", exact: true });
  if (await visible(byAccount)) await byAccount.click();
  const user = door.getByRole("textbox", { name: /^账号/ });
  const secret = door.getByLabel(/^密码/);
  t.must(await visible(user), "登录框里有账号和密码");
  const enter = door.getByRole("button", { name: "进入工作空间", exact: true }).last();
  t.step("错的密码");
  await user.fill(a.account);
  await secret.fill(`wrong-${crypto.randomBytes(4).toString("hex")}`);
  await enter.click();
  await t.until("说明为什么进不去", async () => /账号或密码不对/.test(await page.evaluate(() => document.body.innerText)), 10000)
    .then(() => t.check(true, "错的密码：说“账号或密码不对”，并说怎么办"), () => t.check(false, "错的密码：说“账号或密码不对”，并说怎么办"));
  t.step("对的密码，按回车");
  await secret.fill(password);
  // Enter, as most people do it: the last input is then a key, which is when
  // a ring would be drawn on the title the page puts focus on (walk of
  // 2026-11-15, item 1).
  await secret.press("Enter");
  await t.until("进入 Studio", () => visible(page.getByRole("button", { name: /^我的 Agent/ })), 15000)
    .then(() => t.check(true, "对的密码进入工作空间"), () => t.check(false, "对的密码进入工作空间"));
  t.check((await page.evaluate(() => document.body.innerText)).includes(a.account), `页面上是 ${a.account} 的工作空间`);
  // Signed in without a reload, the card that had focus is gone: focus goes
  // to the page's heading, where the skip link would put it.
  await t.until("焦点到了页面的标题", () => page.evaluate(() => document.activeElement?.matches(".studio main.page h1, .studio main.page")), 6000)
    .then(() => t.check(true, "进入以后焦点在页面的一级标题上，没有掉在页面上"), async () => t.check(false, `进入以后焦点在页面的一级标题上（实际：${await page.evaluate(() => document.activeElement === document.body ? "页面" : document.activeElement?.outerHTML.slice(0, 80))}）`));
  const ring = await page.evaluate(() => { const el = document.activeElement; return el instanceof HTMLElement && el.matches(".studio main.page h1, .studio main.page") ? getComputedStyle(el).outlineStyle : null; });
  t.check(ring === "none", `页面放到标题上的焦点不画焦点环（${ring ?? "焦点不在标题上"}）`);
});

// Walk of 2026-11-15, items 38 and 40: what an ordinary account's skills page
// says it can do, and where "change my password" is looked for first.
test("accounts-ordinary-pages", "普通账号：技能页第一句按它能做的事写；账号菜单第一项是“我的账号”", async (t) => {
  const { a } = people(t);
  const page = await t.newPage({ token: a.token, app: a.app });
  await page.goto(`${a.app}/manage/skills`, { waitUntil: "load" });
  const note = page.locator(".studio-head__note").first();
  await t.until("技能页的第一句", async () => (await note.innerText().catch(() => "")).trim(), 15000).catch(() => {});
  const said = (await note.innerText().catch(() => "")).trim();
  t.check(!/上传/.test(said) && /可以用的技能/.test(said), `技能页不说“上传”，说能用哪些技能、怎么给 Agent 加（${said}）`);
  await page.goto(`${a.app}/manage`, { waitUntil: "load" });
  await t.until("Studio 打开", () => visible(page.getByRole("button", { name: /^我的 Agent/ })), 15000);
  await page.getByTestId("account-menu").click();
  const items = page.getByRole("menuitem");
  await t.until("账号菜单打开", () => visible(items.first()), 5000).catch(() => {});
  const first = (await items.first().innerText().catch(() => "")).trim();
  t.check(first === "我的账号", `账号菜单第一项是“我的账号”（${first}）`);
  await items.first().click();
  await t.until("进入我的账号", () => page.url().endsWith("/manage/me"), 10000)
    .then(() => t.check(true, "点它进入“我的账号”"), () => t.check(false, "点它进入“我的账号”"));
});

// Walkthrough #28: the conversation page asks for its Agent's workflow status
// on every open. In account mode the deployment's own key signs in as the
// default admin, whose row the trial's users file does not have, and that read
// was refused (403 "当前账号不可用") while everything else let it in.
test("accounts-chat-quiet", "账号模式下打开会话页：管理员（部署的钥匙）和普通账号，页面自己发的请求都没有被拒", async (t) => {
  const { where, a } = people(t);
  const operator = lib.instance(where.base, where.work);
  // The sample Agent is the operator's; the ordinary account opens one of its own.
  const made = await api(a, "POST", "/api/manage/agents", {
    name: `走查 ${a.account} 的会话页 ${crypto.randomBytes(2).toString("hex")}`, description: "e2e 走查建的，跑完删掉。", instructions: "简短回答。", model: "demo-model", status: "ready", color: "indigo", icon: "spark", category: "general",
  });
  const id = (made.agent || made).id;
  t.after(() => lib.removeAgent(a, id).catch(() => {}));
  for (const [who, inst, chat] of [["管理员（部署的钥匙）", operator, operator.chat], [a.account, a, `${a.app}/manage/agents/${id}/chat`]]) {
    t.step(`${who} 的会话页`);
    const page = await t.newPage({ token: inst.token, app: inst.app });
    const refused = [];
    page.on("response", (res) => {
      const where = new URL(res.url()).pathname;
      // The trial has no runner for managed websites: that one answers 503 by design.
      if (res.status() >= 400 && where.startsWith("/api/") && !/\/(web-services|web-units)$/.test(where)) refused.push(`${res.status()} ${res.request().method()} ${where.replace(/\/(sessions|apps)\/[^/]+/, "/$1/…")}`);
    });
    const status = page.waitForResponse((res) => /\/agent-workflows\/read$/.test(new URL(res.url()).pathname), { timeout: 20000 }).catch(() => null);
    await page.goto(chat, { waitUntil: "load" });
    const answer = await status;
    t.check(answer && answer.status() === 200, `${who}：会话页问这个 Agent 的工作流状态，服务端回 200（${answer ? answer.status() : "页面没有问"}）`);
    await sleep(2500);
    t.check(refused.length === 0, `${who}：打开会话页没有被拒的请求（${refused.join("、") || "无"}）`);
  }
});

test("accounts-room", "群聊：发一句话对方看得到，@ 提及成员，撤回后两边都只剩“撤回了一条消息”", async (t) => {
  const rooms = require("../rooms.cjs");
  const { where, a, b } = people(t);
  const title = `走查群 ${crypto.randomBytes(2).toString("hex")}`;
  const room = await rooms.makeRoom(where.base, where.work, title);
  t.after(() => api(a, "DELETE", `/api/sessions/${room.session_id}`).catch(() => {}));
  const pageOf = async (who) => (await rooms.roomFor(who, title)).page;
  const tag = crypto.randomBytes(2).toString("hex");
  const line = `大家好，我是 ${a.account}（${tag}）`;
  t.step(`${a.account} 发一句`);
  const pageA = await t.newPage({ token: a.token, app: a.app });
  await pageA.goto(await pageOf(a), { waitUntil: "load" });
  const box = await t.until("群聊的输入框", async () => { const c = await composer(pageA); return (await c.isVisible()) ? c : null; }, 15000);
  await box.fill(line);
  await pageA.keyboard.press("Enter");
  await t.until(`${a.account} 自己的页面上有这句`, async () => (await pageA.evaluate(() => document.body.innerText)).includes(line), 10000)
    .then(() => t.check(true, "发出去的话出现在自己的页面上"), () => t.check(false, "发出去的话出现在自己的页面上"));
  t.step(`${b.account} 看`);
  const pageB = await t.newPage({ token: b.token, app: b.app });
  await pageB.goto(await pageOf(b), { waitUntil: "load" });
  const bText = () => pageB.evaluate(() => document.body.innerText);
  await t.until(`${b.account} 的页面上有这句`, async () => (await bText()).includes(line), 15000)
    .then(() => t.check(true, `${b.account} 的页面上看得到`), () => t.check(false, `${b.account} 的页面上看得到`));

  t.step("@ 提及");
  const input = await composer(pageA);
  await input.click();
  await pageA.keyboard.type("@");
  const menu = pageA.getByRole("listbox");
  await t.until("@ 菜单出现", () => visible(menu), 5000).catch(() => {});
  const menuText = await menu.innerText().catch(() => "");
  t.check(/我的 Agent/.test(menuText) && /成员/.test(menuText) && menuText.includes(b.account), `@ 菜单分组列出 Agent 和成员（含 ${b.account}）`);
  // The member, not the member's Agent: the option that names them without "Agent".
  const member = menu.getByRole("option").filter({ hasText: b.account }).filter({ hasNotText: /Agent/ }).first();
  if (await visible(member)) await member.click(); else await pageA.keyboard.press("Escape");
  await pageA.keyboard.type(` 看一下（${tag}）`);
  await pageA.keyboard.press("Enter");
  await t.until(`${b.account} 看到提到自己的这句`, async () => new RegExp(`@${b.account}[\\s\\S]{0,4}看一下（${tag}）`).test(await bText()), 15000)
    .then(() => t.check(true, `@${b.account} 的那句，${b.account} 的页面上看得到`), () => t.check(false, `@${b.account} 的那句，${b.account} 的页面上看得到`));

  t.step("撤回");
  await pageA.getByText(line).last().hover();
  const recall = pageA.getByTestId("room-recall").first();
  await t.until("“撤回”出现", () => visible(recall), 5000).catch(() => {});
  t.must(await visible(recall), "自己的话悬停时有“撤回”");
  // The first recall button belongs to the first line, the one hovered.
  await pageA.getByText(line).last().locator("xpath=ancestor::*[.//*[@data-testid='room-recall']][1]").getByTestId("room-recall").first().click();
  await t.until("撤回之后", async () => !(await pageA.evaluate(() => document.body.innerText)).includes(line), 8000).catch(() => {});
  const aAfter = await pageA.evaluate(() => document.body.innerText);
  t.check(!aAfter.includes(line) && /你撤回了一条消息/.test(aAfter), "自己的页面上原话没了，写着“你撤回了一条消息”");
  await t.until(`${b.account} 那边也撤回了`, async () => !(await bText()).includes(line), 10000).catch(() => {});
  const bAfter = await bText();
  t.check(!bAfter.includes(line) && new RegExp(`${a.account} 撤回了一条消息`).test(bAfter), `${b.account} 的页面上原话也没了，写着“${a.account} 撤回了一条消息”`);
}, { timeout: 90000 });

test("accounts-room-peer-gate", "群聊里别人的 Agent 等我确认：确认卡就在群聊页上，点“允许”它接着做完", async (t) => {
  const rooms = require("../rooms.cjs");
  const { where, a, b } = people(t);
  const title = `确认群 ${crypto.randomBytes(2).toString("hex")}`;
  const room = await rooms.makeRoom(where.base, where.work, title);
  const peer = rooms.sessionOf(room, b.account);
  t.after(async () => {
    await api(b, "POST", `/api/sessions/${peer}/control`, { action: "cancel" }).catch(() => {});
    await sleep(600);
    await api(a, "DELETE", `/api/sessions/${room.session_id}`).catch(() => {});
  });
  const pageA = await t.newPage({ token: a.token, app: a.app });
  await pageA.goto((await rooms.roomFor(a, title)).page, { waitUntil: "load" });
  await t.until("群聊的输入框", async () => (await composer(pageA)).isVisible(), 15000);
  // Another group chat can be started from here: the row stands where "新会话" does elsewhere,
  // and its dialog opens with the name field ready to type in.
  const newRoom = pageA.locator('[data-testid="sidebar-new-room"]');
  if (t.check(await visible(newRoom), "群聊页侧栏顶上有“新建群聊”")) {
    await newRoom.click();
    await t.until("新建群聊的对话框", () => visible(pageA.locator("#room-create-title")), 5000).catch(() => {});
    await sleep(500);
    t.check(await pageA.evaluate(() => document.activeElement?.id === "room-create-title"), "对话框打开后焦点在群名称里");
    await pageA.keyboard.press("Escape");
    await t.until("对话框关掉", async () => !(await visible(pageA.locator("#room-create-title"))), 5000).catch(() => {});
  }
  // What the page's announcers say from here on (a screen reader hears them).
  await pageA.evaluate(() => {
    window.__e2eSaid = [];
    for (const el of document.querySelectorAll("[data-announcer]")) {
      new MutationObserver(() => { const text = (el.textContent || "").trim(); if (text) window.__e2eSaid.push({ how: el.dataset.announcer, text }); }).observe(el, { childList: true, characterData: true, subtree: true });
    }
  });
  t.step(`${a.account} 请 ${b.account} 的 Agent 汇总周报`);
  // Writing weekly.md waits for whoever asked: here, a.
  await rooms.ask(a, room, "帮我汇总一下这周的周报", b.account);
  // Named after the other Agent ("<名字> 等你确认"); the page's own card is plain "等你确认".
  const card = pageA.getByRole("region", { name: /\S\s*等你确认$/ }).filter({ has: pageA.locator('[data-gate-answer="allow"]') }).first();
  await t.until("就地的确认卡出现", () => visible(card), 30000)
    .then(() => t.check(true, `${b.account} 的 Agent 要写文件时，确认卡就在 ${a.account} 的群聊页上`), () => t.check(false, `${b.account} 的 Agent 要写文件时，确认卡就在 ${a.account} 的群聊页上`));
  await sleep(1000);
  const text = await card.innerText().catch(() => "");
  t.check(/weekly\.md/.test(text), "卡上写着要写的文件 weekly.md");
  t.check(!/以后都允许|不再问/.test(text), "群里每次都单独确认：卡上不给“以后都允许”“不再问”");
  const heard = (await pageA.evaluate(() => window.__e2eSaid.slice())).filter((l) => /等你确认$/.test(l.text));
  t.check(heard.length === 1 && heard[0].how === "assertive", `读屏马上听到一次“<名字> 等你确认”（${heard.map((l) => `${l.how}：${l.text}`).join("、") || "没听到"}）`);
  const here = pageA.url();
  await card.locator('[data-gate-answer="allow"]').first().click().catch(() => {});
  await t.until("卡片收起", async () => !(await visible(card)), 10000)
    .then(() => t.check(true, "点“允许”后卡片收起"), () => t.check(false, "点“允许”后卡片收起"));
  t.check(pageA.url() === here, "没有离开群聊页");
  await t.until("它接着做完", async () => /周报的要点我记在了共享文件夹/.test(await pageA.evaluate(() => document.body.innerText)), 30000)
    .then(() => t.check(true, "它接着写完文件，在群里答完"), () => t.check(false, "它接着写完文件，在群里答完"));
}, {
  timeout: 90000,
  skip: async (inst, run) => missing(inst, run)
    || (!fs.existsSync(path.join(TRIAL, "../../web/ui/src/components/rooms/RoomPeerGate.vue")) ? "等 ui-rooms-assistant 的 90fc735f（在群聊页上就地确认别人的 Agent）合进来" : ""),
});

// Walkthrough #37: another member's Agent asks the viewer a question on the
// room page (RoomPeerQuestion). A screen reader hears who asks and what, once,
// at once, and not the composer card's "Shift+Tab" keys, which do not lead to
// a card that sits under that Agent's line.
test("accounts-room-peer-question", "群聊里别人的 Agent 问我问题：读屏马上听到一次“<名字> 在问你：<问题>”，不报按键", async (t) => {
  const rooms = require("../rooms.cjs");
  const { where, a, b } = people(t);
  const title = `提问群 ${crypto.randomBytes(2).toString("hex")}`;
  const room = await rooms.makeRoom(where.base, where.work, title);
  const peer = rooms.sessionOf(room, b.account);
  t.after(async () => {
    await api(b, "POST", `/api/sessions/${peer}/control`, { action: "cancel" }).catch(() => {});
    await sleep(600);
    await api(a, "DELETE", `/api/sessions/${room.session_id}`).catch(() => {});
  });
  const pageA = await t.newPage({ token: a.token, app: a.app });
  await pageA.goto((await rooms.roomFor(a, title)).page, { waitUntil: "load" });
  await t.until("群聊的输入框", async () => (await composer(pageA)).isVisible(), 15000);
  await pageA.evaluate(() => {
    window.__e2eSaid = [];
    for (const el of document.querySelectorAll("[data-announcer]")) {
      new MutationObserver(() => { const text = (el.textContent || "").trim(); if (text) window.__e2eSaid.push({ how: el.dataset.announcer, text }); }).observe(el, { childList: true, characterData: true, subtree: true });
    }
  });
  t.step(`${a.account} 请 ${b.account} 的 Agent 先向自己提问`);
  await rooms.ask(a, room, "先向我提问，问清楚范围再动手", b.account);
  const card = pageA.getByRole("region", { name: /\S\s*在问你$/ }).first();
  await t.until("就地的问题卡出现", () => visible(card), 30000)
    .then(() => t.check(true, `${b.account} 的 Agent 的问题卡就在 ${a.account} 的群聊页上`), () => t.check(false, `${b.account} 的 Agent 的问题卡就在 ${a.account} 的群聊页上`));
  await sleep(1500);
  const heard = (await pageA.evaluate(() => window.__e2eSaid.slice())).filter((l) => /在问你|等你回答/.test(l.text));
  t.check(heard.length === 1 && heard[0].how === "assertive" && /^\S.*在问你：\S/.test(heard[0].text), `读屏马上听到一次“<名字> 在问你：<问题>”（${heard.map((l) => `${l.how}：${l.text.slice(0, 40)}`).join("、") || "没听到"}）`);
  t.check(!heard.some((l) => /Shift\+Tab/.test(l.text)), "没有报会话页输入框的按键（Shift+Tab 在群里到不了这张卡）");
}, {
  timeout: 90000,
  skip: async (inst, run) => missing(inst, run),
});

test("accounts-room-follow", "群聊里别人的 Agent 回答时，停在底部的人跟到底部，往上翻了的人不被拉走", async (t) => {
  const rooms = require("../rooms.cjs");
  const { where, a, b } = people(t);
  const title = `跟随群 ${crypto.randomBytes(2).toString("hex")}`;
  // The sample conversation: enough lines to scroll, and the second member's
  // Agent left waiting for its owner's confirmation.
  const room = await rooms.seedRoom(where.base, where.work, title);
  t.after(async () => {
    for (const who of [a, b]) await api(who, "POST", `/api/sessions/${rooms.sessionOf(room, who.account)}/control`, { action: "cancel" }).catch(() => {});
    await sleep(600);
    await api(a, "DELETE", `/api/sessions/${room.session_id}`).catch(() => {});
  });
  const pageB = await t.newPage({ token: b.token, app: b.app });
  await pageB.goto((await rooms.roomFor(b, title)).page, { waitUntil: "load" });
  await t.until("群聊的输入框", async () => (await composer(pageB)).isVisible(), 15000);
  t.step(`${b.account} 允许自己的 Agent，等它做完`);
  const gate = pageB.getByRole("region", { name: "等你确认" });
  const stop = pageB.getByRole("button", { name: /^停止$/ }).first();
  await t.until("确认卡出现", () => visible(gate.first()), 20000);
  await t.until("这一轮做完", async () => {
    if (await visible(gate.first())) { await sleep(1000); await gate.locator('[data-gate-answer="allow"]').first().click().catch(() => {}); return false; }
    return !(await visible(stop));
  }, 45000, 600);
  await sleep(2000);
  const place = () => pageB.evaluate(() => {
    const box = document.querySelector(".conversation");
    return { top: Math.round(box.scrollTop), gap: Math.round(box.scrollHeight - box.scrollTop - box.clientHeight), height: box.scrollHeight, view: box.clientHeight };
  });
  const settled = await place();
  t.must(settled.height > settled.view + 100, `这一页长到要滚动（内容 ${settled.height}，窗口 ${settled.view}）`);
  t.check(settled.gap <= 2, `自己的 Agent 做完时停在底部（差 ${settled.gap}px）`);

  // Another member's Agent answers. Its turn reaches this page through that
  // Agent's own conversation, not through this page's stream.
  const grows = async (from, what) => {
    await t.until(what, async () => (await place()).height > from.height + 60, 25000);
    await sleep(2500);
    return place();
  };
  t.step(`${a.account} 问自己的 Agent，${b.account} 停在底部`);
  await rooms.ask(a, room, "群里现在有哪些人？");
  const followed = await grows(settled, `${a.account} 的 Agent 的回答出现在 ${b.account} 的页面上`);
  t.metric("gapAfterPeerAnswerPx", followed.gap);
  t.check(followed.gap <= 2, `${b.account} 的页面跟到了底部（差 ${followed.gap}px，页面长了 ${followed.height - settled.height}px）`);

  t.step(`${b.account} 往上翻了再来一次`);
  await pageB.locator(".conversation").hover();
  await pageB.mouse.wheel(0, -400);
  await sleep(800);
  const reading = await place();
  t.must(reading.gap > 200, `往上翻了（离底部 ${reading.gap}px）`);
  await rooms.ask(a, room, "再说一遍，群里现在有哪些人？");
  const left = await grows(reading, "第二个回答到了");
  t.check(left.top === reading.top, `往上翻了的人留在原地（滚动位置 ${reading.top} → ${left.top}）`);
  t.check(await visible(pageB.getByTestId("jump-bottom")), "右下角有回到底部的按钮");
}, { timeout: 150000 });

test("accounts-run-elsewhere", "开着账号时，别处开始的运行几秒内就在侧栏显示“正在运行”，停下后几秒内不再显示（靠账号已有的推送流，不等 30 秒一次的轮询）", async (t) => {
  const { a } = people(t);
  const made = await api(a, "POST", "/api/manage/agents", {
    name: `走查别处运行 ${crypto.randomBytes(2).toString("hex")}`, description: "e2e 走查建的，跑完删掉。", instructions: "简短回答。",
    model: "demo-model", status: "ready", color: "indigo", icon: "spark", category: "general",
  });
  const id = (made.agent || made).id;
  const sessions = [];
  t.after(async () => {
    for (const sid of sessions) {
      await api(a, "POST", `/api/sessions/${sid}/control`, { action: "cancel" }).catch(() => {});
      await api(a, "DELETE", `/api/sessions/${sid}`).catch(() => {});
    }
    await lib.removeAgent(a, id).catch(() => {});
  });
  const idle = async (sid) => { const snap = (await api(a, "GET", `/api/sessions/${sid}?view=lite`)).snapshot || {}; return !((snap.live && snap.live.active) || (snap.run && snap.run.active)); };
  // Two conversations with something said in each, so both are in the list.
  for (const prompt of ["快答 这里", "快答 别处"]) {
    const sid = (await api(a, "POST", `/api/apps/${id}/sessions`, {})).id;
    sessions.push(sid);
    await api(a, "POST", `/api/sessions/${sid}/messages`, { prompt });
    await t.until(`“${prompt}”答完`, async () => { await sleep(300); return idle(sid); }, 20000);
  }
  const [here, elsewhere] = sessions;
  const page = await t.newPage({ token: a.token, app: a.app });
  await page.goto(`${a.app}/manage/agents/${id}/chat?c=${here}`, { waitUntil: "load" });
  await t.until("输入框出现", async () => (await composer(page)).isVisible(), 20000);
  const row = page.getByRole("navigation").getByRole("button", { name: /^快答 别处/ }).first();
  await t.until("侧栏里有另一个会话", () => visible(row), 10000);
  // Long enough for the page's stream to be connected and its first poll to be behind it:
  // from here the poll alone would take up to thirty seconds.
  await sleep(6000);
  t.check(!/正在运行/.test(await row.innerText()), "开始前，另一个会话那一行没有“正在运行”");

  t.step("在别处开始一轮");
  const started = Date.now();
  await api(a, "POST", `/api/sessions/${elsewhere}/messages`, { prompt: "慢慢写一段" });
  await t.until("侧栏显示“正在运行”", async () => /正在运行/.test(await row.innerText()), 8000)
    .then(() => t.check(true, "别处开始的运行，侧栏显示“正在运行”"), () => t.check(false, "别处开始的运行，侧栏显示“正在运行”"));
  const shown = Date.now() - started;
  t.metric("running_shown_ms", shown);
  t.check(shown < 5000, `在 5 秒以内（${shown} 毫秒）`);

  t.step("在别处停下");
  const stopped = Date.now();
  await api(a, "POST", `/api/sessions/${elsewhere}/control`, { action: "cancel" });
  await t.until("侧栏不再显示“正在运行”", async () => !/正在运行/.test(await row.innerText()), 8000)
    .then(() => t.check(true, "停下之后，侧栏不再显示“正在运行”"), () => t.check(false, "停下之后，侧栏不再显示“正在运行”"));
  const cleared = Date.now() - stopped;
  t.metric("running_cleared_ms", cleared);
  t.check(cleared < 5000, `在 5 秒以内（${cleared} 毫秒）`);
}, { timeout: 120000 });

// The usage page (parity item 7) with accounts: an ordinary account reads its
// own usage and how far the shared quotas are used, with no amounts; the
// administrator reads everyone's, narrows to one account, and sets the quotas.
// Serial: the quotas are the whole server's.
test("accounts-usage", "用量页在账号模式下：普通账号只看到自己的、额度只看到几成；管理员看到每个人的，能按人看", async (t) => {
  const { where, a, b } = people(t);
  const operator = lib.instance(where.base, where.work);
  await api(operator, "PUT", "/api/usage/quotas", { quotas: [{ line: "mock", hours: 5, metric: "requests", limit: 1000 }] });
  t.after(() => api(operator, "PUT", "/api/usage/quotas", { quotas: [] }).catch(() => {}));
  // Each account says one thing to an Agent of its own, so the ledger has both.
  async function say(who) {
    const name = `走查 ${who.account} 的用量 ${crypto.randomBytes(2).toString("hex")}`;
    const made = await api(who, "POST", "/api/manage/agents", {
      name, description: "e2e 走查建的，跑完删掉。", instructions: "简短回答。", model: "demo-model", status: "ready", color: "indigo", icon: "spark", category: "general",
    });
    const id = (made.agent || made).id;
    t.after(() => lib.removeAgent(who, id).catch(() => {}));
    const page = await t.newPage({ token: who.token, app: who.app });
    await page.goto(`${who.app}/manage/agents/${id}/chat`, { waitUntil: "load" });
    await t.until("输入框出现", async () => (await composer(page)).isVisible(), 20000);
    const box = await composer(page);
    await box.click();
    await box.fill("你好");
    await page.keyboard.press("Enter");
    // Synchronised on the server: the ledger has the account's call.
    const usage = await t.until(`用量里记下了 ${who.account} 这一次`, async () => {
      const body = await api(who, "GET", "/api/usage");
      return body.rows.some((r) => r.agent === id) ? body : null;
    }, 30000, 500);
    return { name, id, page, usage };
  }
  t.step("两个账号各说一句");
  const [mineA, mineB] = await Promise.all([say(a), say(b)]);
  const { name, page: pageA, usage: mine } = mineA;
  t.check(!mine.admin && mine.rows.every((r) => r.account === mine.self), `${a.account} 从接口只拿到自己的行`);
  t.check(!mine.rows.some((r) => r.agent === mineB.id), `${a.account} 的接口里没有 ${b.account} 的 Agent`);
  const refused = await fetch(`${b.app}/api/usage?account=${encodeURIComponent(mine.self)}`, { headers: { Authorization: `Bearer ${b.token}` } });
  t.check(refused.status === 403, `${b.account} 要看 ${a.account} 的用量被拒（${refused.status}）`);

  t.step(`${a.account} 的用量页`);
  await pageA.goto(`${a.app}/manage/usage`, { waitUntil: "load" });
  await t.until("用量页出现", () => visible(pageA.getByTestId("usage-tokens")), 15000);
  t.check(await visible(pageA.getByRole("table", { name: "按 Agent" }).getByRole("rowheader", { name: new RegExp(name) })), "“按 Agent”里有自己的 Agent");
  t.check(!(await visible(pageA.getByRole("table", { name: "按账号" }))), "没有“按账号”的表");
  t.check(!(await pageA.getByTestId("usage-page").innerText()).includes(mineB.name), `页面上没有 ${b.account} 的 Agent`);
  t.check(!(await visible(pageA.getByRole("combobox", { name: "看谁的用量" }))), "没有“看谁的用量”");
  const lines = pageA.getByTestId("usage-lines");
  t.check(/近 5 小时 · 调用次数/.test(await lines.innerText().catch(() => "")), "看得到设了额度的接口和它的时段");
  t.check(/正常|快到上限|已到上限/.test(await lines.innerText().catch(() => "")), "额度的状态写成字");
  t.check(!/\/ 1,000|1000/.test(await lines.innerText().catch(() => "")), "看不到额度的数量（会让人算出别人用了多少）");
  t.check(!(await visible(pageA.getByRole("button", { name: /^设置额度/ }))), "不能设额度");

  t.step("管理员的用量页");
  const pageO = await t.newPage({ token: operator.token, app: operator.app });
  await pageO.goto(`${operator.app}/manage/usage`, { waitUntil: "load" });
  await t.until("用量页出现", () => visible(pageO.getByTestId("usage-tokens")), 15000);
  const person = pageO.getByRole("combobox", { name: "看谁的用量" });
  t.check(await visible(person), "管理员有“看谁的用量”");
  const byAccount = pageO.getByRole("table", { name: "按账号" });
  t.check(await visible(byAccount.getByRole("rowheader", { name: new RegExp(a.account) })) && await visible(byAccount.getByRole("rowheader", { name: new RegExp(b.account) })), `“按账号”里有 ${a.account} 和 ${b.account}`);
  // The select's box takes the click; its input sits under the chosen value.
  await pageO.getByTestId("usage-person").click();
  await pageO.getByRole("option", { name: a.account, exact: true }).click();
  await t.until("只看这一个账号", () => visible(pageO.getByRole("heading", { level: 2, name: `${a.account} · 近 7 天` })), 5000)
    .then(() => t.check(true, `选 ${a.account} 以后标题写着“${a.account} · 近 7 天”`), () => t.check(false, `选 ${a.account} 以后标题写着“${a.account} · 近 7 天”`));
  t.check(await visible(pageO.getByRole("button", { name: "设置额度：mock" })), "管理员能设额度");
  t.check(/\/ 1,000/.test(await pageO.getByTestId("usage-lines").innerText().catch(() => "")), "管理员看得到额度的数量");
}, { serial: true, timeout: 120000 });

// Settings › 关于: the build's version, for a signed-in page only. A trial is
// built outside the release, so it says v1.0.0-dev; the release build passes
// vYY.M.D-rc.N, the day and which build of it (Dockerfile, POGO_VERSION).
test("settings-version", "设置里的“关于”写着版本号，滚动和聚焦不推走外壳；没登录的请求拿不到版本号", async (t) => {
  const { where, a } = people(t);
  const operator = lib.instance(where.base, where.work);
  t.step("没登录拿不到，登录了拿得到");
  const anonymous = await (await fetch(`${operator.app}/api/auth/status`)).json();
  t.check(!("version" in anonymous) && !("commit" in anonymous) && !("built_at" in anonymous), "没带凭据的 /api/auth/status 里没有版本号、提交号和构建时间");
  const signedIn = await api(a, "GET", "/api/auth/status");
  t.must(/^v\d+\.\d+\.\d+(-[0-9A-Za-z.]+)?$/.test(signedIn.version || ""), `登录以后拿得到版本号（${signedIn.version}）`);
  for (const theme of ["paper", "graphite"]) {
    t.step(`管理员的设置页 · ${theme}`);
    const page = await t.newPage({ token: operator.token, app: operator.app });
    await page.addInitScript((skin) => { localStorage.setItem("pogo:theme", skin); }, theme);
    await page.goto(`${operator.app}/manage/settings`, { waitUntil: "load" });
    const tabs = page.getByRole("tablist", { name: "设置", exact: true });
    const about = page.getByRole("region", { name: "关于", exact: true });
    const notify = page.getByRole("tabpanel", { name: "通知", exact: true });
    const save = notify.getByRole("button", { name: "保存", exact: true });
    const content = page.locator(".studio .preferences-holder:visible");
    // At phone width the rail still has a box, but lives in the closed drawer.
    const nav = page.getByRole("navigation", { name: "Agent Studio 导航", includeHidden: true });
    await t.until("设置标签加载", () => visible(tabs), 15000);
    await tabs.getByRole("tab", { name: "关于", exact: true }).click();
    await t.until("关于标签显示版本", () => visible(about), 5000);
    t.check(await page.evaluate((skin) => document.documentElement.dataset.theme === skin, theme), `设置页使用 ${theme} 皮肤`);
    const text = (await about.innerText()).replace(/\s+/g, " ");
    t.check(text.includes(`版本 ${signedIn.version}`), `“关于”里写着“版本 ${signedIn.version}”（实际：${text}）`);

    const fullyInView = (locator) => locator.evaluate((el) => {
      const r = el.getBoundingClientRect();
      const pane = el.closest(".preferences-holder").getBoundingClientRect();
      return r.width > 0 && r.height > 0 && r.left >= 0 && r.right <= window.innerWidth
        && r.top >= Math.max(0, pane.top) && r.bottom <= Math.min(window.innerHeight, pane.bottom);
    });
    const frame = () => content.evaluate((el) => {
      const firstNav = document.querySelector(".studio [data-region='nav'] nav button");
      const shell = el.closest(".studio-shell").getBoundingClientRect();
      const studio = el.closest(".studio").getBoundingClientRect();
      const main = el.closest("main.page").getBoundingClientRect();
      const ancestors = [];
      for (let parent = el.parentElement; parent; parent = parent.parentElement) {
        ancestors.push({
          name: parent.className || parent.tagName, top: parent.scrollTop,
          scrolls: /^(auto|scroll)$/.test(getComputedStyle(parent).overflowY) && parent.scrollHeight > parent.clientHeight + 1,
        });
      }
      return {
        navTop: firstNav.getBoundingClientRect().top,
        documentTop: document.scrollingElement.scrollTop,
        shellTop: shell.top, shellBottom: shell.bottom,
        studioTop: studio.top, studioBottom: studio.bottom,
        mainTop: main.top, mainBottom: main.bottom,
        viewportHeight: window.innerHeight, ancestors,
      };
    });

    for (const size of [{ width: 1440, height: 900 }, { width: 1440, height: 600 }, { width: 390, height: 844 }]) {
      const label = `${theme} · ${size.width}×${size.height}`;
      t.step(`${label} · 滚动与焦点`);
      // Resizing an active mode slide aborts its view transition.
      await t.until("模式切换动效结束再换视口", () => page.evaluate(() => !document.documentElement.dataset.modeSlide), 5000);
      await page.setViewportSize(size);
      if (size.width === 390) {
        // Like board.openRail / phone.cjs: narrow-screen navigation is in a drawer.
        await page.getByRole("button", { name: "打开导航", exact: true }).click();
        await t.until("Studio 导航抽屉打开", () => visible(nav), 5000);
        await nav.getByRole("button", { name: "设置", exact: true }).click();
        await t.until("进入设置后抽屉收起", async () => !(await visible(nav)), 5000);
      }
      await tabs.getByRole("tab", { name: "通知", exact: true }).click();
      await t.until("通知标签的保存按钮加载", () => visible(save), 15000);
      await content.evaluate((el) => { el.scrollTop = 0; });
      const before = await frame();
      t.must(before.documentTop === 0, `${label} · 滚动前文档 scrollTop 是 0`);
      const pane = await content.evaluate((el) => ({ overflow: getComputedStyle(el).overflowY, height: el.clientHeight, total: el.scrollHeight }));
      t.must(pane.overflow === "auto" && pane.height > 0, `${label} · 设置内容有自己的滚动区（${pane.height}/${pane.total}，${pane.overflow}）`);
      // Full-height tabs may fit on a tall desktop; the short desktop and
      // phone still exercise actual inner scrolling.
      if (size.height === 600 || size.width === 390) t.must(pane.total > pane.height, `${label} · 通知内容超过面板高度，能实际滚动`);

      const checkFrame = async (action, target = save) => {
        t.check(await fullyInView(target), `${label} · ${action}：${target === save ? '通知的“保存”' : '“关于”region'}完整在内容区和视口内`);
        const after = await frame();
        t.check(after.documentTop === 0 && after.documentTop === before.documentTop, `${label} · ${action}：文档 scrollTop 仍是 0（${after.documentTop}）`);
        t.check(after.navTop === before.navTop, `${label} · ${action}：导航第一项 top 不变（${before.navTop} → ${after.navTop}）`);
        t.check(after.ancestors.every((ancestor) => ancestor.top === 0), `${label} · ${action}：外层容器没有滚动（${JSON.stringify(after.ancestors)}）`);
        t.check(after.ancestors.every((ancestor) => !ancestor.scrolls), `${label} · ${action}：内容区外没有第二层滚动条`);
        t.check(after.shellTop === 0 && after.studioTop === 0 && after.mainTop === 0
          && after.shellBottom === after.viewportHeight && after.studioBottom === after.viewportHeight && after.mainBottom === after.viewportHeight,
          `${label} · ${action}：外壳和页面上下沿贴住窗口，底部没有空带`);
      };

      await content.evaluate((el) => { el.scrollTop = el.scrollHeight; });
      await t.until("通知内容滚到底", () => content.evaluate((el) => el.scrollTop + el.clientHeight >= el.scrollHeight - 1), 5000);
      await checkFrame("滚到底");
      // A fresh trial's Save starts disabled. Only enable the local draft;
      // never submit it or change a saved notification setting.
      if (!(await save.isEnabled())) {
        await page.getByTestId("notify-webhook-address").fill("https://example.invalid/studio-scroll-check");
        await content.evaluate((el) => { el.scrollTop = el.scrollHeight; });
      }
      await page.getByTestId("notify-webhook-title").getByRole("checkbox").focus();
      // A configured webhook also has Remove / Test between the checkbox and Save.
      for (let tabs = 0; tabs < 4 && !(await save.evaluate((el) => el === document.activeElement)); tabs += 1) {
        await page.keyboard.press("Tab");
      }
      t.check(await save.evaluate((el) => el === document.activeElement), `${label} · 焦点在通知的“保存”上`);
      await checkFrame("Tab 到保存");
      // Exercise the browser's automatic focus scroll from an off-screen target too.
      await save.evaluate((el) => el.blur());
      await content.evaluate((el) => { el.scrollTop = 0; });
      await save.focus();
      await checkFrame("从顶部聚焦保存");
      await tabs.getByRole("tab", { name: "关于", exact: true }).click();
      await t.until("关于标签显示", () => visible(about), 5000);
      await checkFrame("切到关于", about);
    }
  }
}, { timeout: 120000 });

test("settings-tabs", "设置标签按账号显示，地址、键盘和账号菜单的通知入口一致", async (t) => {
  const { where, a } = people(t);
  const operator = lib.instance(where.base, where.work);
  const personal = ["外观与语言", "通知", "关于"];
  const tabList = (page) => page.getByRole("tablist", { name: "设置", exact: true });
  const tab = (page, name) => tabList(page).getByRole("tab", { name, exact: true });
  const panel = (page, name) => page.getByRole("tabpanel", { name, exact: true });
  const showsBuildVersion = async (page) => {
    const about = panel(page, "关于");
    const table = about.locator(".component-versions");
    if (!await visible(table)) return /版本\s+v\d+\.\d+\.\d+/.test(await about.innerText());
    // When several components are listed the application version is in the first row.
    const appVersion = table.locator("tbody tr").first().locator(".build-version");
    return await visible(table.getByRole("columnheader", { name: "版本", exact: true }))
      && await visible(appVersion) && /^v\d+\.\d+\.\d+/.test(await appVersion.innerText());
  };
  const trackRuntime = (page) => {
    let count = 0;
    page.on("request", (req) => {
      if (new URL(req.url()).pathname.startsWith("/api/runtime/environment")) count++;
    });
    return () => count;
  };
  const atTab = async (page, name, value) => {
    await t.until(`切到${name}`, async () => (await visible(panel(page, name)))
      && (await tab(page, name).getAttribute("aria-selected")) === "true", 5000);
    t.check(new URL(page.url()).pathname === "/manage/settings" && new URL(page.url()).searchParams.get("tab") === value, `${name}写进设置地址`);
    t.check(await page.locator('.config-module [role="tabpanel"]:visible').count() === 1, `${name}只显示一个面板`);
  };
  const menuNotify = async (page) => {
    await page.getByTestId("account-menu").click();
    await page.getByRole("menuitem", { name: "通知", exact: true }).click();
    await atTab(page, "通知", "notify");
    t.check(!(await visible(page.getByTestId("notify-dialog"))), "账号菜单通知使用设置标签");
  };

  t.step("管理员的五个设置标签");
  const admin = await t.newPage({ token: operator.token, app: operator.app });
  const adminRuntimeRequests = trackRuntime(admin);
  await admin.goto(`${operator.app}/manage/settings`, { waitUntil: "load" });
  await t.until("管理员设置打开", () => visible(tabList(admin)), 15000);
  t.check(await tabList(admin).getByRole("tab").count() === 5, "管理员有五个标签");
  for (const name of [...personal, "工作区", "运行环境"]) t.check(await visible(tab(admin, name)), `管理员有${name}`);
  t.check(await visible(panel(admin, "外观与语言")), "没有 tab 时打开外观与语言");
  t.check(await admin.getByTestId("runtime-environment").count() === 0, "进入设置不提前加载运行环境");

  await tab(admin, "通知").click();
  await atTab(admin, "通知", "notify");
  t.check(await visible(panel(admin, "通知").getByTestId("notification-settings")), "通知标签显示通知设置");
  t.check(!(await visible(admin.locator(".preferences"))) && !(await visible(admin.locator(".preferences-about")))
    && !(await visible(admin.locator(".settings-dialog-embed"))), "通知标签没有外观、关于或部署设置");
  await tab(admin, "关于").click();
  await atTab(admin, "关于", "about");
  t.check(await showsBuildVersion(admin), "关于标签写着版本号");
  await admin.goBack();
  await atTab(admin, "通知", "notify");
  await admin.goForward();
  await atTab(admin, "关于", "about");
  await admin.reload({ waitUntil: "load" });
  await t.until("刷新后设置打开", () => visible(tabList(admin)), 15000);
  await atTab(admin, "关于", "about");
  await tab(admin, "关于").focus();
  await admin.keyboard.press("ArrowLeft");
  await atTab(admin, "通知", "notify");
  await tab(admin, "工作区").click();
  await atTab(admin, "工作区", "general");
  const workspace = panel(admin, "工作区");
  await t.until("工作区配置小节加载", () => visible(workspace.locator(".settings-nav")), 15000);
  for (const name of ["存储", "沙箱", "附件", "工作流", "图标管理", "Web 服务"]) {
    t.check(await visible(workspace.locator(".settings-nav").getByRole("button", { name, exact: true })), `工作区保留${name}小节`);
  }
  await menuNotify(admin);
  t.check(adminRuntimeRequests() === 0, "其他设置标签不触发运行环境查询");
  await tab(admin, "工作区").focus();
  await admin.keyboard.press("ArrowRight");
  await atTab(admin, "运行环境", "runtime");
  await t.until("运行环境加载", () => visible(panel(admin, "运行环境").getByTestId("runtime-environment")), 15000);
  await t.until("打开运行环境后查询清单", () => adminRuntimeRequests() > 0, 5000);
  t.check(!(await visible(admin.locator(".settings-dialog-embed"))), "运行环境不显示工作区表单");
  await menuNotify(admin);
  t.check(await admin.getByTestId("runtime-environment").count() === 0, "离开运行环境后卸载面板内容");

  t.step(`${a.account} 的三个个人标签和通知入口`);
  const ordinary = await t.newPage({ token: a.token, app: a.app });
  const ordinaryRuntimeRequests = trackRuntime(ordinary);
  await ordinary.goto(`${a.app}/`, { waitUntil: "load" });
  const nav = ordinary.getByRole("navigation", { name: "Agent Studio 导航", exact: true });
  const settings = nav.getByRole("button", { name: "设置", exact: true });
  await t.until("普通账号的导航有设置", () => visible(settings), 15000);
  await settings.click();
  await t.until("普通账号进入设置", () => visible(tabList(ordinary)), 5000);
  t.check(await tabList(ordinary).getByRole("tab").count() === 3, "普通账号只有三个个人标签");
  for (const name of personal) t.check(await visible(tab(ordinary, name)), `普通账号有${name}`);
  t.check(await tab(ordinary, "工作区").count() === 0 && await ordinary.locator("#settings-panel-general").count() === 0, "普通账号没有工作区标签或面板");
  t.check(await tab(ordinary, "运行环境").count() === 0 && await ordinary.locator("#settings-panel-runtime").count() === 0, "普通账号没有运行环境标签或面板");
  t.check(await ordinary.locator(".settings-dialog-embed").count() === 0, "普通账号的设置不挂载部署配置");
  await tab(ordinary, "关于").click();
  await atTab(ordinary, "关于", "about");
  t.check(await showsBuildVersion(ordinary), "普通账号也能看到版本号");
  await menuNotify(ordinary);
  for (const value of ["general", "runtime", "unknown"]) {
    await ordinary.goto(`${a.app}/manage/settings?tab=${value}`, { waitUntil: "load" });
    await t.until("无权或未知的标签回到第一个", () => visible(panel(ordinary, "外观与语言")), 15000);
    t.check((await tab(ordinary, "外观与语言").getAttribute("aria-selected")) === "true", `${value} 回到外观与语言`);
    t.check(await ordinary.locator(".settings-dialog-embed").count() === 0, `${value} 不加载部署设置`);
    t.check(await ordinary.getByTestId("runtime-environment").count() === 0, `${value} 不加载运行环境`);
  }
  t.check(ordinaryRuntimeRequests() === 0, "普通账号直达标签也不触发运行环境查询");

  t.step("390 宽的设置标签保持单行，超宽时横向滚动");
  await t.until("模式切换动效结束", () => admin.evaluate(() => !document.documentElement.dataset.modeSlide), 5000);
  await admin.setViewportSize({ width: 390, height: 844 });
  const layout = await tabList(admin).evaluate((el) => {
    const rects = [...el.querySelectorAll('[role="tab"]')].map((button) => button.getBoundingClientRect());
    const style = getComputedStyle(el);
    el.scrollLeft = el.scrollWidth;
    return { overflow: style.overflowX, wrap: style.flexWrap, tops: rects.map((r) => r.top), width: el.clientWidth, total: el.scrollWidth, left: el.scrollLeft };
  });
  t.check(layout.overflow === "auto" && layout.wrap === "nowrap" && layout.tops.every((top) => top === layout.tops[0]), "手机标签在一行，允许横向滑动");
  t.check(layout.total <= layout.width || layout.left > 0, "标签放不下时能横向滚到后面");
  await admin.goto(`${operator.app}/manage/settings?tab=runtime`, { waitUntil: "load" });
  await t.until("手机直达运行环境", () => visible(admin.getByTestId("runtime-environment")), 15000);
  await atTab(admin, "运行环境", "runtime");
  t.check(await tab(admin, "运行环境").evaluate((el) => {
    const rect = el.getBoundingClientRect();
    const list = el.closest('[role="tablist"]').getBoundingClientRect();
    return rect.left >= list.left - 1 && rect.right <= list.right + 1;
  }), "手机直达时选中的标签完整可见");
}, { timeout: 120000 });

// The administrator's Web services page (board 55). The trial instance has no
// runner and no gateway, so after the first step, which is the real answer,
// what the server says about them is given here: the page's own part is when
// it asks, what it says, and that nothing is saved before it has said it.
test("settings-web-services", "设置里的 Web 服务：没配时说清楚；有哪些类型、缺什么；改了先说会重启谁，没说之前不存；重启的进度；离开时能保存", async (t) => {
  const { where } = people(t);
  const operator = lib.instance(where.base, where.work);
  const page = await t.newPage({ token: operator.token, app: operator.app });
  const pane = page.locator(".settings-pane:visible");
  const head = page.getByTestId("ws-admin-head");
  const said = async () => (await head.innerText()).replace(/\s+/g, " ").trim();
  const unsaved = page.getByText(/处修改还没保存/);
  const open = async () => {
    await page.goto(`${operator.app}/manage/settings?tab=general`, { waitUntil: "load" });
    await t.until("工作区的小节打开", () => visible(page.getByTestId("website-settings-open")), 15000);
    await page.getByTestId("website-settings-open").click();
  };
  const pick = async (field, label) => {
    await page.getByTestId(`ws-admin-${field}`).click();
    const option = page.locator(".el-select-dropdown__item:visible").filter({ hasText: new RegExp(`^\\s*${label}(\\s|$)`) }).first();
    await t.until(`${field} 的列表里有 ${label}`, () => visible(option), 5000);
    await option.click();
  };

  t.step("没有配 runner 和网关的实例");
  await open();
  t.check((await page.getByTestId("website-settings-open").innerText()).trim() === "Web 服务", "导航里叫“Web 服务”");
  await t.until("说清楚没有开", async () => /这里还没有开 Web 服务/.test(await pane.innerText().catch(() => "")), 10000)
    .then(() => t.check(true, "没有配时说“这里还没有开 Web 服务”"), () => t.check(false, "没有配时说“这里还没有开 Web 服务”"));
  t.check(await visible(pane.getByRole("button", { name: "重试", exact: true })), "旁边有“重试”");

  const row = (profile, version, build, reason) => ({ profile, version, run: true, build, ...(reason ? { reason } : {}), default_start: /java|go/.test(profile) ? ["{{ARTIFACT}}"] : ["x"] });
  const json = (body, status = 200) => ({ status, contentType: "application/json", body: JSON.stringify(body) });
  const held = {
    settings: { default_lease_seconds: 7200, max_per_session: 2, max_per_user: 4, max_total: 16, internal_port: 8080, cpus: 1, memory_mib: 512 },
    restarting: [], saves: [], previews: [], wait: 0,
  };
  const limits = () => ({ max_cpus: 2, max_memory_mib: 2048, max_pids_limit: 512, max_start_timeout_seconds: 300, max_services_per_user: 10, max_service_lease_seconds: 0, max_builds_per_user: 4 });
  const build = { cpus: 2, memory_mib: 2048, seconds: 600, disk_mib: 4096 };
  const service = (name, over = {}) => ({ service_id: `ws_${name}`, name, owner: "x", session: "s", state: "ready", ...over });
  await page.route("**/api/web-services/capabilities", (route) => route.fulfill(json({
    profiles: [row("python-web", "3.11", true), row("java-web", "21", false, "cannot build: build image pogo-web-build-java21 is not present on this Docker host")],
    features: ["build"], negotiated: true, build_limits: build, build_concurrency: 2,
  })));
  await page.route(/\/api\/web-services\/settings$/, (route) => {
    if (route.request().method() === "GET") return route.fulfill(json({ state: { settings: held.settings, limits: limits(), build_limits: build, usage: { total: 1, users: {}, sessions: {} }, profiles: [], restarting: held.restarting } }));
    const next = route.request().postDataJSON();
    held.saves.push(next);
    if (next.memory_mib !== held.settings.memory_mib) held.restarting = [{ ...service("工作台"), state: "accepted", operation_id: `op_${held.saves.length}` }];
    held.settings = next;
    return route.fulfill(json({ settings: next, effects: { immediate: [], restart_required: [] }, restarted: held.restarting }));
  });
  await page.route("**/api/web-services/settings/preview", async (route) => {
    const next = route.request().postDataJSON();
    held.previews.push(next);
    await sleep(held.wait);
    const restarts = next.memory_mib !== held.settings.memory_mib ? [service("工作台", { changes: [{ field: "memory_mib", from: held.settings.memory_mib, to: next.memory_mib }] })] : [];
    const over = next.max_cpus === 1 ? [service("报表", { unit: "wu_1", session: undefined, excess: [{ field: "cpus", own: 2, running: 2, limit: 1 }], restarted: false })] : [];
    await route.fulfill(json({ settings: next, limits: limits(), build_limits: build, effects: { immediate: [], restart_required: [] }, restarts, over_limit: over })).catch(() => {});
  });

  t.step("有哪些类型、缺什么");
  await pane.getByRole("button", { name: "重试", exact: true }).click();
  await t.until("页面出现", () => visible(page.getByTestId("ws-admin-types")), 10000);
  const types = (await page.getByTestId("ws-admin-types").innerText()).replace(/\s+/g, " ");
  t.check(/Python 3\.11 有 有 可用/.test(types), "Python 3.11 可用");
  t.check(/Java 21 没装 这台机器上没有构建的镜像 pogo-web-build-java21 有 不可用/.test(types), `Java 21 不可用，写明缺什么（实际：${types}）`);
  t.check(/整个平台同时构建 2 个/.test(await page.getByTestId("ws-admin-build").innerText()), "同时构建几个只读地写着");
  t.check(/能用哪些类型/.test(await said()) && !(await visible(unsaved)), "没改的时候页头只有一句说明");

  t.step("不影响服务的改动");
  await pick("max_total", "32 个");
  await t.until("页头说有改动没保存", () => visible(unsaved), 5000);
  await t.until("问过这样存会怎样", async () => held.previews.length === 1, 5000);
  await sleep(300);
  t.check(/能用哪些类型/.test(await said()), "没有服务受影响就不打扰人");
  await page.getByTestId("settings-save").click();
  await t.until("存好了", async () => !(await visible(unsaved)), 5000);
  t.check(held.saves.length === 1 && held.saves[0].max_total === 32 && !("max_cpus" in held.saves[0]), "整份存，没设的项不带");

  t.step("会重启的、超过新上限的");
  await pick("memory_mib", "1 GB");
  await pick("max_cpus", "1 核");
  await t.until("说会重启谁、谁超了", async () => /保存会重启 1 个服务：工作台；1 个服务超过了新的上限：报表/.test(await said()), 5000)
    .then(() => t.check(true, "页头说清会重启谁、谁超过新的上限"), async () => t.check(false, `页头说清会重启谁、谁超过新的上限（实际：${await said()}）`));
  await page.getByTestId("ws-admin-impact-toggle").click();
  const list = (await page.getByTestId("ws-admin-impact").innerText()).replace(/\s+/g, " ");
  t.check(/会重启 工作台 只在会话里 内存 512 MB → 1 GB/.test(list) && /超过新的上限 报表 常驻 CPU：自己要 2 核，下次启动按新上限 1 核/.test(list), `点开是名单（实际：${list}）`);
  await page.getByTestId("settings-discard").click();
  await t.until("放弃以后回到一句说明", async () => /能用哪些类型/.test(await said()) && !(await visible(unsaved)), 5000)
    .then(() => t.check(true, "放弃以后什么都不剩"), () => t.check(false, "放弃以后什么都不剩"));

  t.step("还没说清就按了保存");
  held.wait = 1200;
  await pick("memory_mib", "1 GB");
  await page.getByTestId("settings-save").click();
  await t.until("先说，不存", async () => /先看一下，再点一次“保存”/.test(await said()), 6000)
    .then(() => t.check(true, "先说会重启谁，请再点一次"), async () => t.check(false, `先说会重启谁，请再点一次（实际：${await said()}）`));
  t.check(held.saves.length === 1, "这一下没有存");
  held.wait = 0;
  await page.getByTestId("settings-save").click();
  await t.until("正在重启", async () => /正在重启 1 个服务：工作台/.test(await said()), 6000)
    .then(() => t.check(true, "再点一次就存，页头跟着重启的进度"), async () => t.check(false, `再点一次就存，页头跟着重启的进度（实际：${await said()}）`));
  t.check(held.saves.length === 2 && held.saves[1].memory_mib === 1024, "存的是改过的内存");
  held.restarting = held.restarting.map((r) => ({ ...r, state: "completed" }));
  await t.until("重启完了", async () => /已重启 1 个服务：工作台/.test(await said()), 6000)
    .then(() => t.check(true, "重启完说“已重启”"), async () => t.check(false, `重启完说“已重启”（实际：${await said()}）`));

  t.step("带着没保存的改动离开");
  await pick("max_per_user", "8 个");
  await t.until("页头说有改动没保存", () => visible(unsaved), 5000);
  await sleep(600);
  await page.getByRole("navigation", { name: "Agent Studio 导航", exact: true }).getByRole("button", { name: "技能", exact: true }).click();
  const box = page.locator(".pg-confirm");
  await t.until("问一句", () => visible(box), 5000);
  await box.getByRole("button", { name: "保存配置", exact: true }).click();
  await t.until("存好才离开", async () => /\/manage\/skills/.test(page.url()), 8000)
    .then(() => t.check(held.saves.length === 3 && held.saves[2].max_per_user === 8, "存好了才离开"), () => t.check(false, "存好了才离开"));

  t.step("老的 runner 和网关");
  await page.unroute("**/api/web-services/capabilities");
  await page.route("**/api/web-services/capabilities", (route) => route.fulfill(json({ profiles: [{ profile: "python-web", version: "", run: true, build: false }], features: [], negotiated: false, notes: ["the runner does not report capabilities; only its profile list is used", "the gateway does not report capabilities; Web services features stay off until it does"] })));
  await page.unroute(/\/api\/web-services\/settings$/);
  await page.route(/\/api\/web-services\/settings$/, (route) => route.fulfill(json({ state: { settings: held.settings, limits: limits(), usage: { total: 1, users: {}, sessions: {} }, profiles: ["python-web"], restarting: [] } })));
  await open();
  await t.until("写明要先升级", () => visible(page.getByTestId("ws-admin-upgrade")), 10000);
  t.check(/要先升级网关和 runner/.test(await page.getByTestId("ws-admin-upgrade").innerText()), "类型里写明要先升级网关和 runner");
  t.check(await page.getByTestId("ws-admin-build").count() === 0, "构建那一块不显示");

  t.step("390 宽");
  await t.until("模式切换动效结束", () => page.evaluate(() => !document.documentElement.dataset.modeSlide), 5000);
  await page.setViewportSize({ width: 390, height: 844 });
  await t.until("还在这一页", () => visible(page.getByTestId("ws-admin-limits")), 5000);
  const wide = await pane.evaluate((el) => ({ total: el.scrollWidth, width: el.clientWidth }));
  t.check(wide.total <= wide.width, `手机宽度下不横向滚动（${wide.total}/${wide.width}）`);
}, { timeout: 120000 });

// The rest of the settings page of Web services has a file of its own.
require("./web-services-admin.cjs")(test, people);

module.exports = cases;
