// Studio: the home page, creating an Agent, the models page, MCP, skills.
const fs = require("fs");
const path = require("path");
const crypto = require("crypto");
const { sleep, L, composer, visible, mainText, pageText, openChat, send, idle, api, tempAgent } = require("./page.cjs");
const lib = require("../lib.cjs");

const cases = [];
const test = (name, title, run, opts = {}) => cases.push({ name, title, run, ...opts });

async function studio(t, route = "/manage") {
  await t.page.goto(`${t.inst.app}${route}`, { waitUntil: "load" });
  await t.until("Studio 的导航出现", () => visible(L.studioNav(t.page, "模型")), 20000);
}

test("signin", "登录页：错的密钥说明原因，对的密钥进入；地址栏里的密钥用过就拿掉", async (t) => {
  const { page } = t;
  await page.goto(`${t.inst.app}/manage`, { waitUntil: "load" });
  // Without a key /manage is the landing page; its "进入工作空间" opens the sign-in.
  const heading = page.getByRole("heading", { name: /回到你的\s*工作空间/ });
  await t.until("落地页或登录页出现", async () => (await visible(heading)) || (await visible(page.getByRole("button", { name: /^进入工作空间/ }))), 15000);
  if (!(await visible(heading))) await page.getByRole("button", { name: /^进入工作空间/ }).first().click();
  await t.until("登录页出现", () => visible(heading), 10000);
  const byKey = page.getByRole("button", { name: "访问密钥", exact: true });
  if (await visible(byKey)) await byKey.click();
  // The landing page behind the dialog has buttons of the same name; take the dialog's.
  const dialog = page.getByRole("dialog").filter({ has: heading });
  const door = (await visible(dialog)) ? dialog : page.locator("body");
  const enter = door.getByRole("button", { name: "进入工作空间", exact: true }).last();
  const field = door.getByLabel("访问密钥", { exact: true });
  t.must(await visible(field), "有“访问密钥”输入框");
  t.step("错的密钥");
  await field.fill(`e2e-wrong-${crypto.randomBytes(4).toString("hex")}`);
  await enter.click();
  await t.until("说明为什么进不去", async () => /这个密钥不对/.test(await pageText(page)), 10000)
    .then(() => t.check(true, "错的密钥：说“这个密钥不对”，并说怎么办"), () => t.check(false, "错的密钥：说“这个密钥不对”，并说怎么办"));
  t.check(await visible(field), "进不去时还停在登录页，输入框还在");
  t.step("对的密钥");
  await field.fill(t.inst.token);
  await enter.click();
  await t.until("进入 Studio", () => visible(L.studioNav(page, "模型")), 15000)
    .then(() => t.check(true, "对的密钥进入工作空间"), () => t.check(false, "对的密钥进入工作空间"));
  t.step("地址里带密钥");
  const other = await t.newPage({ token: t.inst.token });
  await t.until("进入 Studio", () => visible(L.studioNav(other, "模型")), 15000);
  t.check(!/token=/.test(other.url()), "用 ?token= 打开之后，地址栏里不再有密钥");
}, { noSignIn: true });

test("visitor", "没登录时：落地页和会话链接都停在门口，不请求要登录才能用的接口", async (t) => {
  const { page } = t;
  // Behind the gate: every /api/ path but the three that speak for themselves
  // and public shares (web/server.go, withToken). A page nobody is signed in
  // on asks who is signed in and nothing else; each further request would be
  // refused, one error in the console apiece.
  const asked = [];
  page.on("request", (request) => {
    const pathname = new URL(request.url()).pathname;
    if (pathname.startsWith("/api/") && !/^\/api\/(auth\/status|login|logout|share\/)/.test(pathname)) asked.push(pathname);
  });
  const said = () => `${asked.length} 次${asked.length ? "：" + [...new Set(asked)].join("、") : ""}`;
  // Long enough for a timer to fire (the chat page polls every four seconds),
  // with the window coming back into view on the way.
  const linger = async () => {
    await sleep(4500);
    await page.evaluate(() => { window.dispatchEvent(new Event("focus")); document.dispatchEvent(new Event("visibilitychange")); });
    await sleep(1000);
  };
  t.step("落地页");
  await page.goto(`${t.inst.app}/manage`, { waitUntil: "load" });
  await t.until("落地页出现", () => visible(page.getByRole("button", { name: /^进入工作空间/ }).first()), 15000);
  await linger();
  t.check(asked.length === 0, `落地页没有请求要登录才能用的接口（${said()}）`);
  t.step("会话链接");
  asked.length = 0;
  await page.goto(t.inst.chat, { waitUntil: "load" });
  await t.until("门口的登录框出现", () => visible(page.getByLabel("访问密钥", { exact: true }).first()), 15000);
  await linger();
  t.check(asked.length === 0, `没登录打开会话链接：停在门口，没有请求要登录才能用的接口（${said()}）`);
  t.step("带着失效的密钥");
  asked.length = 0;
  await page.goto(`${t.inst.app}/manage?token=e2e-gone-${crypto.randomBytes(4).toString("hex")}`, { waitUntil: "load" });
  await t.until("登录框出现并说是链接里的密钥", async () => (await visible(page.getByLabel("访问密钥", { exact: true }).first())) && /链接里的密钥/.test(await pageText(page)), 15000)
    .then(() => t.check(true, "链接里的密钥不对：停在登录框，说是链接里的密钥"), () => t.check(false, "链接里的密钥不对：停在登录框，说是链接里的密钥"));
  await sleep(1500);
  t.check(asked.length === 0, `链接里的密钥不对：没有请求要登录才能用的接口（${said()}）`);
}, { noSignIn: true });

test("studio-home", "Studio 首页：导航、示例 Agent、搜索", async (t) => {
  const { page } = t;
  await studio(t);
  for (const name of ["我的 Agent", "模型", "MCP", "技能"]) t.check(await visible(L.studioNav(page, name)), `导航里有“${name}”`);
  // The list is drawn after the navigation: wait for it rather than look once.
  await t.until("有“新建 Agent”", () => visible(page.getByRole("button", { name: "新建 Agent", exact: true })), 10000)
    .then(() => t.check(true, "有“新建 Agent”"), () => t.check(false, "有“新建 Agent”"));
  // An Agent's card (board 30): the whole card enters its conversation.
  const card = page.getByRole("button", { name: /代码讲解/ }).filter({ hasNotText: /更多/ }).first();
  await t.until("示例 Agent 在列表里", () => visible(card), 10000)
    .then(() => t.check(true, "示例 Agent “代码讲解”在列表里"), () => t.check(false, "示例 Agent “代码讲解”在列表里"));
  t.step("搜索");
  const search = page.getByLabel("搜索 Agent 和会话");
  await search.fill("没有这个名字的Agent");
  await t.until("搜不到时列表变空", async () => !(await visible(card)), 5000).then(() => t.check(true, "搜一个不存在的名字，列表里没有它"), () => t.check(false, "搜一个不存在的名字，列表里没有它"));
  await search.fill("代码");
  await t.until("搜到示例 Agent", () => visible(card), 5000).then(() => t.check(true, "按名字的一部分能搜到"), () => t.check(false, "按名字的一部分能搜到"));
  t.step("点卡片");
  await card.click();
  await t.until("进入它的对话", async () => page.url().includes(`/agents/${t.inst.agentId}/chat`), 10000)
    .then(() => t.check(true, "点卡片进入这个 Agent 的对话"), () => t.check(false, "点卡片进入这个 Agent 的对话"));
});

