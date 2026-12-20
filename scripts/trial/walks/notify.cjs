// Board 42 in the trial instance: the 通知 group in two skins and two widths,
// a run past thirty seconds that ends while the tab is hidden (the system
// notification, sent once, from the hidden-tab poll), and — with
// notifications off — the one question when the user comes back.
//
// "board" measures the 通知 group (allowed, and refused by the browser) and the
// one question against the numbers in the board's source, the way tasks.cjs
// does for board 40. "kinds" walks the board's last two rows: a background
// task's run that ends while the tab is hidden (told only once that kind is
// ticked) and — on an instance started with --accounts — someone naming the
// user in a group conversation.
// "menu" is the way in for an account that has no 设置 page: 通知 in the account
// menu opens the same group in a dialog.
// usage: node pogo/scripts/trial/walks/notify.cjs <port base> <workdir> <out dir> [settings|hidden|offer|board|kinds|menu|all]
const fs = require("fs"), path = require("path");
const [base, work, out, wanted = "all"] = process.argv.slice(2);
const lib = require(path.join(__dirname, "..", "lib.cjs"));
const A = require("./board.cjs");
const inst = lib.instance(base, work);
fs.mkdirSync(out, { recursive: true });
const results = [];
const check = (name, ok, detail = "") => { results.push({ name, ok, detail }); console.log(`${ok ? "ok  " : "FAIL"} ${name}${detail ? ` — ${detail}` : ""}`); };
const PREFS_ON = { on: true, kinds: { waiting: true, finished: true, mention: true, task: false } };

// A stand-in for the browser's notifications, recording what would be shown.
function fake(opts) {
  window.__notes = [];
  window.__asked = 0;
  let permission = opts.permission;
  class FakeNotification {
    constructor(title, o = {}) { window.__notes.push({ title, body: o.body, tag: o.tag }); }
    close() {}
    static get permission() { return permission; }
    static requestPermission() { window.__asked++; permission = opts.answer; return Promise.resolve(permission); }
  }
  window.Notification = FakeNotification;
  try {
    if (opts.prefs && !localStorage.getItem("pogo:notify")) localStorage.setItem("pogo:notify", JSON.stringify(opts.prefs));
  } catch { /* private mode */ }
}
const hide = (page) => page.evaluate(() => {
  Object.defineProperty(document, "visibilityState", { configurable: true, get: () => "hidden" });
  Object.defineProperty(document, "hidden", { configurable: true, get: () => true });
  document.hasFocus = () => false;
  document.dispatchEvent(new Event("visibilitychange"));
  window.dispatchEvent(new Event("blur"));
});
const show = (page) => page.evaluate(() => {
  Object.defineProperty(document, "visibilityState", { configurable: true, get: () => "visible" });
  Object.defineProperty(document, "hidden", { configurable: true, get: () => false });
  document.hasFocus = () => true;
  document.dispatchEvent(new Event("visibilitychange"));
  window.dispatchEvent(new Event("focus"));
});
const active = (page) => page.evaluate(() => { const a = document.activeElement; return a ? `${a.tagName}|${a.className}|${(a.textContent || "").trim().slice(0, 20)}` : ""; });

