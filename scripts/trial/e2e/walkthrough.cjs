// The walkthrough of 2026-11-15 (docs/ux-walkthrough-20261115.md), the items
// that are the conversation page's shell.
//
// Following the end of the conversation (walkthrough 29). The page follows
// the end by scrolling there, and the browser reports that move a frame
// later as a scroll event. It used to read that event as "the reader is now
// this far from the bottom": content that grew again in between — a card 38px
// tall and then 110px more, the last turns of a long conversation taking
// their real height — left the page more than 80px from the bottom and
// following off, with nobody having touched the scroll bar. The new turn,
// the card rising over the composer, the answer: all below the fold, and
// the pill back to the end showing.
//
// Both cases are made to happen when they are worst: the second step of the
// content lands at the moment the page's own scroll reports in, which is when
// they landed in the walkthrough's measurements (when they land a frame later
// both versions keep up, so a real flow passes or fails by timing). The
// content is a plain block added to the end of the conversation and taken
// away again; nothing else on the page is touched.
const { sleep, L, visible, send, idle, openChat, freshSession, api, composer, focusInComposer, runState, tempAgent } = require("./page.cjs");
const lib = require("../lib.cjs");

const cases = [];
const test = (name, title, run, opts = {}) => cases.push({ name, title, run, ...opts });

/** How far the end of the conversation is below what can be seen, and whether the page says so. */
async function where(page) {
  const gap = await page.evaluate(() => {
    const el = document.querySelector("main .conversation");
    return el ? Math.round(el.scrollHeight - el.scrollTop - el.clientHeight) : null;
  });
  // The pill reads "回到底部", or "仍在工作 · N 秒" while a run is going
  // (here it waits for a confirmation): found by what it is, not its words.
  return { gap, pill: await visible(page.locator('[data-testid="jump-bottom"]')) };
}

/**
 * Arms the second step: on the next scroll event the conversation's scroller
 * gets — before the page's own handler sees it — a block of `px` is added to
 * the end of the conversation. The page's handler then finds the end that far
 * below.
 */
function armSecondStep(page, px) {
  return page.evaluate((px) => {
    const grow = (event) => {
      const el = event.target;
      if (!(el instanceof HTMLElement) || !el.matches("main .conversation")) return;
      document.removeEventListener("scroll", grow, true);
      const block = document.createElement("div");
      block.setAttribute("data-e2e-grow", "second");
      block.style.height = `${px}px`;
      el.querySelector(".conv-inner")?.appendChild(block);
    };
    document.addEventListener("scroll", grow, true);
  }, px);
}

/** Adds a block of `px` to the end of the conversation. */
function grow(page, px, name) {
  return page.evaluate(([px, name]) => {
    const block = document.createElement("div");
    block.setAttribute("data-e2e-grow", name);
    block.style.height = `${px}px`;
    document.querySelector("main .conversation .conv-inner")?.appendChild(block);
  }, [px, name]);
}

const removeBlocks = (page) => page.evaluate(() => document.querySelectorAll("[data-e2e-grow]").forEach((el) => el.remove())).catch(() => {});

/**
 * Notes every time the pill back to the end appears from now on, in ms. Only
 * the DOM is watched: reading the layout here would itself move when the
 * browser does its scroll steps.
 */
function watchPill(page) {
  return page.evaluate(() => {
    const t0 = performance.now();
    const seen = () => !!document.querySelector('[data-testid="jump-bottom"]');
    let on = seen();
    window.__e2ePill = on ? [0] : [];
    new MutationObserver(() => {
      const now = seen();
      if (now && !on) window.__e2ePill.push(Math.round(performance.now() - t0));
      on = now;
    }).observe(document.querySelector("main"), { childList: true, subtree: true });
  });
}
const pillSeen = (page) => page.evaluate(() => window.__e2ePill || []);

test("follow-end", "跟到底部：内容分两步长高、进页面时已有确认卡在等，页面都一直停在最新处，不冒出回到底部的按钮；往上滚了就不再跟", async (t) => {
  const { page, inst } = t;
  await openChat(t);
  await freshSession(t);
  // Longer than a screen, then a command that waits for a confirmation.
  await send(t, "写一个很长的回答");
  await idle(t);
  // The line being sent shows above the composer for a moment and the column
  // gets shorter; the browser's anchoring step that follows used to read as
  // the reader leaving: the pill flashed on every message, and now and then
  // following stayed off (380px in the full e2e of bc9690bd).
  await watchPill(page);
  await send(t, "演示有风险的命令");
  await t.until("确认卡在等", () => visible(L.gate(page)), 20000);
  const sid = new URL(page.url()).searchParams.get("c");
  t.must(!!sid, "这场会话有自己的地址");
  t.sessions.add(sid);
  await sleep(800);
  let at = await where(page);
  const flashes = await pillSeen(page);
  t.check(!flashes.length, `发出消息到确认卡升起，回到底部的按钮一次也没冒出来（${flashes.length ? `出现在发送后 ${flashes.join("、")} 毫秒` : "没有出现"}）`);
  t.check(at.gap !== null && at.gap <= 2, `确认卡升起后停在最新处（离底部 ${at.gap}px）`);

  t.step("内容分两步长高：先 38 像素，页面跟过去的那一刻又长 110 像素");
  await armSecondStep(page, 110);
  await grow(page, 38, "first");
  await sleep(600);
  at = await where(page);
  t.check(at.gap !== null && at.gap <= 2 && !at.pill, `两步都跟到了底（离底部 ${at.gap}px，${at.pill ? "冒出了回到底部的按钮" : "没有回到底部的按钮"}）`);
  await grow(page, 150, "third");
  await sleep(600);
  at = await where(page);
  t.check(at.gap !== null && at.gap <= 2 && !at.pill, `之后再长，照样跟着（离底部 ${at.gap}px）`);
  await removeBlocks(page);

  t.step("往上滚了就不跟：读的人走开了，页面不把他拉回去");
  await page.mouse.move(700, 300);
  await page.mouse.wheel(0, -600);
  await sleep(500);
  await grow(page, 120, "while-reading");
  await sleep(500);
  at = await where(page);
  t.check(at.gap !== null && at.gap > 300 && at.pill, `往上滚过之后，新长的内容不把页面拉回底部，回到底部的按钮在（离底部 ${at.gap}px）`);
  await removeBlocks(page);

  t.step("进页面时已有确认卡在等：最后一段内容在页面第一次跟到底时才长出来");
  {
    const fresh = await t.newPage({ token: inst.token, app: inst.app });
    // Armed before the page loads: the first scroll of the conversation is
    // the page following its end on the way in.
    await fresh.addInitScript(() => {
      const grow = (event) => {
        const el = event.target;
        if (!(el instanceof HTMLElement) || !el.matches("main .conversation") || el.scrollTop === 0) return;
        document.removeEventListener("scroll", grow, true);
        const block = document.createElement("div");
        block.setAttribute("data-e2e-grow", "late");
        block.style.height = "268px";
        el.querySelector(".conv-inner")?.appendChild(block);
      };
      document.addEventListener("scroll", grow, true);
    });
    await fresh.goto(page.url(), { waitUntil: "load" });
    await t.until("确认卡在等", () => visible(L.gate(fresh)), 20000);
    await sleep(2500);
    const grown = await fresh.evaluate(() => !!document.querySelector("[data-e2e-grow=late]"));
    const on = await where(fresh);
    t.check(grown, "最后一段内容在页面跟到底的那一刻长了出来");
    t.check(on.gap !== null && on.gap <= 2 && !on.pill, `打开就停在最新处，确认卡上方是最后几行（离底部 ${on.gap}px，${on.pill ? "冒出了回到底部的按钮" : "没有回到底部的按钮"}）`);
    await removeBlocks(fresh);
    await fresh.close();
  }

  t.step("收尾：拒绝那条命令");
  await page.keyboard.press("Escape").catch(() => {});
  await api(inst, "POST", `/api/sessions/${sid}/control`, { action: "cancel" }).catch(() => {});
}, { timeout: 120000, serial: true });

/** What the message box holds now. */
async function boxText(page) {
  const box = await composer(page);
  return box.evaluate((el) => ("value" in el ? el.value : el.textContent) || "");
}
async function clearBox(page) {
  const box = await composer(page);
  await box.click();
  await page.keyboard.press(process.platform === "darwin" ? "Meta+A" : "Control+A");
  await page.keyboard.press("Delete");
}