// Walk of 2026-11-15, items 2 and 3: back to yesterday's conversation in one
// click, and a sentence found without first remembering which Agent heard it.
test("studio-home-sessions", "首页的会话：最近的会话一点就回到那场会话（会话模式）；搜索也搜说过的话，选中落在那句话上；卡片上的“上次用是”打开那场会话", async (t) => {
  const { page } = t;
  const tag = `暗号${crypto.randomBytes(3).toString("hex")}`;
  const start = async () => {
    const conv = await api(t.inst, "POST", `/api/apps/${t.inst.agentId}/sessions`, {});
    const sid = conv.id || conv.session_id;
    t.after(() => api(t.inst, "DELETE", `/api/sessions/${sid}`).catch(() => {}));
    return sid;
  };
  const say = async (sid, prompt, messages) => {
    await api(t.inst, "POST", `/api/sessions/${sid}/messages`, { prompt });
    await t.until("这一轮结束", async () => {
      const snap = (await api(t.inst, "GET", `/api/sessions/${sid}?view=lite`)).snapshot || {};
      return !((snap.live && snap.live.active) || (snap.run && snap.run.active)) && (snap.messages || []).length >= messages;
    }, 30000);
  };
  // One whose name has the word; one where it is only said later, under a
  // long answer, so that opening it at its latest would not show it.
  const named = await start();
  await say(named, `演示后续建议 ${tag} 首页`, 2);
  const said = await start();
  await say(said, "演示后续建议", 2);
  await say(said, `演示后续建议 记下${tag}`, 4);
  await say(said, "来一个很长的回答", 6);

  t.step("最近的会话");
  await studio(t);
  const sessions = page.getByTestId("home-sessions");
  const row = sessions.locator(`a[data-session="${said}"]`);
  await t.until("最近的会话里有刚说过话的那一场", () => visible(row), 15000)
    .then(() => t.check(true, "首页列出最近的会话，有刚说过话的那一场"), () => t.check(false, "首页列出最近的会话，有刚说过话的那一场"));
  t.check(/代码讲解/.test(await row.innerText().catch(() => "")), "这一行写着是哪个 Agent 的");
  await row.click();
  await t.until("进入那场会话", () => page.url().includes(`/agents/${t.inst.agentId}/chat?c=${said}`), 10000)
    .then(() => t.check(true, "一次点击进入那场会话"), () => t.check(false, `一次点击进入那场会话（地址 ${page.url().replace(/^https?:\/\/[^/]+/, "")}）`));
  const mode = page.getByTestId("assistant-mode-switch");
  await t.until("会话出现", async () => (await mainText(page)).includes(`记下${tag}`), 15000).catch(() => {});
  t.check((await mode.getAttribute("data-mode").catch(() => "session")) === "session", "落在会话模式，不是助理");

  t.step("搜索说过的话");
  await studio(t);
  await page.getByLabel("搜索 Agent 和会话").fill(tag);
  const hit = sessions.locator(`a[data-session="${said}"]`);
  await t.until("搜到只在后面说过这个词的那一场", () => visible(hit), 10000)
    .then(() => t.check(true, "首页的搜索框也搜会话里说过的话"), () => t.check(false, "首页的搜索框也搜会话里说过的话"));
  const hitText = await hit.innerText().catch(() => "");
  t.check(hitText.includes(tag) && /代码讲解/.test(hitText), `这一行带着说过的那句话和 Agent 的名字（${hitText.replace(/\s+/g, " ").slice(0, 80)}）`);
  t.check(await visible(sessions.locator(`a[data-session="${named}"]`)), "标题里有这个词的那一场也在");
  await hit.click();
  await t.until("进入那场会话", () => page.url().includes(`?c=${said}`), 10000);
  const shown = (needle) => page.evaluate((text) => {
    const el = [...document.querySelectorAll("[data-mid], [data-prose-mid]")].find((node) => (node.textContent || "").includes(text));
    if (!el) return false;
    const box = el.getBoundingClientRect();
    return box.bottom > 0 && box.top < innerHeight;
  }, needle);
  await t.until("落在那句话上", () => shown(`记下${tag}`), 15000)
    .then(() => t.check(true, "选中以后落在那句话上（在它下面还有一个很长的回答）"), () => t.check(false, "选中以后落在那句话上（在它下面还有一个很长的回答）"));

  t.step("卡片上的“上次用是”");
  await studio(t);
  const last = page.locator(`article[data-agent-id="${t.inst.agentId}"] [data-testid="agent-card-last"]`);
  await t.until("卡片上的“上次用是”是一个链接", () => visible(last), 10000).catch(() => {});
  const href = await last.getAttribute("href").catch(() => null);
  t.check(href === `/manage/agents/${t.inst.agentId}/chat?c=${said}`, `“上次用是”指向最近说过话的那一场（${href}）`);
  if (href) {
    await last.click();
    await t.until("进入那场会话", () => page.url().includes(`?c=${said}`), 10000)
      .then(() => t.check(true, "点它进入那场会话"), () => t.check(false, "点它进入那场会话"));
  }
}, { timeout: 150000 });

// Walk of 2026-11-15, item 39: published, an Agent could not be taken back.
test("studio-unpublish", "“发布与嵌入”里改回草稿：先问一句，答“取消”回到对话框；确定后成了草稿，定义没丢", async (t) => {
  const { page } = t;
  const made = await api(t.inst, "POST", "/api/manage/agents", {
    name: `改回草稿走查 ${crypto.randomBytes(2).toString("hex")}`, description: "e2e 走查建的，跑完删掉。", instructions: "这句说明要留着。", model: "demo-model", status: "ready", color: "indigo", icon: "spark", category: "general",
  });
  const id = (made.agent || made).id;
  t.after(() => lib.removeAgent(t.inst, id).catch(() => {}));
  await studio(t);
  const card = page.locator(`article[data-agent-id="${id}"]`);
  await t.until("新 Agent 的卡片", () => visible(card), 10000);
  await card.hover();
  await card.getByRole("button", { name: /更多/ }).click();
  await page.getByRole("menuitem", { name: "发布与嵌入" }).click();
  const back = page.getByTestId("publish-unpublish");
  await t.until("对话框里有“改回草稿”", () => visible(back), 5000)
    .then(() => t.check(true, "“发布与嵌入”里有“改回草稿”"), () => t.check(false, "“发布与嵌入”里有“改回草稿”"));
  const current = async () => ((await api(t.inst, "GET", "/api/manage/agents")).agents || []).find((a) => a.id === id);
  t.step("先答“取消”");
  await back.click();
  const box = page.locator(".pg-confirm");
  await t.until("先问一句", () => visible(box.getByRole("button", { name: "取消" })), 5000);
  await box.getByRole("button", { name: "取消" }).click();
  await t.until("回到对话框", () => visible(back), 5000)
    .then(() => t.check(true, "答“取消”回到对话框"), () => t.check(false, "答“取消”回到对话框"));
  t.check((await current())?.status === "ready", "答“取消”以后还是已发布");
  t.step("确定");
  // The box answered with 取消 fades out for a moment after it closes; a
  // click then found two "改回草稿" buttons. Wait for it to leave the page,
  // and answer the newest box.
  await t.until("上一个确认框没了", async () => (await box.count()) === 0, 5000).catch(() => {});
  await back.click();
  await t.until("又问一句", () => visible(box.last().getByRole("button", { name: "改回草稿" })), 5000);
  await box.last().getByRole("button", { name: "改回草稿" }).click();
  const after = await t.until("成了草稿", async () => { const a = await current(); return a && a.status === "draft" ? a : null; }, 10000).catch(() => null);
  t.check(!!after, "确定以后成了草稿");
  t.check(after?.instructions === "这句说明要留着。", "Agent 的说明没丢");
  await t.until("卡片上写着草稿", async () => /草稿/.test(await card.innerText().catch(() => "")), 5000)
    .then(() => t.check(true, "卡片上写着“草稿”"), () => t.check(false, "卡片上写着“草稿”"));
});

