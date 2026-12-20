// New features, second half: deny/ask rules, usage page and backup model, line comments and taking a file
// back, editing a plan, undo/restore looks, taking a share back, installing to the home screen.
// node w7-features.cjs [feature,…] [--variants wide,forced,narrow]
const fs = require("fs");
const path = require("path");
const { P, open, sleep, focusInfo, tabTo, sideways, nameless, finish, walk, inst } = require("./kit.cjs");
const kit = require("./kit.cjs");
const state = kit.state();
const { visible, L } = P;
const argv = process.argv.slice(2);
const vi = argv.indexOf("--variants");
const variants = vi >= 0 ? argv[vi + 1].split(",") : ["wide", "forced", "narrow"];
const only = argv[0] && !argv[0].startsWith("--") ? argv[0].split(",") : null;
const want = (k) => !only || only.includes(k);
const a = inst("alice");
const wide = (t) => t.variant === "wide";
const narrow = (t) => t.variant === "narrow";

async function agentFor(key, fields) {
  const s = kit.state();
  if (s[key]) return s[key];
  const op = inst(null);
  const sample = ((await P.api(op, "GET", "/api/manage/agents")).agents || []).find((x) => x.id === op.agentId) || {};
  const made = await P.api(a, "POST", "/api/manage/agents", { description: "复走用的。", instructions: "简短回答。", model: "demo-model", models: ["demo-model", "demo-fast"], status: "ready", color: "amber", icon: "spark", category: "general", tools: sample.tools, ...fields });
  s[key] = (made.agent || made).id;
  kit.saveState(s);
  return s[key];
}
async function session(agent, prompt) {
  const sid = (await P.api(a, "POST", `/api/apps/${agent}/sessions`, {})).id;
  if (prompt) await P.api(a, "POST", `/api/sessions/${sid}/messages`, { prompt });
  return sid;
}
async function settle(sid, ms = 30000) {
  const end = Date.now() + ms;
  while (Date.now() < end) { const s = await P.runState(a, sid); if (!s.active && s.count > 1) return true; await sleep(300); }
  return false;
}
const chatOf = (agent, sid) => `${a.app}/manage/agents/${agent}/chat${sid ? `?c=${sid}` : ""}`;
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
const short = (s, n = 240) => String(s || "").replace(/\s+/g, " ").slice(0, n);