// Walkthrough 5: a conversation picked from the list with the mouse was
// picked to say something in it. Picked from the keyboard, focus stays in the
// list where the arrows go on (board 45). With nothing in particular focused,
// typing writes in the message box; shortcuts stay shortcuts.
test("pick-to-type", "用鼠标点侧栏的一个会话，光标就在输入框里，直接打字；用键盘选的焦点留在列表里；焦点不在任何输入处时打字也进输入框，快捷键照旧", async (t) => {
  const { page } = t;
  const tag = Date.now().toString(36).slice(-4);
  const sids = [];
  await openChat(t);
  for (const name of ["甲", "乙"]) {
    await freshSession(t);
    await send(t, `你好 ${name}${tag}`);
    await idle(t);
    const sid = new URL(page.url()).searchParams.get("c");
    t.must(!!sid, `“${name}”这场有自己的地址`);
    t.sessions.add(sid);
    sids.push(sid);
  }
  const row = (sid) => page.locator(`aside li[data-session="${sid}"] button`).first();

  t.step("用鼠标点第一场");
  await row(sids[0]).click();
  await t.until("打开了第一场", async () => new URL(page.url()).searchParams.get("c") === sids[0], 8000);
  const inBox = await t.until("光标进了输入框", () => focusInComposer(page), 3000).catch(() => false);
  t.check(!!inBox, "用鼠标选了会话，光标就在输入框里");
  await page.keyboard.type("接着说");
  t.check((await boxText(page)).includes("接着说"), `直接打的字进了输入框（“${(await boxText(page)).slice(0, 20)}”）`);
  await clearBox(page);

  t.step("用键盘选第二场");
  await row(sids[1]).focus();
  await page.keyboard.press("Enter");
  await t.until("打开了第二场", async () => new URL(page.url()).searchParams.get("c") === sids[1], 8000);
  await sleep(800);
  const onRow = await page.evaluate((sid) => document.activeElement?.closest("li")?.getAttribute("data-session") === sid, sids[1]);
  t.check(onRow, "用键盘选的，焦点留在那一行，方向键接着在列表里走（45 号稿）");

  t.step("焦点不在任何输入处时打字");
  await page.evaluate(() => (document.activeElement instanceof HTMLElement ? document.activeElement.blur() : undefined));
  t.must(await page.evaluate(() => document.activeElement === document.body), "焦点在页面本身");
  await page.keyboard.type("hello");
  t.check((await boxText(page)).includes("hello"), `打的字进了输入框（“${(await boxText(page)).slice(0, 20)}”）`);
  await clearBox(page);

  t.step("空格和快捷键照旧");
  await page.evaluate(() => (document.activeElement instanceof HTMLElement ? document.activeElement.blur() : undefined));
  t.must(await page.evaluate(() => document.activeElement === document.body), "焦点又在页面本身");
  const before = await boxText(page);
  await page.keyboard.press(" ");
  await sleep(300);
  const after = await boxText(page);
  const active = await page.evaluate(() => `${document.activeElement?.tagName}${document.activeElement?.getAttribute("data-testid") ? "#" + document.activeElement.getAttribute("data-testid") : ""}`);
  t.check(after === before && active === "BODY", `页面上的空格不进输入框，它是滚动页面的键（输入框“${before}”→“${after}”，焦点在 ${active}）`);
  await page.keyboard.press(process.platform === "darwin" ? "Meta+K" : "Control+K");
  const palette = page.locator('[data-testid="command-palette"]');
  const opened = await t.until("命令面板打开", () => visible(palette), 3000).catch(() => false);
  t.check(!!opened && !(await boxText(page)).includes("k"), "⌘K 照样打开命令面板，没有把 k 打进输入框");
  await page.keyboard.press("Escape");
});

// Walkthrough 8: the model is chosen on the empty draft, before the first
// message, and the conversation starts on it. An Agent that allows two models.
test("draft-model", "空的新会话里就能选模型，发第一句时带上：会话就用这个模型开始", async (t) => {
  const { page, inst } = t;
  const crypto = require("crypto");
  const made = await api(inst, "POST", "/api/manage/agents", {
    name: `选模型 ${crypto.randomBytes(2).toString("hex")}`, description: "e2e 走查建的，跑完删掉。", instructions: "简短回答。",
    model: "demo-model", models: ["demo-model", "demo-small"], status: "ready", color: "indigo", icon: "spark", category: "general",
  });
  const id = (made.agent || made).id;
  t.after(async () => {
    const listed = await api(inst, "GET", `/api/apps/${id}/sessions`).catch(() => ({}));
    for (const s of listed.sessions || []) await api(inst, "DELETE", `/api/sessions/${s.id}`).catch(() => {});
    await lib.removeAgent(inst, id).catch(() => {});
  });
  await openChat(t, `${inst.app}/manage/agents/${id}/chat`);
  await freshSession(t);
  const picker = page.locator('[data-testid="model-picker"]').first();
  await t.until("选模型的按钮出现", () => visible(picker), 10000);
  t.check(await picker.isEnabled(), "空的新会话里，选模型的按钮可以用");
  await picker.click().catch(() => {});
  const option = page.getByRole("menuitemradio", { name: "demo-small" });
  const listed = await t.until("菜单里有 demo-small", () => visible(option), 3000).catch(() => false);
  t.check(!!listed, "菜单里列出这个 Agent 允许的模型");
  if (listed) await option.click();
  await sleep(300);
  t.check(/demo-small/.test(await picker.innerText().catch(() => "")), `按钮上写着选好的 demo-small（“${(await picker.innerText().catch(() => "")).trim()}”）`);
  await send(t, "你好");
  await idle(t);
  const sid = new URL(page.url()).searchParams.get("c");
  t.must(!!sid, "第一句发出去，有了会话");
  t.sessions.add(sid);
  const caps = await api(inst, "GET", `/api/apps/${id}/sessions/${sid}/capabilities`).catch(() => ({}));
  t.check(caps.model === "demo-small", `会话就用 demo-small 开始（服务端说是 ${caps.model}）`);
  t.check(/demo-small/.test(await picker.innerText().catch(() => "")), "发出之后按钮上还是 demo-small");
});

// Walkthrough 29, the second half: sending a message turns following back on,
// and that now goes to the end at once. It used to wait for the next change
// of the conversation, and a run whose first word takes a while left the
// reader where they had scrolled to, under their own message.
test("send-goes-to-end", "往上滚过之后发一句话：话一发出，页面就到最新处，不等回答的第一个字", async (t) => {
  const { page, inst } = t;
  await openChat(t);
  await freshSession(t);
  await send(t, "写一个很长的回答");
  await idle(t);
  const sid = t.lastSend.sid;
  await page.mouse.move(700, 300);
  await page.mouse.wheel(0, -900);
  await sleep(500);
  let at = await where(page);
  t.must(at.gap !== null && at.gap > 300, `先往上滚开（离底部 ${at.gap}px）`);
  // The first word of this one takes 13 seconds (the scripted model's "等很久").
  await send(t, "等很久");
  await t.until("这句话进了对话", () => page.evaluate(() => [...document.querySelectorAll("main .conversation .ask")].some((el) => el.textContent.includes("等很久"))), 10000);
  await sleep(800);
  at = await where(page);
  t.check(at.gap !== null && at.gap <= 2 && !at.pill, `话一发出就在最新处，看得见自己刚发的这句（离底部 ${at.gap}px，${at.pill ? "回到底部的按钮还在" : "没有回到底部的按钮"}）`);
  await api(inst, "POST", `/api/sessions/${sid}/control`, { action: "cancel" }).catch(() => {});
}, { timeout: 90000, serial: true });

// Walkthrough 44: the way back to the end is offered only while the end is
// out of sight. A reader who scrolled up and then had the conversation fold
// away until it all fits has nowhere to go back to.
test("pill-nothing-below", "回到底部的按钮只在最新处看不见时出现：内容收到不满一屏，它就收起", async (t) => {
  const { page } = t;
  await openChat(t);
  await freshSession(t);
  await send(t, "你好");
  await idle(t);
  const sid = new URL(page.url()).searchParams.get("c");
  if (sid) t.sessions.add(sid);
  const pill = page.locator('[data-testid="jump-bottom"]');
  // Long for a while (steps unfolded), and the reader goes up.
  await grow(page, 2400, "unfolded");
  await sleep(400);
  await page.mouse.move(700, 300);
  await page.mouse.wheel(0, -1600);
  await t.until("往上滚了，回到底部的按钮出现", () => visible(pill), 4000).catch(() => {});
  t.check(await visible(pill), "往上滚过、最新处在下面时，回到底部的按钮在");
  // Folded away again: everything fits.
  await removeBlocks(page);
  const gone = await t.until("内容收到一屏之内，按钮收起", async () => !(await visible(pill)), 3000).catch(() => false);
  const at = await where(page);
  t.check(!!gone, `内容不满一屏、没有可滚的距离时，回到底部的按钮收起（离底部 ${at.gap}px）`);
});