async function settings() {
  for (const theme of ["paper", "graphite"]) {
    for (const viewport of ["1440x900", "390x844"]) {
      for (const permission of viewport === "1440x900" ? ["granted", "denied"] : ["granted"]) {
        const { browser, context, page } = await lib.open(inst, { theme, viewport });
        await context.addInitScript(fake, { permission, answer: permission, prefs: PREFS_ON });
        await page.goto(`${inst.app}/manage/settings?token=${inst.token}`, { waitUntil: "load" });
        await page.waitForTimeout(1800);
        const group = page.locator("[data-testid=notification-settings]");
        const visible = await group.isVisible().catch(() => false);
        check(`settings: the 通知 group shows (${theme} ${viewport} ${permission})`, visible);
        if (visible) {
          await group.scrollIntoViewIfNeeded();
          await page.waitForTimeout(300);
          await page.screenshot({ path: path.join(out, `settings-${theme}-${viewport}-${permission}.png`) });
          const box = await group.boundingBox();
          const width = Number(viewport.split("x")[0]);
          check(`settings: nothing sticks out at ${viewport}`, !!box && box.x >= 0 && box.x + box.width <= width + 0.5, JSON.stringify(box));
          if (permission === "denied") {
            check("settings: denied greys the switch and says where to change it",
              (await page.locator("[data-testid=notify-master]").getAttribute("class")).includes("is-disabled") && /点地址栏左边的图标/.test(await group.innerText()));
          } else if (theme === "paper" && viewport === "1440x900") {
            // By keyboard: Tab onto the switch, Space turns it off; the kinds go grey.
            await page.locator("[data-testid=notify-master] input").focus();
            const ring = await page.evaluate(() => getComputedStyle(document.activeElement.closest(".el-switch")?.querySelector(".el-switch__core") || document.activeElement).outlineStyle);
            await page.keyboard.press("Space");
            await page.waitForTimeout(300);
            const stored = await page.evaluate(() => JSON.parse(localStorage.getItem("pogo:notify") || "{}"));
            check("settings: Space on the switch turns notifications off", stored.on === false, JSON.stringify(stored));
            check("settings: the kinds are disabled while it is off", await page.locator("fieldset.kinds").evaluate((f) => f.disabled));
            await page.keyboard.press("Space");
            await page.waitForTimeout(300);
            const again = await page.evaluate(() => JSON.parse(localStorage.getItem("pogo:notify") || "{}"));
            check("settings: Space again turns it back on", again.on === true, `${JSON.stringify(again)} ring:${ring}`);
          }
        }
        await browser.close();
      }
    }
  }
}

async function longRunHidden(opts) {
  const { browser, context, page } = await lib.open(inst, { theme: opts.theme || "paper", viewport: opts.viewport || "1440x900" });
  await context.addInitScript(fake, opts.fake);
  const polls = [];
  page.on("request", (request) => { if (request.url().includes("/api/sessions/runs")) polls.push(request.url()); });
  await lib.openChat(page, inst);
  // At phone width the sidebar is folded away; the conversation that opens will do.
  if (Number((opts.viewport || "1440x900").split("x")[0]) >= 768) await lib.newSession(page);
  await lib.send(page, "跑久一点");
  await page.waitForTimeout(2500);
  await hide(page);
  const hiddenAt = Date.now();
  // 34 seconds of thinking, then the answer; the hidden page polls every 15 s.
  const deadline = hiddenAt + 75_000;
  while (Date.now() < deadline) {
    const notes = await page.evaluate(() => window.__notes.length);
    if (notes && !opts.expectNoNote) break;
    await page.waitForTimeout(1000);
  }
  if (opts.expectNoNote) await page.waitForTimeout(3000);
  const notes = await page.evaluate(() => window.__notes);
  return { browser, context, page, notes, polls, hiddenFor: Date.now() - hiddenAt };
}

async function hidden() {
  const run = await longRunHidden({ fake: { permission: "granted", answer: "granted", prefs: PREFS_ON } });
  const { page, notes, polls } = run;
  check("hidden: the hidden page asked after its run", polls.length > 0, `${polls.length} polls, first ${polls[0] || "-"}`);
  check("hidden: one notification for the finished run", notes.length === 1, JSON.stringify(notes));
  check("hidden: it says whose and what happened", notes[0]?.title === "代码讲解 · 已完成", notes[0]?.title);
  check("hidden: the body is the answer's sentence after the title", /跑完了：改了 4 个文件，测试全部通过。$/.test(notes[0]?.body || ""), notes[0]?.body);
  await page.waitForTimeout(16_000); // another poll window: nothing more
  check("hidden: nothing is told twice", (await page.evaluate(() => window.__notes.length)) === 1);
  await show(page);
  await page.waitForTimeout(2500);
  check("hidden: back with notifications on, nothing is asked", !(await page.locator("[data-testid=notify-offer]").isVisible().catch(() => false)));
  check("hidden: coming back tells nothing more", (await page.evaluate(() => window.__notes.length)) === 1);
  await page.screenshot({ path: path.join(out, "hidden-back.png") });
  await run.browser.close();
}