// F6 — "always deny" / "always ask" (core-permissions).
async function rules(t) {
  const { page } = t;
  t.step("拒绝 / 先问规则：卡上的“总是拒绝”、被拦下的那一步、规则列表");
  const agent = await agentFor("rules", { name: "规则试验" });
  await page.goto(chatOf(agent), { waitUntil: "load" });
  await sessionMode(t);
  if (wide(t)) {
    await P.freshSession(t);
    await P.send(t, "演示只读命令");
    await t.until("mkdir 的卡", async () => /mkdir -p build/.test(await L.gate(page).innerText().catch(() => "")), 25000);
    await sleep(1000);
    // Keyboard: from the composer to the card's 更多.
    await (await P.composer(page)).focus();
    const toMore = await tabTo(t, (i) => /^更多/.test(i.name), 8, "Shift+Tab");
    t.check(toMore.n !== null, `从输入框 Shift+Tab ${toMore.n ?? "＞8"} 次到卡片的“更多”（${toMore.path.join(" → ")}）`);
    await t.press("Enter"); await sleep(500);
    const rows = (await page.getByRole("menuitem").allInnerTexts()).map((r) => short(r, 60));
    t.check(rows.some((r) => /总是拒绝/.test(r)) && rows.some((r) => /总是先问|先问/.test(r)) || rows.some((r) => /总是拒绝/.test(r)), `“更多”里：${rows.join(" / ")}`);
    const snap = await t.shot("F6-gate-more", page.getByRole("menu").first());
    t.note(`ARIA：${short(snap, 400)}`);
    for (let i = 0; i < 12 && !/总是拒绝.*所有 mkdir/.test((await focusInfo(page)).name); i += 1) await t.press("ArrowDown");
    t.check(/总是拒绝.*所有 mkdir/.test((await focusInfo(page)).name), "方向键走到“总是拒绝 所有 mkdir … 命令”");
    await t.press("Enter");
    const notice = page.getByRole("status").filter({ hasText: /已保存拒绝规则/ });
    await t.until("提示已保存", () => visible(notice), 8000).then(() => t.check(true, "提示“已保存拒绝规则：mkdir”（读屏念得到：status）"), () => t.check(false, "提示“已保存拒绝规则”"));
    await P.idle(t, 30000).catch(() => {});
    t.step("同一条命令再来一次：被规则拦下的那一步");
    await P.freshSession(t);
    await P.send(t, "演示只读命令");
    await P.idle(t, 30000).catch(() => {});
    for (const line of await L.main(page).locator("button[aria-expanded=false]").filter({ hasText: /已工作|已完成 \d+ 步/ }).all()) await line.click().catch(() => {});
    await sleep(800);
    const refused = L.main(page).getByTestId("step-rule-refused").first();
    t.check(await visible(refused), `过程里写明被规则拦下：${short(await refused.innerText().catch(() => ""), 120)}`);
    await t.shot("F6-refused-step", true);
    const view = refused.getByRole("button", { name: "查看规则" });
    await view.focus().catch(() => {});
    const f = await focusInfo(page);
    t.check(/查看规则/.test(f.name) && f.ring, `“查看规则”能用键盘到、有焦点环（${f.name}，环：${f.ring}）`);
    await t.press("Enter"); await sleep(900);
    const dialog = page.getByRole("dialog", { name: "命令规则" });
    t.check(await visible(dialog), "打开“命令规则”");
    const g = await focusInfo(page);
    t.check(await dialog.evaluate((el) => el.contains(document.activeElement)).catch(() => false), `焦点进了对话框（${g.name || g.tag}）`);
    const dsnap = await t.shot("F6-rules-dialog", dialog);
    t.note(`ARIA：${short(dsnap, 500)}`);
    await t.press("Escape"); await sleep(500);
    const h = await focusInfo(page);
    t.check(/查看规则/.test(h.name), `Esc 关掉后焦点回到“查看规则”（${h.name || h.tag}）`);
    // Clean: delete the rule so later runs see the card again.
    const saved = await P.api(a, "GET", `/api/apps/${agent}/assistant/approval-rules`);
    for (const r of [...(saved.rules || []), ...(saved.ask || []), ...(saved.deny || [])]) await P.api(a, "DELETE", `/api/apps/${agent}/assistant/approval-rules/${r.id}`).catch(() => {});
  } else {
    // The rules list first: at 390 a waiting card covers the composer and its plus menu.
    await P.freshSession(t).catch(() => {});
    if (narrow(t)) { await page.getByRole("button", { name: /^添加文件/ }).first().click().catch(() => {}); }
    else { await page.getByRole("button", { name: /^什么时候问我/ }).first().click().catch(() => {}); }
    await sleep(500);
    await page.getByRole("menuitem", { name: "命令规则…" }).click().catch(() => {});
    await sleep(900);
    const rulesDialog = page.getByRole("dialog", { name: "命令规则" });
    t.check(await visible(rulesDialog), "打开“命令规则”");
    await t.shot("F6-rules-dialog", true);
    if (narrow(t)) t.check(await fits(rulesDialog), "规则列表在 390 宽里放得下");
    await looks(t, "规则列表开着");
    await page.keyboard.press("Escape");
    await sleep(500);
    const sid = await session(agent, "演示有风险的命令");
    await page.goto(chatOf(agent, sid), { waitUntil: "load" });
    await sessionMode(t);
    await t.until("卡", () => visible(L.gate(page)), 25000).catch(() => {});
    await sleep(1000);
    await L.gateMore(page).first().click().catch(() => {});
    await sleep(500);
    await t.shot("F6-gate-more", true);
    if (narrow(t)) t.check(await fits(page.getByRole("menu").first()), "“更多”的菜单在 390 宽里放得下");
    await page.keyboard.press("Escape");
    await P.api(a, "POST", `/api/sessions/${sid}/control`, { action: "cancel" }).catch(() => {});
  }
}

