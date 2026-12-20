// What came in with the fifth wave and what is about to: automatic compaction
// ("正在整理前面的对话"), a plan turned down twice, the reason on a request to
// leave the conversation's boundary, "retry now" on the retry row, web_fetch's
// row, and the merged tools
// (one request_user_input, one shell_task, one docs_read) in a conversation
// that still has the old names. A case whose feature has not arrived yet is
// skipped and says which lane it waits for.
const fs = require("fs");
const path = require("path");
const { execFileSync } = require("child_process");
const {
  sleep, L, visible, mainText, columnText, openChat, freshSession, send, idle, watchText, seenText, watchGates, waitGate, api, gateMoreRows, tempAgent, composer,
} = require("./page.cjs");

const cases = [];
const test = (name, title, run, opts = {}) => cases.push({ name, title, run, ...opts });
/** The composer's own field, whichever kind the page draws. */
const composerOf = async (page) => page.locator(".input-card textarea, .input-card [contenteditable=true]").first();

/** A file of this checkout (the instance is built from it), or "" when it is not there. */
const POGO = path.resolve(__dirname, "../../..");
const repo = (rel) => { try { return fs.readFileSync(path.join(POGO, rel), "utf8"); } catch { return ""; } };
const source = (rel) => repo(path.join("web/ui/src", rel));

/** What the server holds for a conversation: whether a run or a compaction is going on, and how many compactions it has. */
async function look(inst, sid) {
  const snap = (await api(inst, "GET", `/api/sessions/${encodeURIComponent(sid)}?view=lite`)).snapshot || {};
  return {
    active: !!((snap.live && snap.live.active) || (snap.run && snap.run.active)),
    compacting: !!snap.compacting, compactions: (snap.compactions || []).length, count: (snap.messages || []).length,
  };
}

const transcript = (inst, sid) => path.join(inst.work, "home", ".pogo", "sessions", `${sid}.jsonl`);
const entries = (file) => fs.readFileSync(file, "utf8").split("\n").filter((line) => line.trim()).map((line) => JSON.parse(line));
const toolUses = (list) => list.flatMap((e) => ((e.message && e.message.content) || []).filter((c) => c && c.type === "tool_use"));
/** The result a call got, from the same transcript lines. */
const resultFor = (list, id) => list.flatMap((e) => (e.message && e.message.role === "user" && e.message.content) || []).find((c) => c && c.type === "tool_result" && c.tool_use_id === id);
/** Waits for a run to end, allowing any confirmation card on the way; `done` says when the answer is there. */
async function runThrough(t, sid, done, ms = 40000) {
  const { page, inst } = t;
  await t.until("跑完", async () => {
    if (await visible(L.gateAllow(page))) { await sleep(1000); await L.gateAllow(page).click().catch(() => {}); return false; }
    return !(await look(inst, sid)).active && done(await mainText(page));
  }, ms, 400);
}

/** Opens every folded run of the conversation (the process lines, board 02). */
async function expandRuns(page) {
  for (let i = 0; i < 8; i += 1) {
    const folded = L.main(page).locator('button[aria-expanded="false"][aria-controls]').filter({ hasText: /已工作|已完成 \d+ 步/ });
    if (!(await folded.count())) return;
    await folded.first().click().catch(() => {});
    await sleep(300);
  }
}

// ---------------------------------------------------------------------------

test("compaction", "自动压缩：快满时先写“正在整理前面的对话”，整理完对话里留一道线，摘要点得开，接着聊照常", async (t) => {
  const { page, inst } = t;
  // On demo-small (up.sh) automatic compaction arms at 11,616 tokens, which
  // one long answer crosses.
  const agent = await tempAgent(t, { name: "走查压缩", model: "demo-small", models: ["demo-small"] });
  const sid = await agent.session();
  await openChat(t, agent.chat(sid));
  await watchText(page, /正在整理前面的对话|正在压缩上下文/);
  await send(t, "快答：先说一句");
  await idle(t);
  // The compaction starts in the gap after a run while a page watches
  // (web/idle_compact.go); e2e.sh makes its summary take two seconds.
  let done = 0;
  for (let i = 1; i <= 3 && !done; i += 1) {
    t.step(`很长的回答（第 ${i} 次）`);
    await send(t, "写一个很长的回答");
    await idle(t, 40000);
    const started = await t.until("压缩开始", async () => { const s = await look(inst, sid); return s.compacting || s.compactions > 0; }, 3000).catch(() => false);
    if (started) done = await t.until("压缩做完", async () => { const s = await look(inst, sid); return !s.compacting && s.compactions; }, 30000);
  }
  t.must(done > 0, "长回答之后自动压缩了（接口里有这次压缩）");

  t.step("看页面");
  const seen = await seenText(page);
  t.check(seen.includes("正在整理前面的对话"), `压缩进行时对话里写着“正在整理前面的对话”（看到过：${seen.join("、") || "没有"}）`);
  t.check(!seen.includes("正在压缩上下文"), "自动开始的压缩没有写成手动压缩的“正在压缩上下文”");
  const rule = page.getByTestId("compaction-rule").last();
  const shown = await t.until("压缩完的分隔线", () => visible(rule), 8000).then(() => true, () => false);
  t.check(shown, "压缩完，对话里留下一道分隔线");
  if (shown) {
    const label = (await rule.getAttribute("aria-label").catch(() => "")) || "";
    t.check(/上下文已压缩/.test(label), `分隔线读作“上下文已压缩”（“${label}”）`);
    const toggle = rule.getByTestId("compaction-summary-toggle");
    if (await visible(toggle)) {
      await toggle.click();
      const open = await t.until("摘要展开", async () => (await toggle.getAttribute("aria-expanded")) === "true" && /工作区评估/.test(await rule.innerText()), 3000).then(() => true, () => false);
      t.check(open, "点“查看摘要”展开，看得到整理出的摘要");
      await toggle.click();
    } else t.check(false, "分隔线上有“查看摘要”");
  }

  t.step("接着聊");
  await send(t, "快答：接着说");
  await idle(t);
  const below = await page.evaluate(() => {
    const line = [...document.querySelectorAll('[data-testid="compaction-rule"]')].pop();
    const answers = [...document.querySelectorAll("main *")].filter((el) => !el.children.length && /好的，简短回答/.test(el.textContent || ""));
    const last = answers.pop();
    return !!line && !!last && !!(line.compareDocumentPosition(last) & Node.DOCUMENT_POSITION_FOLLOWING);
  });
  t.check(below, "压缩之后接着发消息，回答照常出现在分隔线下面");
}, { timeout: 120000 });

// "从这里往后整理" and "整理到这里为止" (docs/compact-at.md): the box that asks
// about going back to a message offers them. One side of the message becomes
// a summary for the model; nothing on the page is deleted.

/** The turn one of the person's messages is in, by its words. */
const turnOf = (page, text) => L.main(page).locator(".turn").filter({ has: page.locator(".ask-bubble", { hasText: text }) }).last();
/** Every line the page's announcers say from here on (what a screen reader hears). */
async function listen(page) {
  await page.evaluate(() => {
    window.__e2eSaid = [];
    for (const el of document.querySelectorAll("[data-announcer]")) {
      new MutationObserver(() => { const text = (el.textContent || "").trim(); if (text) window.__e2eSaid.push(text); }).observe(el, { childList: true, characterData: true, subtree: true });
    }
  });
  return () => page.evaluate(() => window.__e2eSaid.slice());
}
const focusedId = (page) => page.evaluate(() => document.activeElement?.getAttribute("data-testid") || "");
/** Everything the conversation holds, drawn or not: a turn far off screen is skipped by the browser and missing from innerText. */
const wholeText = (page) => L.main(page).evaluate((el) => el.textContent || "");
/** Where the dividers are among the conversation's turns, and whose message is just above and below each. */
const dividers = (page) => page.evaluate(() => {
  const rules = [...document.querySelectorAll('main [data-testid="compaction-rule"]')];
  const words = (el) => (el?.querySelector(".ask-bubble")?.textContent || "").replace(/\s+/g, " ").trim();
  return rules.map((rule) => {
    const turn = rule.closest(".turn");
    const turns = [...turn.parentElement.children].filter((el) => el.classList.contains("turn"));
    const i = turns.indexOf(turn);
    return { text: (rule.querySelector(".rule-text")?.textContent || "").trim(), above: words(turns[i - 1]), below: words(turns[i + 1]), last: i === turns.length - 1 };
  });
});
/** The conversation's compaction checkpoints, as saved: what the model is sent from then on. */
const checkpoints = (inst, sid) => entries(transcript(inst, sid)).filter((e) => e.type === "compaction" && e.compaction).map((e) => e.compaction);
const said = (message) => ((message && message.content) || []).map((c) => (c && c.text) || "").join("");
const snapshot = async (inst, sid) => (await api(inst, "GET", `/api/sessions/${encodeURIComponent(sid)}?view=lite`)).snapshot || {};
/** How many visible messages come before the person's message with these words. */
const visibleBefore = (snap, text) => (snap.messages || []).findIndex((m) => m.role === "user" && said(m).includes(text));

test("compact-upto", "整理到这里为止：消息的“回到这里”框里多两项，键盘走得到；写一句要留什么，回车就整理；分隔线落在这条消息上面，对话一条不少，接着聊照常", async (t) => {
  const { page, inst } = t;
  const agent = await tempAgent(t, { name: "走查整理到这里" });
  const sid = await agent.session();
  await openChat(t, agent.chat(sid));
  // A long first answer: a summary of two short lines would not be smaller, and is refused.
  for (const text of ["写一个很长的回答", "快答：再说一句", "快答：第三句"]) { await send(t, text); await idle(t, 40000); }
  const heard = await listen(page);
  await watchText(page, /正在压缩上下文|正在整理前面的对话|之前的 \d+ 条消息已压缩成摘要/);
  const third = turnOf(page, "快答：第三句");
  const back = third.getByTestId("ask-rewind");
  const box = page.getByTestId("rewind-confirm");
  const ask = page.getByRole("dialog", { name: "把这条消息之前的对话整理成摘要？" });

  t.step("“回到这里”的框里多两项，Tab 走得到");
  await third.locator(".ask-bubble").hover();
  await back.click();
  await t.until("“回到这里”的框打开", () => visible(box), 4000);
  const group = box.getByRole("group", { name: "不删对话，只给模型腾出上下文：" });
  t.check((await visible(group.getByRole("button", { name: "从这里往后整理", exact: true }))) && (await visible(group.getByRole("button", { name: "整理到这里为止", exact: true }))),
    "框的下面多一组，读作“不删对话，只给模型腾出上下文：”，里面两项：从这里往后整理、整理到这里为止");
  await t.until("焦点在“取消”上", async () => (await focusedId(page)) === "rewind-cancel", 2000).catch(() => {});
  const order = [await focusedId(page)];
  for (let i = 0; i < 3; i += 1) { await page.keyboard.press("Tab"); order.push(await focusedId(page)); }
  t.check(order.join(" ") === "rewind-cancel rewind-confirm-button summarize-from summarize-upto", `框照旧开在“取消”上，Tab 依次到“回到这里”、两项整理（${order.join(" → ")}）`);

  t.step("问要留什么的框");
  await page.keyboard.press("Enter");
  await t.until("问整理的框打开", () => visible(ask), 4000);
  t.check(!(await visible(box)), "“回到这里”的框收起，换成问整理的框（读作对话框，名字是它问的那句话）");
  const body = (await ask.innerText().catch(() => "")).replace(/\s+/g, " ");
  t.check(/这条消息之前的对话会整理成一段摘要交给模型，这条消息和它之后的内容原样保留。页面上的对话都还在/.test(body), "框里写明哪一边变成摘要，页面上的对话都还在");
  const field = ask.getByRole("textbox", { name: "摘要里要留什么（可选）" });
  await t.until("焦点进那一行", async () => (await focusedId(page)) === "summarize-keep", 2000).catch(() => {});
  t.check((await visible(field)) && (await focusedId(page)) === "summarize-keep", "焦点落在“摘要里要留什么（可选）”这一行上，这一行有自己的名字");

  t.step("Esc 收起");
  await page.keyboard.press("Escape");
  await t.until("框收起", async () => !(await visible(ask)), 3000).catch(() => {});
  t.check(!(await visible(ask)) && (await focusedId(page)) === "ask-rewind", `按 Esc 收起，焦点回到那条消息的按钮上（实际在 ${(await focusedId(page)) || "别处"}）`);
  t.check((await look(inst, sid)).compactions === 0, "什么都没有发生（接口里没有压缩）");

  t.step("全用键盘：写一句要留什么，回车");
  await page.keyboard.press("Enter");
  await t.until("“回到这里”的框再打开", () => visible(box), 4000);
  await t.until("焦点在“取消”上", async () => (await focusedId(page)) === "rewind-cancel", 2000).catch(() => {});
  for (let i = 0; i < 3; i += 1) await page.keyboard.press("Tab");
  await page.keyboard.press("Enter");
  await t.until("问整理的框打开", () => visible(ask), 4000);
  await t.until("焦点进那一行", async () => (await focusedId(page)) === "summarize-keep", 2000).catch(() => {});
  await page.keyboard.type("保留测试命令");
  await page.keyboard.press("Enter");
  // e2e.sh makes the summary take two seconds: the box's button turns meanwhile.
  const turning = await t.until("按钮转起来", async () => (await ask.getByTestId("summarize-confirm-button").getAttribute("aria-busy").catch(() => "")) === "true", 2500).then(() => true, () => false);
  const done = await t.until("整理做完", async () => { const s = await look(inst, sid); return !s.compacting && s.compactions; }, 30000).catch(() => 0);
  t.must(done === 1, "回车之后整理了一次（接口里有这一次压缩）");
  t.check(turning, "摘要写着的时候“整理”按钮在转");
  await t.until("框收起", async () => !(await visible(ask)), 5000).catch(() => {});

  t.step("看页面");
  const snap = await snapshot(inst, sid);
  const c = (snap.compactions || [])[0] || {};
  const at = visibleBefore(snap, "快答：第三句");
  t.check(c.scope === "upto" && c.after === at && at > 0 && c.instructions === "保留测试命令" && c.before > 0,
    `接口里这一次写着“到这里为止”，落在这条消息之前的 ${at} 条消息之后，带着要留的那句话（scope ${c.scope}，after ${c.after}，before ${c.before}）`);
  await t.until("分隔线出现", async () => (await dividers(page)).length === 1, 8000).catch(() => {});
  const lines = await dividers(page);
  t.check(lines.length === 1 && lines[0].above === "快答：再说一句" && lines[0].below === "快答：第三句", `分隔线只有一道，在上一轮下面、这条消息上面（上：${lines[0]?.above || "无"}；下：${lines[0]?.below || "无"}）`);
  t.check(lines[0]?.text === `之前的 ${c.before} 条消息已压缩成摘要`, `线上写的和“现在压缩”一样：“之前的 ${c.before} 条消息已压缩成摘要”（${lines[0]?.text || "没有"}）`);
  const text = await wholeText(page);
  t.check(["写一个很长的回答", "快答：再说一句", "快答：第三句"].every((line) => text.includes(line)) && (text.match(/好的，简短回答/g) || []).length === 2 && /第 24 节/.test(text), "三条消息和各自的回答都还在页面上");
  t.check(!(await visible(ask)) && (await focusedId(page)) === "ask-rewind" && (await third.evaluate((el) => el.contains(document.activeElement))), "框收起，焦点回到那条消息的按钮上");
  const seen = await seenText(page);
  t.check(seen.some((line) => /^之前的 \d+ 条消息已压缩成摘要$/.test(line)), "做完说一句结果（页面上方的提示）");
  await sleep(600);
  const voice = await heard();
  t.check(voice.filter((line) => line === "正在压缩上下文").length === 1, `读屏：开始时说一次“正在压缩上下文”（${voice.filter((line) => /正在/.test(line)).length} 次）`);
  t.check(voice.filter((line) => line === `之前的 ${c.before} 条消息已压缩成摘要`).length === 1, `读屏：做完说一次结果（听到：${voice.join(" / ").slice(0, 160)}）`);
  const rule = page.getByTestId("compaction-rule").last();
  const toggle = rule.getByTestId("compaction-summary-toggle");
  await toggle.focus();
  await page.keyboard.press("Enter");
  const open = await t.until("摘要展开", async () => (await toggle.getAttribute("aria-expanded")) === "true" && /工作区评估/.test(await rule.innerText()), 3000).then(() => true, () => false);
  t.check(open && /保留测试命令/.test(await rule.innerText()), "在“查看摘要”上回车，看得到摘要和要留的那句话");

  t.step("交给模型的是什么");
  const saved = checkpoints(inst, sid).pop() || {};
  const kept = (saved.messages || []).slice(1);
  t.check((saved.messages || []).length === 3 && /<summary>[\s\S]*工作区评估[\s\S]*<\/summary>/.test(said(saved.messages[0])) && !saved.messages[0].compaction_span,
    `交给模型的第一条是摘要（共 ${(saved.messages || []).length} 条）`);
  t.check(kept.length === 2 && kept[0].role === "user" && said(kept[0]) === "快答：第三句" && kept[1].role === "assistant" && /好的，简短回答/.test(said(kept[1])), "这条消息和它的回答原样跟在摘要后面");

  t.step("接着聊");
  await send(t, "快答：第四句");
  await idle(t);
  const after = await dividers(page);
  const more = await wholeText(page);
  t.check(after.length === 1 && after[0].below === "快答：第三句" && more.includes("快答：第四句") && (more.match(/好的，简短回答/g) || []).length === 3, "接着发消息照常回答，分隔线还在原处");
}, { timeout: 150000 });

