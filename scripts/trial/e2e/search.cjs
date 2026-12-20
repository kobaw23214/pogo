// Searching what was said, from the Studio sidebar. The server searches the
// caller's own conversations with this Agent (the session index, scoped
// before ranking); a hit is the conversation's name and the sentence that
// matched, the keyword marked. A click, or Enter, opens the conversation on
// that sentence — measured again once the scroll has stopped, so turns drawn
// on the way (content-visibility) cannot leave it off screen. ↑↓ walk the
// results, Esc clears. Another account's conversations are never found.
const crypto = require("crypto");
const { sleep, visible, send, idle, openChat, freshSession, scroller, api } = require("./page.cjs");
const lib = require("../lib.cjs");
const { seed } = require("../seed-long.cjs");

const cases = [];
const test = (name, title, run, opts = {}) => cases.push({ name, title, run, ...opts });

const searchBox = (page) => page.getByPlaceholder("搜索会话", { exact: true });
// The result for the conversation that said `text`: its row, with the quoted sentence under it.
const hitFor = (page, text) => page.locator("li.hit").filter({ has: page.locator("button.s-block", { hasText: text }) }).first();

// Whether `text` in the conversation is on screen inside the conversation's scroller.
async function inView(page, text) {
  const body = await scroller(page);
  return body.evaluate((el, text) => {
    const box = el.getBoundingClientRect();
    const walk = document.createTreeWalker(el, NodeFilter.SHOW_TEXT);
    for (let node = walk.nextNode(); node; node = walk.nextNode()) {
      const at = node.data.indexOf(text);
      if (at < 0) continue;
      const range = document.createRange();
      range.setStart(node, at);
      range.setEnd(node, at + text.length);
      const r = range.getBoundingClientRect();
      if (r.height > 0 && r.top >= box.top - 1 && r.bottom <= box.bottom + 1) return true;
    }
    return false;
  }, text);
}

const focused = (page) => page.evaluate(() => {
  const el = document.activeElement;
  return { cls: el?.className || "", text: (el?.textContent || "").trim().slice(0, 80), tag: el?.tagName || "" };
});