// F7 — the usage page and an Agent's backup model (studio-config; core-ruler's ledger).
async function usage(t) {
  const { page } = t;
  t.step("用量页");
  await page.goto(`${a.app}/manage/usage`, { waitUntil: "load" });
  await t.until("用量页", () => visible(page.getByTestId("usage-tokens")), 15000).catch(() => {});
  await sleep(1200);
  t.check(await visible(page.getByTestId("usage-tokens")), "用量页打开（账号菜单 → 用量）");
  const snap = await t.shot("F7-usage", true);
  if (wide(t)) {
    t.note(`ARIA（前 600 字）：${short(snap, 600)}`);
    const tables = await page.getByRole("table").evaluateAll((els) => els.map((e) => e.getAttribute("aria-label") || (e.querySelector("caption") || {}).textContent || "（无名）"));
    t.check(!tables.some((x) => /无名/.test(x)), `表都有名字：${tables.join("、")}`);
    await page.getByRole("main").focus().catch(() => {});
    const stops = [];
    for (let i = 0; i < 14; i += 1) { await t.press("Tab"); const f = await focusInfo(page); stops.push(`${f.name || f.tag}${f.ring ? "" : "（无环）"}`); }
    t.note(`用量页 Tab 依次：${stops.join(" → ")}`);
    t.check(!stops.some((s) => /无环/.test(s) && !/^body/.test(s)), "Tab 到的每一处都有焦点环");
  }
  await looks(t, "用量页");
  t.step("Agent 的备用模型");
  await page.goto(`${a.app}/manage`, { waitUntil: "load" }); await sleep(900);
  await page.getByRole("button", { name: "日常助手 更多操作" }).click();
  await page.getByRole("menuitem", { name: "编辑" }).click();
  const dialog = page.getByRole("dialog", { name: "编辑 日常助手" });
  await t.until("编辑对话框", () => visible(dialog), 8000);
  await dialog.getByRole("button", { name: /^模型/ }).click().catch(() => {});
  await sleep(700);
  const select = dialog.getByRole("combobox", { name: "备用模型" });
  t.check(await visible(select), "模型那一组里有“备用模型”");
  const opts = await select.locator("option").allInnerTexts().catch(() => []);
  t.note(`备用模型的选项：${opts.join(" / ")}`);
  const group = (await dialog.getByRole("group", { name: "模型" }).innerText().catch(() => "")).replace(/\s+/g, " ");
  t.note(`模型一组的字：${group.slice(0, 200)}`);
  if (wide(t)) {
    await select.focus();
    const f = await focusInfo(page);
    t.check(f.ring, `备用模型的选择框有焦点环（${f.name}）`);
    await select.selectOption({ label: opts.find((o) => /demo-fast/.test(o)) || opts[1] }).catch(() => {});
    await sleep(400);
    t.check(/备用 demo-fast/.test(await dialog.getByRole("button", { name: /^模型/ }).innerText().catch(() => "")), `模型那一行的摘要：${short(await dialog.getByRole("button", { name: /^模型/ }).innerText().catch(() => ""), 80)}`);
  }
  await t.shot("F7-backup-model", dialog);
  if (narrow(t)) t.check(await fits(dialog), "编辑对话框在 390 宽里放得下");
  await page.keyboard.press("Escape"); await sleep(400);
  const leave = page.getByRole("dialog").filter({ hasText: /放弃|不保存|未保存/ });
  if (await visible(leave)) { await leave.getByRole("button", { name: /放弃|不保存|离开/ }).first().click().catch(() => {}); }
}