test("studio-create", "新建一个 Agent 并进入它的对话", async (t) => {
  const { page } = t;
  const name = `走查 Agent ${crypto.randomBytes(2).toString("hex")}`;
  await studio(t);
  await page.getByRole("button", { name: "新建 Agent", exact: true }).first().click();
  const nameBox = page.getByRole("textbox", { name: /^(名字|名称)/ });
  await t.until("创建对话框出现", () => visible(nameBox), 8000);
  await nameBox.fill(name);
  t.step("创建并开始会话");
  await page.getByRole("button", { name: /^创建并(开始会话|进入对话)$/ }).click();
  const id = await t.until("进入新 Agent 的对话页", async () => (page.url().match(/\/agents\/([^/]+)\/chat/) || [])[1], 15000);
  t.after(() => lib.removeAgent(t.inst, id).catch(() => {}));
  t.check(id !== t.inst.agentId, "进的是新建的那个 Agent");
  // The pressed button went with the dialog: focus is put in the new chat's
  // message box, not left on the page (walkthrough #34).
  await t.until("焦点进了输入框", () => page.evaluate(() => document.activeElement?.getAttribute("data-testid") === "composer-input"), 6000)
    .then(() => t.check(true, "创建以后焦点在新对话的输入框里"), async () => t.check(false, `创建以后焦点在新对话的输入框里（实际：${await page.evaluate(() => document.activeElement === document.body ? "页面" : document.activeElement?.outerHTML.slice(0, 80))}）`));
  await openChat(t, page.url());
  t.check((await pageText(page)).includes(name), "页面上写着新 Agent 的名字");
  t.step("在新 Agent 里说一句");
  await send(t, "你好");
  await t.until("回答出现", async () => /想从哪里开始/.test(await mainText(page)), 20000);
  await idle(t);
  t.check(true, "新 Agent 能对话");
  const listed = await api(t.inst, "GET", "/api/manage/agents");
  const agents = Array.isArray(listed) ? listed : listed.agents || listed.items || [];
  t.check(agents.some((a) => (a.id || a.ID) === id && a.name === name), "接口里也有这个 Agent，名字一致");
});

// The new-Agent dialog is a modal <dialog>, in the browser's top layer. Its
// 更多 menu used to be drawn on the page's body, behind it: nothing showed,
// and no template past the row, nor 存为模板 or 管理模板, could be reached
// (12-04). PgMenu now draws it inside the dialog.
test("studio-template-menu", "新建 Agent 对话框里的“更多”：菜单在对话框里看得见、点得到，Esc 只关菜单", async (t) => {
  const { page } = t;
  // A template of the case's own, so there is one past the four in the row.
  const name = `菜单模板 ${crypto.randomBytes(2).toString("hex")}`;
  const made = await api(t.inst, "POST", "/api/manage/templates", {
    name, description: "e2e 走查建的，跑完删掉。", instructions: "这句说明来自 e2e 的模板。", icon: "spark", color: "#5965e8", category: "general", starters: [],
  });
  t.after(() => api(t.inst, "DELETE", `/api/manage/templates/${encodeURIComponent(made.id)}`).catch(() => {}));
  await studio(t);
  await page.getByRole("button", { name: "新建 Agent", exact: true }).first().click();
  await t.until("新建对话框出现", () => visible(page.getByRole("textbox", { name: /^(名字|名称)/ })), 8000);
  const dialog = page.locator("dialog[open]");
  const more = dialog.getByRole("button", { name: "更多", exact: true });
  const menu = page.getByRole("menu", { name: "更多" });

  t.step("打开“更多”");
  await more.click();
  await t.until("菜单出现", () => visible(menu), 5000);
  t.check((await dialog.getByRole("menu").count()) === 1, "菜单在打开的对话框里");
  t.check(await menu.evaluate((el) => {
    const box = el.getBoundingClientRect();
    const hit = document.elementFromPoint(box.left + 24, box.top + 18);
    return !!hit && el.contains(hit);
  }), "菜单没被对话框盖住：点菜单上的一处，点到的是菜单");

  t.step("Esc");
  await page.keyboard.press("Escape");
  await t.until("菜单收起", async () => !(await visible(menu)), 3000);
  t.check((await dialog.count()) === 1, "Esc 只关菜单，对话框还开着");
  t.check(await more.evaluate((el) => el === document.activeElement), "Esc 以后焦点回到“更多”");

  t.step("从菜单选模板");
  await more.click();
  await page.getByRole("menuitem", { name, exact: true }).click();
  // The box holds the template's description and then its instructions.
  await t.until("模板填进表单", async () => (await dialog.getByRole("textbox", { name: "它做什么" }).inputValue()).includes("这句说明来自 e2e 的模板。"), 5000)
    .then(() => t.check(true, "选菜单里的模板：说明填进表单"), () => t.check(false, "选菜单里的模板：说明填进表单"));
  t.check((await dialog.getByRole("button", { name, exact: true, pressed: true }).count()) === 1, "选的模板换进模板行并选中");

  t.step("把现在填的存为模板…");
  await more.click();
  await page.getByRole("menuitem", { name: "把现在填的存为模板…" }).click();
  const templateName = dialog.getByRole("textbox", { name: "模板名称" });
  await t.until("存模板的表单出现", () => visible(templateName), 3000);
  t.check(await templateName.evaluate((el) => el === document.activeElement), "存模板的表单打开，焦点在模板名称框");

  t.step("管理模板…");
  await more.click();
  await page.getByRole("menuitem", { name: "管理模板…" }).click();
  await t.until("模板列表出现", () => visible(dialog.getByRole("button", { name: `删除模板“${name}”` })), 3000)
    .then(() => t.check(true, "管理模板：列表里有这个模板和它的删除按钮"), () => t.check(false, "管理模板：列表里有这个模板和它的删除按钮"));
});

// Which key the scripted model was last asked with: mock_model.py writes a
// short hash of each model-list request's Authorization header, never the key.
const keyHash = (key) => crypto.createHash("sha256").update(`Bearer ${key}`).digest("hex").slice(0, 16);
function lastKeySeen(work) {
  try { return fs.readFileSync(path.join(work, "logs", "mock-requests.jsonl.auth"), "utf8").trim().split("\n").pop(); } catch { return ""; }
}

