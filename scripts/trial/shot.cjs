// Opens the trial instance in a named state and saves a screenshot.
// Usage: node shot.cjs <port-base> <workdir> <state> [--out dir] [--viewport 1440x900] [--reduced-motion]
//                     [--theme paper|graphite|…] [--account name]
// States: studio, create-agent, models, skills, memory, chat-empty, chat-running, chat-confirm,
//         chat-done, chat-question, chat-error, chat-long, chat-rich, chat-blocks,
//         assistant-running, assistant-waiting, assistant-peek, assistant-done, assistant-sessions,
//         room-chat (needs --account and an instance started with --accounts)
// --account opens the page as one of the test accounts of an instance started with
// `up.sh … --accounts`; without it the page is the operator's.
const fs = require("fs");
const path = require("path");
const lib = require("./lib.cjs");
const rooms = require("./rooms.cjs");

const args = lib.parseArgs(process.argv.slice(2), { flags: ["reduced-motion"] });
const [base, work, state] = args._;
if (!base || !work || !state) { console.error("usage: node shot.cjs <port-base> <workdir> <state> [--out dir] [--viewport WxH] [--reduced-motion] [--theme id] [--account name]"); process.exit(1); }
const out = path.resolve(args.out || path.join(work, "shots"));
fs.mkdirSync(out, { recursive: true });