// F8 — comments on a change's lines, sent as one message; one file taken back (ui-tasks-files).
async function review(t) {
  const { page } = t;
  t.step("改动上逐行评论、按文件还原");
  // 日常助手's own folder has report.md: "写几个文件" edits it (+2) and makes a new plan file.
  const agent = state.agent;
  const sid = await session(agent, "写几个文件");
  await settle(sid, 40000);
  await page.goto(chatOf(agent, sid), { waitUntil: "load" });
  await sessionMode(t);
  const panel = page.locator(".turn-review").last();
  const preview = panel.locator('.preview-row[data-path="report.md"]');
  await preview.click();
  const row = panel.locator('.file-row[data-selected="true"]').filter({ hasText: "report.md" });
  t.must(await visible(row), "本轮变更卡列出改过的文件");
  const diff = row.locator("[data-testid=change-diff]").first();
  await t.until("差异展开", () => visible(diff), 5000).catch(() => {});
  await sleep(600);
  t.note(`改动面板第一行：${short(await row.innerText().catch(() => ""), 80)}`);
  const plus = diff.locator("button.review-add").first();
  await plus.focus();
  if (wide(t)) {
    // A key first, so the page treats the focus as the keyboard's.
    await t.press("ArrowDown"); await t.press("ArrowUp");
    const f = await focusInfo(page);
    t.check(f.ring, `行上的“+”用键盘走到时有焦点环（${f.name}）`);
  }
  await t.press("Enter"); await sleep(400);
  await page.keyboard.type("这一行先别改", { delay: 20 });
  await t.press("Meta+Enter"); await sleep(600);
  t.check((await diff.locator("[data-testid=review-comment]").count()) >= 1, "Enter 写、⌘Enter 存，评论留在那一行下面");
  if (wide(t)) { const g = await focusInfo(page); t.check(/写评论/.test(g.name), `存了以后焦点回到那一行的“+”（${g.name}）`); }
  const bar = panel.locator("[data-testid=review-bar]");
  t.check(await visible(bar), `底部数着还没提交的评论：${short(await bar.innerText().catch(() => ""), 60)}`);
  const snap = await t.shot("F8-line-comment", panel);
  if (wide(t)) t.note(`ARIA（前 500 字）：${short(snap, 500)}`);
  if (narrow(t)) t.check(await fits(panel), "改动面板在 390 宽里放得下");
  // One file back.
  const back = row.getByRole("button", { name: /还原|取回|撤回这个文件|恢复/ }).first();
  const backAny = panel.getByRole("button", { name: /还原|取回/ }).first();
  const btn = (await visible(back)) ? back : backAny;
  t.check(await visible(btn), `每个文件有“还原”：${await btn.getAttribute("aria-label").catch(() => "") || await btn.innerText().catch(() => "")}`);
  if (wide(t) && await visible(btn)) {
    await btn.focus();
    await t.press("Enter"); await sleep(700);
    const ask = page.getByRole("dialog").last();
    if (await visible(ask)) { await t.shot("F8-take-back-ask", ask); const ok = ask.getByRole("button", { name: /还原|确定|取回|删除/ }).last(); t.note(`还原前问：${short(await ask.innerText(), 120)}；焦点先在：${(await focusInfo(page)).name}`); await ok.focus(); await t.press("Enter"); await sleep(1200); }
    const f = await focusInfo(page);
    t.note(`还原以后焦点在：${f.name || f.tag}`);
    await t.shot("F8-taken-back", panel);
  }
  await looks(t, "改动面板");
}