async function offer() {
  const runs = wanted === "offer-narrow" ? [["graphite", "390x844"]] : wanted === "offer-wide" ? [["paper", "1440x900"]] : [["paper", "1440x900"], ["graphite", "390x844"]];
  for (const [theme, viewport] of runs) {
    const run = await longRunHidden({ theme, viewport, expectNoNote: true, fake: { permission: "default", answer: "granted" } });
    const { page, notes, polls } = run;
    // What the page's announcers say from here on (a screen reader hears them).
    await page.evaluate(() => { window.__said = []; for (const el of document.querySelectorAll("[data-announcer]")) new MutationObserver(() => { const text = (el.textContent || "").trim(); if (text) window.__said.push(text); }).observe(el, { childList: true, characterData: true, subtree: true }); });
    // Wait out the run while away.
    await page.waitForTimeout(Math.max(0, 42_000 - run.hiddenFor));
    check(`offer (${theme}): nothing is sent while notifications are off`, notes.length === 0 && (await page.evaluate(() => window.__notes.length)) === 0);
    check(`offer (${theme}): a hidden page with notifications off asks the server nothing`, polls.length === 0, `${polls.length} polls`);
    check(`offer (${theme}): not asked while away`, !(await page.locator("[data-testid=notify-offer]").isVisible().catch(() => false)));
    await show(page);
    await page.waitForTimeout(3000);
    const card = page.locator("[data-testid=notify-offer]");
    const shown = await card.isVisible().catch(() => false);
    check(`offer (${theme}): asked once the user is back`, shown, shown ? await card.innerText() : "");
    if (shown) {
      check(`offer (${theme}): it says how long the run took`, /这次用了 \d+ (秒|分钟)。下次跑完的时候通知你？/.test(await card.innerText()), await card.innerText());
      // One pair of live regions for the page (ui-details 46): the offer is said through it, once.
      const heard = await page.evaluate(() => window.__said.filter((line) => /下次跑完的时候通知你/.test(line)));
      check(`offer (${theme}): said once, through the page's announcer`, heard.length === 1, heard.join(" / ") || "not said");
      check(`offer (${theme}): no live region of its own`, (await page.locator(".notify-offer-slot[aria-live], [data-testid=notify-offer][aria-live]").count()) === 0);
      await card.scrollIntoViewIfNeeded();
      await page.screenshot({ path: path.join(out, `offer-${theme}-${viewport}.png`) });
      const width = Number(viewport.split("x")[0]);
      const box = await card.boundingBox();
      check(`offer (${theme}): fits at ${viewport}`, !!box && box.x >= 0 && box.x + box.width <= width + 0.5, JSON.stringify(box));
      if (theme === "paper") {
        await offerNumbers(page);
        // Keyboard: the composer, Shift+Tab back onto 不用 then 开启通知; Enter turns them on.
        await lib.composer(page).focus();
        let reached = "";
        for (let i = 0; i < 12 && !reached.includes("开启通知"); i++) { await page.keyboard.press("Shift+Tab"); reached = await active(page); }
        check("offer: reached from the input by Shift+Tab", reached.includes("开启通知"), reached);
        const ring = await page.evaluate(() => getComputedStyle(document.activeElement).outlineStyle);
        check("offer: the focused button shows its ring", ring !== "none", ring);
        await page.keyboard.press("Enter");
        await page.waitForTimeout(800);
        check("offer: 开启通知 asks the browser, from that key press", (await page.evaluate(() => window.__asked)) === 1);
        const stored = await page.evaluate(() => [localStorage.getItem("pogo:notify"), localStorage.getItem("pogo:notify-offered")]);
        check("offer: notifications are on and the question is spent", JSON.parse(stored[0] || "{}").on === true && stored[1] === "1", JSON.stringify(stored));
        check("offer: the card is gone", !(await card.isVisible().catch(() => false)));
        const focus = await active(page);
        check("offer: focus is back in the input", /TEXTAREA|DIV\|.*(input|editor|composer)/i.test(focus), focus);
        await page.reload({ waitUntil: "load" });
        await page.waitForTimeout(2500);
        check("offer: never asked again", !(await page.locator("[data-testid=notify-offer]").isVisible().catch(() => false)));
      } else {
        await page.locator("[data-testid=notify-offer-no]").click();
        await page.waitForTimeout(500);
        const stored = await page.evaluate(() => [localStorage.getItem("pogo:notify"), localStorage.getItem("pogo:notify-offered")]);
        check(`offer (${theme}): 不用 spends the question and asks the browser nothing`, stored[1] === "1" && (await page.evaluate(() => window.__asked)) === 0, JSON.stringify(stored));
      }
    }
    await run.browser.close();
  }
}