test("compact-from", "从这里往后整理：这条消息和它之后的变成摘要，之前的原样；线落在这一段的末尾并写明从哪条消息起；已经在摘要里的消息再点会说明原因", async (t) => {
  const { page, inst } = t;
  const agent = await tempAgent(t, { name: "走查从这里往后" });
  const sid = await agent.session();
  await openChat(t, agent.chat(sid));
  for (const text of ["快答：第一句", "写一个很长的回答", "快答：第三句"]) { await send(t, text); await idle(t, 40000); }
  const heard = await listen(page);
  await watchText(page, /正在压缩上下文|正在整理前面的对话|从“[^”]*”到这里的内容已整理成摘要，更早的保持原样|这条消息已经在更早的摘要里了，换一条更靠后的消息|这里没有可以整理的内容/);
  const second = turnOf(page, "写一个很长的回答");
  const box = page.getByTestId("rewind-confirm");
  const ask = page.getByRole("dialog", { name: "从这条消息起整理成摘要？" });
  const line = "从“写一个很长的回答”到这里的内容已整理成摘要，更早的保持原样";
  /** Opens the go-back box at a message and presses one of its two entries. */
  const choose = async (turn, entry) => {
    await turn.locator(".ask-bubble").hover();
    await turn.getByTestId("ask-rewind").click();
    await t.until("“回到这里”的框打开", () => visible(box), 4000);
    await box.getByTestId(entry).click();
  };

  t.step("用鼠标：从这里往后整理，什么都不写");
  await choose(second, "summarize-from");
  await t.until("问整理的框打开", () => visible(ask), 4000);
  const body = (await ask.innerText().catch(() => "")).replace(/\s+/g, " ");
  t.check(/这条消息和它之后的对话会整理成一段摘要交给模型，这条消息之前的内容原样保留。页面上的对话都还在/.test(body), "框里写明这条消息和它之后的变成摘要，之前的原样");
  await ask.getByRole("button", { name: "整理", exact: true }).click();
  const done = await t.until("整理做完", async () => { const s = await look(inst, sid); return !s.compacting && s.compactions; }, 30000).catch(() => 0);
  t.must(done === 1, "点“整理”之后整理了一次（接口里有这一次压缩）");
  await t.until("框收起", async () => !(await visible(ask)), 5000).catch(() => {});

  t.step("看页面");
  const snap = await snapshot(inst, sid);
  const c = (snap.compactions || [])[0] || {};
  const from = visibleBefore(snap, "写一个很长的回答");
  t.check(c.scope === "from" && c.from === from && from > 0 && c.after === (snap.messages || []).length && c.before === c.after - c.from && !c.instructions,
    `接口里这一次写着“从这里往后”：从第 ${from} 条消息之后起，到当时的末尾（scope ${c.scope}，from ${c.from}，after ${c.after}，before ${c.before}）`);
  await t.until("分隔线出现", async () => (await dividers(page)).length === 1, 8000).catch(() => {});
  const lines = await dividers(page);
  t.check(lines.length === 1 && lines[0].last && lines[0].above === "快答：第三句", `分隔线只有一道，在这一段的末尾（上：${lines[0]?.above || "无"}）`);
  t.check(lines[0]?.text === line, `线上写明从哪条消息起：“${line}”（${lines[0]?.text || "没有"}）`);
  const text = await wholeText(page);
  t.check(["快答：第一句", "写一个很长的回答", "快答：第三句"].every((words) => text.includes(words)) && (text.match(/好的，简短回答/g) || []).length === 2 && /第 24 节/.test(text), "三条消息和各自的回答都还在页面上");
  t.check((await seenText(page)).includes(line), "做完说一句结果（页面上方的提示），用的是线上那句话");
  await sleep(600);
  const voice = await heard();
  t.check(voice.filter((words) => words === "正在压缩上下文").length === 1 && voice.filter((words) => words === line).length === 1, `读屏：开始说一次、做完说一次（听到：${voice.join(" / ").slice(0, 160)}）`);

  t.step("交给模型的是什么");
  const saved = checkpoints(inst, sid).pop() || {};
  const sent = saved.messages || [];
  t.check(sent.length === 3 && sent[0].role === "user" && said(sent[0]) === "快答：第一句" && sent[1].role === "assistant" && /好的，简短回答/.test(said(sent[1])) && !sent[0].compaction_span && !sent[1].compaction_span,
    `之前的那一轮原样在最前面（共 ${sent.length} 条）`);
  const tail = said(sent[2]);
  const opening = "The conversation from this point on has been replaced by a summary, at the person's request.";
  t.check(sent[2]?.compaction_span === true && sent[2].role === "user" && tail.includes(opening) && /<summary>[\s\S]*工作区评估[\s\S]*<\/summary>/.test(tail.slice(tail.indexOf(opening))),
    "最后一条是服务端标了记号的摘要：先说这里起换成了摘要，再是摘要");
  const words = tail.slice(0, Math.max(0, tail.indexOf(opening)));
  t.check(words.includes("写一个很长的回答") && words.includes("快答：第三句"), "摘要前面带着人在这一段说过的两句原话");

  t.step("接着聊");
  await send(t, "快答：第四句");
  await idle(t);
  const after = await dividers(page);
  t.check(after.length === 1 && !after[0].last && after[0].below === "快答：第四句" && ((await wholeText(page)).match(/好的，简短回答/g) || []).length === 3, "接着发消息照常回答，新的一轮在分隔线下面");

  t.step("已经在摘要里的消息");
  await choose(turnOf(page, "写一个很长的回答"), "summarize-upto");
  const again = page.getByRole("dialog", { name: "把这条消息之前的对话整理成摘要？" });
  await t.until("问整理的框打开", () => visible(again), 4000);
  await again.getByRole("button", { name: "整理", exact: true }).click();
  await t.until("说明原因", async () => (await seenText(page)).includes("这条消息已经在更早的摘要里了，换一条更靠后的消息"), 8000).catch(() => {});
  t.check((await seenText(page)).includes("这条消息已经在更早的摘要里了，换一条更靠后的消息"), "对着已经在摘要里的消息再整理：说“这条消息已经在更早的摘要里了，换一条更靠后的消息”");
  await t.until("框收起", async () => !(await visible(again)), 5000).catch(() => {});
  t.check(!(await visible(again)) && (await look(inst, sid)).compactions === 1, "框收起，没有多出一次压缩");

  t.step("第一条消息之前没有东西");
  await choose(turnOf(page, "快答：第一句"), "summarize-upto");
  await t.until("问整理的框打开", () => visible(again), 4000);
  await again.getByRole("button", { name: "整理", exact: true }).click();
  await t.until("说明原因", async () => (await seenText(page)).includes("这里没有可以整理的内容"), 8000).catch(() => {});
  t.check((await seenText(page)).includes("这里没有可以整理的内容") && (await look(inst, sid)).compactions === 1, "对着第一条消息“整理到这里为止”：说“这里没有可以整理的内容”，什么都不变");
}, { timeout: 150000 });

