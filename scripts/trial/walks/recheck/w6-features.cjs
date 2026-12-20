// The night's new features on real pages, each at 1440 (keyboard, ARIA), in forced colours and at 390.
// node w6-features.cjs [feature,…] [--variants wide,forced,narrow]
const { P, open, sleep, focusInfo, tabTo, sideways, nameless, finish, walk, inst } = require("./kit.cjs");
const state = require("./kit.cjs").state();
const { visible, L } = P;
const argv = process.argv.slice(2);
const vi = argv.indexOf("--variants");
const variants = vi >= 0 ? argv[vi + 1].split(",") : ["wide", "forced", "narrow"];
const only = argv[0] && !argv[0].startsWith("--") ? argv[0].split(",") : null;
const want = (k) => !only || only.includes(k);
const a = inst("alice");
const wide = (t) => t.variant === "wide";
const narrow = (t) => t.variant === "narrow";

async function session(prompt, agent = state.agent) {
  const sid = (await P.api(a, "POST", `/api/apps/${agent}/sessions`, {})).id;
  if (prompt) await P.api(a, "POST", `/api/sessions/${sid}/messages`, { prompt });
  return sid;
}
async function settle(sid, ms = 30000) {
  const end = Date.now() + ms;
  while (Date.now() < end) { const s = await P.runState(a, sid); if (!s.active && s.count > 1) return true; await sleep(300); }
  return false;
}
const chatOf = (sid, agent = state.agent) => `${a.app}/manage/agents/${agent}/chat?c=${sid}`;
async function sessionMode(t) {
  await t.until("输入框出现", async () => (await P.composer(t.page)).isVisible(), 20000).catch(() => {});
  await sleep(500);
  const sw = t.page.locator('[data-testid="assistant-mode-switch"]');
  if ((await sw.getAttribute("data-mode").catch(() => "")) === "session") return;
  if (narrow(t)) {
    const title = t.page.locator(".phone-title").first();
    if (await visible(title)) { await title.click(); const it = t.page.getByRole("menuitemradio", { name: "会话" }).first(); if (await visible(it)) { await it.click(); await sleep(900); } else await t.page.keyboard.press("Escape"); }
    return;
  }
  const tab = L.sessionsTab(t.page);
  if (await visible(tab)) { await (await P.topmost(tab, 1500)).click({ timeout: 3000 }).catch(() => {}); await sleep(700); }
}
async function looks(t, label, scope) {
  const s = await sideways(t.page);
  t.check(!s.pageWider && !s.over.length, `${label}：没有横向溢出${s.over.length ? "：" + s.over.join("、") : ""}`);
  const nn = await nameless(t.page, scope || "body");
  t.check(!nn.length, `${label}：没有无名按钮${nn.length ? "：" + nn.join(" ｜ ") : ""}`);
}
async function fits(locator) {
  return locator.first().evaluate((el) => { const r = el.getBoundingClientRect(); return r.width > 0 && r.left >= -1 && r.right <= innerWidth + 1; }).catch(() => false);
}

