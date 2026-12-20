// The sidebar's list on a conversation page, for an account with more
// conversations than the catalog lists at a time (200). The list is the
// Agent's own (GET /api/apps/{aid}/sessions): it has no pages and no cap, so
// every conversation is a row, down to the first. This walks that with 230
// conversations: all listed, the pinned one on top however old, the list's
// end is the first conversation (by scrolling, and by End), the same in the
// drawer at a phone's width, and a run in the oldest shows on its row.
const crypto = require("crypto");
const { sleep, visible, composer, topmost, api } = require("./page.cjs");
const lib = require("../lib.cjs");

const cases = [];
const test = (name, title, run, opts = {}) => cases.push({ name, title, run, ...opts });

const COUNT = 230;

/** The list's rows that carry `tag`, as the page has them now: title, group heading, whether on screen inside the list. */
function rowsOf(page, tag) {
  return page.evaluate((tag) => {
    const rows = [...document.querySelectorAll("aside li[data-session]")].filter((li) => li.textContent.includes(tag));
    const scrolls = (el) => /(auto|scroll)/.test(getComputedStyle(el).overflowY) && el.scrollHeight > el.clientHeight;
    let box = rows[0] && rows[0].parentElement;
    while (box && !scrolls(box)) box = box.parentElement;
    const frame = box ? box.getBoundingClientRect() : null;
    return rows.map((li) => {
      const r = li.getBoundingClientRect();
      const group = li.closest("[role=group]");
      const heading = group && group.querySelector("h3");
      return {
        id: li.dataset.session,
        text: li.textContent.replace(/\s+/g, " ").trim(),
        group: heading ? heading.textContent.trim() : "",
        shown: r.height > 0,
        inView: !!frame && r.height > 0 && r.top >= frame.top - 1 && r.bottom <= frame.bottom + 1,
      };
    });
  }, tag);
}

/** Scrolls the list (the scrolling box around its rows) to its end; returns how far that was. */
function scrollListToEnd(page) {
  return page.evaluate(async () => {
    const row = document.querySelector("aside li[data-session]");
    const scrolls = (el) => /(auto|scroll)/.test(getComputedStyle(el).overflowY) && el.scrollHeight > el.clientHeight;
    let box = row && row.parentElement;
    while (box && !scrolls(box)) box = box.parentElement;
    if (!box) return null;
    box.scrollTop = box.scrollHeight;
    await new Promise((resolve) => requestAnimationFrame(() => requestAnimationFrame(resolve)));
    return { top: Math.round(box.scrollTop), height: Math.round(box.scrollHeight), view: Math.round(box.clientHeight) };
  });
}