// Walkthrough 21: in a narrow composer the model and the ask mode are icons
// alone. Their names stay what a screen reader is told; display: none had
// taken them away with the words on screen.
test("narrow-names", "输入框变窄、模型和“什么时候问我”只剩图标时，读屏照样读得出它们的名字", async (t) => {
  const { page } = t;
  await openChat(t);
  await freshSession(t);
  // The right panel open narrows the composer under 560px (board 05).
  await page.keyboard.press(process.platform === "darwin" ? "Meta+Backslash" : "Control+Backslash");
  await sleep(600);
  const card = await page.evaluate(() => {
    const el = [...document.querySelectorAll(".input-card")].find((c) => c.getClientRects().length);
    return el ? Math.round(el.getBoundingClientRect().width) : 0;
  });
  t.note(`输入框宽 ${card}px`);
  t.must(card > 0 && card <= 560, `输入框窄到只剩图标（${card}px）`);
  const picker = page.locator('[data-testid="model-picker"]').first();
  t.must(await visible(picker), "选模型的按钮在");
  const snapshot = await picker.ariaSnapshot().catch(() => "");
  t.check(/button "[^"]*demo-model[^"]*"/.test(snapshot), `选模型的按钮读得出模型名（${snapshot.trim().slice(0, 60)}）`);
  const nameless = await page.locator(".input-bar").first().ariaSnapshot().catch(() => "");
  t.check(!/- button(\s*\[|$|\n)/m.test(nameless), `工具行里没有没名字的按钮（${nameless.replace(/\s+/g, " ").slice(0, 120)}）`);
  await page.keyboard.press(process.platform === "darwin" ? "Meta+Backslash" : "Control+Backslash");
});

// Parity 10: a finished conversation is put away and found again; what waits
// on you is counted at the top of the sidebar and listed in one place, the
// conversation that stopped at a step nobody confirmed among it.
test("archive-and-waiting", "归档和在等我的：做完的会话归档后从列表里收起，在最下面的“已归档”里找得回、放得回；在等你确认的、停在没有确认那一步的，侧栏顶上的入口数得到、列得出", async (t) => {
  const { page, inst } = t;
  const tag = Date.now().toString(36).slice(-4);
  const row = (sid) => page.locator(`aside li.srow[data-session="${sid}"]`);
  const menuPick = async (sid, name) => {
    await row(sid).hover();
    await row(sid).locator("button.menu-btn").click();
    const item = page.getByRole("menuitem", { name, exact: true });
    await item.waitFor({ state: "visible", timeout: 3000 });
    await item.click();
  };
  await openChat(t);
  await freshSession(t);
  const done = await send(t, `你好 ${tag}`);
  await idle(t);
  t.must(await visible(row(done)), "这场会话在侧栏里");

  t.step("从“更多”菜单归档");
  await menuPick(done, "归档");
  await t.until("这一行从列表里收起", async () => !(await visible(row(done))), 8000);
  const line = page.locator('[data-testid="sidebar-archived"]');
  t.check(await visible(line), "列表最下面出现“已归档”");

  t.step("在“已归档”里找回，再放回列表");
  await line.click();
  await t.until("已归档里列着它", () => visible(row(done)), 5000);
  t.check(await visible(page.locator(".view-head .view-back")), "列表上方有返回全部会话的箭头");
  await menuPick(done, "取消归档");
  await t.until("已归档里没有它了", async () => !(await visible(row(done))), 8000);
  t.check(await visible(page.locator('[data-testid="view-empty"]')), "已归档空了，就说没有归档的会话");
  await page.locator(".view-head .view-back").click();
  await t.until("回到全部会话，这一行又在了", () => visible(row(done)), 5000);

  t.step("在等你确认的会话：侧栏顶上的入口数得到、列得出");
  const entry = page.locator('[data-testid="sidebar-waiting"]');
  const count = async () => Number(((await entry.textContent()) || "").replace(/\D+/g, "") || 0);
  const before = await count();
  await freshSession(t);
  const waiting = await send(t, "演示有风险的命令");
  await t.until("确认卡在等", () => visible(L.gate(page)), 20000);
  await t.until("入口上的数多了一个", async () => (await count()) === before + 1, 10000);
  // Opened afresh on another conversation, the list's own word is all there
  // is at first: with the events stream connected, the activity poll comes
  // every thirty seconds.
  {
    const elsewhere = new URL(page.url());
    elsewhere.searchParams.set("c", done);
    await page.goto(elsewhere.toString(), { waitUntil: "load" });
    await t.until("侧栏画出了在等的那一行", () => visible(row(waiting)), 15000);
    const chip = ((await row(waiting).locator(".srow-status").textContent().catch(() => "")) || "").trim();
    const first = await count();
    t.check(chip === "等你确认" && first === before + 1, `刚打开页面，在等的那一行就写着等你确认、入口数到 ${first}（行上“${chip}”，要 ${before + 1}）`);
  }
  await entry.click();
  await t.until("在等我的里列着它", () => visible(row(waiting)), 5000);
  t.check(!(await visible(row(done))), "做完的那场不在这里");
  t.check((await entry.getAttribute("aria-pressed")) === "true", "入口按下去了，读屏读得出");
  await api(inst, "POST", `/api/sessions/${waiting}/control`, { action: "cancel" }).catch(() => {});
  await entry.click();

  t.step("停在没有确认的那一步（服务在确认卡等着时停过）：行上写着，也算在等我的");
  // Where the trial instance keeps the transcript (backend.sh's HOME), as
  // next.cjs finds it: the list does not tell a page where a transcript lies
  // on the server (withoutServerPath).
  const fs = require("fs");
  const transcript = require("path").join(inst.work, "home", ".pogo", "sessions", `${done}.jsonl`);
  t.must(fs.existsSync(transcript), "试用实例里有这场会话的记录文件");
  // What the gate leaves beside the transcript while a card is open; the
  // server stopping there leaves it behind (session/waiting.go).
  fs.writeFileSync(`${transcript}.waiting.json`, JSON.stringify({ waiting: ["call_e2e"] }));
  try {
    await page.reload({ waitUntil: "load" });
    await t.until("侧栏回来了", () => visible(row(done)), 15000);
    const chip = row(done).locator(".status-stopped");
    t.check(await visible(chip), `行上写着停下了（“${((await chip.textContent().catch(() => "")) || "").trim()}”）`);
    const sr = ((await row(done).locator(".sr-only").textContent().catch(() => "")) || "").trim();
    t.check(sr === "这一步没有确认，已停下", `读屏读到的和会话页的说法一样（“${sr}”）`);
    await entry.click();
    await t.until("在等我的里列着它", () => visible(row(done)), 5000);
    await row(done).hover();
    await row(done).locator("button.menu-btn").click();
    t.check(await visible(page.getByRole("menuitem", { name: "归档", exact: true })), "停下的会话可以归档（它不在跑）");
    await page.keyboard.press("Escape");
  } finally {
    fs.rmSync(`${transcript}.waiting.json`, { force: true });
  }
}, { timeout: 120000, serial: true });

// Detail 45: the shortcut cards open from the composer's plus menu, and the
// panel's last row saves what is in the box as a card. The tab that floated
// at the column's edge, with its own small "+", is gone.
test("starters-in-plus", "快捷卡片在输入框的＋菜单里：点开还是那个卡片面板，“存为卡片”是面板最下面一行；对话栏边上的小按钮没有了", async (t) => {
  const { page } = t;
  const tag = Date.now().toString(36).slice(-4);
  await openChat(t);
  await freshSession(t);
  await send(t, `你好 ${tag}`);
  await idle(t);
  t.check(!(await visible(page.locator('[data-testid="starter-trigger"]'))), "对话栏左边缘的快捷卡片小按钮没有了");
  const openPanel = async () => {
    await page.locator('[data-testid="attach-add"]').first().click();
    const item = page.getByRole("menuitem", { name: /快捷卡片/ });
    await item.first().waitFor({ state: "visible", timeout: 3000 });
    await item.first().click();
    await t.until("卡片面板打开", () => visible(page.locator('[data-testid="starter-dialog"]')), 5000);
  };
  const save = page.locator('[data-testid="starter-save-draft"]');

  t.step("输入框是空的：面板最下面一行在，按钮按不了，旁边说为什么");
  await openPanel();
  t.must(await visible(save), "面板最下面有“将当前输入保存为快捷卡片”");
  t.check(await save.isDisabled(), "输入框空着，保存按不了");
  t.check(await visible(page.locator(".starter-dialog .save-why")), `旁边写着为什么（“${((await page.locator(".starter-dialog .save-why").textContent().catch(() => "")) || "").trim()}”）`);
  await page.keyboard.press("Escape");
  await t.until("面板关上", async () => !(await visible(page.locator('[data-testid="starter-dialog"]'))), 5000);

  t.step("输入框里写了话：从面板最下面一行存成卡片");
  const box = await composer(page);
  await box.click();
  await box.fill(`存成卡片的话 ${tag}`);
  await openPanel();
  t.must(!(await save.isDisabled()), "写了话，保存可以按了");
  await save.click();
  const form = page.locator('[data-testid="starter-edit-dialog"]');
  await t.until("新卡片的表单打开", () => visible(form), 5000);
  const prompt = ((await form.locator('[data-testid="starter-form-prompt"]').textContent().catch(() => "")) || "").trim();
  t.check(prompt.includes(`存成卡片的话 ${tag}`), `表单里是输入框里的话（“${prompt.slice(0, 40)}”）`);
  await page.keyboard.press("Escape");
  await sleep(300);
  await page.keyboard.press("Escape");
  await box.fill("");
}, { timeout: 90000 });

// A copy of a conversation: a new one of the same Agent holding its history,
// opened at once; the original stays as it was.
test("copy-to-new", "复制到新会话：会话菜单里复制一份，新会话带着原来的话打开、名字后面写着（副本），原来那场还在", async (t) => {
  const { page } = t;
  const tag = Date.now().toString(36).slice(-4);
  await openChat(t);
  await freshSession(t);
  const original = await send(t, `你好 原来的 ${tag}`);
  await idle(t);
  const row = (sid) => page.locator(`aside li.srow[data-session="${sid}"]`);
  await row(original).hover();
  await row(original).locator("button.menu-btn").click();
  const item = page.getByRole("menuitem", { name: "复制到新会话", exact: true });
  await item.waitFor({ state: "visible", timeout: 3000 });
  await item.click();
  const copy = await t.until("地址换成了新会话", async () => {
    const c = new URL(page.url()).searchParams.get("c");
    return c && c !== original ? c : false;
  }, 10000);
  t.sessions.add(copy);
  await t.until("新会话在侧栏里", () => visible(row(copy)), 5000);
  const title = ((await row(copy).locator(".title-text").textContent()) || "").trim();
  t.check(title.endsWith("（副本）"), `新会话的名字后面写着（副本）（“${title}”）`);
  const said = await t.until("新会话里有原来的话", () => page.evaluate((text) => [...document.querySelectorAll("main .conversation .ask")].some((el) => el.textContent.includes(text)), `你好 原来的 ${tag}`), 8000).catch(() => false);
  t.check(!!said, "新会话打开时带着原来说过的话");
  t.check(await visible(row(original)), "原来那场还在侧栏里");
}, { timeout: 60000 });

// The copy from a phone's drawer (the 11-16 recheck, N7): the drawer shuts as
// the copy opens, and the keyboard goes on in the new conversation's box, as
// at full width, not back on the button that opened the drawer.
test("copy-to-new-phone", "390 宽从抽屉里复制到新会话：抽屉收起，焦点在新会话的输入框里，不在“打开菜单”上", async (t) => {
  const { page } = t;
  const tag = Date.now().toString(36).slice(-4);
  await page.setViewportSize({ width: 390, height: 844 });
  // An Agent of its own: nothing another case left waiting is what opens.
  const agent = await tempAgent(t, { name: "走查手机复制" });
  await openChat(t, agent.chat(await agent.session()));
  const openMenu = page.getByRole("button", { name: "打开菜单" });
  const closeMenu = page.getByRole("button", { name: "关闭菜单" });
  // The phone case's way in: at this width the session mode is under the name.
  if (!(await visible(openMenu))) {
    await page.getByRole("button", { name: /更多操作$/ }).click();
    const sessionMode = page.getByRole("menuitemradio", { name: "会话", exact: true });
    await t.until("名字下面的菜单打开", () => visible(sessionMode), 5000);
    if ((await sessionMode.getAttribute("aria-checked")) === "true") await page.keyboard.press("Escape");
    else await sessionMode.click();
    await t.until("会话模式下顶栏左边是“打开菜单”", () => visible(openMenu), 10000);
  }
  // Under twelve characters: the scripted model answers a greeting in words, with no command to confirm.
  const original = await send(t, `你好 抽屉 ${tag}`);
  await idle(t);
  await openMenu.click();
  await t.until("抽屉打开", () => visible(closeMenu), 5000);
  const row = page.locator(`aside li.srow[data-session="${original}"]`);
  await t.until("抽屉里有这一场", () => visible(row), 5000);
  await row.hover();
  await row.locator("button.menu-btn").click();
  const item = page.getByRole("menuitem", { name: "复制到新会话", exact: true });
  await item.waitFor({ state: "visible", timeout: 3000 });
  await item.click();
  const copy = await t.until("地址换成了新会话", async () => {
    const c = new URL(page.url()).searchParams.get("c");
    return c && c !== original ? c : false;
  }, 10000);
  t.sessions.add(copy);
  await t.until("抽屉收起", async () => !(await visible(closeMenu)), 5000);
  const inBox = await t.until("焦点到了新会话的输入框", () => page.evaluate(() => !!document.activeElement?.closest('[data-testid="composer-input"], .input-card')), 4000).catch(() => false);
  const at = await page.evaluate(() => { const a = document.activeElement; return a ? a.getAttribute("aria-label") || a.getAttribute("data-testid") || a.tagName : "无"; });
  t.check(!!inBox, `焦点在新会话的输入框里（现在在“${at}”上）`);
}, { timeout: 60000 });

// core-finish's "到点继续": a conversation a provider's usage limit stopped,
// the provider having said when it lifts, goes on by itself then. Its row
// says when, and stops saying it once a run starts in it.
test("resume-at", "额度用完到点自动继续：服务商说了恢复时间的会话，侧栏那一行写着“几点自动继续”，读屏读得到为什么；在里面再发一句，这行字就没了", async (t) => {
  const { page, inst } = t;
  const tag = Date.now().toString(36).slice(-4);
  const row = (sid) => page.locator(`aside li.srow[data-session="${sid}"]`);
  await openChat(t);
  await freshSession(t);
  const sid = await send(t, `演示额度用完 ${tag}`);
  await idle(t);
  const chip = row(sid).locator('[data-testid="sidebar-resumes"]');
  await t.until("那一行写着几点自动继续", () => visible(chip), 10000);
  const listed = await api(inst, "GET", "/api/sessions");
  const listedRow = (listed.sessions || []).find((s) => s.id === sid) || {};
  const at = listedRow.resume_at;
  t.must(!!at, `接口的那一行带着恢复时间（${at}）`);
  t.check(listedRow.resume_kind === "usage", `接口的那一行说等的是额度（resume_kind ${listedRow.resume_kind}）`);
  const clock = new Date(at).toLocaleTimeString("zh-CN", { hour: "2-digit", minute: "2-digit", hour12: false });
  const text = ((await chip.textContent()) || "").trim();
  t.check(text.endsWith("自动继续") && text.includes(clock), `行上写着“${text}”，要有 ${clock}`);
  // The row's reader and the conversation's card say the same sentence (the 11-16 recheck, N6).
  const card = ((await page.locator('[data-testid="run-resume"] .resume-text').first().textContent().catch(() => "")) || "").trim();
  const sr = ((await row(sid).locator(".sr-only").textContent().catch(() => "")) || "").trim();
  t.check(sr.startsWith("额度用完，") && sr.includes(clock) && sr === card, `读屏读的是卡片上那句（读屏“${sr}”，卡片“${card}”）`);

  t.step("在里面再发一句：新的运行开始，计划作废，这行字没了");
  await send(t, `你好 ${tag}`);
  await idle(t);
  await t.until("那一行不再写几点自动继续", async () => !(await visible(chip)), 10000);
  const after = await api(inst, "GET", "/api/sessions");
  t.check(!((after.sessions || []).find((s) => s.id === sid) || {}).resume_at, "接口的那一行也不带恢复时间了");
}, { timeout: 60000 });

// Parity 4: a question beside the conversation. Asked while a run goes on,
// answered as it is written, kept out of the conversation; ⌘⇧Enter asks the
// box's words there instead of sending them into the run; a question that
// needs looking things up is sent back to the conversation; closing drops
// the thread.
test("side-question", "旁问：运行中从＋菜单打开，一键问“刚才做了什么？”，回答边写边出、不进对话；⌘⇧Enter 把输入框里的话问在旁边；要动手查的问题说去对话里问；Esc 关掉就丢", async (t) => {
  const { page, inst } = t;
  const tag = Date.now().toString(36).slice(-4);
  const panel = page.locator('[data-testid="side-question"]');
  const turns = panel.locator('[data-testid="side-question-turn"]');
  const answerOf = async (i) => ((await turns.nth(i).locator('[data-testid="side-question-answer"]').textContent().catch(() => "")) || "").replace(/\s+/g, " ").trim();
  // An Agent of its own: its 13-second run must not end up the sample
  // Agent's latest conversation while another case (studio-home-sessions)
  // runs beside it and reads that Agent's card.
  const agent = await tempAgent(t, { name: "走查旁问" });
  await openChat(t, agent.chat(await agent.session()));
  // The run's first word is held for 13 seconds: the questions go in while it runs.
  const sid = await send(t, `等很久 ${tag}`);
  await t.until("运行开始了", async () => (await runState(inst, sid)).active, 8000);

  t.step("＋菜单里的“旁问”：打开旁问区，一键问“刚才做了什么？”");
  await page.locator('[data-testid="attach-add"]').first().click();
  const item = page.getByRole("menuitem", { name: /旁问/ });
  await item.first().waitFor({ state: "visible", timeout: 3000 });
  await item.first().click();
  await t.until("旁问区打开", () => visible(panel), 5000);
  t.check(await page.evaluate(() => document.activeElement?.getAttribute("data-testid") === "side-question-input"), "打开后光标在旁问的输入框里");
  await panel.locator('[data-testid="side-question-quick"]').click();
  await t.until("回答在写", async () => (await answerOf(0)).includes("还在跑"), 10000);
  await t.until("回答写完", async () => (await turns.nth(0).getAttribute("data-state")) === "done", 15000);
  const first = await answerOf(0);
  t.check(first.includes("旁问不会进对话记录") && first.includes("问的时候 Agent 正在运行"), `回答写完，并说明问的时候在运行（“${first.slice(0, 60)}…”）`);
  t.check((await runState(inst, sid)).active, "运行没有被打断");

  t.step("⌘⇧Enter：输入框里的话问在旁边，不发进运行");
  const box = await composer(page);
  await box.click();
  await box.fill(`现在改到哪个文件了 ${tag}`);
  await page.keyboard.press(process.platform === "darwin" ? "Meta+Shift+Enter" : "Control+Shift+Enter");
  await t.until("旁问多了一问", async () => (await turns.count()) === 2, 5000);
  const asked = ((await turns.nth(1).locator(".side-q-question").textContent()) || "").trim();
  t.check(asked.endsWith(`现在改到哪个文件了 ${tag}`), `问的是输入框里的话（“${asked}”）`);
  t.check(((await box.textContent().catch(() => "")) || (await box.inputValue().catch(() => "")) || "").trim() === "", "输入框空了");
  await t.until("第二问也答完", async () => (await turns.nth(1).getAttribute("data-state")) === "done", 15000);

  t.step("要动手查的问题：说去对话里问");
  const field = panel.locator('[data-testid="side-question-input"]');
  await field.fill(`你只会动手吧 ${tag}`);
  await field.press("Enter");
  const error = panel.locator('[data-testid="side-question-error"]');
  await t.until("说了为什么没答", () => visible(error), 15000);
  const said = ((await error.textContent()) || "").trim();
  t.check(said === "这要动手查才知道，请直接在对话里问", `说的是去对话里问（“${said}”）`);

  t.step("Esc 关掉：旁问区没了，再打开是空的；对话里没有这些问答");
  await field.press("Escape");
  await t.until("旁问区关上", async () => !(await visible(panel)), 5000);
  t.check(await page.evaluate(() => !!document.activeElement?.closest('[data-testid="composer-input"], .composer-card, [contenteditable=true], textarea')), "光标回到输入框");
  t.check((await runState(inst, sid)).active, "Esc 只关旁问，运行还在跑");
  await page.locator('[data-testid="attach-add"]').first().click();
  await page.getByRole("menuitem", { name: /旁问/ }).first().click();
  await t.until("旁问区又打开", () => visible(panel), 5000);
  t.check((await turns.count()) === 0 && (await visible(panel.locator('[data-testid="side-question-quick"]'))), "再打开是空的");
  await page.keyboard.press("Escape");
  await idle(t, 40000);
  const snap = await api(inst, "GET", `/api/sessions/${encodeURIComponent(sid)}`);
  const said2 = JSON.stringify((snap.snapshot || {}).messages || []);
  t.check(!said2.includes("刚才做了什么") && !said2.includes(`现在改到哪个文件了 ${tag}`) && !said2.includes("旁问不会进对话记录"), "对话记录里没有旁问的问和答");
}, { timeout: 90000 });

// /btw, under Claude Code's name for the side question: listed under "/" with
// the side question's mark; it stays words in the box rather than a chip; the
// words after it are asked on the side, and "/btw" alone opens the side
// question. Neither goes into the conversation.
test("side-question-slash", "/btw：“/”的列表里有“旁问”；/btw 加问题回车，在旁边问、输入框清空、运行不停；只打 /btw 回车就打开旁问区；对话里没有这些", async (t) => {
  const { page, inst } = t;
  const tag = Date.now().toString(36).slice(-4);
  const panel = page.locator('[data-testid="side-question"]');
  const turns = panel.locator('[data-testid="side-question-turn"]');
  const boxText = async () => {
    const box = await composer(page);
    return (await box.inputValue().catch(() => null)) ?? ((await box.textContent().catch(() => "")) || "");
  };
  const chip = page.locator(".composer-token-row");
  const agent = await tempAgent(t, { name: "走查旁问命令" });
  await openChat(t, agent.chat(await agent.session()));
  // The run's first word is held for 13 seconds: /btw goes in while it runs.
  const sid = await send(t, `等很久 ${tag}`);
  await t.until("运行开始了", async () => (await runState(inst, sid)).active, 8000);

  t.step("“/”的列表里有 /btw：名字、说明、旁问的图标；补全后还是打出来的字");
  await (await composer(page)).click();
  await page.keyboard.type("/bt", { delay: 8 });
  const row = page.locator('.slash-command-menu [role="option"]', { hasText: "/btw" });
  await t.until("命令菜单里有 /btw", () => visible(row), 3000);
  const rowText = ((await row.textContent()) || "").replace(/\s+/g, " ").trim();
  t.check(rowText.includes("旁问") && rowText.includes("问这场对话的事，不进对话记录"), `那一行写着名字和说明（“${rowText}”）`);
  t.check((await row.locator(".command-token-icon").count()) === 0, "图标不是上下文用量的圈");
  await page.keyboard.press("Enter");
  await t.until("补全成“/btw ”", async () => (await boxText()) === "/btw ", 3000);
  t.check(!(await visible(chip)), "没有变成命令小块");

  t.step("/btw 加问题回车：在旁边问，输入框清空，运行不停");
  await page.keyboard.type(`现在做到哪了 ${tag}`, { delay: 4 });
  await page.keyboard.press("Enter");
  await t.until("旁问区打开并问了", async () => (await turns.count()) === 1, 5000);
  const asked = ((await turns.nth(0).locator(".side-q-question").textContent()) || "").trim();
  t.check(asked.endsWith(`现在做到哪了 ${tag}`) && !asked.includes("/btw"), `问的是 /btw 后面的话（“${asked}”）`);
  t.check((await boxText()).trim() === "", "输入框空了");
  t.check((await runState(inst, sid)).active, "运行还在跑");
  await t.until("回答写完", async () => (await turns.nth(0).getAttribute("data-state")) === "done", 15000);
  const answer = ((await turns.nth(0).locator('[data-testid="side-question-answer"]').textContent()) || "").replace(/\s+/g, " ").trim();
  t.check(answer.includes("还在跑"), `答的是问的那一刻（“${answer.slice(0, 40)}…”）`);

  t.step("引用排在文字里的输入框：补全后接着打的字在“/btw ”后面，问的就是这些字");
  const layoutToggle = page.getByTestId("composer-layout-toggle");
  await t.until("发送按钮旁有引用卡片排列开关", () => visible(layoutToggle), 5000);
  await layoutToggle.click();
  const doc = page.locator(".inline-composer-document").first();
  await t.until("换成引用排列的输入框", () => visible(doc), 5000);
  const docText = async () => ((await doc.textContent().catch(() => "")) || "").replace(/​/g, "");
  await doc.click();
  await page.keyboard.type("/bt", { delay: 8 });
  await t.until("命令菜单里有 /btw", () => visible(row), 3000);
  await page.keyboard.press("Enter");
  await sleep(200);
  await page.keyboard.type(`改了哪些文件 ${tag}`, { delay: 4 });
  const typed = await docText();
  t.check(typed === `/btw 改了哪些文件 ${tag}`, `打的字接在“/btw ”后面（“${typed}”）`);
  await page.keyboard.press("Enter");
  await t.until("旁问多了一问", async () => (await turns.count()) === 2, 5000);
  const asked2 = ((await turns.nth(1).locator(".side-q-question").textContent()) || "").trim();
  t.check(asked2.endsWith(`改了哪些文件 ${tag}`) && !asked2.includes("/btw"), `问的是 /btw 后面的话（“${asked2}”）`);
  t.check((await docText()).trim() === "", "输入框空了");
  await t.until("第二问也答完", async () => (await turns.nth(1).getAttribute("data-state")) === "done", 15000);
  await layoutToggle.click();
  await t.until("换回普通输入框", async () => !(await visible(doc)), 5000);

  t.step("只打 /btw 回车：打开空的旁问区");
  await panel.locator('[data-testid="side-question-close"]').click();
  await t.until("旁问区关上", async () => !(await visible(panel)), 5000);
  await (await composer(page)).click();
  await page.keyboard.type("/btw", { delay: 8 });
  // Enter in the open command menu completes the command and a second Enter
  // runs it, as with /compact.
  await t.until("命令菜单打开", () => visible(page.locator(".slash-command-menu")), 3000).catch(() => {});
  await page.keyboard.press("Enter");
  await sleep(300);
  await page.keyboard.press("Enter");
  await t.until("旁问区打开", () => visible(panel), 5000);
  t.check((await turns.count()) === 0 && (await visible(panel.locator('[data-testid="side-question-quick"]'))), "打开的是空的旁问区");
  t.check(await page.evaluate(() => document.activeElement?.getAttribute("data-testid") === "side-question-input"), "光标在旁问的输入框里");
  t.check((await boxText()).trim() === "", "输入框空了");
  await page.keyboard.press("Escape");
  await idle(t, 40000);
  const snap = await api(inst, "GET", `/api/sessions/${encodeURIComponent(sid)}`);
  const said = JSON.stringify((snap.snapshot || {}).messages || []);
  t.check(!said.includes(`现在做到哪了 ${tag}`) && !said.includes(`改了哪些文件 ${tag}`) && !said.includes("/btw"), "对话记录里没有 /btw 和旁问");
}, { timeout: 90000 });

test("rail-and-bottom", "回到底部在对话栏正中；正在跑的问题也有快捷定位；悬停能看到回答的开头", async (t) => {
  const { page, inst } = t;
  const tag = Date.now().toString(36).slice(-4);
  await page.setViewportSize({ width: 1440, height: 900 });
  const agent = await tempAgent(t, { name: "走查定位与底部" });
  await openChat(t, agent.chat(await agent.session()));
  await send(t, "写一个很长的回答");
  await idle(t, 40000);
  await send(t, "写一个很长的回答");
  await idle(t, 40000);

  const conversation = page.locator("main .conversation");
  const pill = page.locator('[data-testid="jump-bottom"]');
  const files = page.locator("nav.rail").getByRole("button", { name: "工作区文件", exact: true });
  for (const layout of ["侧栏展开", "侧栏收起", "右侧面板展开", "手机 390"]) {
    t.step(`${layout}：回到底部在消息所在的那一栏正中`);
    if (layout === "侧栏展开" && await page.locator("aside.sidebar").evaluate(el => el.classList.contains("collapsed"))) {
      await page.getByRole("button", { name: "展开侧边栏", exact: true }).click();
    } else if (layout === "侧栏收起") {
      await page.getByRole("button", { name: "收起侧边栏", exact: true }).click();
    } else if (layout === "右侧面板展开") {
      await files.click();
      await t.until("文件面板打开", async () => (await files.getAttribute("aria-expanded")) === "true", 5000);
    } else if (layout === "手机 390") {
      await files.click();
      await page.setViewportSize({ width: 390, height: 844 });
    }
    // Dispatch scroll intent too: setting scrollTop alone is not a reader leaving auto-follow.
    await conversation.evaluate(el => {
      el.dispatchEvent(new WheelEvent("wheel", { deltaY: -10000, bubbles: true }));
      el.scrollTop = 0;
    });
    await t.until("滚到上面以后出现回到底部", () => visible(pill), 5000);
    await sleep(350);
    const offset = await page.evaluate(() => {
      const button = document.querySelector('[data-testid="jump-bottom"]')?.getBoundingClientRect();
      const column = document.querySelector("main .conv-wrap")?.getBoundingClientRect();
      return button && column ? Math.abs(button.left + button.width / 2 - column.left - column.width / 2) : null;
    });
    t.check(offset !== null && offset <= 2, `${layout}：按钮与对话栏的中心相差 ${offset}px，不超过 2px`);
    if (layout === "手机 390") {
      t.check(await conversation.evaluate(el => el.scrollWidth <= el.clientWidth), "手机正文栏没有横向滚动");
      t.check(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), "手机页面没有横向滚动");
    }
  }
  await page.setViewportSize({ width: 1440, height: 900 });

  // Four questions make the rail visible; the fourth must count before the first token.
  await send(t, `你好 ${tag}`);
  await idle(t, 40000);
  const waitingText = `等很久 ${tag}`;
  const sid = await send(t, waitingText);
  await t.until("这一轮正在跑", async () => (await runState(inst, sid)).active, 8000);
  const waiting = conversation.locator(".ask[data-mid]").filter({ hasText: waitingText });
  await t.until("正在跑的问题已画在对话里", () => visible(waiting), 5000);
  const userId = await waiting.getAttribute("data-mid");
  const rail = page.locator('[data-testid="turn-rail"]');
  await t.until("运行中已有快捷定位", () => visible(rail), 3000);
  const userCount = await conversation.locator(".ask[data-mid]").count();
  t.check((await rail.locator(".rail-tick").count()) === userCount, `正在跑时 ${userCount} 条用户消息都有刻度`);

  await conversation.evaluate(el => {
    el.dispatchEvent(new WheelEvent("wheel", { deltaY: -10000, bubbles: true }));
    el.scrollTop = 0;
  });
  // The list is the way to a question (ui-details 31): its row for the running one takes the reader there.
  if ((await rail.getAttribute("aria-expanded")) !== "true") await rail.click();
  const list = page.locator('[data-testid="turn-rail-list"]');
  await t.until("问题列表打开", () => visible(list), 3000);
  const rows = list.locator("[data-rail-row]");
  t.check((await rows.count()) === userCount && (await rows.last().getAttribute("data-user-id")) === userId, "列表也列着同一条正在跑的问题，没有多算");
  const card = page.locator('[data-testid="rail-preview-card"]');
  await rows.last().hover();
  await t.until("正在跑的问题也有预览卡片", async () => (await visible(card)) && ((await card.locator(".rail-preview-question").textContent()) || "").includes(waitingText), 3000);
  t.check((await card.locator(".rail-preview-divider, .rail-preview-answer").count()) === 0, "还没有回答文字时，卡片不留分隔线和回答段");
  await rows.last().click();
  await t.until("点列表里正在跑的那一问，它进入可视区", () => waiting.evaluate(el => {
    const question = el.getBoundingClientRect();
    const viewport = el.closest(".conversation").getBoundingClientRect();
    return question.top >= viewport.top && question.bottom <= viewport.bottom;
  }), 3000);
  t.check((await runState(inst, sid)).active, "定位到它时这一轮还在跑");
  await idle(t, 40000);
  t.check((await rail.locator(".rail-tick").count()) === userCount, "跑完以后仍然只有同样多的刻度");

  t.step("悬停已经有回答的问题，专用卡片里带回答开头");
  // The scripted model's long answer opens with "## 很长的回答" and then "下面一共 24 节，每节两段。"
  // The list may still be open from the row clicked above, lying over the rail itself.
  await page.mouse.move(0, 0);
  if (!(await visible(list))) await rail.hover();
  await t.until("问题列表展开着", () => visible(list), 3000);
  const answered = rows.first();
  await answered.scrollIntoViewIfNeeded();
  await answered.hover();
  const preview = card.locator(".rail-preview-answer");
  await t.until("卡片里有回答的开头", async () => (await visible(card)) && /下面一共 24 节/.test((await preview.textContent().catch(() => "")) || ""), 5000);
  const lines = await preview.evaluate((el) => Math.round(el.getBoundingClientRect().height / parseFloat(getComputedStyle(el).lineHeight)));
  t.check(lines <= 3, `回答的开头最多三行（${lines} 行）`);
  t.check((await card.locator(".rail-preview-question").textContent()) === (await answered.locator(".rail-row-text").textContent()), "卡片标题是这一行的问题");
  t.check(await visible(card.locator(".rail-preview-divider")), "问题和回答之间有分隔线");
  t.check(!!(await card.locator(".rail-preview-time").textContent()), "卡片里仍然有时间");
  t.check(await card.evaluate(el => parseFloat(getComputedStyle(el.querySelector(".rail-preview-answer")).fontSize) < parseFloat(getComputedStyle(el.querySelector(".rail-preview-question")).fontSize)), "回答的字号比问题小一档");
}, { timeout: 180000 });