test("studio-models", "模型页：换一个密钥，再改一个字段保存，刷新后改动还在、密钥没有丢", async (t) => {
  const { page } = t;
  // A throwaway test value for this throwaway instance; never printed. This
  // instance's provider names its key by environment variable (key_env), so
  // the page hands a typed key to the running server, not to providers.json.
  const key = `e2e-test-${crypto.randomBytes(8).toString("hex")}`;
  const file = path.join(t.inst.work, "home", ".pogo", "providers.json");
  const read = () => JSON.parse(fs.readFileSync(file, "utf8"));
  const unsaved = () => page.getByText(/处修改还没保存/);
  const save = async () => {
    await page.getByRole("button", { name: "保存", exact: true }).click();
    await t.until("保存完（页头的“还没保存”消失）", async () => !(await visible(unsaved())), 10000);
  };
  const testConnection = async (label) => {
    await page.getByRole("button", { name: "测试连接" }).first().click();
    return t.until(`${label}：测试连接的结果`, async () => /连接正常，找到 \d+ 个模型/.test(await pageText(page)), 10000).then(() => true, () => false);
  };
  await studio(t, "/manage/models");
  const before = read();
  t.step("换一个密钥");
  await page.getByRole("button", { name: "更换" }).first().click();
  await page.getByLabel(/^密钥/).first().fill(key);
  await t.until("页头说有改动没保存", () => visible(unsaved()), 5000);
  await save();
  const config = await api(t.inst, "GET", "/api/config");
  t.check(!JSON.stringify(config).includes(key), "读配置的接口不把密钥发回浏览器");
  t.must(!fs.readFileSync(file, "utf8").includes(key), "密钥不写进 providers.json（这个接口的密钥来自环境变量）");

  t.step("改“最多输出”");
  const old = before.models.find((m) => m.id === "demo-model").max_tokens;
  const want = old === 4096 ? 8192 : 4096;
  await page.getByRole("button", { name: "编辑 demo-model" }).click();
  await page.getByLabel("最多输出").fill(String(want));
  await page.getByRole("button", { name: "完成", exact: true }).click();
  await t.until("页头说有改动没保存", () => visible(unsaved()), 5000);
  await save();

  t.step("刷新");
  await page.reload({ waitUntil: "load" });
  await t.until("模型列表出现", () => visible(page.getByRole("table", { name: "模型列表" })), 15000);
  const row = page.getByRole("row", { name: /demo-model/ });
  t.check(new RegExp(`${want / 1024}K`).test(await row.innerText()), `刷新后列表里“最多输出”是 ${want / 1024}K`);
  await page.getByRole("button", { name: "编辑 demo-model" }).click();
  t.check((await page.getByLabel("最多输出").inputValue()) === String(want), `刷新后表单里是 ${want}`);
  const after = read();
  t.check(after.models.find((m) => m.id === "demo-model").max_tokens === want, "providers.json 里是新值");
  t.check(JSON.stringify(after.providers) === JSON.stringify(before.providers), "接口那一段（地址、密钥的环境变量名、其他字段）原样没动");
  t.check(/已保存/.test(await page.getByRole("group", { name: /密钥/ }).first().innerText().catch(() => "")), "页面上密钥显示“已保存”");
  t.step("测试连接");
  t.check(await testConnection("刷新后"), "测试连接：连接正常");
  t.check(lastKeySeen(t.inst.work) === keyHash(key), "模型收到的是刚才换上的密钥（保存别的字段没有把它冲掉）");
}, { serial: true });

// The list a connection test returns is where a model is added from: it had to
// be read there, remembered, and typed into the table.
test("studio-listed-models", "测试连接后列在接口下面的模型：每个能“添加”，加进模型列表后写着“已添加”、没有按钮；已有的、名字挂在别的接口下的一开始就没有按钮；上下文和最多输出按接口给的填，没给就填 1M 和 64K", async (t) => {
  const { page } = t;
  const file = path.join(t.inst.work, "home", ".pogo", "providers.json");
  const before = fs.readFileSync(file, "utf8");
  t.after(() => api(t.inst, "PUT", "/api/config", { raw: before }));
  // Two more providers: one with a model of its own, one with none.
  const start = JSON.parse(before);
  start.providers.other = { ...start.providers.mock };
  start.providers.empty = { ...start.providers.mock };
  start.providers.ollama = { ...start.providers.mock };
  start.models.push({ id: "e2e-elsewhere", provider: "other" });
  await api(t.inst, "PUT", "/api/config", { raw: JSON.stringify(start, null, 2) });
  // "b" comes with its limits, as DeepSeek and Kimi list them; the others with
  // a name alone, as most do. An Ollama server is asked about each model.
  const listed = [{ id: "demo-model" }, { id: "e2e-listed-a" }, { id: "e2e-elsewhere" }, { id: "e2e-listed-b", display_name: "Listed B", context_window: 262144, max_output_tokens: 393216 }, { id: "e2e-listed-c" }, { id: "e2e-ollama" }];
  const asked = [];
  await page.route("**/api/config/probe-metadata", (route) => {
    const request = route.request().postDataJSON();
    if (request.preset !== "vllm") asked.push(`${request.preset} ${request.name} ${request.model}`);
    const body = request.preset === "vllm" ? { object: "list", data: listed } : { parameters: "stop \"<end>\"", model_info: { "general.architecture": "gemma4", "gemma4.context_length": 131072 } };
    return route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({ ok: true, status: 200, status_text: "200 OK", body: JSON.stringify(body) }) });
  });
  const saved = () => JSON.parse(fs.readFileSync(file, "utf8")).models;
  const table = page.getByRole("table", { name: "模型列表" });
  // What a test found is listed in place, under the test of the interface it
  // was run on (it was a dialog when this case was first written): a row a model, with "添加" where
  // it can be added, "已添加" where it is in the table under this interface,
  // and where the name is under another, a line that says which.
  const panel = (name) => page.locator(".provider").filter({ has: page.getByRole("button", { name: new RegExp(`^${name}\\b`) }) });
  const box = (name) => panel(name).getByTestId("provider-tested-model-list");
  const item = (name, id) => box(name).getByRole("listitem").filter({ has: page.getByText(id, { exact: true }) });
  const add = (name, id) => item(name, id).getByRole("button", { name: `添加 ${id}`, exact: true });
  const marked = async (name, id) => (await visible(item(name, id).getByText("已添加", { exact: true }))) && (await item(name, id).getByRole("button").count()) === 0;
  const open = async (name) => {
    await page.getByRole("button", { name: new RegExp(`^${name}\\b`), expanded: false }).click();
    const test = panel(name).getByRole("button", { name: "测试连接", exact: true });
    await t.until(`${name} 展开`, () => visible(test), 5000);
    await test.click();
    await t.until(`${name} 的模型列在测试下面`, () => visible(box(name)), 5000);
    await sleep(300);
  };
  const close = async (name) => {
    await page.getByRole("button", { name: new RegExp(`^${name}\\b`), expanded: true }).click();
    await t.until(`${name} 收起`, async () => !(await visible(box(name))), 5000);
  };
  await studio(t, "/manage/models");
  await t.until("模型列表出现", () => visible(table), 10000);

  t.step("一开始");
  await open("mock");
  t.check(await marked("mock", "demo-model"), "已经在模型列表里的：写着“已添加”，没有按钮");
  t.check((await item("mock", "e2e-elsewhere").getByRole("button").count()) === 0 && /用的是接口 other/.test(await item("mock", "e2e-elsewhere").innerText()), "名字已经挂在别的接口下的：没有按钮，写明在哪个接口");
  t.check(await add("mock", "e2e-listed-a").isEnabled() && await add("mock", "e2e-listed-b").isEnabled(), "还没加的：有“添加”，能点");

  t.step("鼠标添加");
  await add("mock", "e2e-listed-a").click();
  await t.until("第一个加上了", () => marked("mock", "e2e-listed-a"), 5000)
    .then(() => t.check(true, "点了以后写着“已添加”，按钮没了"), () => t.check(false, "点了以后写着“已添加”，按钮没了"));
  t.check(/新加了 1 个，保存后生效/.test(await box("mock").innerText()), "列表下面说新加了几个、保存后生效");
  t.check(/接口没给上下文，先按默认填：上下文 1M，最多输出 64K/.test(await item("mock", "e2e-listed-a").innerText()), "接口没给上下文的：那一行写明先按 1M 和 64K 填");
  t.step("键盘添加");
  await add("mock", "e2e-listed-b").focus();
  await page.keyboard.press("Enter");
  await t.until("第二个也加上了", () => marked("mock", "e2e-listed-b"), 5000);
  t.check(await add("mock", "e2e-listed-c").evaluate((el) => el === document.activeElement), "用键盘添加以后，焦点到下一个能点的按钮");
  t.check(/上下文 256K（接口给的），最多输出 25K/.test(await item("mock", "e2e-listed-b").innerText()), "接口给了上下文的：按接口的填，最多输出不超过快压缩时还剩的地方");
  t.check(asked.length === 0, `不是 Ollama 的接口不多问一次（${asked.join("、") || "没有"}）`);
  const row = (id) => table.getByRole("row", { name: new RegExp(id) });
  const cells = async (id) => (await row(id).getByRole("cell").allInnerTexts()).slice(1, 4).map((text) => text.trim()).join(" ");
  t.check((await cells("e2e-listed-a")) === "mock 1M 64K" && (await cells("e2e-listed-b")) === "mock 256K 25K", `两个模型都在模型列表里，接口、上下文、最多输出对（${await cells("e2e-listed-a")}；${await cells("e2e-listed-b")}）`);
  t.check(saved().every((m) => !/e2e-listed/.test(m.id)), "保存以前没有写进 providers.json");

  t.step("还没有模型的接口");
  await close("mock");
  await open("empty");
  await add("empty", "e2e-listed-c").click();
  await sleep(300);
  t.check(await visible(box("empty")) && await marked("empty", "e2e-listed-c"), "给还没有模型的接口加第一个：列表还在，可以接着加");
  t.check(/用的是接口 mock/.test(await item("empty", "e2e-listed-a").innerText()) && (await item("empty", "e2e-listed-a").getByRole("button").count()) === 0, "刚加到 mock 下的，在这里没有按钮，写明在 mock 下");

  t.step("Ollama");
  await close("empty");
  await open("ollama");
  await add("ollama", "e2e-ollama").click();
  await t.until("加上了", () => marked("ollama", "e2e-ollama"), 5000);
  t.check(asked.join() === "ollama-show ollama e2e-ollama" && (await cells("e2e-ollama")) === "ollama 128K 16K", `Ollama 的列表只有名字：再问一次这个模型的上下文（${asked.join("、")}；${await cells("e2e-ollama")}）`);

  t.step("保存");
  await page.getByRole("button", { name: "保存", exact: true }).click();
  await t.until("写进了 providers.json", async () => saved().some((m) => m.id === "e2e-ollama"), 10000);
  const got = Object.fromEntries(saved().map((m) => [m.id, `${m.provider} ${m.context_window} ${m.max_tokens}`]));
  t.check(got["e2e-listed-a"] === "mock 1048576 65536" && got["e2e-listed-b"] === "mock 262144 25600" && got["e2e-listed-c"] === "empty 1048576 65536" && got["e2e-ollama"] === "ollama 131072 16384", `保存后各在自己的接口下，上下文和最多输出写进了文件（${["a", "b", "c"].map((x) => got[`e2e-listed-${x}`]).join("；")}；${got["e2e-ollama"]}）`);
  t.check(got["e2e-elsewhere"] === "other undefined undefined", "没动过的模型还是原样");

  t.step("删掉一行");
  await page.getByRole("button", { name: "e2e-listed-a 的更多操作" }).click();
  await page.getByRole("menuitem", { name: "删除", exact: true }).click();
  await close("ollama");
  await open("mock");
  t.check(await add("mock", "e2e-listed-a").isEnabled() && await marked("mock", "e2e-listed-b"), "从模型列表里删掉以后，又能添加了");
}, { serial: true });