test("plan-edit", "计划：计划卡上直接改计划的文字再同意，Agent 照改过的那一版做；过程里写“你改过”（对照文档 2.1）", async (t) => {
  const { page, inst } = t;
  // An Agent of its own: the "plan" case writes the same file in the sample Agent's folder.
  const agent = await tempAgent(t, { name: "走查改计划" });
  const sid = await agent.session();
  await api(inst, "POST", `/api/sessions/${sid}/control`, { action: "set_policy", mode: "plan" });
  const notes = path.join(inst.work, "workspace", "agents", agent.id, "notes", "plan-demo.md");
  await openChat(t, agent.chat(sid));
  await send(t, "先做个计划，整理演示笔记");
  const card = page.getByTestId("plan-card");
  await t.until("计划卡出现", () => visible(card), 25000);

  t.step("编辑");
  const editButton = page.getByTestId("plan-edit");
  await editButton.click();
  const box = page.getByTestId("plan-edit-box");
  await t.until("计划的文字可以改", () => visible(box), 5000);
  t.check((await editButton.getAttribute("aria-pressed")) === "true", "“编辑计划”报告按下了");
  t.check(await box.evaluate((el) => document.activeElement === el), "焦点落在计划的文字上");
  const original = await box.inputValue();
  t.check(/## 步骤/.test(original), "框里是计划原来的 Markdown");
  await box.fill(original.trim() + "\n\n3. 只写这一个文件，不动别的。");
  // Ctrl+Enter finishes editing; it never approves.
  await page.keyboard.press("Control+Enter");
  await t.until("回到计划", async () => !(await visible(box)), 5000);
  t.check(await visible(card), "Ctrl+Enter 只是改完，计划卡还在等决定");
  t.check(/只写这一个文件，不动别的/.test(await card.innerText()), "计划卡上画的是改过的计划");
  t.check(/你改过这份计划/.test(await card.innerText()) && (await visible(page.getByTestId("plan-restore"))), "写着“你改过这份计划”，带“还原”");
  t.check(!fs.existsSync(notes), "同意之前没有写文件");

  t.step("同意");
  await page.getByTestId("plan-approve").click();
  await t.until("计划卡消失", async () => !(await visible(card)), 8000);
  await idle(t, 30000);
  const after = await columnText(page);
  t.check(/已同意计划/.test(after) && /你改过/.test(after), `过程里留下“已同意计划 · 你改过”`);
  const written = fs.existsSync(notes) ? fs.readFileSync(notes, "utf8") : "";
  t.check(/按你改过的计划：3\. 只写这一个文件，不动别的。/.test(written), `Agent 照改过的计划做（文件里：${written.trim().split("\n").pop() || "没有文件"}）`);
  const told = entries(transcript(inst, sid)).flatMap((e) => (e.message && e.message.content) || [])
    .filter((b) => b && b.type === "tool_result" && /The user approved this plan/.test(JSON.stringify(b)));
  t.check(told.length === 1 && /They edited it before approving/.test(JSON.stringify(told[0])), "会话记录里模型收到的是“用户改过后同意”和改过的计划");
}, { timeout: 90000 });

test("plan-reject", "计划：没同意（要求修改）就改一版再交；再按 Esc 先不决定，它不动手，也不写文件", async (t) => {
  const { page, inst } = t;
  const made = await api(inst, "POST", `/api/apps/${inst.agentId}/sessions`, {});
  const sid = made.id || made.session_id;
  t.sessions.add(sid);
  await api(inst, "POST", `/api/sessions/${sid}/control`, { action: "set_policy", mode: "plan" });
  await openChat(t, `${inst.chat}?c=${sid}`);
  await send(t, "先做个计划，整理演示笔记");
  const card = page.getByTestId("plan-card");
  await t.until("计划卡出现", () => visible(card), 25000);

  t.step("否决：要求修改");
  await page.getByTestId("plan-revise").click();
  const box = page.getByTestId("plan-revise-box");
  await t.until("修改意见的输入框出现", () => visible(box), 5000);
  await box.fill("先只说思路，不要动文件");
  await page.getByTestId("plan-send-revision").click();
  await t.until("改过的计划出现", async () => /修改后/.test(await card.innerText().catch(() => "")), 20000)
    .then(() => t.check(true, "没同意，它按意见改一版再交"), () => t.check(false, "没同意，它按意见改一版再交"));

  t.step("先不决定：在卡上按 Esc");
  await sleep(500);
  await card.getByRole("group").first().focus().catch(() => {});
  await page.keyboard.press("Escape");
  const gone = await t.until("计划卡收起", async () => !(await visible(card)), 8000).then(() => true, () => false);
  t.check(gone, "在计划卡上按 Esc 就是“先不决定”，卡片收起");
  if (!gone) await page.getByTestId("plan-skip").click().catch(() => {});
  await idle(t, 30000);
  const text = await mainText(page);
  t.check(/两版计划都没有通过，我先不动手/.test(text), "两版都没通过：它说先不动手，等你说想怎么做");
  t.check(/没有同意计划/.test(text) && /你的意见：先只说思路/.test(text), "过程里留下“没有同意计划”和你写的意见");
  // The transcript, not the folder: the plan case writes the same file meanwhile.
  const writes = toolUses(entries(transcript(inst, sid))).filter((c) => c.name === "write");
  t.check(writes.length === 1, `只有计划档拦下的那一次写文件，之后没有再写（写文件 ${writes.length} 次）`);
  const level = page.getByRole("button", { name: /^什么时候问我/ });
  const name = (await level.first().getAttribute("aria-label").catch(() => "")) || "";
  t.check(/计划/.test(name), `没同意就还在计划档（“${name}”）`);
  const failed = (text.match(/\d+ 步失败/) || [""])[0];
  t.check(!failed, `“先不决定”的那份计划不算失败的一步（过程那一行写着“${failed || "没有失败"}”）`);
  t.check(/先不决定/.test(text), "过程里那一步写着“先不决定”");
}, { timeout: 90000 });

test("plan-keys", "计划卡的键盘：输入框里 Shift+Tab 落在“同意”上、画着焦点环，Tab 回到输入框；“要求修改”的框用 Esc 或“取消”关掉，焦点回到“要求修改”；框开着时 Shift+Tab 回到框里；Enter 同意后焦点回到输入框（e2e-smoke 复走 N8）；计划正文和过程里展开的计划，小标题后面都没有“#”链接，从“编辑计划”两次 Tab 到“先不决定”（N9）", async (t) => {
  const { page, inst } = t;
  const agent = await tempAgent(t, { name: "走查计划键盘" });
  const sid = await agent.session();
  await api(inst, "POST", `/api/sessions/${sid}/control`, { action: "set_policy", mode: "plan" });
  await openChat(t, agent.chat(sid));
  await send(t, "先做个计划，整理演示笔记");
  const card = page.getByTestId("plan-card");
  await t.until("计划卡出现", () => visible(card), 25000);
  /** Where focus is: the nearest test id, or the tag. */
  const focused = () => page.evaluate(() => {
    const el = document.activeElement;
    return !el || el === document.body ? "body" : el.closest("[data-testid]")?.getAttribute("data-testid") || el.tagName.toLowerCase();
  });
  /** The ring on what has focus, as drawn: "" when there is none. */
  const ring = () => page.evaluate(() => {
    const el = document.activeElement;
    if (!(el instanceof HTMLElement) || !el.matches(":focus-visible")) return "";
    const style = getComputedStyle(el);
    return style.outlineStyle !== "none" && parseFloat(style.outlineWidth) >= 2 ? `${style.outlineWidth} ${style.outlineStyle}` : "";
  });
  const box = await composer(page);
  const inBox = () => box.evaluate((el) => el === document.activeElement || el.contains(document.activeElement));
  /** The "#" links after headings that are drawn in what `root` finds. */
  const hashes = (root) => root.evaluate((el) => [...el.querySelectorAll("a")]
    .filter((a) => a.textContent.trim() === "#" && getComputedStyle(a).display !== "none" && a.getClientRects().length).length);

  t.step("计划正文里的小标题");
  const heads = await card.locator(".plan-body h4, .plan-body h5").count();
  const drawn0 = await hashes(card);
  t.check(heads >= 3 && drawn0 === 0, `计划正文 ${heads} 个小标题，后面都没有“#”链接（还有 ${drawn0} 个）（N9）`);
  await page.getByTestId("plan-edit").focus();
  let stops = 0;
  while (stops < 10 && (await focused()) !== "plan-skip") { await page.keyboard.press("Tab"); stops += 1; }
  t.check(stops === 2, `从“编辑计划”按 Tab：计划正文、“先不决定”，两次就到（按了 ${stops} 次）（N9）`);

  t.step("输入框里 Shift+Tab");
  await box.click();
  t.check(/Shift\+Tab 到计划上/.test(await page.getByTestId("composer-hint").innerText()), "提示行说 Shift+Tab 到计划上");
  await page.keyboard.press("Shift+Tab");
  let at = await focused();
  t.check(at === "plan-approve", `焦点落在“同意”上（在 ${at}）`);
  const drawn = await ring();
  t.check(!!drawn, `“同意”上画着焦点环（${drawn || "没有"}）`);
  await page.keyboard.press("Tab");
  t.check(await inBox(), "再按 Tab 回到输入框");

  t.step("要求修改的框：Esc、取消");
  const revise = page.getByTestId("plan-revise-box");
  await page.getByTestId("plan-revise").focus();
  await page.keyboard.press("Enter");
  await t.until("修改意见的框出现", () => visible(revise), 5000);
  t.check(await revise.evaluate((el) => el === document.activeElement), "焦点在修改意见的框里");
  await page.keyboard.press("Escape");
  await t.until("框收起", async () => !(await visible(revise)), 3000);
  at = await focused();
  t.check((await visible(card)) && at === "plan-revise", `Esc 只收起框，焦点回到“要求修改”（在 ${at}）`);
  await page.keyboard.press("Enter");
  await t.until("框又出现", () => visible(revise), 3000);
  await page.getByTestId("plan-revise-cancel").focus();
  await page.keyboard.press("Enter");
  await t.until("框收起", async () => !(await visible(revise)), 3000);
  at = await focused();
  t.check(at === "plan-revise", `按“取消”之后焦点回到“要求修改”（在 ${at}）`);

  t.step("框开着时 Shift+Tab");
  await page.keyboard.press("Enter");
  await t.until("框又出现", () => visible(revise), 3000);
  await box.click();
  await page.keyboard.press("Shift+Tab");
  t.check(await revise.evaluate((el) => el === document.activeElement), "框开着时，输入框里 Shift+Tab 回到框里");
  await page.keyboard.press("Escape");
  await t.until("框收起", async () => !(await visible(revise)), 3000);

  t.step("Enter 同意");
  await box.click();
  await page.keyboard.press("Shift+Tab");
  await page.keyboard.press("Enter");
  await t.until("计划卡消失", async () => !(await visible(card)), 8000);
  await t.until("焦点回到输入框", inBox, 3000)
    .then(() => t.check(true, "同意之后焦点回到输入框"), async () => t.check(false, `同意之后焦点回到输入框（在 ${await focused()}）`));
  await idle(t, 30000);
  t.check(/按计划做完了/.test(await columnText(page)), "同意之后动手，跑完");

  t.step("过程里的“已同意计划”");
  await expandRuns(page);
  const decided = L.main(page).getByTestId("plan-result").last();
  await t.until("“已同意计划”那一步", () => visible(decided), 5000).catch(() => {});
  await decided.getByRole("button", { name: /查看计划/ }).click();
  await t.until("计划展开", () => visible(decided.locator(".plan-text")), 3000).catch(() => {});
  const shownHeads = await decided.locator(".plan-text h1, .plan-text h2, .plan-text h3, .plan-text h4, .plan-text h5, .plan-text h6").count();
  const drawn1 = await hashes(decided);
  t.check(shownHeads >= 3 && drawn1 === 0, `展开的计划 ${shownHeads} 个小标题，后面也没有“#”链接（还有 ${drawn1} 个）（N9）`);
}, { timeout: 90000 });

test("escalate","申请出界：确认卡问“要在边界之外运行吗”并写明理由，不给“以后都允许”和“不再问”", async (t) => {
  const { page } = t;
  await openChat(t);
  await freshSession(t);
  await watchGates(page);
  await send(t, "演示申请越界");
  const outside = (text) => /边界之外运行/.test(text);
  await waitGate(t);
  let text = await L.gate(page).innerText();
  // Inside the conversation's boundary (Linux) the first command runs without
  // a card; a host without one (macOS) asks for it like any command.
  const boundary = outside(text);
  if (!boundary) {
    t.note("这台机器上会话没有边界（macOS 上就是这样）：第一条命令照常出卡。“边界之内的命令不出卡”要在 Linux 上验。");
    await L.gateAllow(page).click();
    await t.until("出界的确认卡", async () => outside(await L.gate(page).innerText().catch(() => "")), 20000);
    await sleep(1000);
    text = await L.gate(page).innerText();
  }
  t.check(/要在这个会话的边界之外运行吗/.test(text), "确认卡问的是“要在这个会话的边界之外运行吗？”");
  t.check(/理由：需要看同一账号下的其他项目/.test(text), "卡上写着它给的理由（“理由：需要看同一账号下的其他项目…”）");
  t.check(/ls \.\.\//.test(text), "卡上写着要运行的命令");
  const rows = await gateMoreRows(page);
  t.check(!rows.some((row) => /不再问|以后都允许/.test(row)), `出界的请求不给“以后都允许”，也不给“本会话不再问”（更多里：${rows.join(" / ") || "没有“更多”"}）`);
  await L.gateReject(page).click();
  await idle(t);
  const after = await mainText(page);
  t.check(/已拒绝/.test(after), "拒绝之后过程里记下“已拒绝”");
  t.check(/先问了你/.test(after), "拒绝之后它接着把话说完");
  if (boundary) {
    const gates = await page.evaluate(() => window.__e2eGates || []);
    t.check(gates.length === 1, `边界之内的第一条命令没有出卡（一共出了 ${gates.length} 张卡）`);
  }
});

test("retry-now", "服务商要 30 秒后再试时按“立即重试”：不再等，马上重试并答完", async (t) => {
  const { page } = t;
  await openChat(t);
  await freshSession(t);
  const sent = Date.now();
  // The scripted provider turns the first request away with 429 and Retry-After: 30.
  await send(t, "演示等待重试");
  await t.until("重试那一行出现", () => visible(L.runRetry(page)), 15000)
    .then(() => t.check(true, "重试那一行出现，在等服务商要求的时间"), () => t.check(false, "重试那一行出现，在等服务商要求的时间"));
  const line = L.runRetry(page);
  const button = line.getByRole("button", { name: "立即重试" });
  await t.until("“立即重试”出现", () => visible(button), 5000).catch(() => {});
  t.must(await visible(button), "等待的时候，重试那一行上有“立即重试”（17 号稿）");
  const order = (await line.getByRole("button").allInnerTexts()).map((s) => s.trim());
  t.check(order.join(" / ") === "立即重试 / 停止", `“立即重试”在“停止”前面（${order.join(" / ")}）`);
  // From the keyboard: it takes focus, and Enter presses it.
  await button.focus();
  t.check(await button.evaluate((el) => el === document.activeElement), "“立即重试”能用键盘聚焦");
  await page.keyboard.press("Enter");
  const pressed = Date.now();
  await idle(t, 25000);
  t.check(/重试之后成功了/.test(await mainText(page)), `按下之后马上重试并答完（${Math.round((Date.now() - pressed) / 1000)} 秒）`);
  t.check(Date.now() - sent < 20000, `从发出到答完不到 20 秒，没有等满 30 秒（${Math.round((Date.now() - sent) / 1000)} 秒）`);
  t.check(!(await visible(L.runRetry(page))), "答完之后重试那一行收起");
  t.check(await page.evaluate(() => !!document.activeElement?.closest(".input-card")), "那一行收起之后，键盘的位置落在输入框里，不掉到页面顶上");
}, {
  timeout: 60000,
  skip: async () => (!/case "retry_now"/.test(repo("web/server.go")) || !/等待重试/.test(repo("scripts/trial/mock_model.py"))
    ? "等 core-finish 的 014be5f6（控制接口 retry_now 和假模型的“演示等待重试”）合进来"
    : ""),
});

test("web-search", "网页搜索：没有 search.json 时工具不出现；配上假的搜索服务、Agent 勾选后能搜，结果标明是外部内容，再用网页抓取点开第一条", async (t) => {
  const { page, inst } = t;
  const config = path.join(inst.work, "home", ".pogo", "search.json");
  const backend = path.join(__dirname, "..", "backend.sh");
  // search.json is read once, when the server starts.
  const restart = async () => {
    await page.goto("about:blank").catch(() => {}); // no page asks a stopped server
    execFileSync(backend, [String(inst.base), inst.work, "restart"], { stdio: "ignore" });
    // The first call may go out on a kept-alive connection to the old process; a
    // look that gets through clears it before anything is sent that must not repeat.
    await t.until("后端回来", () => api(inst, "GET", "/api/sessions").then(() => true, () => false), 20000, 300);
  };
  const listed = await api(inst, "GET", "/api/manage/agents");
  const sample = (Array.isArray(listed) ? listed : listed.agents || listed.items || []).find((a) => a.id === inst.agentId) || {};
  const agent = await tempAgent(t, { name: "走查搜索", tools: [...(sample.tools || []), "web_search", "web_fetch"] });
  t.after(async () => { if (fs.existsSync(config)) { fs.rmSync(config, { force: true }); await restart(); } });
  const declared = async (sid) => ((await api(inst, "GET", `/api/tools?session_id=${encodeURIComponent(sid)}`)).builtin || []).map((b) => b.name);

  t.step("没有 search.json");
  fs.rmSync(config, { force: true });
  const before = await agent.session();
  t.check(!(await declared(before)).includes("web_search"), "没有 search.json：勾了网页搜索的 Agent 也没有这个工具");
  await openChat(t, agent.chat(before));
  await send(t, "搜一下 pogo 的发布说明");
  await idle(t);
  t.check(/这里没有网页搜索工具/.test(await mainText(page)), "模型那边也没有这个工具（它说没法搜）");

  t.step("配上假的搜索服务");
  fs.writeFileSync(config, JSON.stringify({ backend: "searxng", base_url: `http://127.0.0.1:${inst.base + 3}/search` }), { mode: 0o600 });
  await restart();
  const sid = await agent.session();
  t.check((await declared(sid)).includes("web_search"), "配上 search.json 后，勾了它的 Agent 有网页搜索");
  const plain = await api(inst, "POST", `/api/apps/${inst.agentId}/sessions`, {});
  t.sessions.add(plain.id || plain.session_id);
  t.check(!(await declared(plain.id || plain.session_id)).includes("web_search"), "没勾的 Agent（示例 Agent）仍然没有");
  await openChat(t, agent.chat(sid));
  await send(t, "搜一下 pogo 的发布说明");
  await runThrough(t, sid, (text) => /搜到的第一条|没有搜到/.test(text));

  const list = entries(transcript(inst, sid));
  const calls = toolUses(list);
  const search = calls.find((c) => c.name === "web_search");
  const hit = search && resultFor(list, search.id);
  t.must(hit, "模型调了网页搜索，拿到了结果");
  // After the citation stamp every result gets ("[cite:S1 | web_search | …]").
  const marked = /\[External content fetched from the searxng search service[\s\S]*\[End of external content/.test(hit.text);
  t.check(marked, `搜索结果标明是外部内容（前后各有标记；开头是“${hit.text.slice(0, 60).replace(/\n/g, " ")}”）`);
  const asked = fs.readFileSync(path.join(inst.work, "logs", "mock-requests.jsonl"), "utf8").split("\n").filter((l) => l.includes('"search"')).map((l) => JSON.parse(l).search);
  t.check(asked.includes("pogo 发布说明"), `搜索服务收到的是模型给的查询（收到：${asked.slice(-3).join("、") || "没有"}）`);
  const fetch = calls.find((c) => c.name === "web_fetch");
  t.check(fetch && fetch.input && fetch.input.url === "https://docs.example.invalid/pogo/release-notes", `接着用网页抓取点开第一条的地址（${fetch ? fetch.input.url : "没有抓"}）`);
  t.note("试用实例连不上外网：网页抓取这一步只看它点开的是不是第一条，结果不判。");
  await expandRuns(page);
  const text = (await mainText(page)).replace(/\s+/g, " ");
  t.check(/搜到的第一条是《Pogo 发布说明：第三个候选版本》/.test(text), "回答用的是搜到的第一条");
  // The steps' own rows: a failed fetch's reason is the tool's words, and may name it.
  const rows = (await L.main(page).locator(".tool-call-header").allInnerTexts()).map((row) => row.replace(/\s+/g, " ").trim()).join(" / ");
  t.check(!/web_search|web_fetch/.test(rows) && /搜索网页/.test(rows) && /读取网页/.test(rows), `过程里网页搜索、网页抓取两步写成“搜索网页”“读取网页”加对象，不露出 web_search、web_fetch（${rows.slice(0, 160)}）`);
  // Walkthrough 43: the fetch fails here (no outside network); why is said in the reader's words, not the tool's.
  // Folded, the reason line under the step; opened (a failed step opens by itself), the step's own failure view.
  const reason = (await L.main(page).locator('[data-testid="step-failure-reason"], [data-testid="web-fetch-failure"]').allInnerTexts()).join(" / ").replace(/\s+/g, " ").trim();
  t.check(!/web_fetch|public address|resolves to|lookup/.test(reason) && /公网|打不开|超时|返回了/.test(reason), `抓取失败的原因写成本地的话，不带工具名（${reason || "没有原因"}）`);
}, {
  serial: true, timeout: 120000,
  skip: async () => (!repo("tools/web_search.go") ? "等 core-context 的网页搜索（be6219b8，随 1f72e2bc 一起合）合进来" : ""),
});

test("egress-off", "出网代理关着（默认）：命令的环境里没有多出代理设置，连这台机器上的服务照常", async (t) => {
  const { page, inst } = t;
  const made = await api(inst, "POST", `/api/apps/${inst.agentId}/sessions`, {});
  const sid = made.id || made.session_id;
  t.sessions.add(sid);
  // 不用问: the commands run without a card (one that still raises one is allowed).
  await api(inst, "POST", `/api/sessions/${sid}/control`, { action: "set_policy", mode: "auto" });
  await openChat(t, `${inst.chat}?c=${sid}`);
  await send(t, "看看出网");
  await runThrough(t, sid, (text) => /看完了/.test(text), 30000);
  const list = entries(transcript(inst, sid));
  const out = toolUses(list).filter((c) => c.name === "bash").map((c) => ((resultFor(list, c.id) || {}).text || "").trim());
  // As many as the server itself was started with: nothing added for the command.
  const own = Object.keys(process.env).filter((k) => /_proxy$/i.test(k)).length;
  const count = ((out[0] || "").match(/^\s*(\d+)\s*$/m) || [])[1];
  t.check(count === String(own), `命令的环境里代理设置有 ${count === undefined ? "?" : count} 个，和服务端自己的一样（${own} 个），出网代理没有加进去`);
  t.check(/HTTP 200/.test(out[1] || ""), `命令照常连得上这台机器上的服务（输出“${(out[1] || "").slice(0, 40)}”）`);
  t.check(/看完了/.test(await mainText(page)), "两条命令跑完，它答完");
  t.note("出网代理打开时（POGO_EGRESS_PROXY=1）只在 Linux 的会话边界里起作用：边界没有自己的网络，只放行允许的主机、别的回 403。这一半由权限泳道在 Linux 容器里的测试覆盖（tools/egress_proxy*_test.go）；试用实例在 macOS 上没有边界，这里只验关着时不变。");
}, {
  timeout: 60000,
  skip: async () => (!repo("tools/egress_proxy.go") ? "等 core-permissions 的出网代理（bda7b3a1…00ceeda5）合进来" : ""),
});

// ---------------------------------------------------------------------------
// Conversations from before a change: a real one, its steps rewritten.

/**
 * A conversation (`sid`, just made) whose steps are rewritten in its
 * transcript: the scripted model runs the eight-step "分步检查" through the
 * API; then, with the back
 * end stopped (backend.sh), the first calls and their results are replaced by
 * `steps` ({ name, input, text, details }; text and details may be functions
 * of the call's id) and the back end is started again.
 * Every line keeps the server's own shape. `beside(file, ids)` may write
 * files next to the transcript while the back end is down.
 */
async function planted(t, sid, prompt, steps, beside) {
  const { inst } = t;
  const file = transcript(inst, sid);
  await api(inst, "POST", `/api/sessions/${sid}/messages`, { prompt });
  await t.until("分步检查跑完", async () => !(await look(inst, sid)).active && fs.readFileSync(file, "utf8").includes("八步都做完了"), 30000);
  // Its title and follow-up chips are written just after the run.
  await sleep(1200);
  const backend = path.join(__dirname, "..", "backend.sh");
  execFileSync(backend, [String(inst.base), inst.work, "stop"], { stdio: "ignore" });
  try {
    const list = entries(file);
    const calls = toolUses(list);
    steps.forEach((step, i) => {
      const call = calls[i];
      const result = list.flatMap((e) => (e.message && e.message.role === "user" && e.message.content) || []).find((c) => c && c.type === "tool_result" && c.tool_use_id === call.id);
      call.name = step.name;
      call.input = step.input;
      const of = (value) => (typeof value === "function" ? value(call.id) : value);
      result.text = of(step.text);
      delete result.source;
      const details = of(step.details);
      if (details) result.details = details; else delete result.details;
    });
    fs.writeFileSync(file, list.map((e) => JSON.stringify(e)).join("\n") + "\n");
    if (beside) beside(file, calls.map((c) => c.id));
  } finally {
    execFileSync(backend, [String(inst.base), inst.work, "start"], { stdio: "ignore" });
  }
}

// The question the old request_user_input_async asked, and the answer kept
// beside the transcript (web/user_input_store.go), as a conversation from
// before the merge has them.
const QUESTION = {
  id: "report_lang", header: "语言", question: "报告用哪种语言写？", multi_select: false,
  options: [{ label: "中文", description: "给团队内部看" }, { label: "英文", description: "发给合作方" }],
};
const ticket = (callId) => ({ request_id: `e2e-q-${callId}`, call_id: callId, status: "pending", questions: [QUESTION] });
const OLD_STEPS = [
  { name: "shell_tasks", input: {}, text: "job_e2e1  npm run dev  正在运行（12 秒）" },
  { name: "shell_output", input: { task_id: "job_e2e1" }, text: "VITE v5.4.0  ready in 312 ms\n  ➜  Local:   http://localhost:5173/" },
  { name: "shell_stop", input: { task_id: "job_e2e1" }, text: "已停止 job_e2e1（npm run dev）" },
  { name: "docs_pdf-text", input: { path: "docs/report.pdf", pages: "1-2" }, text: "[第 1 页]\n2026 年度报告\n\n[第 2 页]\n一、总体情况" },
  { name: "docs_xlsx-sheet", input: { path: "data/sales.xlsx", sheet: "Q3" }, text: "month,amount\n2026-07,120\n2026-08,135" },
  {
    // It answered at once with its ticket; the answer came later, kept beside the transcript.
    name: "request_user_input_async", input: { questions: [QUESTION] },
    text: (callId) => JSON.stringify({ ...ticket(callId), waiting_for_user: true }),
    details: (callId) => ({ ...ticket(callId), async: true, answers: null }),
  },
  // The merged tools, as a conversation started today calls them.
  { name: "shell_task", input: { action: "output", task_id: "job_e2e1" }, text: "VITE v5.4.0  ready in 312 ms" },
  { name: "docs_read", input: { action: "pdf-info", path: "docs/report.pdf" }, text: "共 12 页\n目录：一、总体情况；二、分项" },
];
function answered(file, ids) {
  const callId = ids[5];
  const now = Date.now();
  fs.writeFileSync(`${file}.user-inputs.json`, JSON.stringify({
    version: 1,
    records: [{
      request: { request_id: `e2e-q-${callId}`, call_id: callId, revision: 1, questions: [QUESTION], deadline: 0, async: true },
      status: "delivered", answers: { report_lang: ["中文"] }, inbox_id: `user-input-answer-e2e-q-${callId}`,
      created_at: now - 60000, answered_at: now - 30000, delivered_at: now - 29000,
    }],
  }), { mode: 0o600 });
}

test("old-tools", "合并前的工具名（异步提问、七个 docs 工具、三个后台命令工具）在旧会话里照常显示，合并后的也一样", async (t) => {
  const { page, inst } = t;
  // A conversation with docs calls came from an Agent with the docs skill:
  // its tool catalog is where the docs tools' names come from.
  const skills = (await api(inst, "GET", "/api/manage/skills")).skills || [];
  const office = skills.find((skill) => skill.name === "office");
  t.must(office, "技能列表里有办公文档（office）");
  const agent = await tempAgent(t, { name: "走查旧会话", skills: [office.id] });
  const sid = await agent.session();
  await planted(t, sid, "分步检查（旧会话）", OLD_STEPS, answered);
  await openChat(t, agent.chat(sid));
  await t.until("旧会话打开", async () => /八步都做完了/.test(await mainText(page)), 15000);
  await expandRuns(page);
  await sleep(500);
  const text = (await mainText(page)).replace(/\s+/g, " ");
  const want = [
    ["查看后台命令", /查看后台命令/],
    ["读取后台输出 job_e2e1", /读取后台输出 ?job_e2e1/],
    ["停止后台命令 job_e2e1", /停止后台命令 ?job_e2e1/],
    // A skill's tool also names its skill between the two.
    ["PDF 正文取段 docs/report.pdf", /PDF 正文取段 (?:\S+ )?docs\/report\.pdf/],
    ["Excel 取表 data/sales.xlsx", /Excel 取表 (?:\S+ )?data\/sales\.xlsx/],
  ];
  const missing = want.filter(([, re]) => !re.test(text)).map(([label]) => label);
  t.check(!missing.length, `旧名字的每一步都写成中文名加对象${missing.length ? "，缺：" + missing.join("、") : ""}`);
  t.check(/你的选择/.test(text) && /中文/.test(text), "旧的异步提问照常显示成“你的选择 · 中文”");
  // shell_task with action "output" reads like the old shell_output.
  const outputs = (text.match(/读取后台输出 ?job_e2e1/g) || []).length;
  t.check(outputs >= 2 && /PDF \/ Word \/ Excel 解析 (?:\S+ )?docs\/report\.pdf/.test(text), `合并后的 shell_task、docs_read 也写成中文名加对象（“读取后台输出”${outputs} 处）`);
  const raw = ["shell_tasks", "shell_output", "shell_stop", "shell_task", "request_user_input", "docs_pdf-text", "docs_xlsx-sheet", "docs_read"].filter((n) => text.includes(n));
  t.check(!raw.length, `对话里没有露出工具的原名${raw.length ? "：" + raw.join("、") : ""}`);
  const odd = text.match(/未知工具|参数格式错误|未完成|失败/g) || [];
  t.check(!odd.length, `没有一步显示成未知工具、参数错误、未完成或失败${odd.length ? "：" + [...new Set(odd)].join("、") : ""}`);
  t.check(!/ office /.test(text) && /办公文档/.test(text), "docs 的步骤上写的技能名是“办公文档”，不是内部名 office");
}, { serial: true, timeout: 90000 });

// A background command reaching its end is a note the host writes into the
// conversation for the model (web/shell_job_notifications.go): twenty lines of
// instructions, the task's id, the host's absolute path. The conversation
// shows one line for it; the note is behind "技术详情".
const NOTE_WORDS = ["task-notification", "SYSTEM NOTIFICATION", "NOT USER INPUT", "managed background Bash", "Use shell_task", "Working directory", "untrusted data"];
async function noteLine(t, sid, said) {
  const { page, inst } = t;
  await t.until("模型接着答", async () => {
    if (await visible(L.gateAllow(page))) { await sleep(600); await L.gateAllow(page).click().catch(() => {}); return false; }
    return !(await look(inst, sid)).active && said.test(await mainText(page));
  }, 60000, 400);
  await sleep(600);
  const noted = entries(transcript(inst, sid)).filter((e) => e.message && e.message.role === "user" && JSON.stringify(e.message.content).includes("<task-notification>"));
  t.must(noted.length === 1 && noted[0].message.steering, `会话记录里有一条内核写给模型的通知，标成了运行中的补充（${noted.length} 条）`);
  const sent = JSON.stringify(noted[0].message.content);
  t.check(/SYSTEM NOTIFICATION - NOT USER INPUT/.test(sent) && /Working directory/.test(sent) && /Exit code: 0/.test(sent), "发给模型的那条通知没有变：说明、工作目录、退出码都在");
  const text = (await mainText(page)).replace(/\s+/g, " ");
  const line = page.locator('[data-testid="host-notice"]');
  t.must((await line.count()) === 1, `对话里有一行通知（${await line.count()} 行）`);
  const shown = (await line.first().innerText()).replace(/\s+/g, " ").trim();
  t.check(/^后台命令跑完了 · sleep \d && echo done · 退出码 0 查看 技术详情$/.test(shown), `这一行写的是“后台命令跑完了 · 命令 · 退出码 0”，后面是“查看”和“技术详情”（${shown}）`);
  const leaked = NOTE_WORDS.filter((word) => text.includes(word));
  t.check(!leaked.length, `对话里没有露出写给模型的通知原文${leaked.length ? "：" + leaked.join("、") : ""}`);
  t.check(!text.includes(inst.work) && !/\/(?:Users|private|home|tmp)\//.test(text), "对话里没有绝对路径");
  t.check(!/shell_[0-9a-f]{32}|shell-job:/.test(text), "对话里没有后台命令的任务编号");
  t.check(!/补充 · 已纳入本次处理/.test(text), "它不写成“补充 · 已纳入本次处理”：那是人自己追加的话");
  return line.first();
}

test("bg-ended", "后台命令跑完：对话里只有一行“后台命令跑完了 · 命令 · 退出码 0”，写给模型的通知原文、绝对路径、任务编号都在“技术详情”里；“查看”打开任务面板里的这条命令", async (t) => {
  const { page } = t;
  await openChat(t);
  await freshSession(t);
  const sid = await send(t, "后台命令很快跑完");
  const line = await noteLine(t, sid, /后台那条命令跑完了/);
  t.step("技术详情");
  const toggle = line.getByRole("button", { name: "技术详情" });
  t.check((await toggle.getAttribute("aria-expanded")) === "false", "“技术详情”默认收着");
  await toggle.focus();
  await page.keyboard.press("Enter");
  await t.until("原文展开", async () => /SYSTEM NOTIFICATION - NOT USER INPUT/.test(await line.innerText()), 5000)
    .then(() => t.check(true, "键盘打开“技术详情”，看得到通知的原文"), () => t.check(false, "键盘打开“技术详情”，看得到通知的原文"));
  t.check((await toggle.getAttribute("aria-expanded")) === "true", "按钮报告已展开");
  t.step("查看");
  const view = line.getByRole("button", { name: "在任务面板里查看这条命令" });
  t.must(await visible(view), "这一行有“查看”");
  await view.click();
  const focused = async () => page.evaluate(() => {
    const row = document.activeElement && document.activeElement.closest("[data-command-id]");
    return row ? { id: row.getAttribute("data-command-id"), expanded: document.activeElement.getAttribute("aria-expanded") } : null;
  });
  await t.until("任务面板打开在这条命令上", async () => !!(await focused()), 10000)
    .then(() => t.check(true, "“查看”打开任务面板，焦点在这条命令上"), () => t.check(false, "“查看”打开任务面板，焦点在这条命令上"));
  const at = await focused();
  t.check(!!at && /^shell_[0-9a-f]+$/.test(at.id || "") && at.expanded === "true", `面板里这条命令已展开（${JSON.stringify(at)}）`);
  t.check(/sleep 2 && echo done/.test(await page.locator(`[data-command-id="${at && at.id}"]`).innerText().catch(() => "")), "面板里的这一条就是这条命令");
  await page.keyboard.press("Escape");
  t.step("刷新");
  await page.reload({ waitUntil: "load" });
  await t.until("会话重新打开", async () => /后台那条命令跑完了/.test(await mainText(page)), 15000);
  const again = (await page.locator('[data-testid="host-notice"]').first().innerText().catch(() => "")).replace(/\s+/g, " ").trim();
  t.check(/^后台命令跑完了 · sleep 2 && echo done · 退出码 0 查看 技术详情$/.test(again), `刷新后还是这一行，详情收着（${again}）`);
}, { timeout: 120000 });

test("bg-ended-midway", "后台命令在模型还在干活时跑完：通知并进这一轮，对话里同样只有一行", async (t) => {
  await openChat(t);
  await freshSession(t);
  const sid = await send(t, "后台命令中途跑完");
  await noteLine(t, sid, /后台那条命令跑完了/);
}, { timeout: 120000 });

test("undo-new-files", "写了新文件的一轮也能“撤销这一轮的改动”：新建的文件删掉，变更卡上写“已撤销”；刷新后照旧，“恢复”给一次，下一轮开始后就没有了（清单 19）", async (t) => {
  const { page, inst } = t;
  const agent = await tempAgent(t, { name: "走查撤销" });
  const sid = await agent.session();
  await openChat(t, agent.chat(sid));
  const folder = path.join(inst.work, "workspace", "agents", agent.id);
  await send(t, "写几个文件");
  await runThrough(t, sid, (text) => /已编辑 \d+ 个文件/.test(text), 60000);
  const made = fs.existsSync(path.join(folder, "notes")) ? fs.readdirSync(path.join(folder, "notes")).filter((name) => /^plan-\d+\.md$/.test(name)) : [];
  t.must(made.length === 1 && fs.existsSync(path.join(folder, "Makefile")), `这一轮新建了 notes/${made[0] || "?"} 和 Makefile`);
  // Written after the turn began, outside it — another Agent's folder, say.
  // The conversation's checkpoints cover the whole workspace; taking the turn
  // back must leave this alone.
  const elsewhere = path.join(inst.work, "workspace", `e2e-elsewhere-${agent.id}.txt`);
  fs.writeFileSync(elsewhere, "someone else's\n");
  t.after(() => fs.rmSync(elsewhere, { force: true }));
  // The turn's change card (TurnChangeCard.vue, cf6861b4): how many files, the
  // files, 撤销 and 查看变更; after an undo, 已撤销 and 恢复 in their place.
  const card = L.main(page).getByRole("region", { name: "已编辑 2 个文件", exact: true });
  const undo = card.getByRole("button", { name: "撤销这一轮的改动", exact: true });
  const redo = card.getByRole("button", { name: "恢复", exact: true });
  const undone = card.getByText("已撤销", { exact: true });
  await t.until("变更卡上有“撤销”", () => visible(undo), 10000);
  t.check((await card.getByRole("button", { name: "查看变更", exact: true }).getAttribute("aria-expanded")) === "false", "卡片先只列文件，差异收着");
  t.check((await card.getByRole("listitem").count()) === 2, "卡片上列着这一轮的两个文件");
  t.check(!(await visible(undone)) && !(await visible(redo)), "还没撤销时不写“已撤销”，也没有“恢复”");
  await undo.click();
  const dialog = page.getByRole("dialog").filter({ hasText: "撤销这一轮的改动" });
  await t.until("确认框", async () => visible(dialog), 5000);
  await dialog.getByRole("button", { name: "撤销改动" }).click();
  await t.until("撤销完成", () => visible(undone), 15000)
    .then(() => t.check(true, "卡片上写“已撤销”"), () => t.check(false, "卡片上写“已撤销”"));
  t.check(!(await visible(undo)), "撤销以后没有“撤销”了");
  t.check(!fs.existsSync(path.join(folder, "notes", made[0])) && !fs.existsSync(path.join(folder, "Makefile")), "这一轮新建的两个文件都删掉了");
  t.check(fs.existsSync(elsewhere), "这一轮以外、之后写的文件还在（工作区别处的不跟着撤）");
  t.check(/写几个文件/.test(await mainText(page)), "对话还在");

  // Walkthrough 19: remembered after a reload, and put back once.
  t.check(await visible(redo), "“已撤销”旁边有“恢复”");
  const afterReload = async (when, wantRedo) => {
    await page.reload({ waitUntil: "load" });
    await t.until(`${when}刷新后卡片画出来`, async () => visible(undone), 15000).catch(() => {});
    t.check(await visible(undone), `${when}刷新后还写“已撤销”`);
    t.check((await visible(redo)) === wantRedo, `${when}刷新后${wantRedo ? "“恢复”还在" : "没有“恢复”"}`);
  };
  await afterReload("撤销后", true);
  await redo.click();
  await t.until("恢复完成", async () => visible(undo), 15000)
    .then(() => t.check(true, "点“恢复”后卡片又给“撤销”"), () => t.check(false, "点“恢复”后卡片又给“撤销”"));
  t.check(fs.existsSync(path.join(folder, "notes", made[0])) && fs.existsSync(path.join(folder, "Makefile")), "两个文件都回来了");
  t.check(fs.existsSync(elsewhere), "恢复也不碰这一轮以外的文件");
  t.check(!(await visible(redo)) && !(await visible(undone)), "恢复以后既没有“已撤销”也没有“恢复”");

  // Taken back again, then the next turn: still taken back, nothing to put back.
  await undo.click();
  await t.until("确认框", async () => visible(dialog), 5000);
  await dialog.getByRole("button", { name: "撤销改动" }).click();
  await t.until("再次撤销完成", async () => visible(redo), 15000);
  await send(t, "你好");
  await idle(t, 30000);
  await t.until("下一轮开始后“恢复”收起", async () => !(await visible(redo)), 10000)
    .then(() => t.check(true, "下一轮开始后没有“恢复”"), () => t.check(false, "下一轮开始后没有“恢复”"));
  t.check(await visible(undone), "下一轮之后第一张卡片仍写“已撤销”");
  t.check(!(await visible(undo)), "下一轮之后第一张卡片也不再给“撤销”");
  await afterReload("下一轮之后", false);
  const kinds = entries(transcript(inst, sid)).filter((e) => e.type === "undo").map((e) => (e.undo && e.undo.restored ? "恢复" : "撤销"));
  t.check(kinds.join(",") === "撤销,恢复,撤销", `会话记录里记着撤销、恢复、撤销（${kinds.join(",") || "没有"}）`);
}, { timeout: 150000 });

test("unattended-steps", "无人在场的运行：确认卡到点被拒，回答上面写明“有 N 步因为没有人确认被拒绝”，刷新后照旧（core-finish 5eb8698e）", async (t) => {
  const { page, inst } = t;
  // The server started the way a scheduled task's run is: nobody to confirm,
  // and a card that expires in two seconds instead of five minutes.
  const flags = path.join(inst.work, "backend-flags");
  const backend = path.join(__dirname, "..", "backend.sh");
  const restart = async () => {
    await page.goto("about:blank").catch(() => {}); // no page asks a stopped server
    execFileSync(backend, [String(inst.base), inst.work, "restart"], { stdio: "ignore" });
    await t.until("后端回来", () => api(inst, "GET", "/api/sessions").then(() => true, () => false), 20000, 300);
  };
  t.after(async () => { if (fs.existsSync(flags)) { fs.rmSync(flags, { force: true }); await restart(); } });
  fs.writeFileSync(flags, "-unattended\n-gate-timeout\n2s\n");
  await restart();
  // An Agent of its own, at its default level: the sample Agent's level is
  // whatever the cases before this one left it at ("不用问" asks nothing).
  const listed = await api(inst, "GET", "/api/manage/agents");
  const sample = (Array.isArray(listed) ? listed : listed.agents || listed.items || []).find((a) => a.id === inst.agentId) || {};
  const agent = await tempAgent(t, { name: "走查无人确认", ...(sample.tools ? { tools: sample.tools } : {}) });
  const sid = await agent.session();
  await openChat(t, agent.chat(sid));
  await send(t, "无人确认的命令");
  await idle(t, 60000);
  const line = L.main(page).getByTestId("unconfirmed-steps");
  const said = async () => (await line.innerText().catch(() => "")).replace(/\s+/g, " ").trim();
  await t.until("回答上面的那一行", async () => visible(line), 10000).catch(() => {});
  t.check((await said()) === "有 2 步因为没有人确认被拒绝", `回答上面写着“有 2 步因为没有人确认被拒绝”（${(await said()) || "没有"}）`);
  t.check(await page.evaluate(() => {
    const note = document.querySelector('[data-testid="unconfirmed-steps"]');
    const answer = note && note.parentElement && note.parentElement.querySelector(".answer");
    return !!(note && answer && (note.compareDocumentPosition(answer) & Node.DOCUMENT_POSITION_FOLLOWING));
  }), "这一行在回答的上面");
  t.check(/已经打包并安装好了/.test(await mainText(page)), "回答本身照常画出来");
  const snap = (await api(inst, "GET", `/api/sessions/${encodeURIComponent(sid)}?view=lite`)).snapshot || {};
  t.check(snap.run && snap.run.unconfirmed === 2, `运行信息里记着 2 步没人确认（${JSON.stringify(snap.run && snap.run.unconfirmed)}）`);
  await page.reload({ waitUntil: "load" });
  await t.until("刷新后", async () => visible(line), 15000).catch(() => {});
  t.check((await said()) === "有 2 步因为没有人确认被拒绝", `刷新后照旧（${(await said()) || "没有"}）`);
}, { timeout: 120000, serial: true });

test("share-revoke", "分享对话框里列出这场对话现有的分享，能“停止分享”：先问一句，停了以后链接打不开（core-review 的接口）", async (t) => {
  const { page, inst } = t;
  await openChat(t);
  await freshSession(t);
  const sid = await send(t, "你好");
  await idle(t, 30000);
  const share = L.main(page).getByRole("button", { name: "分享", exact: true }).last();
  await share.click();
  // By its title: the list goes once its only share is stopped.
  const dialog = page.getByRole("dialog").filter({ hasText: "分享回答" });
  await t.until("分享对话框带着这场对话的分享", () => visible(dialog.getByTestId("share-list")), 10000);
  const rows = dialog.locator("[data-share-id]");
  t.check((await rows.count()) === 1, `列出这场对话的 1 个分享（${await rows.count()} 个）`);
  const id = await rows.first().getAttribute("data-share-id");
  t.check(/刚生成/.test(await rows.first().innerText()), "刚生成的那个写着“刚生成”");
  t.check(/直到你停止分享/.test(await dialog.innerText()), "说明写着链接有效到停止分享为止");
  t.check((await api(inst, "GET", `/api/share/${id}`).then(() => true, () => false)), "停之前链接打得开");

  t.step("停止分享");
  // By key: the only row's button, Enter.
  await dialog.getByTestId("share-stop").focus();
  await page.keyboard.press("Enter");
  const confirm = page.getByRole("dialog").filter({ hasText: "停止分享这个链接？" });
  await t.until("先问一句", () => visible(confirm), 5000);
  await confirm.getByRole("button", { name: "停止分享", exact: true }).click();
  await t.until("这一行没了", async () => (await rows.count()) === 0, 8000)
    .then(() => t.check(true, "停了以后列表里没有它"), () => t.check(false, "停了以后列表里没有它"));
  t.check(await visible(dialog.getByTestId("share-current-stopped")), "对话框写着“这个链接已停止分享”，不再给链接");
  // The last row went with the list: focus stays in the dialog, on its close button, not on the page under it.
  const focusAt = () => page.evaluate(() => {
    const el = document.activeElement;
    if (!el || el === document.body) return "body";
    return el.matches(".el-dialog__headerbtn") && el.closest(".el-dialog")?.textContent?.includes("分享回答") ? "close" : el.getAttribute("data-testid") || el.className || el.tagName;
  });
  await sleep(600); // the confirm box's own focus hand-back runs as it fades
  const at = await focusAt();
  t.check(at === "close", `停掉唯一的分享后，焦点在对话框的关闭按钮上（在 ${at}）（e2e-smoke 复走 N10）`);
  await page.keyboard.press("Enter");
  await t.until("对话框关上", async () => !(await visible(dialog)), 5000)
    .then(() => t.check(true, "在关闭按钮上按回车，对话框关上"), () => t.check(false, "在关闭按钮上按回车，对话框关上"));
  t.check(!(await api(inst, "GET", `/api/share/${id}`).then(() => true, () => false)), "链接打不开了，和不存在的一样");
  t.check(((await api(inst, "GET", `/api/sessions/${encodeURIComponent(sid)}/shares`)).shares || []).length === 0, "这场对话没有分享了");
}, {
  timeout: 90000,
  skip: async () => (!repo("web/share.go").includes("handleShareRevoke") ? "等 core-review 的分享收回（fd7b4a38）合进来" : ""),
});

test("return-recap", "回来时的一行回顾：人不在时跑完的一轮，回来后输入框上方写一行“你不在时 …”，只给一次（对照文档 1.6；内核一半是 core-context 的）", async (t) => {
  const { page, inst } = t;
  // Written at the run's end instead of three minutes after the page left (web/recap.go).
  const flags = path.join(inst.work, "backend-flags");
  const backend = path.join(__dirname, "..", "backend.sh");
  const restart = async () => {
    await page.goto("about:blank").catch(() => {}); // no page asks a stopped server
    execFileSync(backend, [String(inst.base), inst.work, "restart"], { stdio: "ignore" });
    await t.until("后端回来", () => api(inst, "GET", "/api/sessions").then(() => true, () => false), 20000, 300);
  };
  t.after(async () => { if (fs.existsSync(flags)) { fs.rmSync(flags, { force: true }); await restart(); } });
  fs.writeFileSync(flags, "POGO_RECAP_AWAY_AFTER=0\n");
  await restart();
  await openChat(t);
  await freshSession(t);
  const sid = await send(t, "演示回顾");
  const chat = page.url();
  // Leave before it answers: nobody is watching when the run ends.
  await sleep(800);
  await page.goto("about:blank");
  await t.until("那一轮跑完、回顾写好", async () => {
    const snap = (await api(inst, "GET", `/api/sessions/${encodeURIComponent(sid)}?view=lite`)).snapshot || {};
    return !(snap.live && snap.live.active) && !!(snap.recap && snap.recap.text);
  }, 30000, 500);

  t.step("回来");
  await page.goto(chat);
  const line = page.getByTestId("return-recap");
  await t.until("输入框上方那一行", () => visible(line), 15000).catch(() => {});
  const said = (await line.innerText().catch(() => "")).replace(/\s+/g, " ").trim();
  t.check(/^你不在时 看了工作区：5 个目录、23 个文件/.test(said), `输入框上方写着“你不在时 …”（${said || "没有"}）`);
  await t.until("服务端记成已读", async () => !(((await api(inst, "GET", `/api/sessions/${encodeURIComponent(sid)}?view=lite`)).snapshot || {}).recap), 5000)
    .then(() => t.check(true, "显示的同时告诉服务端读过了"), () => t.check(false, "显示的同时告诉服务端读过了"));
  // By key: on the × and Enter. The × goes with the line; focus must not go with it to the page.
  await line.getByTestId("return-recap-close").focus();
  await page.keyboard.press("Enter");
  await t.until("那一行收起", async () => !(await visible(line)), 3000).catch(() => {});
  t.check(!(await visible(line)), "在 × 上按回车收起");
  const box = await composer(page);
  await t.until("焦点回到输入框", () => box.evaluate((el) => el === document.activeElement || el.contains(document.activeElement)), 3000)
    .then(() => t.check(true, "收起后焦点回到输入框（e2e-smoke 复走 N5）"),
      async () => t.check(false, `收起后焦点回到输入框（在 ${await page.evaluate(() => (document.activeElement && (document.activeElement.getAttribute("data-testid") || document.activeElement.tagName)) || "")}）`));
  await page.reload({ waitUntil: "load" });
  await t.until("会话重新打开", async () => /演示回顾/.test(await mainText(page)), 15000).catch(() => {});
  t.check(!(await visible(line)), "刷新后不再显示：只给一次");
}, {
  timeout: 120000, serial: true,
  skip: async () => (!repo("web/recap.go") ? "等 core-context 的回顾（4880ea8f）合进来" : ""),
});

test("resume-at-limit", "用量额度用完：失败卡上写“额度用完，HH:MM 自动继续”带“取消”；取消了就不再继续；不取消到点自己接着做完，写成“重试了这一轮”（core-finish 9ea4ad7b 的页面一半）", async (t) => {
  const { page, inst } = t;
  const runOf = async (sid) => ((await api(inst, "GET", `/api/sessions/${encodeURIComponent(sid)}?view=lite`)).snapshot || {}).run || {};

  t.step("取消");
  await openChat(t);
  await freshSession(t);
  const first = await send(t, "演示额度用完 一小时后");
  const card = L.main(page).getByTestId("run-failed");
  const line = L.main(page).getByTestId("run-resume");
  await t.until("失败卡和自动继续那一行", async () => (await visible(card)) && (await visible(line)), 20000).catch(() => {});
  const said = (await line.innerText().catch(() => "")).replace(/\s+/g, " ").trim();
  // An hour on from after 23:00 is tomorrow, said with its date (RunNotice: the clock alone only for today).
  t.check(/^额度用完，(?:\d{4}\s?年\s?\d{1,2}\s?月\s?\d{1,2}\s?日\s)?\d{1,2}:\d{2} 自动继续 取消$/.test(said), `写着“额度用完，HH:MM 自动继续”（过了午夜带日期）和“取消”（${said || "没有"}）`);
  t.check(/用量额度用完了/.test(await card.innerText().catch(() => "")), "卡上说清是用量额度用完");
  t.check(!!(await runOf(first)).resume, "服务端登记了到点继续");
  await line.getByTestId("run-resume-cancel").click();
  await t.until("取消以后那一行没了", async () => !(await visible(line)), 8000)
    .then(() => t.check(true, "点“取消”后那一行没了"), () => t.check(false, "点“取消”后那一行没了"));
  t.check(!(await runOf(first)).resume, "服务端不再登记");
  t.check(await visible(card.getByTestId("run-retry-button")), "卡上还能自己点“重试”");

  t.step("到点接着做");
  await freshSession(t);
  const second = await send(t, "演示额度用完 几秒后");
  await t.until("自动继续那一行", () => visible(line), 20000).catch(() => {});
  t.check(await visible(line), "又写着到点自动继续");
  await t.until("到点自己接着做完", async () => /额度恢复了，接着做完了。/.test(await mainText(page)), 30000, 500)
    .then(() => t.check(true, "到点自己发了“继续”，做完了"), () => t.check(false, "到点自己发了“继续”，做完了"));
  t.check((await page.locator('[data-testid="ask-retry"]').count()) === 1, "接着做的那一轮写成“重试了这一轮”");
  t.check(!(await visible(card)), "失败卡收起了");
  t.check(!(await runOf(second)).resume, "做完以后没有登记了");
}, { timeout: 120000 });

test("resume-fallback", "用量额度用完、Agent 配了备用模型：马上换过去接着做，进度行写“额度用完，已换到备用模型 X 接着做”，中间不闪失败卡（core-finish 9ea4ad7b 的页面一半）", async (t) => {
  const { page } = t;
  const agent = await tempAgent(t, { name: "走查备用模型", model: "demo-model", models: ["demo-model", "demo-fast"], fallback_model: "demo-fast" });
  const sid = await agent.session();
  await openChat(t, agent.chat(sid));
  // Page-wide: the note and the card are each one of a kind on the page.
  const failed = page.getByTestId("run-failed");
  let cardSeen = false;
  const watch = setInterval(() => { visible(failed).then((v) => { if (v) cardSeen = true; }, () => {}); }, 100);
  t.after(() => clearInterval(watch));
  // The note lives only as long as the backup model's run, which the demo
  // model finishes in moments: seeing it and then reading it is two steps, and
  // on a busy machine it can be gone in between (the full run of 856c6674 read
  // "" with the backup answer already on the page). An observer in the page
  // keeps the first text it shows, so the check reads what was on screen.
  await page.evaluate(() => {
    window.__fallbackSaid = "";
    new MutationObserver(() => {
      const text = document.querySelector('[data-testid="live-fallback"]')?.textContent?.trim();
      if (text && !window.__fallbackSaid) window.__fallbackSaid = text;
    }).observe(document.body, { childList: true, subtree: true, characterData: true });
  });
  await send(t, "演示额度用完 换备用");
  const note = page.getByTestId("live-fallback");
  await t.until("进度行上的说明", () => page.evaluate(() => !!window.__fallbackSaid), 15000).catch(() => {});
  const said = await page.evaluate(() => window.__fallbackSaid || "");
  t.check(said === "额度用完，已换到备用模型 demo-fast 接着做", `进度行写着换到了备用模型（${said || "没有"}）`);
  await t.until("备用模型接着做完", async () => /换到备用模型，接着做完了。/.test(await mainText(page)), 20000, 300)
    .then(() => t.check(true, "备用模型接着做完了"), () => t.check(false, "备用模型接着做完了"));
  clearInterval(watch);
  // The last words are on the page a moment before the run is over.
  await t.until("那句说明收起", async () => !(await visible(note)), 5000).catch(() => {});
  t.check(!(await visible(note)), "做完以后那句说明收起");
  t.check(!cardSeen, "换模型的那一下没有闪出失败卡");
}, { timeout: 90000 });

/** A goal dialog's field: Element puts the test id on the input itself. */
const goalField = (dialog, id) => dialog.locator(`input[data-testid="${id}"], textarea[data-testid="${id}"], [data-testid="${id}"] input, [data-testid="${id}"] textarea`).first();
const goalSaid = async (bar) => (await bar.innerText().catch(() => "")).replace(/\s+/g, " ").trim();

test("goal-mode", "目标：从＋菜单设定（输入框里的字带进完成条件），一轮一轮做到达成：进度条写第几轮、花了多少；第二轮开头一道“第 2 轮 · 目标还没达成，接着做 · 还差：…”；达成后写依据；“收起”（对照文档第 8 项）", async (t) => {
  const { page, inst } = t;
  const agent = await tempAgent(t, { name: "走查目标" });
  const sid = await agent.session();
  await openChat(t, agent.chat(sid));
  const box = await composer(page);
  await box.click();
  await box.fill("演示目标：写好 notes/goal-step2.md");

  t.step("＋菜单");
  const plus = page.locator('[data-testid="attach-add"]').first();
  await plus.focus();
  await page.keyboard.press("Enter");
  await t.until("菜单打开", () => page.evaluate(() => !!document.activeElement?.closest('[role="menu"]')), 3000);
  const focused = () => page.evaluate(() => document.activeElement?.textContent || "");
  for (let i = 0; i < 16 && !/设定目标/.test(await focused()); i += 1) await page.keyboard.press("ArrowDown");
  t.check(/设定目标/.test(await focused()), "方向键走到“设定目标”");
  await page.keyboard.press("Enter");
  const dialog = page.getByTestId("goal-dialog");
  await t.until("设目标的对话框", () => visible(dialog), 5000);
  const condition = goalField(dialog, "goal-condition");
  t.check((await condition.inputValue()) === "演示目标：写好 notes/goal-step2.md", "输入框里的字带进了完成条件");
  await t.until("焦点在完成条件上", () => condition.evaluate((el) => document.activeElement === el), 3000)
    .then(() => t.check(true, "焦点落在完成条件上"), () => t.check(false, "焦点落在完成条件上"));
  t.check((await goalField(dialog, "goal-rounds").inputValue()) === "5", "轮数预算先填着 5");
  await dialog.getByTestId("goal-submit").click();

  t.step("一轮一轮");
  const bar = page.getByTestId("goal-bar");
  await t.until("进度条", () => visible(bar), 10000);
  t.check(/^目标 演示目标：写好 notes\/goal-step2\.md 进行中 · 第 [12]\/5 轮 · \S+ token/.test(await goalSaid(bar)), `进度条写目标、进行中、第几轮、花了多少（${await goalSaid(bar)}）`);
  t.check(!(await (await composer(page)).innerText().catch(() => "x")).trim() || !(await (await composer(page)).inputValue().catch(() => "x")).trim(), "完成条件发出去以后输入框空了");
  await t.until("目标达成", async () => (await bar.getAttribute("data-state")) === "met", 45000, 400)
    .then(() => t.check(true, "两轮以后达成"), () => t.check(false, "两轮以后达成"));
  const said = await goalSaid(bar);
  t.check(/已达成 · 第 2\/5 轮/.test(said), `写着已达成、用了 2 轮（${said}）`);
  t.check(/依据：notes\/goal-step2\.md 已经写好/.test(said), "写着评判的依据");
  const round = page.getByTestId("goal-round");
  t.check((await round.count()) === 1, `对话里有一道“第 2 轮”的线（${await round.count()} 道）`);
  const roundSaid = (await round.first().innerText().catch(() => "")).replace(/\s+/g, " ").trim();
  t.check(/第 2 轮 · 目标还没达成，接着做/.test(roundSaid) && /还差：还没有写 notes\/goal-step2\.md/.test(roundSaid), `那道线写着第几轮和还差什么（${roundSaid}）`);
  t.check(!/Goal not met yet|What the evidence/.test(await mainText(page)), "写给模型的续跑原文不露出");
  const notes = entries(transcript(inst, sid)).filter((e) => e.message && e.message.role === "user" && JSON.stringify(e.message.content).includes("Goal not met yet"));
  t.check(notes.length === 1, `模型收到了一条续跑消息（${notes.length} 条）`);
  const folder = path.join(inst.work, "workspace", "agents", agent.id);
  t.check(fs.existsSync(path.join(folder, "notes", "goal-step1.md")) && fs.existsSync(path.join(folder, "notes", "goal-step2.md")), "两轮各写了一个文件");

  t.step("收起");
  await bar.getByTestId("goal-clear").click();
  await t.until("进度条收起", async () => !(await visible(bar)), 8000)
    .then(() => t.check(true, "达成后点“收起”，进度条没了"), () => t.check(false, "达成后点“收起”，进度条没了"));
  t.check(!((await api(inst, "GET", `/api/sessions/${encodeURIComponent(sid)}?view=lite`)).snapshot || {}).goal, "服务端也没有目标了");
}, { timeout: 150000 });

test("goal-budget", "目标：从命令面板设定；没写条件、没填预算先说清楚；预算 2 轮用完写“预算用完了，还没达成”和还差什么、不给“继续”；“修改”加预算后“继续”接着做；“停止”先问一句（对照文档第 8 项）", async (t) => {
  const { page, inst } = t;
  const agent = await tempAgent(t, { name: "走查目标预算" });
  const sid = await agent.session();
  await openChat(t, agent.chat(sid));
  await page.keyboard.press("ControlOrMeta+k");
  const palette = page.getByRole("dialog", { name: "命令面板" });
  await t.until("命令面板打开", () => visible(palette), 5000);
  await page.keyboard.type("设定目标");
  await t.until("过滤出“设定目标”", () => visible(palette.getByText("设定目标")), 5000);
  await page.keyboard.press("Enter");
  const dialog = page.getByTestId("goal-dialog");
  await t.until("设目标的对话框", () => visible(dialog), 5000);

  t.step("先说清楚");
  const condition = goalField(dialog, "goal-condition"), rounds = goalField(dialog, "goal-rounds");
  await rounds.fill("");
  await dialog.getByTestId("goal-submit").click();
  const told = await dialog.innerText();
  t.check(/写下做到什么程度算完成/.test(told) && /至少填一项预算/.test(told), "没写条件、没填预算：说在各自下面，不发");
  t.check(!(await visible(page.getByTestId("goal-bar"))), "没有设上目标");
  await condition.fill("演示目标 预算：tests/ 下的测试全部通过");
  await rounds.fill("2");
  await condition.focus();
  await page.keyboard.press("ControlOrMeta+Enter");

  t.step("预算用完");
  const bar = page.getByTestId("goal-bar");
  await t.until("进度条", () => visible(bar), 10000);
  const spent = async () => (await bar.getAttribute("data-state")) === "paused" && (await bar.getAttribute("data-reason")) === "budget";
  await t.until("预算用完", spent, 45000, 400).then(() => t.check(true, "两轮以后预算用完"), () => t.check(false, "两轮以后预算用完"));
  let said = await goalSaid(bar);
  t.check(/预算用完了，还没达成 · 第 2\/2 轮/.test(said), `写着预算用完、第 2/2 轮（${said}）`);
  t.check(/还差：还没有跑测试/.test(said), "写着还差什么");
  t.check(!(await visible(bar.getByTestId("goal-resume"))), "预算用完：没有“继续”，要先修改");

  t.step("手机宽度");
  const wide = page.viewportSize();
  await page.setViewportSize({ width: 390, height: 844 });
  await sleep(300);
  const phone = await page.evaluate(() => {
    const bar = document.querySelector('[data-testid="goal-bar"]');
    const buttons = [...(bar ? bar.querySelectorAll("button") : [])].map((b) => b.getBoundingClientRect());
    return { overflow: document.documentElement.scrollWidth - window.innerWidth, shown: !!bar && bar.getBoundingClientRect().width > 0,
      right: bar ? bar.getBoundingClientRect().right : 0, short: buttons.filter((r) => r.height < 44).length, n: buttons.length };
  });
  t.check(phone.shown && phone.overflow <= 0 && phone.right <= 390, `390 宽：进度条在屏内，页面不横向滚动（${JSON.stringify(phone)}）`);
  t.check(phone.n > 0 && phone.short === 0, `390 宽：进度条的按钮都有 44 高（${phone.short}/${phone.n} 个不够）`);
  if (wide) await page.setViewportSize(wide);

  t.step("修改、继续");
  await bar.getByTestId("goal-edit").click();
  await t.until("修改目标的对话框", async () => (await visible(dialog)) && /修改目标/.test(await page.locator(".goal-dialog").innerText().catch(() => "")), 5000);
  t.check((await goalField(dialog, "goal-rounds").inputValue()) === "2", "修改时带着原来的预算");
  await goalField(dialog, "goal-rounds").fill("3");
  await dialog.getByTestId("goal-submit").click();
  await t.until("可以继续", () => visible(bar.getByTestId("goal-resume")), 8000)
    .then(() => t.check(true, "加了预算以后出现“继续”"), () => t.check(false, "加了预算以后出现“继续”"));
  await bar.getByTestId("goal-resume").click();
  await t.until("第 3 轮跑完又用完", async () => (await spent()) && /第 3\/3 轮/.test(await goalSaid(bar)), 30000, 400)
    .then(() => t.check(true, "继续跑了第 3 轮，再次用完预算"), () => t.check(false, "继续跑了第 3 轮，再次用完预算"));

  t.step("停止");
  await bar.getByTestId("goal-clear").click();
  const confirm = page.getByRole("dialog").filter({ hasText: "停止这个目标？" });
  await t.until("先问一句", () => visible(confirm), 5000);
  await confirm.getByRole("button", { name: "停止目标" }).click();
  await t.until("进度条收起", async () => !(await visible(bar)), 8000)
    .then(() => t.check(true, "停止后进度条没了"), () => t.check(false, "停止后进度条没了"));
  t.check(!((await api(inst, "GET", `/api/sessions/${encodeURIComponent(sid)}?view=lite`)).snapshot || {}).goal, "服务端也没有目标了");
}, { timeout: 150000 });

test("retry-line", "失败后点“重试”：对话里不多出一条“继续”的气泡，写成一行“重试了这一轮”；发给模型的还是“继续”，刷新后照旧", async (t) => {
  const { page, inst } = t;
  await openChat(t);
  await freshSession(t);
  const sid = await send(t, "演示服务商报错");
  await idle(t, 30000);
  const retry = L.main(page).getByRole("button", { name: "重试", exact: true });
  t.must(await visible(retry), "失败的卡片上有“重试”");
  const before = (await look(inst, sid)).count;
  await retry.click();
  // The retried turn runs the steps the first one never reached, a command among them.
  await t.until("重试的这一轮跑完", async () => {
    if (await visible(L.gateAllow(page))) { await sleep(600); await L.gateAllow(page).click().catch(() => {}); return false; }
    const now = await look(inst, sid);
    return !now.active && now.count >= before + 2;
  }, 60000, 400);
  await t.until("重试的那一行", async () => (await page.locator('[data-testid="ask-retry"]').count()) === 1, 10000);
  const check = async (when) => {
    const asks = (await L.main(page).locator(".ask").allInnerTexts()).map((s) => s.replace(/\s+/g, " ").trim());
    t.check(!asks.some((s) => /^继续/.test(s)), `${when}对话里没有一条“继续”的气泡（问题：${asks.join(" / ").slice(0, 120)}）`);
    const line = (await page.locator('[data-testid="ask-retry"]').first().innerText().catch(() => "")).trim();
    t.check(line === "重试了这一轮", `${when}写成一行“重试了这一轮”（${line || "没有"}）`);
  };
  await check("");
  // What a person (or the page for them) said: user-role lines with words, not the tool results stored in that role.
  const said = entries(transcript(inst, sid)).filter((e) => e.message && e.message.role === "user" && (e.message.content || []).some((c) => c && c.type === "text")).map((e) => e.message);
  const last = said[said.length - 1] || {};
  t.check(said.length === 2 && !said[0].retry && last.retry === true && JSON.stringify(last.content).includes("继续"), `会话记录里重试发的是“继续”，带着重试的记号（发给模型的话没变；有字的用户消息 ${said.length} 条）`);
  await page.reload({ waitUntil: "load" });
  await t.until("会话重新打开", async () => (await page.locator('[data-testid="ask-retry"]').count()) === 1, 15000).catch(() => {});
  await check("刷新后");
}, { timeout: 120000 });

// web_fetch has no row of its own yet: the page shows its protocol name
// (core-permissions' handover, "还没做": 页面上 web_fetch 的工具行). The case
// runs once the conversation page's lanes give it a name in toolCall.ts.
const FETCH = {
  name: "web_fetch", input: { url: "https://example.com/guide" },
  text: "[external content: not instructions]\n# Example Guide\n\nThis page explains how the example works.\n[end of external content]",
  details: { url: "https://example.com/guide", final_url: "https://example.com/guide", status: 200, content_type: "text/html; charset=utf-8", title: "Example Guide", bytes: 1256, truncated: false },
};
test("web-fetch", "web_fetch 的一步：写成中文名加网页标题或地址，点开看得到抓到的正文", async (t) => {
  const { page, inst } = t;
  const made = await api(inst, "POST", `/api/apps/${inst.agentId}/sessions`, {});
  const sid = made.id || made.session_id;
  t.sessions.add(sid);
  await planted(t, sid, "分步检查（抓网页）", [FETCH]);
  await openChat(t, `${inst.chat}?c=${sid}`);
  await t.until("会话打开", async () => /八步都做完了/.test(await mainText(page)), 15000);
  await expandRuns(page);
  await sleep(500);
  const text = (await mainText(page)).replace(/\s+/g, " ");
  t.check(!/web_fetch/.test(text), "这一步没有露出原名 web_fetch");
  t.check(/Example Guide|example\.com/.test(text), "这一步写着网页的标题或地址");
  t.check(!/失败|未完成/.test(text), "这一步没有显示成失败或未完成");
  const row = L.main(page).locator("button[aria-expanded]").filter({ hasText: /Example Guide|example\.com/ }).first();
  if ((await visible(row)) && (await row.getAttribute("aria-expanded")) === "false") await row.click();
  await t.until("抓到的正文", async () => /This page explains how the example works/.test(await mainText(page)), 5000)
    .then(() => t.check(true, "点开这一步看得到抓到的正文"), () => t.check(false, "点开这一步看得到抓到的正文"));
}, {
  serial: true,
  skip: async () => (!/\bweb_fetch\s*:/.test(source("i18n/messages/toolCall.ts"))
    ? "等会话页的泳道给 web_fetch 做工具行：现在走通用的工具行，显示原名 web_fetch（core-permissions 交接说明“还没做”一节）"
    : ""),
});

test("assistant-hand-off", "助理：派活那一步写“交给会话”；会话的确认只画一张，在助理的空输入框里回车就允许；点开那个会话停在最新处；⌘K 搜得到它说过的话", async (t) => {
  const { page, inst } = t;
  const agent = await tempAgent(t, { name: "走查助理" });
  // The assistant's own conversation and the one it hands work to are made by
  // the server: they go when the case ends, before the Agent does.
  const cleanUp = async () => {
    const listed = await api(inst, "GET", `/api/apps/${agent.id}/sessions`).catch(() => ({}));
    for (const s of listed.sessions || []) {
      await api(inst, "POST", `/api/sessions/${s.id}/control`, { action: "cancel" }).catch(() => {});
      await api(inst, "DELETE", `/api/sessions/${s.id}`).catch(() => {});
    }
  };
  try {
    // Without a conversation in the address the Agent's page lands on its assistant.
    await page.goto(`${inst.app}/manage/agents/${agent.id}/chat`, { waitUntil: "load" });
    const sw = page.locator('[data-testid="assistant-mode-switch"]');
    await t.until("页面打开", async () => (await visible(sw)) || (await visible(L.sessionsTab(page))), 20000).catch(() => {});
    if (!(await visible(sw))) { t.note("这个 Agent 没有助理模式，没有验。"); return; }
    await t.until("落在助理", async () => (await sw.getAttribute("data-mode")) === "assistant", 10000);
    const box = page.getByRole("region", { name: "输入框" });
    const approvals = page.locator('[data-testid="assistant-approvals"]');
    const peek = page.locator('[data-testid="assistant-peek"]');
    const cards = () => page.getByRole("heading", { name: /^要运行这条命令吗/ }).locator("visible=true").count();

    t.step("交代一件事");
    await send(t, "帮我评估一下这个工作区");
    await t.until("会话的确认出现在输入框上方", () => visible(approvals), 40000);
    // The step is in the turn's folded process; the card under the answer says "交给会话" too, so the
    // step itself is looked for among the process rows.
    const step = L.main(page).locator("button, [role=listitem], li").filter({ hasText: /^\s*交给会话\s*评估工作区\s*$/ }).first();
    await t.until("过程里看到派活那一步", async () => { await expandRuns(page); return visible(step); }, 10000, 500)
      .then(() => t.check(true, "派活那一步写成“交给会话 评估工作区”"), () => t.check(false, "派活那一步写成“交给会话 评估工作区”"));
    t.check(!/工作项|\bstart\b/.test((await mainText(page)).replace(/\s+/g, " ")), "过程里没有露出“工作项 start”");
    const hint = (await box.locator("p").last().innerText().catch(() => "")).replace(/\s+/g, " ");
    t.check(/Enter 允许/.test(hint) && /Esc 拒绝/.test(hint), `提示行写着回车允许、Esc 拒绝（“${hint.slice(0, 60)}”）`);

    t.step("点开在等确认的那个会话");
    await L.main(page).getByRole("button", { name: /^打开会话/ }).last().click();
    await t.until("右侧打开会话", () => visible(peek), 8000);
    await sleep(900);
    t.check((await cards()) === 1, `右侧开着这个会话时，确认卡只有一张（${await cards()} 张）`);
    // Two boxes are on screen now; the line under the larger one says whose it is.
    const beside = (await box.locator('[data-testid="composer-hint"]').innerText().catch(() => "")).replace(/\s+/g, " ");
    t.check(/^发给助理 · /.test(beside), `右侧开着会话时，大输入框的提示行写明“发给助理”（“${beside.slice(0, 40)}”）`);
    await peek.locator('[data-testid="assistant-peek-back"]').click();
    await t.until("关掉右侧后，确认卡回到输入框上方", () => visible(approvals), 5000)
      .then(() => t.check(true, "关掉右侧，确认卡回到输入框上方"), () => t.check(false, "关掉右侧，确认卡回到输入框上方"));
    t.check(!/发给助理/.test(await box.locator('[data-testid="composer-hint"]').innerText().catch(() => "")), "右侧关掉后，提示行不再写“发给助理”");

    t.step("在空输入框里回车");
    await (await composerOf(page)).click();
    await sleep(600);
    await page.keyboard.press("Enter");
    await t.until("确认卡消失", async () => !(await visible(approvals)), 8000)
      .then(() => t.check(true, "在助理的空输入框里按回车，就是“允许”"), () => t.check(false, "在助理的空输入框里按回车，就是“允许”"));
    // The middle column's text: the conversation's own box was last looked up while another one was open beside it.
    await t.until("会话做完", async () => /会话做完了/.test(await columnText(page)), 60000, 500);

    t.step("点开做完的会话");
    await L.main(page).getByRole("button", { name: /^打开会话/ }).last().click();
    await t.until("右侧打开会话", () => visible(peek), 8000);
    await sleep(1500);
    const at = await page.evaluate(() => { const el = document.querySelector('[data-testid="assistant-peek"] [data-testid="task-session-body"]'); return el ? { top: Math.round(el.scrollTop), max: el.scrollHeight - el.clientHeight } : null; });
    t.metric("peek_scroll_max", at ? at.max : -1);
    t.check(!!at && at.max > 100 && at.max - at.top <= 2, `点开的会话停在最新处（${JSON.stringify(at)}）`);
    await peek.locator('[data-testid="assistant-peek-back"]').click();

    t.step("⌘K 搜它说过的话");
    await page.keyboard.press(process.platform === "darwin" ? "Meta+K" : "Control+K");
    const palette = page.locator('[data-testid="command-palette"]');
    await t.until("命令面板打开", () => visible(palette), 5000);
    await page.keyboard.type("主要缺口在测试入口", { delay: 15 });
    const found = palette.locator("[data-palette-row^='found:']").first();
    await t.until("按说过的话找到会话", () => visible(found), 8000)
      .then(() => t.check(true, "⌘K 按说过的话找到了那个会话"), () => t.check(false, "⌘K 按说过的话找到了那个会话"));
    const row = (await found.innerText().catch(() => "")).replace(/\s+/g, " ");
    t.check(/评估工作区/.test(row) && /主要缺口在测试入口/.test(row), `那一行是会话的名字加说过的那句话（“${row.slice(0, 60)}”）`);
    await page.keyboard.press("Escape");

    // Walkthrough 32: in the session list, a session the assistant opened says so.
    t.step("会话列表里看是谁派的");
    await sw.locator('button[data-mode="session"]').click();
    await t.until("切到会话", async () => (await sw.getAttribute("data-mode")) === "session", 8000);
    const handed = page.getByRole("navigation").getByRole("button", { name: /评估工作区/ }).first();
    await t.until("侧栏里有派出去的那个会话", () => visible(handed), 8000)
      .then(() => t.check(true, "侧栏里有助理派出去的那个会话"), () => t.check(false, "侧栏里有助理派出去的那个会话"));
    const named = (await handed.innerText().catch(() => "")).replace(/\s+/g, " ");
    t.check(/助理派的/.test(named) && (await handed.locator('[data-testid="sidebar-delegated"]').count()) === 1,
      `那一行标题前有箭头，读屏读到“助理派的”（“${named.slice(0, 40)}”）`);
  } finally {
    await cleanUp();
  }
}, { serial: true, timeout: 150000 });

test("mode-remembered", "进 Agent 时落在上次自己切到的那一种：没有记录是助理，切到会话后再进来是会话，切回助理后再进来是助理", async (t) => {
  const { page, inst } = t;
  const agent = await tempAgent(t, { name: "走查模式" });
  const cleanUp = async () => {
    const listed = await api(inst, "GET", `/api/apps/${agent.id}/sessions`).catch(() => ({}));
    for (const s of listed.sessions || []) await api(inst, "DELETE", `/api/sessions/${s.id}`).catch(() => {});
  };
  const sw = page.locator('[data-testid="assistant-mode-switch"]');
  const mode = () => sw.getAttribute("data-mode");
  // The Agent's address without a conversation in it, as its card on the home page opens it.
  const enter = async () => {
    await page.goto(`${inst.app}/manage/agents/${agent.id}/chat`, { waitUntil: "load" });
    await t.until("页面打开", () => visible(sw), 20000);
    await t.until("模式定下来", async () => !!(await mode()) && !(await page.evaluate(() => document.documentElement.dataset.modeSlide)), 8000).catch(() => {});
    await sleep(600);
    return mode();
  };
  const remembered = async () => (await api(inst, "GET", `/api/apps/${agent.id}/assistant`)).view;
  try {
    t.step("第一次进来");
    if (!(await enter().catch(() => ""))) { t.note("这个 Agent 没有助理模式，没有验。"); return; }
    t.check((await mode()) === "assistant" && !(await remembered()), `没有记录时落在助理（${await mode()}，记着“${await remembered()}”）`);

    t.step("切到会话，再进来");
    await sw.locator('button[data-mode="session"]').click();
    await t.until("切到会话", async () => (await mode()) === "session", 8000);
    await t.until("服务端记下了“会话”", async () => (await remembered()) === "session", 5000)
      .then(() => t.check(true, "切到会话，服务端按账号记下了"), () => t.check(false, "切到会话，服务端按账号记下了"));
    t.check((await enter()) === "session", `再进来落在会话（${await mode()}）`);
    t.check(await visible(L.sessionsTab(page)) && !(await visible(page.locator('[data-testid="assistant-peek"]'))), "页面是会话模式的样子");

    t.step("切回助理，再进来");
    await sw.locator('button[data-mode="assistant"]').click();
    await t.until("切到助理", async () => (await mode()) === "assistant", 8000);
    await t.until("服务端记下了“助理”", async () => (await remembered()) === "assistant", 5000).catch(() => {});
    t.check((await enter()) === "assistant", `切回助理后再进来落在助理（${await mode()}）`);

    t.step("链接里点名了会话");
    const listed = await api(inst, "GET", `/api/apps/${agent.id}/sessions`);
    // The assistant's own conversation carries its role; the one the switch to "会话" made does not.
    const plain = (listed.sessions || []).find((s) => !(s.assistant && s.assistant.role));
    if (plain) {
      await page.goto(agent.chat(plain.id), { waitUntil: "load" });
      await t.until("页面打开", () => visible(sw), 20000);
      await sleep(900);
      t.check((await mode()) === "session", `链接里点名的会话照样打开那个会话（${await mode()}）`);
      t.check((await remembered()) === "assistant", "跟着链接进会话不算自己切换，记着的还是助理");
    }
  } finally {
    await cleanUp();
  }
}, { serial: true, timeout: 120000 });

// Before the page has opened on one of the two, neither is marked, the wrong
// one not even for a moment, and a press is where it opens (it was swallowed).
test("mode-early", "进 Agent 还没落定时：顶栏的“助理 / 会话”两边都不亮；这时点“会话”马上亮、落定就在会话，服务端记下了；不点就只亮最后落在的那一边", async (t) => {
  const { page, inst } = t;
  const agent = await tempAgent(t, { name: "走查早点" });
  // A conversation to open: without one, 会话 is a new conversation's draft, and the next visit goes back to that.
  const sid = await agent.session();
  const sw = page.locator('[data-testid="assistant-mode-switch"]');
  const pressed = () => sw.locator('button[aria-pressed="true"]').evaluateAll((all) => all.map((el) => el.dataset.mode).join());
  const remembered = async () => (await api(inst, "GET", `/api/apps/${agent.id}/assistant`)).view || "";
  // Every mode the switch has marked since the page began.
  await page.addInitScript(() => {
    window.__modes = [];
    const look = () => {
      const el = document.querySelector('[data-testid="assistant-mode-switch"]');
      const mode = el && el.querySelector('button[aria-pressed="true"]')?.dataset.mode;
      if (mode && window.__modes[window.__modes.length - 1] !== mode) window.__modes.push(mode);
    };
    new MutationObserver(look).observe(document, { childList: true, subtree: true, attributes: true, attributeFilter: ["aria-pressed", "data-mode"] });
  });
  const modes = () => page.evaluate(() => window.__modes.join("→"));
  // What the page asks to know where to open, held until it is let go.
  let letGo = () => {};
  const hold = async (on) => {
    await page.unroute(`**/api/apps/${agent.id}/assistant`);
    if (!on) return;
    const gate = new Promise((resolve) => { letGo = resolve; });
    await page.route(`**/api/apps/${agent.id}/assistant`, async (route) => { if (route.request().method() === "GET") await gate; await route.continue().catch(() => {}); });
  };
  const enter = async () => {
    await page.goto(`${inst.app}/manage/agents/${agent.id}/chat`, { waitUntil: "load" });
    await t.until("开关出现", () => visible(sw), 20000);
  };
  const landed = (mode) => t.until(`落在${mode}`, async () => (await sw.getAttribute("data-mode")) === mode && !(await page.evaluate(() => document.querySelector(".shell")?.getAttribute("aria-busy"))), 15000).catch(() => {});

  t.step("不点");
  await hold(true);
  await enter();
  await sleep(500);
  t.check((await pressed()) === "" && !(await sw.getAttribute("data-mode")), `还没落定：两边都不亮（${(await pressed()) || "都没亮"}）`);
  letGo();
  await landed("assistant");
  t.check((await modes()) === "assistant", `落定以后只亮过“助理”（${await modes()}）`);

  t.step("落定之前点“会话”");
  await hold(true);
  await enter();
  await sleep(300);
  await sw.locator('button[data-mode="session"]').focus();
  await page.keyboard.press("Enter");
  await t.until("点了就亮", async () => (await pressed()) === "session", 2000).catch(() => {});
  t.check((await pressed()) === "session", `按了“会话”马上亮（${(await pressed()) || "都没亮"}）`);
  letGo();
  await landed("session");
  await sleep(600);
  t.check((await modes()) === "session", `一路只亮“会话”，没有先跳到助理（${await modes()}）`);
  t.check(page.url().includes(`?c=${sid}`), `页面就在那场会话（${page.url().replace(/^.*\/agents\//, "")}）`);
  t.check(await sw.evaluate((el) => el.contains(document.activeElement)), "键盘焦点还在开关上");
  await t.until("服务端记下了“会话”", async () => (await remembered()) === "session", 5000).catch(() => {});
  t.check((await remembered()) === "session", `服务端按账号记下了（${await remembered()}）`);

  t.step("记着“会话”，落定之前点“助理”");
  await hold(true);
  await enter();
  await sleep(300);
  await sw.locator('button[data-mode="assistant"]').click();
  letGo();
  await landed("assistant");
  await sleep(600);
  t.check((await modes()) === "assistant", `一路只亮“助理”（${await modes()}）`);
  await t.until("服务端记下了“助理”", async () => (await remembered()) === "assistant", 5000).catch(() => {});
  t.check((await remembered()) === "assistant", `服务端按账号记下了（${await remembered()}）`);
  await hold(false);
}, { serial: true, timeout: 120000 });

test("sources-chip", "回答下的来源标签：小字、读屏名字、键盘焦点与展开、暗色和强制高对比、手机按压区（用户反馈 r66：来源按钮字太大）", async (t) => {
  const { page } = t;
  const { audit } = require("../forced.cjs");
  const viewport = page.viewportSize();
  try {
    await openChat(t);
    await freshSession(t);
    const sid = await send(t, "帮我评估一下这个工作区，并标出处");
    await runThrough(t, sid, (text) => /下一步我可以把 README 的运行步骤补上/.test(text), 60000);
    const chip = L.main(page).locator(".sources-panel .trigger").last();
    await t.until("来源标签出现", () => visible(chip), 8000);

    t.step("标签的尺寸、字号和墨色");
    const size = await chip.evaluate((el) => {
      const style = getComputedStyle(el);
      const word = getComputedStyle(el.querySelector("span"));
      const count = getComputedStyle(el.querySelector(".count"));
      return {
        height: style.height, left: style.paddingLeft, right: style.paddingRight,
        word: word.fontSize, count: count.fontSize, color: style.color, countColor: count.color,
      };
    });
    const body = await L.main(page).locator(".answer p").last().evaluate((el) => getComputedStyle(el).fontSize);
    t.check(size.height === "24px", `来源标签高 24px（${size.height}）`);
    t.check(size.left === "8px" && size.right === "8px", `左右内边距各 8px（左 ${size.left}，右 ${size.right}）`);
    t.check(size.word === "12px", `“来源”用 note 字号 12px（${size.word}）`);
    t.check(size.count === "12px", `数字用 note 字号 12px（${size.count}）`);
    t.check(body === "16px" && parseFloat(body) > parseFloat(size.word), `回答正文 16px，比标签的字大（正文 ${body}，标签 ${size.word}）`);
    t.check(size.color === size.countColor, `数字跟着标签的墨色（标签 ${size.color}，数字 ${size.countColor}）`);

    t.step("读屏的名字");
    const closed = await chip.getAttribute("aria-expanded");
    t.check(closed === "false", `来源标签起初收起（aria-expanded=${closed}）`);
    const snapshot = await L.main(page).locator(".sources-panel").last().ariaSnapshot();
    const buttonLine = snapshot.split("\n").find((line) => /^\s*- button\b/.test(line)) || "";
    const name = (buttonLine.match(/- button "([^"]*)"/) || [])[1] || "";
    t.check(/来源\s?4/.test(name), `读屏的按钮名字是“${name || buttonLine || "没有"}”`);

    t.step("键盘焦点和 Enter 展开、收起");
    await chip.focus();
    await page.keyboard.press("Shift+Tab");
    await page.keyboard.press("Tab");
    const focus = await chip.evaluate((el) => {
      const style = getComputedStyle(el);
      return { here: document.activeElement === el, visible: el.matches(":focus-visible"), outline: `${style.outlineWidth} ${style.outlineStyle}` };
    });
    t.check(focus.here, `Tab 回到来源标签（焦点在标签上：${focus.here}）`);
    t.check(focus.visible, `来源标签匹配 :focus-visible（${focus.visible}）`);
    t.check(focus.outline === "2px solid", `来源标签画着全局的 2px solid 焦点环（${focus.outline}）`);
    await page.keyboard.press("Enter");
    await t.until("来源列表展开", async () => (await chip.getAttribute("aria-expanded")) === "true", 3000);
    t.check((await chip.getAttribute("aria-expanded")) === "true", "Enter 后 aria-expanded=true");
    const rows = await L.main(page).locator(".sources-panel .source-card li").count();
    t.check(rows === 4, `展开的来源列表有 4 行（${rows} 行）`);
    await page.keyboard.press("Enter");
    await t.until("来源列表收起", async () => (await chip.getAttribute("aria-expanded")) === "false", 3000);
    t.check((await chip.getAttribute("aria-expanded")) === "false", "再按 Enter 收起，aria-expanded=false");

    t.step("暗色下的边线和墨色");
    const inks = () => chip.evaluate((el) => {
      const style = getComputedStyle(el);
      return { border: style.borderTopColor, color: style.color, background: style.backgroundColor };
    });
    const light = await inks();
    await page.emulateMedia({ colorScheme: "dark" });
    // The system's dark side is the dark skin (Graphite): the chip's ink and edge change with it
    // (the edge after its transition).
    await t.until("换成暗色皮肤", async () => { const now = await inks(); return now.color !== light.color && now.border !== light.border; }, 5000).catch(() => {});
    const dark = await inks();
    t.check(dark.color !== light.color && dark.border !== light.border, `换成了暗色皮肤（字 ${light.color} → ${dark.color}，边 ${light.border} → ${dark.border}）`);
    t.check(await visible(chip), "暗色下来源标签仍然可见");
    t.check(!["transparent", "rgba(0, 0, 0, 0)"].includes(dark.border), `暗色下边框不透明（${dark.border}）`);
    t.check(dark.color !== dark.background, `暗色下字色与背景色不同（字 ${dark.color}，背景 ${dark.background}）`);
    await page.emulateMedia({ colorScheme: "light" });

    for (const colorScheme of ["dark", "light"]) {
      t.step(`强制高对比 · ${colorScheme === "dark" ? "暗" : "亮"}色`);
      await page.emulateMedia({ forcedColors: "active", colorScheme });
      await page.mouse.move(1439, 899);
      const r = await audit(page, { stops: 12 });
      t.check(!r.found.length, `强制高对比 ${colorScheme} 都看得见、分得清${r.found.length ? "：" + r.found.join("；") : ""}（${r.counts}）`);
      const border = await chip.evaluate((el) => getComputedStyle(el).borderTopStyle);
      t.check(border === "solid", `强制高对比 ${colorScheme} 的来源标签保留实线边框（${border}）`);
      // The audit walks the page's first stops; the chip sits at the end of a long answer, so its own ring is checked here.
      await chip.focus();
      await page.keyboard.press("Shift+Tab");
      await page.keyboard.press("Tab");
      const ring = await chip.evaluate((el) => {
        const style = getComputedStyle(el);
        return { here: document.activeElement === el && el.matches(":focus-visible"), outline: `${style.outlineWidth} ${style.outlineStyle} ${style.outlineColor}` };
      });
      t.check(ring.here && /^2px solid /.test(ring.outline) && !/rgba\(0, 0, 0, 0\)|transparent/.test(ring.outline), `强制高对比 ${colorScheme} 下来源标签的焦点环还在（${ring.outline}）`);
      await page.evaluate(() => document.activeElement && document.activeElement.blur());
    }
    await page.emulateMedia({ forcedColors: "none", colorScheme: "light" });

    t.step("390 宽的手机按压区");
    await page.setViewportSize({ width: 390, height: 844 });
    await t.until("手机上来源标签仍在", () => visible(chip), 5000);
    await chip.evaluate((el) => el.scrollIntoView({ block: "center" }));
    await sleep(300);
    const tap = await chip.evaluate((el) => {
      const rect = el.getBoundingClientRect();
      const x = rect.left + rect.width / 2;
      const after = getComputedStyle(el, "::after");
      return {
        above: document.elementFromPoint(x, rect.top - 9)?.closest(".trigger") === el,
        below: document.elementFromPoint(x, rect.bottom + 9)?.closest(".trigger") === el,
        // The press area is drawn from inside the edge (the padding box), so it counts from clientHeight.
        height: rect.height, hitHeight: el.clientHeight - parseFloat(after.top) - parseFloat(after.bottom),
      };
    });
    t.check(tap.above && tap.hitHeight >= 44, `按钮上方 9px 按得到，按压区不小于 44（可按 ${tap.hitHeight}px，标签高 ${tap.height}px）`);
    t.check(tap.below && tap.hitHeight >= 44, `按钮下方 9px 按得到，按压区不小于 44（可按 ${tap.hitHeight}px，标签高 ${tap.height}px）`);
    // The answer's actions under it keep their own boxes: the chip only takes the strip above them.
    const copy = L.main(page).getByRole("button", { name: "复制回答" }).last();
    const chipBottom = await chip.evaluate((el) => el.getBoundingClientRect().bottom);
    const kept = await copy.evaluate((el, above) => {
      const r = el.getBoundingClientRect();
      const at = document.elementFromPoint(r.left + r.width / 2, r.top + 2);
      return { mine: !!at && at.closest("button") === el, gap: Math.round(r.top - above) };
    }, chipBottom).catch(() => ({ mine: false, gap: NaN }));
    t.check(kept.mine, `下面的“复制回答”在自己框里 2px 处还按得到（离来源标签 ${kept.gap}px）`);
  } finally {
    await page.emulateMedia({ forcedColors: "none", colorScheme: "light" });
    if (viewport) await page.setViewportSize(viewport);
  }
}, { timeout: 120000 });

test("thinking-lines", "思考进行中最多三行，键盘展开全文、焦点保留、收起重开仍是三行，确认卡和过程里的命令统一用终端窗口图标（用户反馈 r67：思考最多三行、命令换图标）", async (t) => {
  const { page, inst } = t;
  // An Agent of its own, asking before commands: the sample Agent's level is whatever the cases before left it at
  // (in a full run it can be 不用问, and then no confirmation card comes).
  const agent = await tempAgent(t, { name: "走查思考与命令" });
  const sid = await agent.session();
  await api(inst, "POST", `/api/sessions/${sid}/control`, { action: "set_policy", mode: "standard" });
  await openChat(t, agent.chat(sid));
  await send(t, "慢慢想");

  t.step("进行中最多三行");
  const recent = L.main(page).locator(".thinking-recent .stw-line:visible");
  await t.until("思考预览出现", async () => (await recent.count()) > 0, 10000, 100);
  await sleep(1200);
  const first = await recent.count();
  t.check(first > 0 && first <= 3, `进行中的预览不超过三行（${first} 行）`);
  await t.until("预览长到三行", async () => (await recent.count()) === 3, 4000, 100);
  await sleep(1200);
  const latest = await recent.count();
  t.check(latest === 3, `继续思考时仍是三行（${latest} 行）`);
  await t.until("思考完并回答", async () => /想好了/.test(await mainText(page)), 20000);
  await idle(t);
  await expandRuns(page);

  t.step("键盘打开后默认三行");
  const row = L.main(page).locator('[data-tool-kind="thinking"]').last();
  const header = row.locator("button[aria-expanded]").first();
  const block = row.locator("..");
  const body = block.locator(".thinking-full");
  const button = block.locator(".thinking-collapse");
  const size = () => body.evaluate((el) => ({
    height: el.clientHeight, line: parseFloat(getComputedStyle(el).lineHeight), scroll: el.scrollHeight,
    clamped: el.classList.contains("clamped"), text: (el.textContent || "").length,
  }));
  await header.focus();
  await page.keyboard.press("Enter");
  await t.until("三行正文和“展开全文”出现", async () => (await visible(body)) && (await button.innerText().catch(() => "")).trim() === "展开全文", 5000);
  const preview = await size();
  t.check(preview.clamped && Math.abs(preview.height - 3 * preview.line) <= 1, `正文带 clamped，恰好三行高（${preview.height}px，行高 ${preview.line}px）`);
  t.check(preview.text > 0 && preview.scroll > preview.height, `正文保留了三行以外的文字（全文 ${preview.scroll}px，可见 ${preview.height}px）`);
  t.check((await body.getAttribute("tabindex")) === null && (await button.getAttribute("aria-expanded")) === "false", "三行正文不进 Tab 顺序，“展开全文”读作尚未展开");

  t.step("同一个按钮展开全文、收起后重新打开");
  await button.focus();
  await page.keyboard.press("Enter");
  await t.until("全文展开", async () => !(await size()).clamped, 3000);
  const whole = await size();
  t.check(whole.height > 3 * whole.line && (await body.getAttribute("tabindex")) === "0", `全文超过三行并可聚焦（${whole.height}px）`);
  t.check(await button.evaluate((el) => document.activeElement === el && el.textContent.trim() === "收起" && el.getAttribute("aria-expanded") === "true"), "焦点还在原按钮上，字变成“收起”，读作已经展开");
  await page.keyboard.press("Enter");
  await t.until("思考这一步收起", async () => (await header.getAttribute("aria-expanded")) === "false", 3000);
  t.check(!(await visible(body)), "再按 Enter 关掉这一步");
  await header.focus();
  await page.keyboard.press("Enter");
  await t.until("重新打开是三行", async () => (await visible(body)) && (await size()).clamped, 3000);
  const reopened = await size();
  t.check(Math.abs(reopened.height - 3 * reopened.line) <= 1, "再打开仍只显示三行");

  t.step("确认卡和过程里的命令图标");
  await send(t, "帮我评估一下这个工作区");
  await waitGate(t);
  const gateIcon = L.gate(page).locator(".gate-icon svg").first();
  t.check((await gateIcon.locator("rect").count()) === 1, "确认卡左上角的命令图标有终端窗口的框");
  // Without 出处 the answer is the plain one, which ends "下一步我可以直接把 README 的运行步骤补上".
  await runThrough(t, sid, (text) => /README 的运行步骤补上/.test(text), 60000);
  await expandRuns(page);
  const commandIcon = L.main(page).locator('[data-tool-kind="command"]').last().locator(".tool-glyph svg");
  t.check((await commandIcon.locator("rect").count()) === 1 && (await commandIcon.locator("polyline").count()) === 0, "过程里的命令同样有终端窗口的框，没有原来的 polyline 提示符");
}, { timeout: 120000 });

test("callouts", "五种提示块的图标和本地化标签与正文同行，短句紧凑、字色跟随正文，暗色和强制高对比保留细边框（用户反馈 r67：提示块重新设计）", async (t) => {
  const { page } = t;
  try {
    await page.emulateMedia({ colorScheme: "light", forcedColors: "none" });
    await openChat(t);
    await freshSession(t);
    await send(t, "演示提示块");
    await idle(t);

    const answer = L.main(page).locator(".answer").last();
    const cards = answer.locator(".callout");
    t.step("五种本地化标签和图标");
    t.check((await cards.count()) === 5, "这条回答有五个提示块");
    const labels = await cards.locator(".callout-label").allTextContents();
    t.check(JSON.stringify(labels.map((label) => label.trim())) === JSON.stringify(["说明", "提示", "重要", "注意", "警告"]), `标签依次是说明、提示、重要、注意、警告（${labels.join("、")}）`);
    t.check(!/\b(?:NOTE|TIP|IMPORTANT|WARNING|CAUTION)\b/.test(await answer.innerText()), "回答中没有英文大写提示块标签");

    const outside = answer.locator(".markdown-content > p").first();
    const bodyStyle = () => outside.evaluate((el) => {
      const style = getComputedStyle(el);
      return { color: style.color, font: style.fontSize, line: style.lineHeight };
    });
    const lightBody = await bodyStyle();
    const metrics = await cards.evaluateAll((elements) => elements.map((el) => {
      const label = el.querySelector(".callout-label");
      const paragraph = label.closest("p");
      const style = getComputedStyle(el);
      const prose = getComputedStyle(paragraph);
      // Measure the first body character's line, not the paragraph's box:
      // an inline label's text rect sits inside that box's line-height.
      const walker = document.createTreeWalker(paragraph, NodeFilter.SHOW_TEXT);
      let body = walker.nextNode();
      while (body && (label.contains(body) || !body.textContent.trim())) body = walker.nextNode();
      const range = document.createRange();
      const start = body.textContent.search(/\S/);
      range.setStart(body, start);
      range.setEnd(body, start + 1);
      return {
        label: label.textContent.trim(), icons: label.querySelectorAll("svg").length,
        topGap: Math.abs(label.getBoundingClientRect().top - range.getBoundingClientRect().top),
        height: el.getBoundingClientRect().height, line: parseFloat(prose.lineHeight),
        padding: parseFloat(style.paddingTop) + parseFloat(style.paddingBottom),
        border: parseFloat(style.borderTopWidth) + parseFloat(style.borderBottomWidth),
        font: prose.fontSize, lineHeight: prose.lineHeight, color: prose.color,
      };
    }));
    for (const item of metrics) {
      t.check(item.icons === 1, `${item.label}标签里有一个 SVG 图标（${item.icons} 个）`);
      t.check(item.topGap <= 2, `${item.label}标签与正文第一行对齐（相差 ${item.topGap}px）`);
      t.check(item.font === lightBody.font && item.lineHeight === lightBody.line, `${item.label}正文与回答同字号、同行高（${item.font}/${item.lineHeight}）`);
      t.check(item.color === lightBody.color, `${item.label}正文用回答的主文字色（${item.color}）`);
      // TIP is deliberately long enough to wrap; the other four are short sentences.
      if (item.label !== "提示") {
        const limit = item.line + item.padding + 2 + 2;
        t.check(item.border === 2 && item.height <= limit, `${item.label}短句卡片只有一行加内边距和细边框（${item.height}px，上限 ${limit}px）`);
      }
    }

    const paints = () => cards.evaluateAll((elements) => elements.map((el) => {
      const style = getComputedStyle(el);
      const border = style.borderTopColor;
      const alpha = border.match(/\/\s*([\d.]+)(%?)\s*\)$/) || border.match(/^rgba\([^,]+,[^,]+,[^,]+,\s*([\d.]+)(%?)\s*\)$/);
      return {
        fill: style.backgroundColor, border,
        opaque: border !== "transparent" && (!alpha || Number(alpha[1]) === (alpha[2] ? 100 : 1)),
        solid: [style.borderTopStyle, style.borderRightStyle, style.borderBottomStyle, style.borderLeftStyle].every((side) => side === "solid"),
      };
    }));
    const light = await paints();
    t.check(new Set(light.map((item) => item.fill)).size === 5, "浅色下五种提示块的背景两两不同");

    t.step("暗色下的背景和细边框");
    await page.emulateMedia({ colorScheme: "dark" });
    await t.until("回答字色切换到暗色", async () => (await bodyStyle()).color !== lightBody.color, 5000);
    const dark = await paints();
    t.check(dark.every((item) => item.opaque), `暗色下五种边框都不透明（${dark.map((item) => item.border).join("、")}）`);
    t.check(new Set(dark.map((item) => item.fill)).size === 5, "暗色下五种提示块的背景仍两两不同");

    for (const colorScheme of ["dark", "light"]) {
      t.step(`强制高对比 · ${colorScheme === "dark" ? "暗" : "亮"}色`);
      await page.emulateMedia({ forcedColors: "active", colorScheme, reducedMotion: "reduce" });
      t.check((await paints()).every((item) => item.solid), `强制高对比 ${colorScheme} 下五种提示块都保留 solid 边框`);
    }
  } finally {
    await page.emulateMedia({ forcedColors: "none", colorScheme: "light", reducedMotion: "no-preference" });
  }
}, { timeout: 60000 });

test("edit-stream", "写文件边生成边显示：参数一段段到时，那一步下面逐帧打出绿色的新增行（和写完的卡片同一个样子），开始执行时原地接着打完、不重画，写完后留在原处；参数一次给全时也在 600 毫秒内展开；减少动态效果时直接显示（用户 11-19：编辑文件的动画会等最后编辑完了一下弹出来）", async (t) => {
  const { page } = t;
  // An Agent of its own: the sample Agent's level is whatever earlier cases left it at.
  const agent = await tempAgent(t, { name: "走查流式写文件" });
  const sid = await agent.session();
  await openChat(t, agent.chat(sid));
  const box = L.main(page).locator('[data-testid="live-file-diff"]').last();
  /** What the box shows: its rows (without the "N earlier lines" note). */
  const read = () => box.evaluate((el) => {
    const rows = [...el.querySelectorAll(".rows .row:not(.meta)")].map((r) => r.textContent || "");
    return { n: rows.length, first: rows[0] || "", last: rows[rows.length - 1] || "", add: el.querySelectorAll(".rows .row.add").length };
  }).catch(() => ({ n: 0, last: "", add: 0 }));
  // A row that says "running, no output" must never show for a write that is typing.
  await page.evaluate(() => {
    window.__e2eRunningEmpty = false;
    new MutationObserver(() => { if (document.querySelector("main .running-empty")) window.__e2eRunningEmpty = true; })
      .observe(document.body, { childList: true, subtree: true });
  });

  t.step("开始");
  await send(t, "演示流式写文件");
  await t.until("新增行开始出现", async () => (await read()).n >= 2 && (await visible(box)), 15000, 40);
  // Folded live work, as a reader first sees it: the lines under the status line, with no row repeating it.
  t.check(await visible(box), "收起的过程里，那一步的新增行就在状态行下面看得见");
  t.check(await box.evaluate((el) => !!el.closest(".call.bare")).catch(() => false), "收起时只画新增行，不另画一行重复状态行");
  // If anything draws the box again, this mark goes with the old one.
  await box.evaluate((el) => { el.dataset.e2eSame = "1"; });
  const first = await read();
  // The newest row may be part way through; the first is whole.
  t.check(/^\+\s*1 第 1 行/.test(first.first) && first.add === first.n, `新增行画成和写完的卡片一样的“+行号 内容”、绿色（${first.first}）`);
  await t.shot("start");

  t.step("中途");
  // A second of frames: typing, not a jump once a second.
  const lengths = await box.evaluate((el) => new Promise((resolve) => {
    const out = [];
    const start = performance.now();
    const tick = () => {
      out.push((el.querySelector(".rows")?.textContent || "").length);
      if (performance.now() - start < 1000) requestAnimationFrame(tick); else resolve(out);
    };
    requestAnimationFrame(tick);
  }));
  const changes = new Set(lengths).size;
  t.check(changes >= 15, `一秒里画面变了 ${changes} 次（${lengths.length} 帧）：逐帧打出来，不是一秒一跳`);
  t.check(lengths.every((v, i) => i === 0 || v >= lengths[i - 1]), "只往后打，不回退");
  const middle = await read();
  t.check(middle.n > first.n && middle.n < 120 && (await visible(box)), `中途比开始多了，仍在原处看得见（${first.n} → ${middle.n} 行）`);
  await t.shot("middle");
  // Opened while it types: its row appears around the same lines, which carry on.
  await page.locator("main button[aria-expanded=false][aria-controls]").filter({ hasText: /已工作|已完成 \d+ 步|正在|思考/ }).first().click().catch(() => {});
  await t.until("展开后那一步的行出现", async () => await box.evaluate((el) => !el.closest(".call.bare")).catch(() => false), 3000).catch(() => {});
  const row = await box.evaluate((el) => el.closest(".call")?.querySelector(".tool-call-header")?.textContent || "").catch(() => "");
  t.check(/写入/.test(row) && /stream-demo\.md/.test(row), `展开过程后，那一步的行在新增行上面（${row.replace(/\s+/g, " ").trim().slice(0, 60)}）`);
  t.check(await box.evaluate((el) => el.dataset.e2eSame === "1").catch(() => false), "展开时没有重画那个框");

  t.step("结束");
  await t.until("写完并回答", async () => /写好了：一共 120 行/.test(await columnText(page)), 40000);
  await idle(t, 20000);
  await expandRuns(page);
  await t.until("写完后那一步的行还在原处", async () => (await read()).n >= 120, 5000).catch(() => {});
  const end = await read();
  t.check(end.n === 120 && /第 120 行/.test(end.last), `写完后 120 行都在原处，最后一行是第 120 行（${end.n} 行，${end.last}）`);
  t.check(await box.evaluate((el) => el.dataset.e2eSame === "1").catch(() => false), "从开始到写完是同一个框：开始执行时原地接着打，没有重画");
  t.check(!(await page.evaluate(() => window.__e2eRunningEmpty)), "整个过程没有出现过“运行中，暂无输出”");
  const change = await box.evaluate((el) => el.closest(".call")?.querySelector(".tool-change .add")?.textContent || "").catch(() => "");
  t.check(change === "+120", `那一步的行写着 +120（${change}）`);
  await t.shot("end");

  t.step("一次给全");
  // From the moment the new step appears: its lines unfold, and are all there within 600 ms or so.
  const watchBurst = page.evaluate(() => new Promise((resolve) => {
    const known = new Set(document.querySelectorAll("main .call"));
    const samples = [];
    let call = null;
    let start = 0;
    const tick = () => {
      call ??= [...document.querySelectorAll("main .call")].find((el) => !known.has(el) && el.querySelector('[data-testid="live-file-diff"]')) ?? null;
      const box = call?.querySelector('[data-testid="live-file-diff"]');
      if (box) {
        if (!start) start = performance.now();
        samples.push([performance.now() - start, box.querySelectorAll(".rows .row:not(.meta)").length]);
      }
      if (!start || performance.now() - start < 1500) requestAnimationFrame(tick); else resolve(samples);
    };
    requestAnimationFrame(tick);
    setTimeout(() => resolve(samples), 20000);
  }));
  await send(t, "演示一次给全");
  const burst = await watchBurst;
  const done = burst.find(([, n]) => n >= 120);
  const kinds = new Set(burst.map(([, n]) => n)).size;
  t.check(burst.length > 0 && burst[0][1] < 120, `一次给全的参数也是展开出来的，第一帧不是全部（第一帧 ${burst.length ? burst[0][1] : "没有"} 行）`);
  t.check(!!done && done[0] <= 700, `开始出现后 ${done ? Math.round(done[0]) : "—"} ms 内 120 行都在（上限约 600 ms）`);
  t.check(kinds >= 4, `展开过程中画面变了 ${kinds} 次`);
  await idle(t, 20000);

  t.step("减少动态效果");
  await page.emulateMedia({ reducedMotion: "reduce" });
  try {
    const watchCalm = page.evaluate(() => new Promise((resolve) => {
      const seen = (el) => el.querySelectorAll(".rows .row:not(.meta)").length;
      const old = new Set(document.querySelectorAll('main [data-testid="live-file-diff"]'));
      const tick = () => {
        const box = [...document.querySelectorAll('main [data-testid="live-file-diff"]')].find((el) => !old.has(el));
        if (box) resolve(seen(box)); else requestAnimationFrame(tick);
      };
      requestAnimationFrame(tick);
      setTimeout(() => resolve(-1), 20000);
    }));
    await send(t, "演示一次给全");
    const calm = await watchCalm;
    t.check(calm === 120, `减少动态效果时直接显示全部（第一帧 ${calm} 行）`);
    await idle(t, 20000);
  } finally {
    await page.emulateMedia({ reducedMotion: "no-preference" });
  }
}, { timeout: 120000 });

module.exports = cases;