test("rail-at-end-and-width", "到底时定位最后一问；正文占对话区 80%；定位卡片支持鼠标和键盘", async (t) => {
  const { page } = t;
  const tag = Date.now().toString(36).slice(-4);
  await page.setViewportSize({ width: 1440, height: 900 });
  const agent = await tempAgent(t, { name: "走查定位与正文宽度" });
  await openChat(t, agent.chat(await agent.session()));
  // Keep the last answer short: at the end its question can still be below
  // the viewport's reading line, which used to leave the previous entry current.
  for (const text of ["写一个很长的回答", `快答：定位第二问 ${tag}`, `快答：定位第三问 ${tag}`, `快答：定位最后一问 ${tag}`]) {
    await send(t, text);
    await idle(t, 40000);
  }
  const sidebar = page.locator("aside.sidebar");
  if (await sidebar.evaluate(el => el.classList.contains("collapsed"))) await page.getByRole("button", { name: "展开侧边栏", exact: true }).click();
  // These width checks use a full conversation column with no right panel.
  const expandedPanels = page.locator('nav.rail button[aria-expanded="true"]');
  for (let tries = 0; tries < 6 && await expandedPanels.count(); tries++) await expandedPanels.first().click();
  await sleep(350);

  t.check((await sidebar.getByRole("button", { name: "新建群聊", exact: true, includeHidden: true }).count()) === 0, "会话侧栏和折叠图标栏都没有新建群聊按钮");
  const newSession = L.newSession(page);
  const newSessionText = (await newSession.textContent()) || "";
  t.check(newSessionText.includes("新会话") && !/⌘|⇧|Ctrl/.test(newSessionText), "新会话按钮的文字没有 Mac 或 Ctrl 快捷键");
  await page.mouse.move(0, 0);
  await newSession.hover();
  await sleep(800);
  t.check((await page.locator("#pg-tip.is-open").count()) === 0, "悬停新会话 800 毫秒没有提示");
  const contrast = await newSession.evaluate(el => {
    const button = getComputedStyle(el).backgroundColor;
    const sidebar = getComputedStyle(el.closest("aside.sidebar")).backgroundColor;
    const luminance = color => {
      const srgb = /color\(srgb ([\d.]+) ([\d.]+) ([\d.]+)/.exec(color);
      const channels = srgb ? srgb.slice(1, 4).map(Number) : (color.match(/[\d.]+/g) || []).slice(0, 3).map(value => Number(value) / 255);
      const linear = channels.map(value => value <= 0.04045 ? value / 12.92 : ((value + 0.055) / 1.055) ** 2.4);
      return linear[0] * 0.2126 + linear[1] * 0.7152 + linear[2] * 0.0722;
    };
    return { button, sidebar, difference: Math.abs(luminance(button) - luminance(sidebar)) };
  });
  t.check(contrast.difference >= 0.4, `新会话背景 ${contrast.button} 与侧栏 ${contrast.sidebar} 的亮度差足够大（${contrast.difference.toFixed(3)}）`);
  await page.mouse.move(0, 0);

  const dimensions = () => page.evaluate(() => {
    const wrap = document.querySelector("main .conv-wrap").getBoundingClientRect();
    const inner = document.querySelector("main .conv-inner").getBoundingClientRect();
    const input = document.querySelector("main .input-card").getBoundingClientRect();
    const conversation = document.querySelector("main .conversation");
    const padding = getComputedStyle(conversation);
    return {
      column: wrap.width, body: inner.width, input: input.width,
      available: conversation.clientWidth - parseFloat(padding.paddingLeft) - parseFloat(padding.paddingRight),
      leftPadding: parseFloat(padding.paddingLeft), rightPadding: parseFloat(padding.paddingRight),
      overflow: document.documentElement.scrollWidth > innerWidth || conversation.scrollWidth > conversation.clientWidth,
    };
  });
  t.step("1440 宽：正文是对话区的 80%，输入框多 48");
  let size = await dimensions();
  t.check(Math.abs(size.body - size.column * 0.8) <= 2, `1440：正文 ${size.body}px，对话区 ${size.column}px 的 80% 是 ${size.column * 0.8}px`);
  t.check(Math.abs(size.input - size.body - 48) <= 2, `1440：输入框比正文宽 ${size.input - size.body}px`);

  await page.setViewportSize({ width: 2560, height: 1100 });
  await sleep(350);
  size = await dimensions();
  t.check(Math.abs(size.body - 1200) <= 2, `2560：正文封顶 1200px，实际 ${size.body}px`);
  t.check(Math.abs(size.input - size.body - 48) <= 2, `2560：输入框比正文宽 ${size.input - size.body}px`);

  await page.setViewportSize({ width: 390, height: 844 });
  await sleep(350);
  size = await dimensions();
  t.check(Math.abs(size.body - size.available) <= 2 && size.leftPadding === 14 && size.rightPadding === 14, `390：正文占满原有两侧各 14px 留白内的 ${size.available}px，实际 ${size.body}px`);
  t.check(!size.overflow && Math.abs(size.input - size.column + 24) <= 2, "390：输入框保留两侧各 12px，正文和页面都没有横向滚动");

  // Back to 1440 for the rail; whether the sidebar came back open after the
  // phone's drawer does not matter to what follows.
  await page.setViewportSize({ width: 1440, height: 900 });
  await sleep(350);
  const conversation = page.locator("main .conversation");
  const pill = page.locator('[data-testid="jump-bottom"]');
  const rail = page.locator('[data-testid="turn-rail"]');
  await conversation.evaluate(el => {
    el.dispatchEvent(new WheelEvent("wheel", { deltaY: 100000, bubbles: true }));
    el.scrollTop = el.scrollHeight;
  });
  await t.until("已经到底，回到底部按钮消失", async () => (await conversation.evaluate(el => el.scrollHeight - el.clientHeight - el.scrollTop <= 2)) && !(await visible(pill)), 5000);
  await t.until("四问的定位刻度出现", () => visible(rail), 5000);
  const ticks = rail.locator(".rail-tick");
  t.check((await ticks.count()) === 4 && (await rail.locator(".rail-tick.current").count()) === 1 && (await ticks.last().getAttribute("class")).includes("current"), "到底时只有最后一道刻度是当前");
  t.check(await ticks.last().evaluate(el => el.getBoundingClientRect().width > el.previousElementSibling.getBoundingClientRect().width), "最后一道刻度比前一道长");

  await page.mouse.move(0, 0);
  await rail.hover();
  const list = page.locator('[data-testid="turn-rail-list"]');
  await t.until("问题列表展开", () => visible(list), 3000);
  const rows = list.locator("[data-rail-row]");
  t.check((await list.locator(".rail-list-head").count()) === 0 && !((await list.textContent()) || "").includes("这段对话里的"), "列表没有看得见的标题行");
  t.check((await list.getAttribute("aria-label")) === "这段对话里的 4 个问题" && (await rail.getAttribute("aria-label")) === "这段对话里的 4 个问题", "列表和按钮保留原来的读屏名字");
  t.check((await list.locator('[data-rail-row][aria-current="true"]').count()) === 1 && (await rows.last().getAttribute("aria-current")) === "true" && (await rows.last().getAttribute("class")).includes("current"), "到底时列表也只高亮最后一行");

  const card = page.locator('[data-testid="rail-preview-card"]');
  const first = rows.first();
  await first.hover();
  await t.until("悬停出现有回答的预览卡片", async () => (await visible(card)) && /下面一共 24 节/.test((await card.locator(".rail-preview-answer").textContent().catch(() => "")) || ""), 3000);
  t.check((await card.locator(".rail-preview-question").textContent()) === (await first.locator(".rail-row-text").textContent()) && (await visible(card.locator(".rail-preview-divider"))), "卡片有问题、分隔线和回答开头");
  t.check(!(await first.getAttribute("data-pg-tip")), "这一行使用专用卡片");
  const appearance = await card.evaluate(el => {
    const question = el.querySelector(".rail-preview-question");
    const answer = el.querySelector(".rail-preview-answer");
    const style = getComputedStyle(answer);
    const rect = el.getBoundingClientRect();
    const row = document.querySelector('[data-testid="turn-rail-list"] [data-rail-row="0"]').getBoundingClientRect();
    return {
      smaller: parseFloat(style.fontSize) < parseFloat(getComputedStyle(question).fontSize),
      lines: answer.getBoundingClientRect().height / parseFloat(style.lineHeight),
      clamp: style.webkitLineClamp,
      width: rect.width,
      inWindow: rect.left >= 8 && rect.right <= innerWidth - 8 && rect.top >= 8 && rect.bottom <= innerHeight - 8,
      besideRow: rect.right <= row.left - 4 && Math.abs(rect.top - row.top) <= 2,
    };
  });
  t.check(appearance.smaller && appearance.lines <= 3.05 && appearance.clamp === "3", "回答小一档，并用 CSS 截断到最多三行");
  t.check(appearance.width >= 280 && appearance.width <= 320 && appearance.inWindow && appearance.besideRow, "预览卡片宽 280–320，位于行左边并竖直对齐，且不出窗口");
  const cardId = await card.getAttribute("id");
  t.check(!!cardId && (await first.getAttribute("aria-describedby")) === cardId, "问题行关联卡片，让读屏读到回答开头");

  t.step("聚焦一行，再按方向键：立即出现同一张卡片");
  await rail.focus();
  await page.keyboard.press("Escape");
  await t.until("先收起鼠标打开的列表和卡片", async () => !(await visible(list)) && !(await visible(card)), 3000);
  await page.mouse.move(0, 0);
  await page.keyboard.press("Enter");
  await t.until("用键盘打开列表时立即预览当前行", async () => (await visible(card)) && (await card.locator(".rail-preview-question").textContent()) === (await rows.last().locator(".rail-row-text").textContent()), 1000);
  await first.focus();
  t.check((await card.getAttribute("id")) === cardId && (await card.locator(".rail-preview-question").textContent()) === (await first.locator(".rail-row-text").textContent()), "聚焦第一行就立即更新同一张卡片");
  await page.keyboard.press("ArrowDown");
  await t.until("方向键移到第二问并更新同一张卡片", async () => (await card.getAttribute("id")) === cardId && (await card.locator(".rail-preview-question").textContent()) === (await rows.nth(1).locator(".rail-row-text").textContent()), 1000);
  t.check(await rows.nth(1).evaluate(el => document.activeElement === el && el.getAttribute("aria-describedby") !== null), "第二行取得焦点，并关联回答预览");
  await page.keyboard.press("Escape");
  await t.until("Esc 收起列表和卡片", async () => !(await visible(list)) && !(await visible(card)), 3000);
  t.check(await rail.evaluate(el => document.activeElement === el), "Esc 后焦点回到快捷定位按钮");
}, { timeout: 180000 });

// Assistant mode keeps one conversation with the Agent's assistant, as "我的
// 助理" does: its first question can already be a long answer, or a hand-off
// whose replies come back under it, so the rail is there as soon as the
// conversation scrolls (a session's waits for four questions). It is the same
// rail: at the conversation's right edge, here just left of the assistant's
// session column; it lists the person's questions, and a row scrolls there.
// The scripted model's assistant answers "很长" itself, at length.
test("assistant-rail", "助理模式的对话：第一问的回答超出一屏，右边就有快捷定位；刻度和列表是自己的提问，点一行滚到那一轮，键盘照样能开；位置在对话栏右缘、会话面板左边；390 宽不横向滚动", async (t) => {
  const { page } = t;
  await page.setViewportSize({ width: 1440, height: 900 });
  const agent = await tempAgent(t, { name: "走查助理定位" });
  // An Agent's page that names no conversation opens on its assistant.
  await page.goto(`${t.inst.app}/manage/agents/${agent.id}/chat`, { waitUntil: "load" });
  const settled = () => page.evaluate(() => document.querySelector('[data-testid="assistant-mode-switch"]')?.getAttribute("data-mode") === "assistant"
    && !document.documentElement.dataset.modeSlide && /[?&]c=/.test(location.search));
  await t.until("进入助理模式，助理的对话已打开", settled, 20000);
  await t.until("输入框出现", async () => (await composer(page)).isVisible(), 10000);
  const conversation = page.locator("main .conversation");
  const rail = page.locator('[data-testid="turn-rail"]');
  const asks = conversation.locator(".ask[data-mid]");
  const questions = ["写一个很长的回答", `演示追问预览 助理第二问 ${Date.now().toString(36).slice(-4)}`];

  t.step("第一问：长回答超出一屏");
  await send(t, questions[0]);
  await idle(t, 40000);
  await t.until("对话超出一屏", () => conversation.evaluate(el => el.scrollHeight > el.clientHeight * 1.05), 5000);
  await t.until("第一问之后就有快捷定位", () => visible(rail), 5000);
  t.check((await rail.locator(".rail-tick").count()) === 1 && (await asks.count()) === 1, "一条提问，一道刻度");
  t.check((await rail.getAttribute("aria-label")) === "这段对话里的 1 个问题", "读屏名字数的是这一个问题");
  const place = await page.evaluate(() => {
    const box = (el) => el && el.getBoundingClientRect();
    const scroller = document.querySelector("main .conversation");
    const stack = box(document.querySelector('[data-testid="turn-rail"]'));
    const column = box(scroller);
    const panel = box(document.querySelector(".assistant-workbench-col"));
    const inset = scroller.offsetWidth - scroller.clientWidth;
    return {
      fromEdge: Math.round(column.right - inset - stack.right),
      beforePanel: panel ? Math.round(panel.left - stack.right) : null,
      middle: Math.round(Math.abs(stack.top + stack.height / 2 - (column.top + column.height / 2))),
    };
  });
  t.check(place.fromEdge === 0 && place.beforePanel !== null && place.beforePanel >= 0 && place.middle <= 2,
    `刻度贴着对话栏右缘（差 ${place.fromEdge}px），在会话面板左边（隔 ${place.beforePanel}px），上下居中（差 ${place.middle}px）`);

  t.step("第二问：刻度和列表都是两条自己的提问");
  await send(t, questions[1]);
  await idle(t, 40000);
  await t.until("两道刻度", async () => (await rail.locator(".rail-tick").count()) === 2, 5000);
  t.check((await asks.count()) === 2, "对话里两条提问");
  await conversation.evaluate(el => {
    el.dispatchEvent(new WheelEvent("wheel", { deltaY: 100000, bubbles: true }));
    el.scrollTop = el.scrollHeight;
  });
  await page.mouse.move(0, 0);
  await rail.hover();
  const list = page.locator('[data-testid="turn-rail-list"]');
  await t.until("悬停展开问题列表", () => visible(list), 3000);
  const rows = list.locator("[data-rail-row]");
  const texts = (await rows.locator(".rail-row-text").allTextContents()).map(s => s.trim());
  t.check(JSON.stringify(texts) === JSON.stringify(questions), `列表是自己的两条提问（${texts.join(" / ")}）`);
  t.check((await rows.last().getAttribute("aria-current")) === "true", "到底时当前是最后一问");

  t.step("点第一行，滚到第一问");
  const first = asks.first();
  const before = await conversation.evaluate(el => el.scrollTop);
  await rows.first().click();
  await t.until("第一问滚进视口上沿附近", () => first.evaluate(el => {
    const question = el.getBoundingClientRect();
    const viewport = el.closest(".conversation").getBoundingClientRect();
    return question.top >= viewport.top && question.top <= viewport.top + 120;
  }), 3000);
  t.check((await conversation.evaluate(el => el.scrollTop)) < before, "对话往上滚了");
  await t.until("刻度的当前一道跟着到第一问", async () => (await rail.locator(".rail-tick").first().getAttribute("class")).includes("current"), 3000);

  t.step("键盘：回车打开、Esc 收起并回到按钮");
  await page.mouse.move(0, 0);
  await t.until("鼠标移开后列表收起", async () => !(await visible(list)), 3000);
  await rail.focus();
  await page.keyboard.press("Enter");
  await t.until("回车打开列表，焦点在第一问那一行", async () => (await visible(list)) && await rows.first().evaluate(el => document.activeElement === el), 3000);
  await page.keyboard.press("Escape");
  await t.until("Esc 收起列表", async () => !(await visible(list)), 3000);
  t.check(await rail.evaluate(el => document.activeElement === el), "焦点回到快捷定位按钮");

  t.step("390 宽：快捷定位在窗口里，页面和对话都不横向滚动");
  await page.setViewportSize({ width: 390, height: 844 });
  await t.until("换成手机的样子", () => page.evaluate(() => document.querySelector("main .conv-wrap")?.getBoundingClientRect().width <= 390), 5000);
  await sleep(400);
  const phone = await page.evaluate(() => {
    const sideways = (el) => { const was = el.scrollLeft; el.scrollLeft = was + 40; const moved = el.scrollLeft !== was; el.scrollLeft = was; return moved; };
    const stack = document.querySelector('[data-testid="turn-rail"]')?.getBoundingClientRect();
    return {
      page: document.documentElement.scrollWidth > innerWidth || sideways(document.scrollingElement),
      conversation: sideways(document.querySelector("main .conversation")),
      rail: stack ? stack.left >= 0 && stack.right <= innerWidth : null,
    };
  });
  t.check(!phone.page && !phone.conversation, "页面和对话栏都不横向滚动");
  t.check(phone.rail === true, "快捷定位在窗口里");
  await page.setViewportSize({ width: 1440, height: 900 });
}, { timeout: 180000 });

test("hover-row-and-timer", "运行中悬停或聚焦提问：操作行不与计时重叠、不推动页面，移开后计时恢复", async (t) => {
  const { page, inst } = t;
  const tag = Date.now().toString(36).slice(-4);
  const agent = await tempAgent(t, { name: "走查操作行与计时" });
  await openChat(t, agent.chat(await agent.session()));
  const text = `等很久 ${tag}`;
  const sid = await send(t, text);
  const ask = page.locator("main .conversation .ask").filter({ hasText: text });
  const turn = ask.locator("..");
  const row = ask.locator(".ask-meta");
  const timer = turn.locator('[data-testid="live-work-timer"]');
  const opacity = () => timer.evaluate(el => Number(getComputedStyle(el).opacity));
  const layout = () => turn.evaluate(el => {
    const rect = el.getBoundingClientRect();
    return { top: rect.top, height: rect.height };
  });
  const rowAndTimer = () => timer.evaluate(el => {
    const row = el.closest(".turn").querySelector(".ask-meta");
    const a = row.getBoundingClientRect();
    const b = el.getBoundingClientRect();
    return {
      rowOpacity: Number(getComputedStyle(row.querySelector("button")).opacity),
      timerOpacity: Number(getComputedStyle(el).opacity),
      overlap: a.left < b.right && a.right > b.left && a.top < b.bottom && a.bottom > b.top,
    };
  });

  await page.mouse.move(0, 0);
  await t.until("这一轮还在跑，计时已经出现", async () => (await runState(inst, sid)).active && (await visible(timer)) && (await opacity()) > 0.9, 8000);
  const before = await layout();
  await ask.locator(".ask-bubble").hover();
  await sleep(400);
  let state = await rowAndTimer();
  t.check((await visible(row)) && state.rowOpacity > 0.9, "悬停后操作行看得见");
  t.check(!state.overlap || state.timerOpacity < 0.1, "计时与操作行不相交，或计时已经淡出");
  const after = await layout();
  t.check(Math.abs(after.top - before.top) < 1 && Math.abs(after.height - before.height) < 1, "操作行出现没有推动对话内容");

  await page.mouse.move(0, 0);
  await sleep(400);
  t.check((await visible(timer)) && (await opacity()) > 0.9, "鼠标移开后计时恢复可见");

  t.step("键盘聚焦操作行时也让开计时");
  await row.locator("button").first().focus();
  await sleep(400);
  state = await rowAndTimer();
  t.check((await visible(row)) && state.rowOpacity > 0.9 && (!state.overlap || state.timerOpacity < 0.1), "焦点在操作行里时也没有重叠");
  await (await composer(page)).focus();
  await sleep(400);
  t.check((await visible(timer)) && (await opacity()) > 0.9, "焦点回到输入框后计时恢复");
  t.check((await runState(inst, sid)).active, "检查完成时这一轮仍在运行");
  await idle(t);
});

module.exports = cases;