// F1 — coming back, one line above the composer (conv-events page half, core-context).
async function recap(t) {
  const { page } = t;
  t.step("回来时的一行回顾");
  // "Nobody watching": the conversation's stream opened once and closed again before the message goes.
  const sid = await session();
  const ctrl = new AbortController();
  const res = await fetch(`${a.app}/api/sessions/${sid}/stream`, { headers: { Authorization: `Bearer ${a.token}` }, signal: ctrl.signal }).catch(() => null);
  if (res && res.body) { const reader = res.body.getReader(); await Promise.race([reader.read(), sleep(3000)]).catch(() => {}); }
  ctrl.abort();
  await sleep(500);
  await P.api(a, "POST", `/api/sessions/${sid}/messages`, { prompt: "演示回顾" });
  await settle(sid);
  await t.until("服务端写好回顾", async () => ((await P.api(a, "GET", `/api/sessions/${sid}?view=lite`)).snapshot || {}).recap, 20000, 400).catch(() => t.note("20 秒内接口里没有 recap"));
  await page.goto(chatOf(sid), { waitUntil: "load" });
  await sessionMode(t);
  const line = page.getByTestId("return-recap");
  await t.until("回顾那一行", () => visible(line), 10000).catch(() => {});
  t.must(await visible(line), "回来时输入框上方有一行回顾");
  const text = (await line.innerText()).replace(/\s+/g, " ");
  t.note(`回顾：${text}`);
  const snap = await t.shot("F1-recap", line);
  if (narrow(t)) t.check(await fits(line), "这一行在 390 宽里放得下");
  if (wide(t)) {
    t.note(`ARIA：${snap.replace(/\s+/g, " ").slice(0, 200)}`);
    await (await P.composer(page)).focus();
    const back = await tabTo(t, (i) => i.testid === "return-recap-close" || /关闭|知道了|收起/.test(i.name), 8, "Shift+Tab");
    t.check(back.n !== null, `从输入框 Shift+Tab ${back.n ?? "＞8"} 次到关掉它的按钮（${back.path.join(" → ")}）`);
    if (back.n !== null) {
      t.check(back.info.ring, "关掉的按钮有焦点环");
      await t.press("Enter"); await sleep(500);
      t.check(!(await visible(line)), "回车关掉了");
      const f = await focusInfo(page);
      t.check(await P.focusInComposer(page), `关掉后焦点回到输入框（${f.tag} ${f.name}）`);
    }
  }
  await looks(t, "会话页带回顾");
}

// F2 — a side question (conv-shell page half, core-context).
async function sideQuestion(t) {
  const { page } = t;
  t.step("旁问：⌘⇧Enter、＋菜单、命令面板");
  const sid = await session("你好");
  await settle(sid);
  await page.goto(chatOf(sid), { waitUntil: "load" });
  await sessionMode(t);
  const panel = page.locator('[data-testid="side-question"]');
  if (wide(t)) {
    const box = await P.composer(page);
    await box.click();
    await box.fill("刚才说到哪了");
    await t.press("Meta+Shift+Enter");
    await t.until("旁问的面板", () => visible(panel), 8000).catch(() => {});
    t.check(await visible(panel), "⌘⇧Enter 打开旁问，问的是输入框里那句");
    await t.until("旁问的回答", async () => ((await panel.locator('[data-testid="side-question-answer"]').first().textContent().catch(() => "")) || "").trim().length > 0, 15000).catch(() => {});
    const answer = ((await panel.locator('[data-testid="side-question-answer"]').first().textContent().catch(() => "")) || "").replace(/\s+/g, " ").trim();
    t.check(!!answer, `旁问有回答：${answer.slice(0, 60)}`);
    const left = await (await P.composer(page)).inputValue().catch(() => "?");
    t.note(`⌘⇧Enter 之后输入框里还剩：“${left}”`);
    const snap = await t.shot("F2-side-question", panel);
    t.note(`ARIA：${snap.replace(/\s+/g, " ").slice(0, 220)}`);
    const f = await focusInfo(page);
    t.note(`回答出来后焦点在：${f.name || f.tag}（${f.testid}）`);
    await page.locator('[data-testid="side-question-input"]').focus().catch(() => {});
    await t.press("Escape"); await sleep(500);
    t.check(!(await visible(panel)), "Esc 关掉旁问");
    t.check(await P.focusInComposer(page), "关掉后焦点回到输入框");
    // Command palette.
    await t.press("Meta+k"); await sleep(600);
    await page.keyboard.type("旁问", { delay: 40 }); await sleep(800);
    const opt = page.getByRole("option", { name: /旁问/ }).first();
    t.check(await visible(opt), "命令面板里打“旁问”找得到");
    await t.shot("F2-palette");
    if (await visible(opt)) { await t.press("Enter"); await sleep(800); t.check(await visible(panel), "从命令面板打开旁问"); t.check(await page.evaluate(() => document.activeElement?.getAttribute("data-testid") === "side-question-input"), "打开后光标在旁问的输入框里"); await t.press("Escape"); }
  }
  // The plus menu (every look).
  await page.locator('[data-testid="attach-add"]').first().click();
  await sleep(500);
  const item = page.getByRole("menuitem", { name: /旁问/ }).first();
  t.check(await visible(item), "＋菜单里有“旁问”");
  await item.click().catch(() => {});
  await sleep(900);
  t.check(await visible(panel), "从＋菜单打开旁问");
  await t.shot("F2-side-question-plus", true);
  if (narrow(t)) t.check(await fits(panel), "旁问在 390 宽里放得下");
  await looks(t, "旁问开着");
}

