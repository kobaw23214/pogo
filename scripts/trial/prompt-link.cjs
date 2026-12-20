#!/usr/bin/env node
// Links with words for the box (docs/prompt-links.md), walked on a trial
// instance:
//
//   1. /a/<agent>?prompt=… opens a new conversation draft with the words in
//      the box, sends nothing, says so, and takes them out of the address;
//      Enter then sends them as the person's own message;
//   2. with c=<conversation> they go after the draft the person left there;
//   3. on 我的助理 they go in its one conversation;
//   4. a control command is not put in the box.
//
// Usage: node pogo/scripts/trial/prompt-link.cjs <port-base> <workdir> [--shots <dir>]
// The instance is one up.sh started (single-user).
const fs = require("fs");
const path = require("path");
const lib = require("./lib.cjs");

const args = lib.parseArgs(process.argv.slice(2), {});
const [base, work] = args._;
if (!base || !work) {
  console.error("usage: prompt-link.cjs <port-base> <workdir> [--shots <dir>]");
  process.exit(2);
}
const inst = lib.instance(base, path.resolve(work));
const api = (method, route, body) => lib.call(inst, method, route, body);
const shots = args.shots ? path.resolve(args.shots) : "";
if (shots) fs.mkdirSync(shots, { recursive: true });
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

let failed = 0;
function check(ok, label, detail = "") {
  console.log(`${ok ? "通过" : "没过"}  ${label}${!ok && detail ? `\n      ${detail}` : ""}`);
  if (!ok) failed += 1;
}

async function until(label, probe, ms = 20000) {
  const end = Date.now() + ms;
  for (;;) {
    const got = await probe().catch(() => null);
    if (got) return got;
    if (Date.now() > end) throw new Error(`等了 ${ms / 1000} 秒还没有：${label}`);
    await sleep(150);
  }
}

async function shot(page, name) {
  if (shots) await page.screenshot({ path: path.join(shots, name) });
}

const sessionsOf = async (agent) => {
  const got = await api("GET", `/api/apps/${encodeURIComponent(agent)}/sessions`);
  return (Array.isArray(got) ? got : got.sessions || []).map((s) => s.id);
};
const boxText = async (box) => box.inputValue().catch(async () => box.innerText());

(async () => {
  const agent = inst.agentId;
  const mine = await api("POST", "/api/me/assistant");
  const { browser, page } = await lib.open(inst);
  try {
    // 1. A new conversation with the words in the box; nothing is sent.
    const before = await sessionsOf(agent);
    const words = "写一份本周周报\n分三段：做完的、在做的、下周的";
    await page.goto(`${inst.app}/a/${encodeURIComponent(agent)}?prompt=${encodeURIComponent(words)}`, { waitUntil: "load" });
    const box = lib.composer(page);
    await until("输入框里有链接的话", async () => (await boxText(box)) === words);
    check(true, "打开链接后，输入框里是链接里的两行话");
    check(await lib.waitForText(page, /链接里的话已经填进输入框，看过再发送/, 5000), "提示“链接里的话已经填进输入框”");
    check(!new URL(page.url()).searchParams.has("prompt"), "地址栏里不再有 prompt=", page.url());
    await sleep(800);
    check((await sessionsOf(agent)).length === before.length, "什么也没发：没有新建会话");
    await shot(page, "1-filled.png");
    await box.click();
    await page.keyboard.press("End");
    await page.keyboard.press("Enter");
    const after = await until("按回车后建了会话", async () => {
      const now = await sessionsOf(agent);
      return now.length > before.length ? now : null;
    });
    const sid = after.find((id) => !before.includes(id));
    const sent = await until("这句话进了会话", async () => {
      const snap = (await api("GET", `/api/sessions/${encodeURIComponent(sid)}`)).snapshot || {};
      return (snap.messages || []).find((m) => m.role === "user");
    });
    check(JSON.stringify(sent.content || []).includes("写一份本周周报"), "按回车后，它作为人自己的消息发了出去");

    // 2. After the draft the person left in a conversation.
    const talk = (await api("POST", `/api/apps/${encodeURIComponent(agent)}/sessions`, {})).id;
    await api("POST", `/api/sessions/${encodeURIComponent(talk)}/messages`, { prompt: "快答：讲一下入口文件" });
    await page.goto(`${inst.app}/a/${encodeURIComponent(agent)}?c=${encodeURIComponent(talk)}`, { waitUntil: "load" });
    await sleep(1500);
    const box2 = lib.composer(page);
    await box2.click();
    await page.keyboard.type("我自己的草稿", { delay: 10 });
    await sleep(600);
    await page.goto(`${inst.app}/a/${encodeURIComponent(agent)}?c=${encodeURIComponent(talk)}&prompt=${encodeURIComponent("再补一句：给出处")}`, { waitUntil: "load" });
    const box3 = lib.composer(page);
    const merged = await until("草稿后面接上了链接的话", async () => {
      const text = await boxText(box3);
      return text.includes("再补一句") ? text : null;
    }).catch(() => "");
    check(merged === "我自己的草稿\n\n再补一句：给出处", "带 c= 的链接接在那场会话的草稿后面", JSON.stringify(merged));
    check(await lib.waitForText(page, /链接里的话接在了你的草稿后面/, 5000), "提示“接在了你的草稿后面”");
    check(new URL(page.url()).searchParams.get("c") === talk && !new URL(page.url()).searchParams.has("prompt"), "地址里还是那场会话，没有 prompt=", page.url());
    await shot(page, "2-appended.png");
    await box3.fill("");
    await sleep(400);

    // 3. 我的助理: its one conversation.
    await page.goto(`${inst.app}/a/${encodeURIComponent(mine.agent_id)}?prompt=${encodeURIComponent("今天有什么在等我？")}`, { waitUntil: "load" });
    const box4 = lib.composer(page);
    await until("助理的输入框里有链接的话", async () => (await boxText(box4)) === "今天有什么在等我？");
    check(true, "我的助理的输入框里是链接里的话");
    await sleep(800);
    const params = new URL(page.url()).searchParams;
    check(!params.has("prompt") && (!params.has("c") || params.get("c") === mine.session_id), "在助理那一场对话里，没有开新对话", page.url());
    await shot(page, "3-assistant.png");
    await box4.fill("");
    await sleep(400);

    // 4. A control command is not put in.
    await page.goto(`${inst.app}/a/${encodeURIComponent(agent)}?c=${encodeURIComponent(talk)}&prompt=${encodeURIComponent("/compact")}`, { waitUntil: "load" });
    check(await lib.waitForText(page, /链接里是一条控制命令，没有填进输入框/, 8000), "控制命令不填，并说明原因");
    check(!(await boxText(lib.composer(page))).includes("/compact"), "输入框里没有 /compact");
    await shot(page, "4-refused.png");
  } finally {
    await browser.close();
  }
  console.log(failed ? `${failed} 项没过` : "全部通过");
  process.exit(failed ? 1 : 0);
})().catch((e) => {
  console.error(e);
  process.exit(1);
});