// ── against the board's numbers ───────────────────────────────────────────────
const measured = [];
const T = (title, rows) => { measured.push({ title, rows: A.table(title, rows) }); };

async function board() {
  for (const permission of ["granted", "denied"]) {
    const { browser, context, page } = await lib.open(inst, { theme: "paper", viewport: "1440x900" });
    await context.addInitScript(fake, { permission, answer: permission, prefs: PREFS_ON });
    await page.goto(`${inst.app}/manage/settings?token=${inst.token}`, { waitUntil: "load" });
    await page.waitForTimeout(1800);
    const G = "[data-testid=notification-settings] ";
    if (!(await page.locator(G).first().isVisible().catch(() => false))) { check(`board: the 通知 group shows (${permission}) — the settings page needs an instance started with --accounts`, false); await browser.close(); continue; }
    await page.locator(G).first().scrollIntoViewIfNeeded();
    await page.waitForTimeout(300);
    await A.shot(page, "[data-testid=notification-settings]", path.join(out, `board-settings-${permission}.png`));
    const m = (sel, n) => A.measure(page, G + sel, n);
    const card = await A.measure(page, "[data-testid=notification-settings]"), title = await m("h2"), master = await m(".master"), label = await m(".label"), sub = await m(".sub");
    const sw = await m(".el-switch__core"), knob = await m(".el-switch__action"), rule = await m(".rule"), kinds = await m(".kinds");
    const rows = await page.locator(G + ".kind").evaluateAll((els) => els.map((el) => { const r = el.getBoundingClientRect(); const box = el.querySelector(".el-checkbox__inner"), words = el.querySelector(".el-checkbox__label"), hint = el.querySelector(".hint"); const b = box.getBoundingClientRect(), w = words.getBoundingClientRect(); const cs = getComputedStyle(box), ws = getComputedStyle(words);
      return { h: r.height, text: words.innerText.trim(), hint: hint ? hint.innerText.trim() : "", hintSize: hint ? getComputedStyle(hint).fontSize : "", hintLine: hint ? getComputedStyle(hint).lineHeight : "", hintColor: hint ? getComputedStyle(hint).color : "", hintGap: hint ? hint.getBoundingClientRect().x - el.querySelector(".el-checkbox").getBoundingClientRect().right : 0,
        box: `${b.width}×${b.height}`, radius: cs.borderRadius, bg: cs.backgroundColor, edge: cs.borderTopColor, gap: w.x + Number.parseFloat(ws.paddingLeft) - (b.x + b.width), size: ws.fontSize, line: ws.lineHeight, checked: el.querySelector("input").checked, x: b.x - r.x }; }));
    if (permission === "granted") {
      T("42 · 设置里的“通知”", [
        ["卡片", "w", 560, card.w], ["卡片", "paddingLeft", 20, card.paddingLeft], ["卡片", "paddingTop", 20, card.paddingTop], ["卡片", "borderRadius", 16, card.borderRadius], ["卡片", "borderTopColor", "#e1dcd4", card.borderTopColor], ["卡片", "backgroundColor", "#ffffff", card.backgroundColor],
        ["标题", "文字", "通知", title.text], ["标题", "fontSize", 16, title.fontSize], ["标题", "lineHeight", 24, title.lineHeight], ["标题", "fontWeight", 600, title.fontWeight],
        ["开关那一行", "h", 44, master.h], ["开关那一行", "和标题的距离", 12, master.y - (title.y + title.h)], ["开关那一行", "gap", 12, master.columnGap],
        ["“系统通知”", "文字", "系统通知", label.text], ["“系统通知”", "fontWeight", 500, label.fontWeight], ["“系统通知”", "fontSize", 14, label.fontSize],
        ["下面一句", "文字", "标签页不在眼前时，用系统通知告诉你", sub.text], ["下面一句", "fontSize", 12, sub.fontSize], ["下面一句", "lineHeight", 18, sub.lineHeight], ["下面一句", "color", "#6b655d", sub.color],
        ["开关", "w", 36, sw.w], ["开关", "h", 20, sw.h], ["开关（开）", "backgroundColor", "#2b2622", sw.backgroundColor], ["开关的圆点", "w", 16, knob.w],
        ["分隔线", "h", 1, rule?.h], ["分隔线", "backgroundColor", "#f1eeea", rule?.backgroundColor], ["分隔线", "和开关那一行的距离", 8, rule ? rule.y - (master.y + master.h) : undefined],
        ["勾选项", "和分隔线的距离", 8, rule ? kinds.y - (rule.y + rule.h) : undefined],
        ["勾选项", "四个", "等我确认或回答的时候｜跑完或者出错停下的时候｜群里有人 @ 我的时候｜后台任务跑完的时候", rows.map((r) => r.text).join("｜")],
        ["勾选项", "前三个勾着，最后一个没勾", "true,true,true,false", rows.map((r) => r.checked).join(",")],
        ...rows.flatMap((r, i) => [[`第 ${i + 1} 行`, "h", 32, r.h], [`第 ${i + 1} 行`, "方框", "16×16", r.box], [`第 ${i + 1} 行`, "方框圆角", 4, r.radius], [`第 ${i + 1} 行`, "方框和文字的间距", 8, r.gap], [`第 ${i + 1} 行`, "fontSize", 14, r.size]]),
        ["勾着的方框", "backgroundColor", "#2b2622", rows[0]?.bg], ["没勾的方框", "边", "#948d82", rows[3]?.edge], ["没勾的方框", "backgroundColor", "#ffffff", rows[3]?.bg],
        ["第二行后面的小字", "文字", "运行超过 30 秒才发", rows[1]?.hint], ["第二行后面的小字", "fontSize", 12, rows[1]?.hintSize], ["第二行后面的小字", "lineHeight", 18, rows[1]?.hintLine], ["第二行后面的小字", "color", "#6b655d", rows[1]?.hintColor], ["第二行后面的小字", "和文字的间距", 8, rows[1]?.hintGap],
      ]);
    } else {
      const note = await m(".denied"), words = await m(".denied p"), retry = await m(".denied .pg-btn");
      T("42 · 浏览器不允许的时候", [
        ["下面一句", "文字", "浏览器现在不允许", sub.text], ["下面一句", "color", "#8a6113", sub.color], ["下面一句", "fontSize", 12, sub.fontSize],
        ["开关（关着、不能点）", "backgroundColor", "#d3ccc2", sw.backgroundColor],
        ["说明", "和开关那一行的距离", 8, note.y - (master.y + master.h)], ["说明", "paddingTop", 10, note.paddingTop], ["说明", "paddingLeft", 12, note.paddingLeft], ["说明", "borderRadius", 8, note.borderRadius], ["说明", "backgroundColor", "#faf2e4", note.backgroundColor],
        ["说明", "fontSize", 13, note.fontSize], ["说明", "lineHeight", 20, note.lineHeight], ["说明", "color", "#8a6113", note.color], ["说明", "文字", "点地址栏左边的图标，把“通知”改成“允许”，再回来点重试。", words.text],
        ["重试", "和那句话的距离", 8, retry.y - (words.y + words.h)], ["重试", "h", 28, retry.h], ["重试", "paddingLeft", 10, retry.paddingLeft], ["重试", "borderRadius", 8, retry.borderRadius], ["重试", "backgroundColor", "#ffffff", retry.backgroundColor], ["重试", "color", "#22201d", retry.color],
        ["重试", "边（稿 #d9c391；皮肤里最近的是警示色的第五档 #d7b782）", "#d7b782", retry.borderTopColor],
      ]);
    }
    await browser.close();
  }
}