// F9 — a plan edited on its card (conv-events).
async function planEdit(t) {
  const { page } = t;
  t.step("计划卡片上改计划");
  const agent = await agentFor("plan", { name: "先计划" });
  const sid = await session(agent);
  await P.api(a, "POST", `/api/sessions/${sid}/control`, { action: "set_policy", mode: "plan" });
  await page.goto(chatOf(agent, sid), { waitUntil: "load" });
  await sessionMode(t);
  const box0 = await P.composer(page);
  await box0.click(); await box0.fill("先做个计划，整理演示笔记"); await page.keyboard.press("Enter");
  const card = page.getByTestId("plan-card");
  await t.until("计划卡", () => visible(card), 25000);
  await sleep(1200);
  const csnap = await t.shot("F9-plan-card", card);
  if (narrow(t)) t.check(await fits(card), "计划卡在 390 宽里放得下");
  const edit = page.getByTestId("plan-edit");
  if (wide(t)) {
    t.note(`ARIA：${short(csnap, 400)}`);
    await (await P.composer(page)).focus();
    await t.press("Shift+Tab"); await sleep(300);
    const head = await focusInfo(page);
    t.check(head.ring, `Shift+Tab 到计划上，看得出焦点在哪（落在：${head.name}[${head.tag}]，环：${head.ring}）`);
    await t.shot("F9-plan-shift-tab", card);
    const toEdit = await tabTo(t, (i) => i.testid === "plan-edit", 4);
    t.check(toEdit.n !== null, `再 Tab ${toEdit.n ?? "＞4"} 次到“编辑计划”`);
    const toSkip = await tabTo(t, (i) => i.testid === "plan-skip", 12);
    t.note(`从“编辑计划”到“先不决定”要 Tab ${toSkip.n ?? "＞12"} 次：${toSkip.path.join(" → ")}`);
    await page.getByTestId("plan-edit").focus();
    await t.press("Enter"); await sleep(600);
  } else await edit.click().catch(() => {});
  const box = page.getByTestId("plan-edit-box");
  await t.until("计划的文字可以改", () => visible(box), 5000).catch(() => {});
  t.check(await visible(box), "点“编辑计划”后计划的文字可以改");
  if (wide(t)) t.check(await box.evaluate((el) => document.activeElement === el).catch(() => false), "焦点落在计划的文字上");
  const original = await box.inputValue().catch(() => "");
  await box.fill(original.trim() + "\n\n3. 只写这一个文件，不动别的。");
  await page.keyboard.press(process.platform === "darwin" ? "Meta+Enter" : "Control+Enter");
  await sleep(700);
  const ctext = short(await card.innerText(), 300);
  t.check(/你改过这份计划/.test(ctext), `卡上写“你改过这份计划”：${ctext.slice(0, 120)}`);
  await t.shot("F9-plan-edited", card);
  await page.getByTestId("plan-approve").click().catch(() => {});
  await sleep(1500);
  await looks(t, "计划卡");
  await P.api(a, "POST", `/api/sessions/${sid}/control`, { action: "cancel" }).catch(() => {});
}

// F10 — an undone turn after a reload, in forced colours and at 390 (the 1440 look is walkthrough 19).
async function undoLooks(t) {
  const { page } = t;
  t.step("撤销后刷新还在、能恢复（外观）");
  const sid = await session(state.agent, "写几个文件");
  await settle(sid, 40000);
  await page.goto(chatOf(state.agent, sid), { waitUntil: "load" });
  await sessionMode(t);
  const undo = L.main(page).getByRole("button", { name: "撤销这一轮的改动" }).last();
  await t.until("撤销的按钮", () => visible(undo), 10000).catch(() => {});
  await undo.click().catch(() => {});
  await sleep(600);
  const ok = page.getByRole("dialog").last().getByRole("button", { name: /撤销改动/ });
  if (await visible(ok)) await ok.click();
  await sleep(1500);
  await page.reload({ waitUntil: "load" }); await sleep(2500);
  const restore = L.main(page).getByRole("button", { name: /恢复/ }).last();
  t.check(await visible(restore), "刷新后还是“已撤销 · 恢复”");
  await restore.scrollIntoViewIfNeeded().catch(() => {});
  await t.shot("F10-undone", true);
  if (narrow(t)) t.check(await fits(restore), "“恢复”在 390 宽里点得到");
  await looks(t, "撤销后的会话");
}