const states = {
  async studio(page, inst) { await page.goto(`${inst.app}/manage`, { waitUntil: "load" }); await page.waitForTimeout(1200); },
  async "create-agent"(page, inst) {
    await states.studio(page, inst);
    await page.locator("button").filter({ hasText: /(创建|新建) Agent/ }).first().click();
    await page.waitForTimeout(1000);
  },
  async models(page, inst) { await states.studio(page, inst); await page.locator("button").filter({ hasText: /^模型/ }).first().click(); await page.waitForTimeout(1000); },
  async skills(page, inst) { await states.studio(page, inst); await page.locator("button").filter({ hasText: /^(Skill|技能)/ }).first().click(); await page.waitForTimeout(1000); },
  async memory(page, inst) { await page.goto(`${inst.app}/manage/memory`, { waitUntil: "load" }); await page.waitForTimeout(1200); },
  async "chat-empty"(page, inst) { await lib.openChat(page, inst); await lib.newSession(page); },
  async "chat-running"(page, inst) { await states["chat-empty"](page, inst); await lib.send(page, "帮我评估一下这个工作区"); await page.waitForTimeout(2500); },
  async "chat-confirm"(page, inst) {
    await states["chat-empty"](page, inst);
    await lib.send(page, "帮我评估一下这个工作区");
    const end = Date.now() + 30000;
    while (Date.now() < end) {
      if (await page.locator("button").filter({ hasText: /^(允许|批准)/ }).first().isVisible().catch(() => false)) break;
      await page.waitForTimeout(400);
    }
    await page.waitForTimeout(500);
  },
  async "chat-done"(page, inst) {
    await states["chat-empty"](page, inst);
    await lib.send(page, "帮我评估一下这个工作区");
    const end = Date.now() + 90000;
    while (Date.now() < end) {
      await lib.allowOnce(page);
      if (await page.evaluate(() => /下一步|建议的测试入口/.test(document.body.innerText) && !!document.querySelector(".input-card textarea"))) {
        if (await lib.waitForText(page, /保持|下一步/, 4000)) break;
      }
      await page.waitForTimeout(500);
    }
    await page.waitForTimeout(6000); // let the answer finish streaming
  },
  async "chat-question"(page, inst) { await states["chat-empty"](page, inst); await lib.send(page, "先向我提问，再评估工作区"); await lib.waitForText(page, /需要多细/, 20000); await page.waitForTimeout(500); },
  async "chat-error"(page, inst) { await states["chat-empty"](page, inst); await lib.send(page, "演示出错的情况"); await page.waitForTimeout(14000); },
  async "chat-long"(page, inst) { await states["chat-empty"](page, inst); await lib.send(page, "写一个很长的回答"); await page.waitForTimeout(16000); },
  async "chat-rich"(page, inst) { await states["chat-empty"](page, inst); await lib.send(page, "给我一个富文本的回答"); await page.waitForTimeout(9000); },

  // ── Assistant mode (ui-details 28): the sample Agent's assistant hands the job to a session ──
  async "assistant-running"(page, inst) {
    await page.goto(inst.chat, { waitUntil: "load" });
    await page.waitForTimeout(1500);
    const tab = page.locator(".ms-option", { hasText: "助理" }).first();
    if (await tab.isVisible().catch(() => false)) { await tab.click(); await page.waitForTimeout(1000); }
    await page.mouse.move(700, 5);
    await lib.send(page, "帮我评估一下这个工作区");
    await page.locator(".awc.tone-running").last().waitFor({ timeout: 30000 }).catch(() => {});
    await page.waitForTimeout(2000);
  },
  async "assistant-waiting"(page, inst) {
    await states["assistant-running"](page, inst);
    await page.locator("[data-testid=assistant-approvals]").waitFor({ timeout: 40000 }).catch(() => {});
    await page.waitForTimeout(800);
  },
  async "assistant-peek"(page, inst) {
    await states["assistant-waiting"](page, inst);
    await page.locator("[data-testid=assistant-sessions] .ws-open").first().click();
    await page.waitForTimeout(2500);
  },
  async "assistant-done"(page, inst) {
    await states["assistant-waiting"](page, inst);
    const end = Date.now() + 90000;
    while (Date.now() < end) {
      await lib.allowOnce(page);
      if (await page.locator(".awc.tone-done").last().isVisible().catch(() => false) && !(await page.locator(".awc.tone-running, .awc.tone-waiting").count())) break;
      await page.waitForTimeout(700);
    }
    await page.waitForTimeout(3500); // the assistant's own closing words
  },
  async "assistant-sessions"(page, inst) {
    await states["assistant-done"](page, inst);
    await page.locator("[data-testid=assistant-sessions] [role=radio]").nth(1).click();
    await page.waitForTimeout(500);
  },

  // ── Group conversation (ui-details 29): the sample room, as the account given by --account ──
  async "room-chat"(page, inst) {
    if (!inst.account) throw new Error("room-chat needs --account <name>");
    const room = (await rooms.roomFor(inst)) || (await rooms.seedRoom(base, work), await rooms.roomFor(inst));
    await page.goto(room.page, { waitUntil: "load" });
    await page.waitForTimeout(3500);
    await page.mouse.move(700, 5);
  },

  // ui-content: a long file, a wide table, a paging data table, a chart and a sequence diagram (boards 06, 18, 19).
  async "chat-blocks"(page, inst) { await states["chat-empty"](page, inst); await lib.send(page, "给我看各种内容块"); await lib.waitForText(page, /列表里的代码/, 30000); await page.waitForTimeout(3000); },
};

(async () => {
  if (!states[state]) { console.error(`unknown state "${state}". Known: ${Object.keys(states).join(", ")}`); process.exit(1); }
  const inst = lib.instance(base, work, args.account);
  const { browser, page } = await lib.open(inst, { viewport: args.viewport, reducedMotion: args["reduced-motion"], theme: args.theme });
  try {
    await states[state](page, inst);
    const suffix = `${args.theme ? `-${args.theme}` : ""}${args.account ? `-${args.account}` : ""}${args["reduced-motion"] ? "-reduced" : ""}`;
    const file = path.join(out, `${state}-${(args.viewport || "1440x900")}${suffix}.png`);
    await page.screenshot({ path: file });
    console.log(file);
  } finally { await browser.close(); }
})().catch((error) => { console.error(String(error).split("\n")[0]); process.exit(1); });