/** The one question's own numbers; called by offer() once the card is on the page. */
async function offerNumbers(page) {
  const C = "[data-testid=notify-offer] ";
  const card = await A.measure(page, "[data-testid=notify-offer]"), text = await A.measure(page, C + "p"), on = await A.measure(page, C + "[data-testid=notify-offer-on]"), no = await A.measure(page, C + "[data-testid=notify-offer-no]");
  await A.shot(page, "[data-testid=notify-offer]", path.join(out, "board-offer.png"));
  T("42 · 只问一次的那句话", [
    ["卡片", "paddingTop", 12, card.paddingTop], ["卡片", "paddingLeft", 16, card.paddingLeft], ["卡片", "borderRadius", 12, card.borderRadius], ["卡片", "backgroundColor", "#ece8e2", card.backgroundColor],
    ["卡片", "fontSize", 13, card.fontSize], ["卡片", "lineHeight", 20, card.lineHeight],
    ["那句话", "文字", true, /^这次用了 \d+ (秒|分钟)。下次跑完的时候通知你？$/.test(text.text)],
    ["两个按钮", "在那句话下面，隔 8", 8, on.y - (text.y + text.h)], ["两个按钮", "间距", 8, no.x - (on.x + on.w)],
    ["开启通知", "文字", "开启通知", on.text], ["开启通知", "h", 28, on.h], ["开启通知", "边到字（内边距加 1px 边框，每个按钮都有）", 10, parseFloat(on.paddingLeft) + parseFloat(on.borderLeftWidth)], ["开启通知", "borderRadius", 8, on.borderRadius], ["开启通知", "backgroundColor", "#2b2622", on.backgroundColor], ["开启通知", "color", "#ffffff", on.color], ["开启通知", "fontWeight", 500, on.fontWeight],
    ["不用", "文字", "不用", no.text], ["不用", "h", 28, no.h], ["不用", "边到字（内边距加 1px 边框）", 8, parseFloat(no.paddingLeft) + parseFloat(no.borderLeftWidth)], ["不用", "color", "#46423c", no.color],
  ]);
}