// F3 — a run stopped at a usage limit goes on by itself (conv-events card, conv-shell row, core-finish).
async function resumeAt(t) {
  const { page } = t;
  t.step("到点自动继续：会话页的卡片和侧栏的行");
  await page.goto(state.chat, { waitUntil: "load" });
  await sessionMode(t);
  if (!narrow(t)) await P.freshSession(t);
  let sid;
  if (narrow(t)) { sid = await session("演示额度用完 一小时后"); await settle(sid); await page.goto(chatOf(sid), { waitUntil: "load" }); await sleep(1500); }
  else { sid = await P.send(t, "演示额度用完 一小时后"); await P.idle(t, 30000); }
  const card = L.main(page).getByTestId("run-failed");
  const line = L.main(page).getByTestId("run-resume");
  await t.until("自动继续那一行", () => visible(line), 10000).catch(() => {});
  t.must(await visible(line), "卡片上写什么时候自动继续");
  t.note(`卡片：${(await card.innerText().catch(() => "")).replace(/\s+/g, " ").slice(0, 160)}`);
  const snap = await t.shot("F3-resume-card", card);
  if (narrow(t)) t.check(await fits(card), "卡片在 390 宽里放得下");
  if (!narrow(t)) {
    const chip = page.locator(`aside li.srow[data-session="${sid}"]`).locator('[data-testid="sidebar-resumes"]');
    t.check(await visible(chip), `侧栏那一行写着自动继续：“${(await chip.innerText().catch(() => "")).trim()}”`);
    const sr = ((await page.locator(`aside li.srow[data-session="${sid}"]`).locator(".sr-only").textContent().catch(() => "")) || "").trim();
    t.note(`侧栏那一行读屏念：${sr}`);
    await t.shot("F3-resume-row", page.locator("aside").first());
  }
  if (wide(t)) {
    t.note(`ARIA：${snap.replace(/\s+/g, " ").slice(0, 240)}`);
    await (await P.composer(page)).focus();
    const back = await tabTo(t, (i) => i.testid === "run-resume-cancel" || /^取消/.test(i.name), 12, "Shift+Tab");
    t.check(back.n !== null, `从输入框 Shift+Tab ${back.n ?? "＞12"} 次到“取消”（${back.path.join(" → ")}）`);
    if (back.n !== null) { t.check(back.info.ring, "“取消”有焦点环"); await t.press("Enter"); await sleep(800); t.check(!(await visible(line)), "回车取消了自动继续"); const f = await focusInfo(page); t.note(`取消后焦点在：${f.name || f.tag}`); }
  }
  await looks(t, "停在额度上的会话");
}