test("studio-models-sort", "模型列表的四列都能排序：升序、降序、再点回到原来的顺序；编辑时那一行不跳走；保存不改配置文件里的顺序", async (t) => {
  const { page } = t;
  const file = path.join(t.inst.work, "home", ".pogo", "providers.json");
  const before = fs.readFileSync(file, "utf8");
  t.after(() => api(t.inst, "PUT", "/api/config", { raw: before }));
  const start = JSON.parse(before);
  start.providers.another = { ...start.providers.mock };
  start.models = [
    { id: "demo-model", provider: "mock", context_window: 200000, max_tokens: 8192 },
    { id: "sort-5.10", provider: "another", context_window: 1048576, max_tokens: 65536 },
    { id: "demo-small", provider: "mock", context_window: 28000, max_tokens: 2048 },
    { id: "sort-5.9", provider: "another" },
    { id: "demo-fast", provider: "mock", context_window: 128000, max_tokens: 16384 },
  ];
  start.default = "demo-model";
  await api(t.inst, "PUT", "/api/config", { raw: JSON.stringify(start, null, 2) });
  const fileOrder = start.models.map((m) => m.id);
  const table = page.getByRole("table", { name: "模型列表" });
  const head = (name) => table.getByRole("columnheader", { name, exact: true });
  const press = async (name) => { await head(name).getByRole("button").click(); await sleep(150); };
  // The first cell of every row that has one: the model's name, without the "默认" beside it.
  const shown = async () => {
    const names = [];
    for (const row of await table.getByRole("row").all()) {
      const cell = row.getByRole("cell").first();
      if (!(await row.getByRole("cell").count())) continue;
      const name = (await cell.innerText()).split("\n")[0].trim();
      if (fileOrder.includes(name) || /^(zzz|新模型)/.test(name)) names.push(name);
    }
    return names;
  };
  const is = async (want, text) => { const got = await shown(); t.check(JSON.stringify(got) === JSON.stringify(want), `${text}（${got.join("、")}）`); };
  await studio(t, "/manage/models");
  await t.until("模型列表出现", () => visible(table), 10000);

  t.step("名称");
  await is(fileOrder, "一开始是配置文件里的顺序");
  await press("名称");
  await is(["demo-fast", "demo-model", "demo-small", "sort-5.9", "sort-5.10"], "点一下：按名称升序，名字里的数字按大小排");
  t.check((await head("名称").getAttribute("aria-sort")) === "ascending", "表头标着升序");
  await press("名称");
  await is(["sort-5.10", "sort-5.9", "demo-small", "demo-model", "demo-fast"], "再点：降序");
  t.check((await head("名称").getAttribute("aria-sort")) === "descending", "表头标着降序");
  await press("名称");
  await is(fileOrder, "第三下：回到原来的顺序");
  t.check((await head("名称").getAttribute("aria-sort")) === "none", "表头不再标着排序");

  t.step("接口、上下文、最多输出");
  await press("接口");
  await is(["sort-5.10", "sort-5.9", "demo-model", "demo-small", "demo-fast"], "按接口：同一个接口的保持原来的先后");
  await press("上下文");
  await is(["demo-small", "demo-fast", "demo-model", "sort-5.10", "sort-5.9"], "换一列：按上下文从小到大，没填的在最后");
  t.check((await head("接口").getAttribute("aria-sort")) === "none", "换列以后，前一列不再标着排序");
  await press("上下文");
  await is(["sort-5.10", "demo-model", "demo-fast", "demo-small", "sort-5.9"], "从大到小，没填的还在最后");
  await press("最多输出");
  await is(["demo-small", "demo-model", "demo-fast", "sort-5.10", "sort-5.9"], "按最多输出从小到大");

  t.step("编辑时不跳走");
  await press("名称");
  await page.getByRole("button", { name: "编辑 demo-fast" }).click();
  await table.getByLabel(/^名称/).last().fill("zzz");
  await is(["zzz", "demo-model", "demo-small", "sort-5.9", "sort-5.10"], "正在改名的那一行留在原处");
  await table.getByRole("button", { name: "完成", exact: true }).click();
  await sleep(150);
  await is(["demo-model", "demo-small", "sort-5.9", "sort-5.10", "zzz"], "改完（完成）以后排到新名字该在的地方");

  t.step("排着序添加");
  await page.getByRole("button", { name: "添加模型", exact: true }).click();
  await sleep(200);
  await is(["demo-model", "demo-small", "sort-5.9", "sort-5.10", "zzz", "新模型"], "新加的一行在最后");
  t.check(await table.getByLabel(/^名称/).last().evaluate((el) => el === document.activeElement), "光标在它的名称里");
  await table.getByLabel(/^名称/).last().fill("sort-5.2");
  await table.getByRole("button", { name: "完成", exact: true }).click();

  t.step("保存");
  await page.getByRole("button", { name: "保存", exact: true }).click();
  await t.until("写进了 providers.json", async () => JSON.parse(fs.readFileSync(file, "utf8")).models.some((m) => m.id === "sort-5.2"), 10000);
  const saved = JSON.parse(fs.readFileSync(file, "utf8")).models.map((m) => m.id);
  t.check(JSON.stringify(saved) === JSON.stringify(["demo-model", "sort-5.10", "demo-small", "sort-5.9", "zzz", "sort-5.2"]), `配置文件里的顺序没有跟着排序变（${saved.join("、")}）`);
  t.check((await head("名称").getAttribute("aria-sort")) === "ascending", "保存以后排序还在");
}, { serial: true });