test("sidebar-long", `会话超过 200 场的账号（${COUNT} 场）：侧栏列出和这个 Agent 的每一场，置顶的在最上面，滚到底或按 End 是最早那场；390 宽的抽屉里一样；最早那场运行起来，它那一行写“正在运行”`, async (t) => {
  const where = t.accounts;
  const [name] = lib.accounts(where.work);
  const a = lib.instance(where.base, where.work, name);
  const tag = `长列表${crypto.randomBytes(2).toString("hex")}`;
  const made = await api(a, "POST", "/api/manage/agents", {
    name: `侧栏走查 ${tag}`, description: "e2e 走查建的，跑完删掉。", instructions: "简短回答。", model: "demo-model", status: "ready", color: "indigo", icon: "spark", category: "general",
  });
  const agent = (made.agent || made).id;
  const sids = [];
  t.after(async () => {
    // The run the last step starts, should the case have stopped before it stopped it.
    if (sids[0]) await api(a, "POST", `/api/sessions/${sids[0]}/control`, { action: "cancel" }).catch(() => {});
    for (const sid of sids) await api(a, "DELETE", `/api/sessions/${sid}`).catch(() => {});
    await lib.removeAgent(a, agent).catch(() => {});
  });
  const title = (n) => `${tag} 第 ${String(n).padStart(3, "0")} 场`;
  const seeded = Date.now();
  for (let n = 1; n <= COUNT; n += 1) {
    const conv = await api(a, "POST", `/api/apps/${agent}/sessions`, {});
    const sid = conv.id || conv.session_id;
    await api(a, "PATCH", `/api/sessions/${sid}`, { title: title(n) });
    sids.push(sid);
  }
  // An old one is pinned: the third, far below where a list of 200 would stop.
  await api(a, "PATCH", `/api/sessions/${sids[2]}`, { pinned: true });
  t.note(`造了 ${COUNT} 场会话，用了 ${Date.now() - seeded} 毫秒`);

  const asked = Date.now();
  const direct = await api(a, "GET", `/api/apps/${agent}/sessions`);
  const mine = (direct.sessions || []).filter((s) => (s.title || "").includes(tag));
  t.note(`列表接口：${Date.now() - asked} 毫秒，${JSON.stringify(direct).length} 字节，${mine.length} 场`);
  t.check(mine.length === COUNT && !("next" in direct), `这个 Agent 的列表接口一次给出全部 ${COUNT} 场，没有分页（实际 ${mine.length} 场）`);

  t.step("桌面：全部列出，置顶的在最上面");
  // This case's own page, signed in as the account: a failure's screenshot is of it.
  const { page } = t;
  await page.goto(`${a.app}/manage?token=${a.token}`, { waitUntil: "load" });
  await page.goto(`${a.app}/manage/agents/${agent}/chat`, { waitUntil: "load" });
  await t.until("输入框出现", async () => (await composer(page)).isVisible(), 20000);
  // An Agent's page opens with the assistant; the list is in session mode.
  const tab = page.locator('[data-testid="assistant-mode-switch"] button[data-mode="session"]');
  if (await visible(tab)) await (await topmost(tab, 1500)).click({ timeout: 3000 }).catch(() => {});
  const opened = Date.now();
  await t.until(`侧栏显示出来，里面有 ${COUNT} 行`, async () => {
    const now = await rowsOf(page, tag);
    return now.length === COUNT && now[0].shown;
  }, 20000).catch(() => {});
  await t.until("模式切换的动效结束", () => page.evaluate(() => !document.documentElement.dataset.modeSlide), 5000).catch(() => {});
  let rows = await rowsOf(page, tag);
  t.check(rows.length === COUNT && rows.every((r) => r.shown), `侧栏列出全部 ${COUNT} 场（实际 ${rows.length} 行，${rows.filter((r) => r.shown).length} 行画出来了，切到会话模式后 ${Date.now() - opened} 毫秒内）`);
  t.check(new Set(rows.map((r) => r.id)).size === rows.length, "每场会话只占一行");
  t.check(rows[0] && rows[0].text.includes(title(3)) && rows[0].group === "置顶", `最上面是置顶的那一场，在“置顶”一组里（实际：“${rows[0] ? rows[0].text.slice(0, 40) : ""}”，组“${rows[0] ? rows[0].group : ""}”）`);
  const firstRow = (list) => list.find((r) => r.text.includes(title(1)));
  t.check(!!firstRow(rows) && !firstRow(rows).inView, "最早那场在列表里，一开始在视口外面");

  t.step("滚到底：最早那场");
  const end = await scrollListToEnd(page);
  rows = await rowsOf(page, tag);
  const last = rows[rows.length - 1];
  t.check(!!end && end.height > end.view * 3, `列表比窗口长得多（全长 ${end ? end.height : 0}，窗口 ${end ? end.view : 0}）`);
  t.check(last && last.text.includes(title(1)) && last.inView, `滚到底，最后一行是最早那场，在视口里（实际：“${last ? last.text.slice(0, 40) : ""}”，${last && last.inView ? "看得见" : "看不见"}）`);

  t.step("键盘：Home 回到第一行，End 到最早那场");
  await page.locator(`aside li[data-session="${sids[0]}"] button`).first().focus();
  await page.keyboard.press("Home");
  const focusedRow = () => page.evaluate(() => { const li = document.activeElement && document.activeElement.closest("li[data-session]"); return li ? li.dataset.session : ""; });
  t.check((await focusedRow()) === sids[2], "Home 落在第一行（置顶的那一场）");
  await page.keyboard.press("End");
  t.check((await focusedRow()) === sids[0], "End 落在最后一行（最早那场）");
  await page.keyboard.press("ArrowUp");
  t.check((await focusedRow()) === sids[1], "↑ 到它上面那一行（第二场）");

  t.step("390 宽：抽屉里也是全部，滚到底是最早那场");
  await t.until("模式切换的动效结束", () => page.evaluate(() => !document.documentElement.dataset.modeSlide), 5000).catch(() => {});
  await page.setViewportSize({ width: 390, height: 844 });
  const openMenu = page.getByRole("button", { name: "打开菜单" });
  await t.until("页面换成手机的样子（顶栏左边是“打开菜单”）", () => visible(openMenu), 5000);
  await openMenu.click({ timeout: 8000 });
  const closeDrawer = page.getByRole("button", { name: "关闭菜单" });
  await t.until("抽屉打开", () => visible(closeDrawer), 5000);
  rows = await rowsOf(page, tag);
  t.check(rows.length === COUNT, `抽屉里列出全部 ${COUNT} 场（实际 ${rows.length} 行）`);
  const phoneEnd = await scrollListToEnd(page);
  rows = await rowsOf(page, tag);
  const phoneLast = rows[rows.length - 1];
  t.check(phoneLast && phoneLast.text.includes(title(1)) && phoneLast.inView, `抽屉里滚到底，最后一行是最早那场，在视口里（滚到 ${phoneEnd ? phoneEnd.top : "?"}）`);
  const wide = await page.evaluate(() => document.documentElement.scrollWidth > innerWidth + 1);
  t.check(!wide, "抽屉打开时页面没有横向滚动");
  await closeDrawer.click({ timeout: 8000 });
  await page.setViewportSize({ width: 1440, height: 900 });
  await t.until("回到桌面的样子", async () => !(await visible(openMenu)), 5000);

  t.step("最早那场运行起来：它那一行写“正在运行”");
  // Started from outside this page (another tab, a script): the row learns
  // of it from the activity poll, which answers for every conversation of
  // the caller's, not only the 200 whose catalog rows are the newest. With
  // accounts the poll is slow while the page's push stream is up (30 s), and
  // a page asks at once when it comes back to the front: that is what is
  // done here, so each look below is one poll.
  const look = () => page.evaluate(() => { document.dispatchEvent(new Event("visibilitychange")); });
  const rowSays = async (words) => {
    const row = (await rowsOf(page, tag)).find((r) => r.id === sids[0]);
    return !!row && row.text.includes(words);
  };
  await api(a, "POST", `/api/sessions/${sids[0]}/messages`, { prompt: "慢慢写" });
  // Asked until the answer has it: the run takes a moment to start.
  const running = await t.until("最早那场的那一行写“正在运行”", async () => { await look(); await sleep(300); return rowSays("正在运行"); }, 10000, 400).catch(() => false);
  t.check(!!running, "别处开始的运行，页面问活动时就在最早那场的那一行上看得到");
  // Asked again, it is still there: an answer that left this conversation
  // out would take the mark off, since each answer replaces the last.
  await look();
  await sleep(1500);
  t.check(await rowSays("正在运行"), "再问一次，那一行还写着“正在运行”");
  await api(a, "POST", `/api/sessions/${sids[0]}/control`, { action: "cancel" }).catch(() => {});
  const stopped = await t.until("停下以后那一行不再写“正在运行”", async () => { await look(); await sleep(300); return !(await rowSays("正在运行")); }, 10000, 400).catch(() => false);
  t.check(!!stopped, "停下以后页面再问，那一行的“正在运行”去掉了");
}, {
  noSignIn: true, timeout: 180000,
  skip: (inst, run) => (run.accounts && lib.accounts && lib.accounts(run.accounts.work).length >= 2 ? null : "没有账号模式的实例（e2e.sh 会自动起一个）"),
});

module.exports = cases;