// F4 — archive, and one place for what waits on you (conv-shell; a11y by studio-config).
async function archiveWaiting(t) {
  const { page } = t;
  t.step("在等我的、归档");
  await page.goto(state.chat, { waitUntil: "load" });
  await sessionMode(t);
  if (narrow(t)) { const menu = page.getByRole("button", { name: /打开菜单/ }).first(); if (await visible(menu)) { await menu.click(); await sleep(700); } }
  const entry = page.locator('[data-testid="sidebar-waiting"]');
  await t.until("“在等我的”", () => visible(entry), 8000).catch(() => {});
  t.must(await visible(entry), "侧栏有“在等我的”");
  t.note(`入口：${(await entry.innerText()).replace(/\s+/g, " ")}（读屏名：${await entry.getAttribute("aria-label").catch(() => "")}）`);
  await entry.click();
  await sleep(1000);
  const snap = await t.shot("F4-waiting", page.locator("aside").first());
  const listText = (await page.locator("aside").first().innerText()).replace(/\s+/g, " ");
  t.check(/等你确认|在等/.test(listText), `“在等我的”列出在等的会话：${listText.slice(0, 160)}`);
  if (wide(t)) {
    t.note(`ARIA：${snap.replace(/\s+/g, " ").slice(0, 240)}`);
    await t.press("Escape"); await sleep(600);
    const f = await focusInfo(page);
    t.check(/在等我的/.test(f.name) || f.testid === "sidebar-waiting", `Esc 离开“在等我的”，焦点回到入口（${f.name || f.tag}）`);
    // Archive one finished conversation from its row menu, by keyboard.
    const sid = await session("快答：归档这一场");
    await settle(sid);
    await page.reload({ waitUntil: "load" }); await sleep(1500);
    const row = page.locator(`aside li.srow[data-session="${sid}"]`);
    await row.locator("button.srow-open").focus().catch(() => {});
    await t.press("ArrowRight");
    const onMore = await focusInfo(page);
    t.check(/更多|操作/.test(onMore.name), `从这一行按 → 到它的“更多”（${onMore.name}）`);
    await t.press("Enter");
    await sleep(400);
    await sleep(400);
    const arch = page.getByRole("menuitem", { name: "归档", exact: true });
    t.check(await visible(arch), "做完的会话菜单里有“归档”");
    for (let i = 0; i < 10 && !/^归档/.test((await focusInfo(page)).name); i += 1) await t.press("ArrowDown");
    await t.press("Enter");
    await sleep(1200);
    const archived = page.locator('[data-testid="sidebar-archived"]');
    t.check(await visible(archived), `侧栏底下有“已归档”：${(await archived.innerText().catch(() => "")).trim()}`);
    if (await visible(archived)) { await archived.click(); await sleep(900); await t.shot("F4-archived", page.locator("aside").first()); await t.press("Escape"); }
  }
  await looks(t, "在等我的");
}

// F5 — copy a conversation into a new one (conv-shell; a11y by studio-config).
async function copyToNew(t) {
  const { page } = t;
  t.step("复制到新会话");
  const sid = await session("你好 原来的那一场");
  await settle(sid);
  await page.goto(chatOf(sid), { waitUntil: "load" });
  await sessionMode(t);
  await sleep(800);
  // The conversation's own menu in the top bar (the row's menu is the other way).
  const top = page.locator("main").getByRole("button", { name: /更多|会话操作|操作/ }).first();
  let opened = false;
  if (await visible(top)) { await top.click(); await sleep(400); opened = await visible(page.getByRole("menuitem", { name: "复制到新会话", exact: true })); }
  if (!opened) {
    if (narrow(t)) { const menu = page.getByRole("button", { name: /打开菜单/ }).first(); if (await visible(menu)) { await menu.click(); await sleep(700); } }
    await page.locator(`aside li.srow[data-session="${sid}"] button.menu-btn`).click({ force: true }).catch(() => {}); await sleep(400);
  }
  const item = page.getByRole("menuitem", { name: "复制到新会话", exact: true });
  t.must(await visible(item), "菜单里有“复制到新会话”");
  await t.shot("F5-menu", page.getByRole("menu").first());
  if (wide(t)) { await item.focus(); await t.press("Enter"); } else await item.click();
  await t.until("换到新的那一场", async () => { const m = page.url().match(/[?&]c=([^&#]+)/); return m && decodeURIComponent(m[1]) !== sid; }, 10000).catch(() => {});
  await sleep(1500);
  const now = decodeURIComponent((page.url().match(/[?&]c=([^&#]+)/) || [])[1] || "");
  t.check(now && now !== sid, "打开的是新的一场");
  t.check(/原来的那一场/.test(await P.mainText(page)), "新的一场里有原来的对话");
  const f = await focusInfo(page);
  t.check(await P.focusInComposer(page), `复制后焦点在新会话的输入框（${f.tag} ${f.name}）`);
  await t.shot("F5-copied", true);
  await looks(t, "复制出来的会话");
}

(async () => {
  const features = { recap, side: sideQuestion, resume: resumeAt, waiting: archiveWaiting, copy: copyToNew };
  for (const [key, fn] of Object.entries(features)) {
    if (!want(key)) continue;
    for (const variant of variants) await walk(fn, await open(`f-${key}`, { variant, url: state.chat }));
  }
  await finish("w6.json");
})();