// ── the board's last two rows ─────────────────────────────────────────────────
const prefsWith = (kinds) => ({ on: true, kinds: { waiting: true, finished: true, mention: true, task: false, ...kinds } });
const notesOf = (page) => page.evaluate(() => window.__notes);
async function waitNotes(page, ms) {
  const end = Date.now() + ms;
  while (Date.now() < end) { if ((await notesOf(page)).length) break; await page.waitForTimeout(1000); }
  return notesOf(page);
}

async function kinds() {
  // A background task's run that ends while the tab is hidden: told only once the kind is ticked.
  // Where accounts exist the task is an account's: one made with the operator's
  // key has no account to run as on a trial instance, and would not go through.
  const who = lib.accounts(work).length ? lib.instance(base, work, lib.accounts(work)[0]) : inst;
  for (const on of [false, true]) {
    const { browser, context, page } = await lib.open(who, { theme: "paper", viewport: "1440x900" });
    await context.addInitScript(fake, { permission: "granted", answer: "granted", prefs: prefsWith({ task: on }) });
    const asked = [];
    page.on("request", (request) => { const u = new URL(request.url()); if (u.pathname === "/api/tasks") asked.push(u.search); });
    await lib.openChat(page, who);
    await page.waitForTimeout(800);
    asked.length = 0;
    await hide(page);
    await page.waitForTimeout(2500); // the first look: what is already over is not news
    const title = `通知走查 ${Date.now() % 100000}`;
    const made = await lib.call(who, "POST", "/api/schedule/jobs", { title, agent_id: who.agentId, prompt: "你好", parts: [{ type: "text", text: "你好" }], input_layout: "inline", kind: "cron", cron: "0 9 1 1 *", timezone: "Asia/Singapore" });
    try {
      await lib.call(who, "POST", `/api/schedule/jobs/${made.job.id}/run-now`);
      const notes = on ? await waitNotes(page, 40_000) : (await page.waitForTimeout(20_000), await notesOf(page));
      if (on) {
        check("kinds: a background task's run ended while away — one notification", notes.length === 1, JSON.stringify(notes));
        check("kinds: it says whose task and how it ended", notes[0]?.title === "代码讲解 · 后台任务已完成", notes[0]?.title);
        check("kinds: the body is the task and what it said", (notes[0]?.body || "").startsWith(`${title}：你好！我是这个工作区的 Agent`), notes[0]?.body);
        await page.waitForTimeout(17_000);
        check("kinds: it is told once", (await notesOf(page)).length === 1);
      } else {
        check("kinds: with “后台任务跑完的时候” not ticked, nothing is told", notes.length === 0, JSON.stringify(notes));
        check("kinds: and a hidden page does not ask after the tasks", asked.length === 0, `${asked.length} request(s)`);
      }
    } finally {
      await lib.call(who, "DELETE", `/api/schedule/jobs/${made.job.id}`).catch(() => {});
    }
    await browser.close();
  }

  // Someone names the user in a group conversation: needs two accounts.
  const names = lib.accounts(work);
  if (names.length < 2) { console.log("     (群里 @ 的那一半要账号模式的实例：up.sh … --accounts a,b；这次跳过)"); return; }
  const rooms = require(path.join(__dirname, "..", "rooms.cjs"));
  const [first, second] = names;
  const mine = lib.instance(base, work, first), theirs = lib.instance(base, work, second);
  const room = await rooms.makeRoom(base, work, "通知走查");
  try {
    for (const on of [true, false]) {
      const { browser, context, page } = await lib.open(mine, { theme: "paper", viewport: "1440x900" });
      await context.addInitScript(fake, { permission: "granted", answer: "granted", prefs: prefsWith({ mention: on }) });
      await page.goto(room.page, { waitUntil: "load" });
      await page.waitForTimeout(2500);
      await hide(page);
      await page.waitForTimeout(16_500); // one look from the hidden page: the baseline
      const text = `@${first} 周五前能给我吗？${on ? "" : "（第二次）"}`;
      await lib.call(theirs, "POST", `/api/sessions/${rooms.sessionOf(room, second)}/messages`, { prompt: text, mentions: [first] });
      const notes = on ? await waitNotes(page, 35_000) : (await page.waitForTimeout(32_000), await notesOf(page));
      if (on) {
        check("kinds: named in a group while away — one notification", notes.length === 1, JSON.stringify(notes));
        check("kinds: the title is the group and what happened", notes[0]?.title === "通知走查 · 有人 @ 你", notes[0]?.title);
        check("kinds: the body is who said it and what", notes[0]?.body === `${second}：${text}`, notes[0]?.body);
        // The group is one log under each member's conversation: the line is told once all the same.
        await page.waitForTimeout(17_000);
        check("kinds: it is told once, though every member's conversation of the group reports it", (await notesOf(page)).length === 1, JSON.stringify(await notesOf(page)));
      } else {
        check("kinds: with “群里有人 @ 我的时候” not ticked, nothing is told", notes.length === 0, JSON.stringify(notes));
      }
      await browser.close();
    }
  } finally {
    await lib.call(mine, "DELETE", `/api/sessions/${room.session_id}`).catch(() => {});
  }
}