// Leaving with edits that are not saved: the box's own answer saves them and
// goes on. It was "留在这一页", which left the user to find the save button and
// to leave again.
test("studio-leave", "模型页加了模型没保存就去别的页：弹框的“保存配置”存好再走，Esc 留下，“放弃修改”不存；同名的两个模型也能存好就走", async (t) => {
  const { page } = t;
  const file = path.join(t.inst.work, "home", ".pogo", "providers.json");
  const before = fs.readFileSync(file, "utf8");
  t.after(() => api(t.inst, "PUT", "/api/config", { raw: before }));
  const saved = (id) => JSON.parse(fs.readFileSync(file, "utf8")).models.filter((m) => m.id === id).length;
  const table = page.getByRole("table", { name: "模型列表" });
  const row = (id) => table.getByRole("row", { name: new RegExp(id) });
  const box = page.getByRole("dialog", { name: "放弃还没保存的修改吗？" });
  const answer = (name) => box.getByRole("button", { name, exact: true });
  const at = (section) => t.until(`到了 /manage/${section}`, async () => new URL(page.url()).pathname === `/manage/${section}`, 10000).then(() => true, () => false);
  const models = async () => {
    await L.studioNav(page, "模型").click();
    await t.until("模型列表出现", () => visible(table), 10000);
  };
  const add = async (id) => {
    await page.getByRole("button", { name: "添加模型", exact: true }).click();
    await table.getByLabel(/^名称/).last().fill(id);
    await t.until("页头说有改动没保存", () => visible(page.getByText(/处修改还没保存/).first()), 5000);
  };
  const leave = async (name) => {
    await L.studioNav(page, name).click();
    await t.until("离开前问一句", () => visible(answer("保存配置")), 5000);
    await sleep(300);
  };
  await studio(t, "/manage/models");
  await t.until("模型列表出现", () => visible(table), 10000);

  t.step("Esc 留下");
  await add("e2e-leave-a");
  await leave("技能");
  t.check(await visible(answer("放弃修改")) && !(await visible(answer("留在这一页"))), "弹框里是“放弃修改”和“保存配置”");
  t.check(await page.evaluate(() => (document.activeElement.textContent || "").trim()) === "保存配置", "焦点在“保存配置”上");
  await page.keyboard.press("Escape");
  await t.until("弹框关掉", async () => !(await visible(box)), 5000);
  t.check(new URL(page.url()).pathname === "/manage/models" && await visible(row("e2e-leave-a").first()) && saved("e2e-leave-a") === 0, "按 Esc：留在模型页，改动还在，没有保存");

  t.step("保存配置");
  await leave("技能");
  await answer("保存配置").click();
  t.check(await at("skills"), "点“保存配置”：去了技能页");
  t.check(saved("e2e-leave-a") === 1, "点“保存配置”：新模型写进了 providers.json");
  await t.until("弹框关掉", async () => !(await visible(box)), 5000);
  await sleep(600);
  t.check(!(await visible(box)), "没有再问第二次");

  t.step("同名的第二个模型");
  await models();
  await add("e2e-leave-a");
  await leave("技能");
  await answer("保存配置").click();
  t.check(await at("skills") && saved("e2e-leave-a") === 2, "同名的第二个模型：也存好就走");
  await models();
  t.check(!(await visible(page.getByText(/处修改还没保存/).first())), "回来以后页头不说还有改动没保存");

  t.step("放弃修改");
  await add("e2e-leave-b");
  await leave("MCP");
  await answer("放弃修改").click();
  t.check(await at("mcp") && saved("e2e-leave-b") === 0, "点“放弃修改”：离开，没有保存");
  await models();
  t.check(await row("e2e-leave-b").count() === 0, "回来以后那一行没有了");
}, { serial: true });

test("studio-mcp", "MCP 页：打开“添加连接”，焦点在对话框里，Esc 关掉后焦点回到按钮", async (t) => {
  const { page } = t;
  await studio(t, "/manage/mcp");
  const trigger = page.getByRole("button", { name: "添加连接" }).first();
  await t.until("“添加连接”出现", () => visible(trigger), 10000);
  await trigger.click();
  const dialog = page.getByRole("dialog", { name: "添加 MCP 连接" });
  await t.until("对话框出现", () => visible(dialog), 5000);
  await sleep(300);
  const inside = () => dialog.evaluate((el) => el.contains(document.activeElement));
  t.check(await inside(), "打开后焦点在对话框里");
  for (let i = 0; i < 15; i += 1) await page.keyboard.press("Tab");
  t.check(await inside(), "按 15 次 Tab 焦点还在对话框里");
  t.step("Esc");
  await page.keyboard.press("Escape");
  await t.until("对话框关掉", async () => !(await visible(dialog)), 5000)
    .then(() => t.check(true, "Esc 关掉对话框"), () => t.check(false, "Esc 关掉对话框"));
  await sleep(300);
  t.check(await page.evaluate(() => (document.activeElement && document.activeElement.textContent || "").trim() === "添加连接"), "关掉后焦点回到“添加连接”");
});

test("studio-skills", "技能页列出内置技能，点一个打开详情，Esc 关掉", async (t) => {
  const { page } = t;
  await studio(t);
  await L.studioNav(page, "技能").click();
  await t.until("技能页打开", async () => /\/manage\/skills/.test(page.url()), 8000);
  const builtIn = L.main(page).getByText("内置", { exact: true });
  await t.until("技能列表出现", async () => (await builtIn.count()) > 0, 10000);
  t.check((await builtIn.count()) >= 3, `列出了内置技能（${await builtIn.count()} 个）`);
  t.step("看详情");
  const first = L.main(page).getByRole("button", { name: "办公文档", exact: true });
  t.must(await visible(first), "有“办公文档”这个技能");
  await first.click();
  const panel = page.getByRole("dialog");
  const opened = await t.until("详情打开", () => visible(panel), 5000).catch(() => false);
  t.check(!!opened && /办公文档/.test(await panel.innerText().catch(() => "")), "点技能打开它的详情");
  if (opened) {
    await page.keyboard.press("Escape");
    await t.until("详情关掉", async () => !(await visible(panel)), 5000)
      .then(() => t.check(true, "Esc 关掉详情"), () => t.check(false, "Esc 关掉详情"));
  }
});

