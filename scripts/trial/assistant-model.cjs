#!/usr/bin/env node
// "我的助理"'s models (docs/super-agent-design.md §18), walked on a trial
// instance up.sh started (single-user; its providers.json has demo-model, the
// default, demo-fast and demo-small, all on the scripted model):
//
//   1. the assistant's model picker offers all three, on the default;
//   2. the Models page's save (PUT /api/config, as the page sends it) makes
//      demo-small the default: the conversation is on it, its page says so;
//   3. demo-fast picked in the conversation's picker, the default changed to
//      demo-model: the conversation keeps demo-fast, and its next request
//      asks the scripted model for demo-fast;
//   4. demo-fast taken off the Models page: the conversation is on the
//      default again.
//
// Usage: node pogo/scripts/trial/assistant-model.cjs <port-base> <workdir> [--out <dir>]
// providers.json is put back as it was when it ends. --out keeps a picture of
// each step.
const fs = require("fs");
const path = require("path");
const lib = require("./lib.cjs");

const args = lib.parseArgs(process.argv.slice(2), {});
const [base, work] = args._;
if (!base || !work) {
  console.error("usage: assistant-model.cjs <port-base> <workdir> [--out <dir>]");
  process.exit(2);
}
const inst = lib.instance(base, path.resolve(work));
const api = (method, route, body) => lib.call(inst, method, route, body);
const mockLog = path.join(inst.work, "logs", "mock-requests.jsonl");
const out = args.out ? path.resolve(args.out) : "";
if (out) fs.mkdirSync(out, { recursive: true });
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

async function idle(sid) {
  await sleep(300);
  await until(`会话 ${sid} 停下`, async () => {
    const snap = (await api("GET", `/api/sessions/${encodeURIComponent(sid)}?view=lite`)).snapshot || {};
    return !((snap.live && snap.live.active) || (snap.run && snap.run.active));
  }, 30000);
}

/** The Models page's save of file with these changes. */
async function saveModels(file, change) {
  const saved = await api("PUT", "/api/config", { file: change({ ...file }) });
  if (saved.warnings && saved.warnings.length) console.log(`      保存时的提示：${saved.warnings.join("；")}`);
}

function requestsFor(text) {
  try {
    return fs.readFileSync(mockLog, "utf8").split("\n").filter(Boolean).map((l) => JSON.parse(l))
      .filter((r) => (r.users || []).some((u) => String(u).includes(text)));
  } catch { return []; }
}

(async () => {
  const original = (await api("GET", "/api/config")).file;
  const mine = await api("POST", "/api/me/assistant", {});
  const caps = () => api("GET", `/api/apps/${encodeURIComponent(mine.agent_id)}/sessions/${encodeURIComponent(mine.session_id)}/capabilities`);
  const { browser, page } = await lib.open(inst);
  const picker = page.locator("[data-testid=model-picker]").first();
  const openAssistant = async () => {
    await page.goto(`${inst.app}/a/${encodeURIComponent(mine.agent_id)}?c=${encodeURIComponent(mine.session_id)}`, { waitUntil: "load" });
    await picker.waitFor({ state: "visible", timeout: 15000 });
    await page.waitForTimeout(1500);
  };
  const shot = async (name) => { if (out) await page.screenshot({ path: path.join(out, name) }); };
  try {
    // From the default, in a conversation that has not chosen another model
    // (a walk before this one may have left it on its own choice).
    await saveModels(original, (f) => ({ ...f, default: "demo-model" }));
    await idle(mine.session_id);
    await api("POST", `/api/sessions/${encodeURIComponent(mine.session_id)}/control`, { action: "set_model", model: "demo-model" });

    // 1. Every model on the Models page, the default in effect.
    await openAssistant();
    let now = await caps();
    check(now.model === "demo-model" && JSON.stringify(now.models) === JSON.stringify(["demo-model", "demo-fast", "demo-small"]),
      "助理能选全部三个模型，用的是默认的 demo-model", JSON.stringify({ model: now.model, models: now.models }));
    check(!(await picker.isDisabled()), "模型选择器能点");
    await picker.click();
    await page.waitForTimeout(500);
    const rows = (await page.locator("[role=menuitemradio], [role=menuitem]").allInnerTexts()).map((r) => r.split(/\s/)[0]);
    check(["demo-model", "demo-fast", "demo-small"].every((m) => rows.includes(m)), "点开列出三个模型", JSON.stringify(rows));
    await shot("1-picker.png");
    await page.keyboard.press("Escape");

    // 2. A new default on the Models page reaches the conversation.
    await saveModels(original, (f) => ({ ...f, default: "demo-small" }));
    now = await caps();
    check(now.model === "demo-small", "默认改成 demo-small 后对话也是 demo-small", now.model);
    await openAssistant();
    check((await picker.innerText()).trim() === "demo-small", "页面上的选择器显示 demo-small", await picker.innerText());
    await shot("2-new-default.png");

    // 3. The conversation's own choice outlasts the next default.
    await picker.click();
    await page.waitForTimeout(400);
    await page.locator("[role=menuitemradio], [role=menuitem]").filter({ hasText: "demo-fast" }).first().click();
    await until("对话换到 demo-fast", async () => (await caps()).model === "demo-fast");
    await saveModels(original, (f) => ({ ...f, default: "demo-model" }));
    now = await caps();
    check(now.model === "demo-fast", "自己选了 demo-fast，默认改回 demo-model 后仍是 demo-fast", now.model);
    await openAssistant();
    check((await picker.innerText()).trim() === "demo-fast", "页面上的选择器显示 demo-fast", await picker.innerText());
    const ask = `模型走查 ${Date.now()}：写一段很长的回答`;
    await lib.send(page, ask);
    const asked = await until("假模型收到这一问", async () => requestsFor(ask)[0]);
    check(asked.model === "demo-fast", "这一问的请求用的是 demo-fast", asked.model);
    await idle(mine.session_id);
    await shot("3-own-choice.png");

    // 4. Its model taken away: back on the default.
    await saveModels(original, (f) => ({ ...f, default: "demo-model", models: (f.models || []).filter((m) => m.id !== "demo-fast") }));
    now = await caps();
    check(now.model === "demo-model" && !now.models.includes("demo-fast"), "demo-fast 删掉后对话回到默认的 demo-model", JSON.stringify({ model: now.model, models: now.models }));
  } catch (err) {
    check(false, "走查没走完", err.message);
  } finally {
    await browser.close();
    await api("PUT", "/api/config", { file: original }).catch((err) => check(false, "放回 providers.json", err.message));
  }
  console.log(failed ? `${failed} 项没过` : "全部通过");
  process.exit(failed ? 1 : 0);
})();
