// A reply after a command started in the background (core-finish, 11-19): the
// session the user exported as session-3, replayed with the scripted model.
// The reply that started `sleep` went on — "稍候", a loop of "等待", a line in
// the user's voice, and a search for what that line asked. The host's guard
// now ends that reply at its budget, and nothing of the line or the search
// reaches the record or runs; the command's result starts a run of its own.
const fs = require("fs");
const path = require("path");
const { mainText, openChat, freshSession, send } = require("./page.cjs");

const cases = [];
const test = (name, title, run, opts = {}) => cases.push({ name, title, run, ...opts });

const transcript = (inst, sid) => path.join(inst.work, "home", ".pogo", "sessions", `${sid}.jsonl`);
const entries = (file) => {
  try {
    return fs.readFileSync(file, "utf8").split("\n").filter((line) => line.trim()).map((line) => JSON.parse(line));
  } catch {
    return [];
  }
};
const textOf = (m) => (m.content || []).filter((b) => b.type === "text").map((b) => b.text).join("");

test("background-chatter", "启动后台命令以后还在“等待…”、编出一行 User:：这一轮在预算处干净地结束，那一行和它后面的搜索不进记录、不执行；后台命令的结果来了另起一轮回报（session-3 的复现）", async (t) => {
  const { page, inst } = t;
  await openChat(t);
  await freshSession(t);
  const sid = await send(t, "演示后台乱跑：两秒后看一下金价");

  t.step("后台命令的结果另起一轮回报");
  await t.until("回报出来", async () => /后台命令结束：三分钟后的金价是 3721\.65/.test(await mainText(page)), 40000, 500)
    .then(() => t.check(true, "后台命令结束后另起一轮回报了结果"), () => t.check(false, "后台命令结束后另起一轮回报了结果"));

  t.step("启动后台命令以后的那条回复");
  const list = entries(transcript(inst, sid));
  const replies = list.filter((e) => e.type === "message" && e.message && e.message.role === "assistant").map((e) => e.message);
  const cut = replies.find((m) => m.cut);
  t.check(!!cut, `那条回复被宿主截断（cut=${cut ? cut.cut : "没有"}）`);
  const kept = cut ? [...textOf(cut)].length : 0;
  t.check(cut && kept > 0 && kept <= 400, `留下的文字不超过 400 字（${kept} 字）`);
  t.check(!replies.some((m) => /User:|查一下任务/.test(textOf(m))), "记录里没有编出来的 User: 那一行");
  const calls = replies.flatMap((m) => (m.content || []).filter((b) => b.type === "tool_use"));
  t.check(calls.length === 1 && /sleep 2/.test(JSON.stringify(calls[0].input || {})), `只有启动后台命令那一次调用，没有后面的搜索（${calls.map((c) => JSON.stringify(c.input || {})).join("；")}）`);
  const shown = await mainText(page);
  t.check(!/User: 查一下任务/.test(shown), "页面上没有那一行");
  t.check(!/(等待。等待。等待。等待通知。){2}/.test(shown), "页面上没有成串的“等待”");

  t.step("模型收到的请求");
  // The conversation's own requests carry its tools; the follow-up suggestions after each run carry none.
  const asked = fs.readFileSync(path.join(inst.work, "logs", "mock-requests.jsonl"), "utf8").split("\n").filter((line) => line.includes("演示后台乱跑"))
    .map((line) => JSON.parse(line)).filter((r) => r.tools > 0);
  const afterReceipt = asked.filter((r) => (r.roles || []).includes("tool"));
  t.check(asked.length === 3, `对话自己一共三次请求：启动、那条回复、回报（${asked.length} 次）`);
  t.check(afterReceipt.length >= 1 && (afterReceipt[0].stop || []).includes("\nUser:"), `回执之后的那次请求带着角色停止词（${afterReceipt.length ? JSON.stringify(afterReceipt[0].stop) : "没有这次请求"}）`);
  t.check(!(asked[0].stop), "第一次请求不带停止词");
}, { timeout: 90000 });

module.exports = cases;