// The Agent's backup model (parity item 1, core-finish's fallback_model).
test("agent-fallback", "Agent 的“备用模型”：勾了第二个模型才能选，存下来以后再打开还在，取消勾选就跟着去掉", async (t) => {
  const { page } = t;
  const name = `走查备用 ${crypto.randomBytes(2).toString("hex")}`;
  const made = await api(t.inst, "POST", "/api/manage/agents", {
    name, description: "e2e 走查建的，跑完删掉。", instructions: "简短回答。", model: "demo-model", models: ["demo-model", "demo-fast"],
    status: "ready", color: "indigo", icon: "spark", category: "general",
  });
  const id = (made.agent || made).id;
  t.after(() => lib.removeAgent(t.inst, id).catch(() => {}));
  const saved = async () => {
    const body = await api(t.inst, "GET", "/api/manage/agents");
    return ((Array.isArray(body) ? body : body.agents || body.items || []).find((a) => a.id === id) || {}).fallback_model || "";
  };
  const dialog = page.getByRole("dialog", { name: `编辑 ${name}` });
  const select = dialog.getByRole("combobox", { name: "备用模型" });
  async function openModels() {
    await studio(t);
    await page.getByRole("button", { name: `${name} 更多操作` }).click();
    await page.getByRole("menuitem", { name: "编辑" }).click();
    await t.until("编辑对话框出现", () => visible(dialog), 8000);
    await dialog.getByRole("button", { name: /^模型/ }).click();
    await t.until("模型一栏打开", () => visible(select), 5000);
  }
  await openModels();
  t.check(/额度用完时直接换到它接着做/.test(await dialog.getByRole("group", { name: "模型" }).innerText()), "下面写着它做什么：“额度用完时直接换到它接着做”");
  t.check(await select.evaluate((el) => el.getAttribute("aria-describedby") === "agent-fallback-hint"), "说明连在选择框上，读屏会读");
  const options = await select.locator("option").allInnerTexts();
  t.check(options.length === 2 && /demo-fast/.test(options[1]) && !options.some((o) => /demo-model/.test(o)), `只列默认之外打了勾的模型（${options.join("、")}）`);
  t.step("选一个备用并保存");
  await select.selectOption("demo-fast");
  t.check(/备用 demo-fast/.test(await dialog.getByRole("button", { name: /^模型/ }).innerText()), "模型那一行的摘要写上“备用 demo-fast”");
  await dialog.getByRole("button", { name: "保存", exact: true }).click();
  await t.until("对话框关掉", async () => !(await visible(dialog)), 10000);
  t.check((await saved()) === "demo-fast", "存下来的 Agent 带着备用模型 demo-fast");
  t.step("再打开，取消勾选它");
  await openModels();
  t.check((await select.inputValue()) === "demo-fast", "再打开时备用模型还是 demo-fast");
  await dialog.getByRole("checkbox", { name: /demo-fast/ }).uncheck();
  t.check((await select.inputValue()) === "" && (await select.isDisabled()), "取消勾选以后备用模型跟着去掉，选择框不能选了");
  t.check(/再勾一个模型/.test(await dialog.getByRole("group", { name: "模型" }).innerText()), "说明换成“再勾一个模型，就能把它设为备用模型”");
  await dialog.getByRole("button", { name: "保存", exact: true }).click();
  await t.until("对话框关掉", async () => !(await visible(dialog)), 10000);
  t.check((await saved()) === "", "存下来的 Agent 不再有备用模型");
});

// The usage page (parity item 7). Serial: it sets this server's quotas, which
// every page reads, and puts them back to none when it is done.
test("usage-page", "用量页：从账号菜单进去，先是数字和“主要花在哪”，再是按 Agent、按模型的表；管理员给接口设额度，超了就提醒", async (t) => {
  const { page } = t;
  await api(t.inst, "PUT", "/api/usage/quotas", { quotas: [] });
  t.step("先有一轮对话");
  await openChat(t);
  await send(t, "你好");
  await idle(t);
  t.step("从账号菜单进去");
  await studio(t);
  await page.getByTestId("account-menu").click();
  const item = page.getByRole("menuitem", { name: "用量" });
  t.must(await visible(item), "账号菜单里有“用量”");
  await item.click();
  await t.until("用量页打开", async () => /\/manage\/usage/.test(page.url()) && (await visible(page.getByRole("heading", { level: 1, name: "用量" }))), 15000);
  const tokens = page.getByTestId("usage-tokens");
  await t.until("数字出现", () => visible(tokens), 15000);
  t.check(/\d/.test(await tokens.innerText()) && (await tokens.innerText()).trim() !== "0", `Token 不是空的（${(await tokens.innerText()).trim()}）`);
  t.check(Number((await page.getByTestId("usage-calls").innerText()).replace(/\D/g, "")) >= 1, "调用次数至少 1");
  t.check(/没有声明单价/.test(await page.getByTestId("usage-cost-note").innerText()), "没有单价时不写 0，说明为什么");
  t.check(await visible(page.getByTestId("usage-why").getByRole("listitem")), "有“主要花在哪”的句子");
  const agents = page.getByRole("table", { name: "按 Agent" });
  t.check(await visible(agents.getByRole("rowheader", { name: /代码讲解/ })), "“按 Agent”的表里有“代码讲解”这一行");
  t.check(await visible(page.getByRole("table", { name: "按模型" }).getByRole("columnheader", { name: "Token" })), "“按模型”的表有列标题");

  t.step("时间范围用方向键换");
  const week = page.getByRole("radio", { name: "近 7 天" });
  t.check((await week.getAttribute("aria-checked")) === "true", "默认看近 7 天");
  await week.focus();
  await page.keyboard.press("ArrowLeft");
  await t.until("换到今天", async () => (await page.getByRole("radio", { name: "今天" }).getAttribute("aria-checked")) === "true", 3000)
    .then(() => t.check(true, "← 换到“今天”"), () => t.check(false, "← 换到“今天”"));
  t.check(await visible(page.getByRole("heading", { level: 2, name: "今天" })), "数字上面的标题跟着变成“今天”");

  t.step("给接口设额度");
  const edit = page.getByRole("button", { name: "设置额度：mock" });
  t.must(await visible(edit), "接口“mock”有“设置额度”");
  await edit.click();
  const dialog = page.getByRole("dialog", { name: "mock 的额度" });
  await t.until("对话框出现", () => visible(dialog), 5000);
  await dialog.getByRole("button", { name: "添加一个时段" }).click();
  await sleep(200);
  const limit = dialog.getByRole("group", { name: "第 1 条" }).getByLabel("上限");
  t.check(await limit.evaluate((el) => el === document.activeElement), "添加以后焦点在新一条的“上限”上");
  await dialog.getByRole("button", { name: "保存", exact: true }).click();
  await sleep(200);
  t.check(await visible(dialog.getByText("上限要大于 0")), "上限空着就保存：写明原因，不关对话框");
  t.check((await limit.getAttribute("aria-invalid")) === "true", "出错的输入框标成无效");
  await limit.fill("1");
  await dialog.getByRole("button", { name: "保存", exact: true }).click();
  await t.until("对话框关掉", async () => !(await visible(dialog)), 8000);
  await sleep(400);
  t.check(await page.evaluate(() => /设置额度/.test(document.activeElement?.textContent || "")), "关掉以后焦点回到“设置额度”");
  const meter = page.locator('[data-window="mock/5h/requests"]');
  await t.until("新的时段出现", () => visible(meter), 8000);
  t.check(/已到上限/.test(await meter.innerText()), `一次的上限已经用完：写着“已到上限”（${(await meter.innerText()).replace(/\s+/g, " ")}）`);
  t.check(/有额度已经到了上限/.test(await page.getByTestId("usage-alert").innerText().catch(() => "")), "页面最上面说“有额度已经到了上限”");

  t.step("账号那一行带着提醒");
  await page.reload({ waitUntil: "load" });
  await t.until("用量页回来", () => visible(page.getByTestId("usage-tokens")), 15000);
  const dot = page.getByTestId("account-usage-alert");
  await t.until("账号那一行有提醒", () => dot.count().then((n) => n > 0), 8000)
    .then(() => t.check(true, "账号那一行有一个点"), () => t.check(false, "账号那一行有一个点"));
  t.check(/额度快到上限/.test(await page.getByTestId("account-menu").innerText()), "点在读屏那里有话：“有额度快到上限”");
  await api(t.inst, "PUT", "/api/usage/quotas", { quotas: [] });
}, { serial: true });