test("search-content", "侧栏搜索找得到说过的话：会话名加命中的那一句（关键词标出），点一下打开并落在那条消息上；↑↓ 选、回车打开、Esc 清空；没有结果时说清楚；手机宽度在抽屉里照样能用", async (t) => {
  const { page } = t;
  const tag = `暗号${crypto.randomBytes(3).toString("hex")}`;
  await openChat(t);
  await freshSession(t);
  // The fake model's plain-answer scene: no tool, nothing to approve.
  await send(t, `演示后续建议 ${tag}`);
  await idle(t);
  const target = page.url();
  await freshSession(t);

  // How long the server takes, for the report (the first search after a
  // restart brings the index up to date with whatever changed meanwhile).
  const asked = Date.now();
  const direct = await api(t.inst, "GET", `/api/apps/${t.inst.agentId}/sessions/search?q=${encodeURIComponent(tag)}`);
  t.note(`搜索接口：${Date.now() - asked} 毫秒，${(direct.hits || []).length} 条，第一条引了 ${(((direct.hits || [])[0] || {}).blocks || []).length} 句`);

  t.step("输入以后列出内容命中：会话名，加命中的那一句");
  const input = searchBox(page);
  t.must(await visible(input), "侧栏的搜索框写着“搜索会话”");
  await input.fill(tag);
  const hit = hitFor(page, tag);
  await t.until("搜索结果里出现说过这句话的会话", () => visible(hit), 15000).catch(async (error) => {
    // What the server and the sidebar held at that moment, for whoever reads the report.
    const again = await api(t.inst, "GET", `/api/apps/${t.inst.agentId}/sessions/search?q=${encodeURIComponent(tag)}`).catch((e) => ({ error: String(e) }));
    const side = await page.evaluate(() => [...document.querySelectorAll("li.hit")].map((li) => `${li.dataset.session}:${li.querySelectorAll(".s-block").length}`).join(" "));
    t.note(`没等到时：接口 ${JSON.stringify(again).slice(0, 300)}；侧栏 ${side || "没有结果行"}；搜索框“${await input.inputValue()}”`);
    throw error;
  });
  t.check((await hit.locator("button.hit-open").innerText()).trim().length > 0, "结果上有会话名");
  const marked = await hit.locator("button.s-block mark").first().innerText().catch(() => "");
  t.check(marked.toLowerCase() === tag.toLowerCase(), `命中的那一句里关键词标出来了（<mark>${marked}</mark>）`);

  t.step("点一下：打开那场会话，落在那条消息上");
  await hit.locator("button.hit-open").click();
  await t.until("打开了那场会话", async () => page.url() === target, 10000);
  const landed = await t.until("那句话在视口里", () => inView(page, tag), 6000).catch(() => false);
  t.check(!!landed, "落点就是说这句话的那条消息");

  t.step("键盘：从搜索框按 ↓ 到结果，再 ↓ 到那一句，回车打开；Esc 清空");
  await freshSession(t);
  await input.fill(tag);
  await t.until("结果出来", () => visible(hit), 10000);
  await input.focus();
  await page.keyboard.press("ArrowDown");
  let f = await focused(page);
  t.check(/\bhit-open\b/.test(f.cls), `↓ 从搜索框到第一个结果（实际：${f.tag}.${f.cls}）`);
  await page.keyboard.press("ArrowDown");
  f = await focused(page);
  t.check(/\bs-block\b/.test(f.cls) && f.text.includes(tag), `再 ↓ 到它下面命中的那一句（实际：${f.tag}.${f.cls} “${f.text}”）`);
  await page.keyboard.press("Enter");
  await t.until("回车打开了那场会话", async () => page.url() === target, 10000);
  t.check(!!(await t.until("回车后那句话在视口里", () => inView(page, tag), 6000).catch(() => false)), "回车也落在那条消息上");
  await input.focus();
  await page.keyboard.press("Escape");
  t.check((await input.inputValue()) === "" && (await page.evaluate(() => document.activeElement?.tagName)) === "INPUT", "Esc 清空搜索框，焦点还在框里");
  t.check(!(await visible(page.locator("li.hit").first())), "清空以后结果没了，列表回到平时的样子");

  t.step("没有结果时");
  const nothing = `没有这个词${tag}`;
  await input.fill(nothing);
  const empty = page.getByTestId("search-empty");
  await t.until("说没有结果", () => visible(empty), 10000);
  t.check((await empty.innerText()).trim() === `没有标题或内容匹配「${nothing}」的会话`, `说的是“没有标题或内容匹配「…」的会话”（实际：“${(await empty.innerText()).trim()}”）`);
  t.check((await empty.getAttribute("role")) === "status", "这句话读屏会念（role=status）");

  t.step("搜索词太长时");
  // Past the server's ceiling (200 characters, or 16 words) the search is
  // refused as the caller's mistake: the box says so plainly, not as a failure.
  const tooLong = "搜索词太长了，换几个关键词试试";
  for (const [what, long] of [["字数", "长".repeat(201)], ["词数", Array.from({ length: 17 }, (_, i) => `词${i}`).join(" ")]]) {
    await input.fill(long);
    const said = await t.until(`${what}超了时说一句话`, async () => (await visible(empty)) && (await empty.innerText()).trim() === tooLong, 10000).catch(() => false);
    t.check(!!said, `${what}超了：说“${tooLong}”，不当成出错（实际：“${(await empty.innerText().catch(() => "")).trim()}”）`);
  }
  await input.fill("");

  t.step("手机宽度：在抽屉里搜，点了抽屉收起，落在那条消息上");
  // A click that cannot get through says what stood in its way.
  const tap = async (locator, what) => {
    try { await locator.click({ timeout: 8000 }); } catch (error) {
      const why = await page.evaluate(() => {
        const d = (el) => !el ? "null" : `${el.tagName}.${String(el.className || "").split(" ").slice(0, 2).join(".")}`;
        return JSON.stringify({ inert: [...document.querySelectorAll("[inert]")].map(d), active: d(document.activeElement), width: innerWidth });
      }).catch((e) => String(e));
      t.note(`${what}点不到：${why}`);
      throw error;
    }
  };
  await t.until("模式切换的动效结束", () => page.evaluate(() => !document.documentElement.dataset.modeSlide), 5000).catch(() => {});
  await page.setViewportSize({ width: 390, height: 844 });
  // The page takes the phone layout a frame or so after the window narrows:
  // a click before that can land on the wide sidebar's button, which the
  // folded drawer then takes away.
  const openMenu = page.getByRole("button", { name: "打开菜单" });
  await t.until("页面换成手机的样子（顶栏左边是“打开菜单”）", () => visible(openMenu), 5000);
  await freshSession(t);
  await tap(openMenu, "“打开菜单”");
  const closeDrawer = page.getByRole("button", { name: "关闭菜单" });
  await t.until("抽屉打开", () => visible(closeDrawer), 5000);
  await searchBox(page).fill(tag);
  await t.until("抽屉里出现结果", () => visible(hitFor(page, tag)), 10000);
  await tap(hitFor(page, tag).locator("button.hit-open"), "抽屉里的结果");
  await t.until("抽屉收起", async () => !(await visible(closeDrawer)), 5000);
  await t.until("打开了那场会话", async () => page.url() === target, 10000);
  t.check(!!(await t.until("那句话在视口里", () => inView(page, tag), 6000).catch(() => false)), "手机上也落在那条消息上");
  await tap(openMenu, "再一次“打开菜单”");
  await t.until("抽屉打开", () => visible(closeDrawer), 5000);
  await searchBox(page).fill("");
  await tap(closeDrawer, "“关闭菜单”");
});