// F11 — a share taken back (core-review; the dialog by conv-events).
async function share(t) {
  const { page } = t;
  t.step("分享能收回");
  const sid = await session(state.agent, "你好");
  await settle(sid);
  await page.goto(chatOf(state.agent, sid), { waitUntil: "load" });
  await sessionMode(t);
  const btn = L.main(page).getByRole("button", { name: "分享", exact: true }).last();
  t.must(await visible(btn), "回答下面有“分享”");
  if (wide(t)) { await btn.focus(); await t.press("Enter"); } else await btn.click();
  const dialog = page.getByRole("dialog").filter({ hasText: "分享回答" });
  await t.until("分享对话框", () => visible(dialog), 8000);
  // Make a link first if the dialog asks for it.
  const make = dialog.getByRole("button", { name: /创建链接|生成链接|分享链接|复制链接/ }).first();
  if (await visible(make) && !(await visible(dialog.getByTestId("share-list")))) { await make.click().catch(() => {}); await sleep(1200); }
  await t.until("这场对话的分享列表", () => visible(dialog.getByTestId("share-list")), 10000).catch(() => {});
  const link = await dialog.locator("input.url, input[readonly]").first().inputValue().catch(() => "");
  t.note(`分享链接：${link.replace(/[A-Za-z0-9_-]{8,}/, "…")}`);
  const snap = await t.shot("F11-share-dialog", dialog);
  if (wide(t)) t.note(`ARIA：${short(snap, 500)}`);
  if (narrow(t)) t.check(await fits(dialog), "分享对话框在 390 宽里放得下");
  const stop = dialog.getByTestId("share-stop");
  t.check(await visible(stop), "有“停止分享”");
  if (wide(t)) {
    await stop.focus(); const f = await focusInfo(page); t.check(f.ring, `“停止分享”能用键盘到、有焦点环（${f.name}）`);
    await t.press("Enter");
  } else await stop.click();
  const confirm = page.getByRole("dialog").filter({ hasText: "停止分享这个链接？" });
  await t.until("先问一句", () => visible(confirm), 5000).catch(() => {});
  await t.shot("F11-stop-ask", confirm);
  const yes = confirm.getByRole("button", { name: "停止分享", exact: true });
  if (wide(t)) { await yes.focus(); await t.press("Enter"); } else await yes.click().catch(() => {});
  await sleep(1200);
  t.check(await visible(dialog.getByTestId("share-current-stopped")), "对话框写着“这个链接已停止分享”");
  if (wide(t)) { const f = await focusInfo(page); t.check(f.tag !== "body", `停止后焦点没丢（${f.name || f.tag}）`); }
  const shareId = (String(link || "").match(/\/([A-Za-z0-9_-]{8,})\/?(?:[?#].*)?$/) || [])[1];
  if (shareId) {
    const res = await fetch(`${a.app}/api/share/${shareId}`).catch(() => null);
    t.check(res && res.status >= 400, `收回后分享的内容取不到（GET /api/share/… → HTTP ${res ? res.status : "?"}）`);
  } else t.note(`没读到链接地址（${short(link, 60)}），没有验链接本身`);
  await t.shot("F11-stopped", dialog);
  await looks(t, "分享对话框");
  await page.keyboard.press("Escape");
}

// F12 — installing Pogo to the home screen, from the notification settings (ui-tasks-files; a11y by studio-config).
// The browser never offers installing in an incognito context (every Playwright context is one), so this look
// runs in a persistent profile of the full Chromium: Page.getInstallabilityErrors is empty there.
async function installLooks() {
  const { lib, OUT, WORK } = kit;
  const { chromium } = lib.findPlaywright();
  const looksOf = [["wide", { width: 1440, height: 900 }, "none"], ["forced", { width: 1440, height: 900 }, "active"], ["narrow", { width: 390, height: 844 }, "none"]];
  for (const [variant, viewport, forcedColors] of looksOf) {
    if (!variants.includes(variant)) continue;
    const dir = path.join(WORK, `recheck-profile-${variant}`);
    fs.rmSync(dir, { recursive: true, force: true });
    const ctx = await chromium.launchPersistentContext(dir, { channel: "chromium", viewport, locale: "zh-CN", forcedColors, colorScheme: forcedColors === "active" ? "dark" : "light" });
    const page = ctx.pages()[0] || await ctx.newPage();
    const checks = [];
    const check = (ok, message) => { checks.push({ ok: !!ok, message }); console.log(`    ${ok ? "✓" : "✗"} ${message}`); };
    console.log(`  · f-install-${variant}: 通知设置里装到主屏`);
    try {
      await page.goto(`${a.app}/manage?token=${a.token}`, { waitUntil: "load" });
      await sleep(2500);
      const errs = await (await ctx.newCDPSession(page)).send("Page.getInstallabilityErrors").catch(() => ({ installabilityErrors: ["?"] }));
      check(!(errs.installabilityErrors || []).length, `浏览器认为装得上（installabilityErrors：${JSON.stringify(errs.installabilityErrors || [])}）`);
      if (variant === "narrow") { const m = page.getByRole("button", { name: /打开菜单|导航/ }).first(); if (await visible(m)) { await m.click(); await sleep(600); } }
      await page.getByRole("button", { name: "alice", exact: true }).click().catch(() => {});
      await sleep(400);
      await page.getByRole("menuitem", { name: "通知" }).click().catch(() => {});
      await sleep(1500);
      const dialog = page.getByRole("dialog").last();
      const btn = dialog.getByRole("button", { name: /^安装/ }).first();
      check(await visible(btn), "通知设置里有“安装”（装到主屏幕）");
      if (await visible(btn)) {
        const desc = await btn.evaluate((el) => (el.getAttribute("aria-describedby") || "").split(/\s+/).filter(Boolean).map((id) => (document.getElementById(id) || {}).textContent || "").join(" ").trim());
        check(/主屏/.test(desc), `“安装”的描述念得出它做什么：${short(desc, 120)}`);
        await btn.focus(); await page.keyboard.press("Shift+Tab"); await page.keyboard.press("Tab");
        const f = await focusInfo(page);
        check(/安装/.test(f.name) && f.ring, `键盘走到“安装”有焦点环（${f.name}）`);
        if (variant === "narrow") check(await fits(dialog), "通知设置在 390 宽里放得下");
        fs.writeFileSync(path.join(OUT, `f-install-${variant}-F12-dialog.aria.yml`), (await dialog.ariaSnapshot().catch(() => "")) + "\n");
      }
      await page.screenshot({ path: path.join(OUT, `f-install-${variant}-F12-dialog.png`) });
    } catch (e) { check(false, `走不下去了：${String(e.message || e).split("\n")[0].slice(0, 160)}`); }
    await ctx.close();
    fs.rmSync(dir, { recursive: true, force: true });
    installed.push({ name: `f-install-${variant}`, checks });
  }
}
const installed = [];

(async () => {
  const features = { rules, usage, review, plan: planEdit, undo: undoLooks, share };
  for (const [key, fn] of Object.entries(features)) {
    if (!want(key)) continue;
    for (const variant of variants) {
      if (key === "undo" && variant === "wide") continue;
      await walk(fn, await open(`f-${key}`, { variant }));
    }
  }
  if (want("install")) await installLooks();
  await finish("w7.json");
  const bad = installed.flatMap((r) => r.checks.filter((c) => !c.ok).map((c) => `${r.name}: ${c.message}`));
  if (want("install")) console.log(`装到主屏：没过 ${bad.length} 项${bad.length ? "：\n  " + bad.join("\n  ") : ""}`);
})();