// Board 48: the library as a Studio page, and as the library tab of a
// conversation's shortcut panel. Its own folder, deleted again at the end.
test("information", "信息库：页头和工具条同 Studio；建文件夹、上传、改名只选中扩展名前面、搜索、删除先说清会一起删什么；会话的快捷方式面板里点一行就引用", async (t) => {
  const { page } = t;
  const tag = crypto.randomBytes(2).toString("hex"), folderName = `走查资料 ${tag}`, notes = `走查纪要 ${tag}.md`, data = `走查数据 ${tag}.csv`;
  const dir = path.join(t.inst.work, `e2e-information-${tag}`);
  fs.mkdirSync(dir, { recursive: true });
  fs.writeFileSync(path.join(dir, notes), "# 走查纪要\n\n- 一\n");
  fs.writeFileSync(path.join(dir, data), "a,b\n1,2\n");
  t.after(async () => {
    fs.rmSync(dir, { recursive: true, force: true });
    const tree = await api(t.inst, "GET", "/api/information").catch(() => null);
    const left = tree?.entries?.find((entry) => entry.kind === "folder" && entry.name === folderName);
    if (left) await api(t.inst, "DELETE", `/api/information/entries/${left.id}?revision=${tree.revision}&recursive=true`).catch(() => {});
  });
  const row = (name) => page.locator("li[data-testid=information-item]", { hasText: name }).first();
  await studio(t, "/manage/information");
  t.step("页头和工具条");
  await t.until("信息库的页头", () => visible(page.getByRole("heading", { name: "信息库", level: 1 })), 15000);
  t.check(/所有 Agent 共用/.test(await pageText(page)), "页头的说明写“所有 Agent 共用”");
  t.check(await visible(page.getByTestId("information-upload")), "页头右边有“上传文件”");
  // A previous visit may have left the page inside a folder.
  const top = page.locator("button.lib-crumb").first();
  if (await visible(top)) await top.click();

  t.step("新建文件夹");
  await page.getByTestId("information-new").click();
  await page.getByRole("menuitem", { name: /^文件夹/ }).click();
  await page.getByTestId("information-name-input").fill(folderName);
  await page.getByTestId("information-name-save").click();
  await t.until("新文件夹在列表里", () => visible(row(folderName)), 10000);
  t.check(await row(folderName).locator(".lib-icon svg").count() > 0 && await row(folderName).locator(".lib-icon .iconify").count() === 0, "文件夹用跟随文字颜色的线条图标");

  t.step("进文件夹、上传");
  await row(folderName).locator("button.lib-open").click();
  await t.until("空文件夹说它还是空的", async () => /里还没有东西/.test(await pageText(page)), 5000);
  t.check(await visible(page.getByRole("navigation", { name: "路径" })), "进了文件夹有路径一行");
  await page.locator("[data-testid=information-library] input[type=file]").setInputFiles([path.join(dir, notes), path.join(dir, data)]);
  await t.until("两个文件都传上来", async () => (await page.locator("li[data-testid=information-item]").count()) === 2, 15000);
  await t.until("Studio 的第二行显示正文开头", async () => (await row(notes).getByTestId("information-excerpt").textContent())?.trim() === "走查纪要", 5000)
    .then(() => t.check(true, "md 第二行是正文第一行“走查纪要”（不带 Markdown 的 #）"), () => t.check(false, "md 第二行是正文第一行“走查纪要”（不带 Markdown 的 #）"));

  t.step("改名（键盘）");
  await row(notes).locator("button.lib-open").focus();
  await page.keyboard.press("ArrowRight");
  t.must(await page.evaluate(() => !!document.activeElement?.classList.contains("lib-more-btn")), "→ 走到这一行的“更多”");
  await page.keyboard.press("Enter");
  await page.getByRole("menuitem", { name: "重命名" }).click();
  const input = page.getByTestId("information-name-input");
  const stem = `走查纪要 ${tag}`.length;
  await t.until("改名框只选中扩展名前面", () => input.evaluate((el, n) => el.selectionStart === 0 && el.selectionEnd === n, stem), 5000)
    .then(() => t.check(true, "改名时先选中扩展名前面的那一段"), () => t.check(false, "改名时先选中扩展名前面的那一段"));
  await page.keyboard.type(`会议纪要 ${tag}`);
  await page.keyboard.press("Enter");
  await t.until("改了名，扩展名还在", () => visible(row(`会议纪要 ${tag}.md`)), 10000);

  t.step("搜索");
  await page.locator("[data-testid=information-library] input[type=search]").fill(`会议纪要 ${tag}`);
  await t.until("搜到一项", async () => /在整个信息库里找到 1 项/.test(await pageText(page)), 5000)
    .then(() => t.check(true, "搜索说找到几项"), () => t.check(false, "搜索说找到几项"));
  await page.getByRole("button", { name: "清除搜索" }).first().click();

  t.step("会话里引用");
  const agent = await tempAgent(t, { name: "走查信息库" });
  await openChat(t, agent.chat(await agent.session()));
  await page.getByRole("button", { name: "快捷方式", exact: true }).click();
  // The shortcuts panel's frame (board 47): the library is its second tab.
  await page.getByRole("tab", { name: "信息库", exact: true }).click();
  const panel = page.locator("[data-testid=information-library].picker");
  const prow = (name) => panel.locator("li[data-testid=information-item]", { hasText: name }).first();
  await t.until("面板里有这个文件夹", () => visible(prow(folderName)), 10000);
  if ((await prow(folderName).locator("button.lib-open").getAttribute("aria-expanded")) !== "true") await prow(folderName).locator("button.lib-open").click();
  await t.until("文件夹原地展开", () => visible(prow(data)), 5000);
  t.check((await prow(`会议纪要 ${tag}.md`).getByTestId("information-excerpt").textContent())?.trim() === "走查纪要", "快捷区里同样显示 md 正文的第一行");
  await prow(data).locator("button.lib-open").click();
  const chip = page.getByRole("button", { name: `移除 ${data}` });
  await t.until("输入框里多了这份引用", () => visible(chip), 10000)
    .then(() => t.check(true, "点一行就引用到输入框"), () => t.check(false, "点一行就引用到输入框"));
  if (await visible(chip)) await chip.click();

  t.step("删除");
  await studio(t, "/manage/information");
  if (await visible(page.locator("button.lib-crumb").first())) await page.locator("button.lib-crumb").first().click();
  await row(folderName).hover();
  await row(folderName).locator("button.lib-more-btn").click();
  await page.getByRole("menuitem", { name: "删除" }).click();
  const box = page.locator(".el-message-box");
  await t.until("先问一句", () => visible(box), 5000);
  t.check(/里面的 2 个文件会一起删除/.test(await box.innerText()), "删除前说清里面的 2 个文件会一起删掉");
  await box.getByRole("button", { name: "删除" }).click();
  await t.until("文件夹不在了", async () => !(await visible(row(folderName))), 10000);
  t.check(!(await visible(row(folderName))), "删掉以后列表里没有它");
}, { timeout: 150000 });

module.exports = cases;