test("search-long", "200 轮的长会话里搜很早的一句（第 3 轮），点一下落在那条消息上（滚动停下后再量一次）", async (t) => {
  const { page, inst } = t;
  // Made the way the perf group makes its own (the back end restarts on the
  // way, hence serial): two real turns, copied to 200.
  const record = await seed(inst.base, inst.work, { turns: 200, stepsEvery: 20, fast: true });
  t.sessions.add(record.session);
  await openChat(t);
  const input = searchBox(page);
  await input.fill("R003");
  // This case's own conversation: the perf group's, made the same way, says "R003" too.
  const hit = page.locator(`li.hit[data-session="${record.session}"]`).filter({ has: page.locator("button.s-block", { hasText: "R003" }) });
  await t.until("搜到第 3 轮说的那句", () => visible(hit), 15000);
  await hit.locator("button.hit-open").click();
  await t.until("打开了 200 轮的那场会话", async () => page.url().includes(record.session), 20000);
  const landed = await t.until("第 3 轮的那句话在视口里", () => inView(page, "R003"), 15000).catch(() => false);
  t.check(!!landed, "落在第 3 轮的那条消息上");
  const where = await (await scroller(page)).evaluate((el) => ({ top: Math.round(el.scrollTop), height: Math.round(el.scrollHeight) }));
  t.check(where.top < where.height * 0.05, `停在会话的最前面一带（滚到 ${where.top}，全长 ${where.height}）`);
  // Still there a moment later: nothing (the stream, a late layout) pulls it away.
  await sleep(1500);
  t.check(await inView(page, "R003"), "过一会儿还在原处，没有被拉走");
  await input.fill("");
}, { timeout: 180000, serial: true });

test("search-accounts", "账号之间：各自只搜得到自己的会话，用别人的 Agent 去搜什么也拿不到", async (t) => {
  const where = t.accounts;
  const [a, b] = lib.accounts(where.work);
  const people = [lib.instance(where.base, where.work, a), lib.instance(where.base, where.work, b)];
  const tag = `暗号${crypto.randomBytes(3).toString("hex")}`;
  const mine = {};
  for (const who of people) {
    const made = await api(who, "POST", "/api/manage/agents", {
      name: `搜索走查 ${who.account} ${tag}`, description: "e2e 走查建的，跑完删掉。", instructions: "简短回答。", model: "demo-model", status: "ready", color: "indigo", icon: "spark", category: "general",
    });
    const id = (made.agent || made).id;
    t.after(() => lib.removeAgent(who, id).catch(() => {}));
    const conv = await api(who, "POST", `/api/apps/${id}/sessions`, {});
    const sid = conv.id || conv.session_id;
    await api(who, "POST", `/api/sessions/${sid}/messages`, { prompt: `演示后续建议 ${who.account} ${tag}` });
    await t.until(`${who.account} 的这一轮结束`, async () => {
      const snap = (await api(who, "GET", `/api/sessions/${sid}?view=lite`)).snapshot || {};
      return !((snap.live && snap.live.active) || (snap.run && snap.run.active)) && (snap.messages || []).length >= 2;
    }, 30000);
    mine[who.account] = { id, sid };
  }
  const search = async (who, agent) => {
    const r = await fetch(`${who.app}/api/apps/${agent}/sessions/search?q=${encodeURIComponent(tag)}`, { headers: { Authorization: `Bearer ${who.token}` } });
    return { status: r.status, ids: r.ok ? ((await r.json()).hits || []).map((h) => h.id) : [] };
  };
  const [A, B] = people;
  const own = await search(A, mine[a].id);
  t.check(own.status === 200 && own.ids.length === 1 && own.ids[0] === mine[a].sid, `${a} 搜到自己说的那一场（${own.status}，${own.ids.length} 条）`);
  const theirs = await search(B, mine[b].id);
  t.check(theirs.status === 200 && theirs.ids.length === 1 && theirs.ids[0] === mine[b].sid, `${b} 说了同一个词，也只搜到自己的那一场，没有 ${a} 的（${theirs.ids.length} 条）`);
  const across = await search(B, mine[a].id);
  t.check(across.status >= 400 || across.ids.length === 0, `${b} 拿 ${a} 的 Agent 去搜，什么也拿不到（${across.status}，${across.ids.length} 条）`);
}, {
  noSignIn: true,
  skip: (inst, run) => (run.accounts && lib.accounts && lib.accounts(run.accounts.work).length >= 2 ? null : "没有账号模式的实例（e2e.sh 会自动起一个）"),
});

module.exports = cases;