// ── every account's way to the switch ─────────────────────────────────────────
async function menu() {
  // An ordinary account where accounts exist (its Studio has no 设置); the one key otherwise.
  const names = lib.accounts(work);
  const who = names.length ? lib.instance(base, work, names[0]) : inst;
  for (const [theme, viewport] of [["paper", "1440x900"], ["graphite", "390x844"]]) {
    const { browser, context, page } = await lib.open(who, { theme, viewport });
    await context.addInitScript(fake, { permission: "granted", answer: "granted", prefs: PREFS_ON });
    await page.goto(`${who.app}/manage`, { waitUntil: "load" });
    await page.waitForTimeout(1500);
    const tag = `(${theme} ${viewport})`;
    if (names.length) check(`menu ${tag}: this account's Studio has no 设置 page`, !(await page.getByRole("button", { name: /^设置/ }).first().isVisible().catch(() => false)));
    // On a phone the rail is a drawer behind the page's menu button.
    const trigger = page.locator("[data-testid=account-menu]");
    if (!(await trigger.isVisible().catch(() => false))) { await page.getByRole("button", { name: /菜单|导航/ }).first().click().catch(() => {}); await page.waitForTimeout(500); }
    await trigger.click();
    const item = page.getByRole("menuitem", { name: "通知", exact: true });
    check(`menu ${tag}: the account menu has 通知`, await item.isVisible().catch(() => false));
    await item.click();
    await page.waitForTimeout(600);
    const dialog = page.getByRole("dialog", { name: "通知" });
    const group = dialog.locator("[data-testid=notification-settings]");
    check(`menu ${tag}: it opens the 通知 group in a dialog`, (await dialog.isVisible().catch(() => false)) && (await group.isVisible().catch(() => false)));
    check(`menu ${tag}: the dialog names it once — the group has no title of its own there`, (await group.locator("h2").count()) === 0);
    const box = await dialog.boundingBox(), width = Number(viewport.split("x")[0]);
    check(`menu ${tag}: it fits the window`, !!box && box.x >= 0 && box.x + box.width <= width + 0.5, JSON.stringify(box));
    await page.screenshot({ path: path.join(out, `menu-${theme}-${viewport}.png`) });
    await group.locator("[data-testid=notify-kind-task] input").focus();
    await page.keyboard.press("Space");
    await page.waitForTimeout(300);
    const stored = await page.evaluate(() => JSON.parse(localStorage.getItem("pogo:notify") || "{}"));
    check(`menu ${tag}: ticking “后台任务跑完的时候” is kept`, stored.kinds && stored.kinds.task === true, JSON.stringify(stored.kinds));
    await page.keyboard.press("Escape");
    await page.waitForTimeout(500);
    check(`menu ${tag}: Esc closes it`, !(await dialog.isVisible().catch(() => false)));
    await browser.close();
  }
}

(async () => {
  if (wanted === "all" || wanted === "settings") await settings();
  if (wanted === "all" || wanted === "board") await board();
  if (wanted === "all" || wanted === "hidden") await hidden();
  if (wanted === "all" || wanted.startsWith("offer")) await offer();
  if (wanted === "all" || wanted === "kinds") await kinds();
  if (wanted === "all" || wanted === "menu") await menu();
  const rows = measured.flatMap((t) => t.rows), off = rows.filter((r) => !r.same).length;
  fs.writeFileSync(path.join(out, `notify-${wanted}.json`), JSON.stringify({ checks: results, measured }, null, 1));
  if (rows.length) console.log(`\n合计 ${rows.length - off}/${rows.length} 处和稿一致，${off} 处不一样`);
  const failed = results.filter((r) => !r.ok).length;
  console.log(`${results.length - failed}/${results.length} passed`);
  if (off || failed) process.exitCode = 1;
})().catch((error) => { console.error(error); process.exit(1); });
