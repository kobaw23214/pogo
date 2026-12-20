#!/usr/bin/env node
// The results not looked at yet (docs/work-report.md, phase six), walked on a
// trial instance:
//
//   1. a scheduled task of the instance's Agent runs after the account's inbox
//      was made: the task center marks the task, counts the run on the runs
//      pill, marks its row, and offers to mark all read;
//   2. opening the run makes it no longer news, on the page and on the server;
//   3. another run, not opened, is in 我的助理's brief;
//   4. "全部标为已读" marks the Agent's runs read.
//
// Usage: node pogo/scripts/trial/result-inbox.cjs <port-base> <workdir> [--shots <dir>]
// The instance is one up.sh started (single-user).
const fs = require("fs");
const path = require("path");
const lib = require("./lib.cjs");

const args = lib.parseArgs(process.argv.slice(2), {});
const [base, work] = args._;
if (!base || !work) {
  console.error("usage: result-inbox.cjs <port-base> <workdir> [--shots <dir>]");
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

async function until(label, probe, ms = 30000) {
  const end = Date.now() + ms;
  for (;;) {
    const got = await probe().catch(() => null);
    if (got) return got;
    if (Date.now() > end) throw new Error(`等了 ${ms / 1000} 秒还没有：${label}`);
    await sleep(200);
  }
}

async function shot(page, name) {
  if (shots) await page.screenshot({ path: path.join(shots, name) });
}

// A run of the job, started now and waited for until it ended.
async function runNow(job) {
  const before = ((await api("GET", `/api/tasks?agent_id=${encodeURIComponent(inst.agentId)}`)).runs || []).filter((r) => r.task_id === `schedule:${job.id}`).length;
  await api("POST", `/api/schedule/jobs/${encodeURIComponent(job.id)}/run-now`);
  return until("定时任务跑完", async () => {
    const runs = ((await api("GET", `/api/tasks?agent_id=${encodeURIComponent(inst.agentId)}`)).runs || []).filter((r) => r.task_id === `schedule:${job.id}`);
    const ended = runs.filter((r) => ["completed", "failed", "interrupted", "cancelled"].includes(r.status));
    return ended.length > before ? ended.sort((a, b) => b.created_at - a.created_at)[0] : null;
  }, 60000);
}

async function openTaskCenter(page) {
  await page.goto(`${inst.app}/a/${encodeURIComponent(inst.agentId)}`, { waitUntil: "load" });
  await page.locator('button[data-mode="session"]:visible, [data-testid="attach-add"]:visible').first().waitFor();
  const sessionMode = page.locator('button[data-mode="session"]');
  if (await sessionMode.isVisible() && (await sessionMode.getAttribute("aria-pressed")) !== "true") await sessionMode.click();
  await page.locator('[data-testid="attach-add"]:visible').click();
  await page.locator('[data-pg-menu-key="automations"]').click();
  await page.getByTestId("task-center").waitFor();
  await sleep(800);
}

(async () => {
  // The inbox is made before the runs, so they are news; what this Agent ran
  // before the walk is not its news.
  await api("GET", "/api/tasks/inbox");
  await api("POST", "/api/tasks/inbox/seen", { agent_id: inst.agentId });
  await sleep(50);
  const talk = (await api("POST", `/api/apps/${encodeURIComponent(inst.agentId)}/sessions`, {})).id;
  const tz = Intl.DateTimeFormat().resolvedOptions().timeZone;
  const tag = String(Date.now() % 100000);
  const job = (await api("POST", "/api/schedule/jobs", { agent_id: inst.agentId, source_session_id: talk, name: `points-${tag}`, title: "今天的要点",
    prompt: "快答：整理今天的要点", timezone: tz, kind: "cron", cron: "0 3 * * *" })).job;
  const first = await runNow(job);

  const { browser, page } = await lib.open(inst);
  try {
    // 1. The task center says what is news.
    await openTaskCenter(page);
    const center = page.getByTestId("task-center");
    check(await center.locator('[data-testid="task-unread"]').count() === 1, "任务列表里，这个任务名后面有一个新结果的点");
    await center.getByRole("tab", { name: /运行记录/ }).click();
    await sleep(500);
    const pill = await center.getByRole("tab", { name: /运行记录/ }).innerText();
    check(/运行记录\s*1/.test(pill), "“运行记录”上数着 1 个新结果", pill);
    const row = center.locator(`[data-testid="task-run-list"] li[data-unread]`);
    check(await row.count() === 1 && (await row.first().innerText()).includes("今天的要点"), "那次运行的行标成了新结果");
    check(await center.getByTestId("task-mark-all-read").isVisible(), "有“全部标为已读”");
    await shot(page, "1-unread.png");

    // 2. Opened, it is no longer news.
    await center.locator(`[data-run-id="${first.id}"]`).click();
    await sleep(600);
    await center.getByTestId("task-back").click();
    await sleep(600);
    check(await center.locator(`[data-testid="task-run-list"] li[data-unread]`).count() === 0, "打开看过以后，行上不再标新");
    const inbox = await api("GET", "/api/tasks/inbox");
    check(inbox.opened.includes(first.id), "服务端也记下了它打开过", JSON.stringify(inbox.opened));

    // 3. Another run, not opened: in the brief.
    const second = await runNow(job);
    const mine = await api("POST", "/api/me/assistant");
    const snapshot = async () => (await api("GET", `/api/sessions/${encodeURIComponent(mine.session_id)}`)).snapshot || {};
    const reportCalls = (snap) => (snap.messages || []).flatMap((m) => m.content || []).filter((b) => b.type === "tool_use" && b.name === "activity_report");
    const asked = reportCalls(await snapshot()).length;
    await page.goto(`${inst.app}/a/${encodeURIComponent(mine.agent_id)}`, { waitUntil: "load" });
    await sleep(1500);
    const box = lib.composer(page);
    await box.click();
    await page.keyboard.type("/brief", { delay: 10 });
    await page.keyboard.press("Escape");
    await page.keyboard.press("Enter");
    // This brief, not one an earlier walk left in the conversation.
    const snap = await until("这一份简报写完", async () => {
      const now = await snapshot();
      const done = reportCalls(now).length > asked && !((now.live && now.live.active) || (now.run && now.run.active));
      return done ? now : null;
    }, 60000);
    const calls = reportCalls(snap);
    // Results are keyed by call id, not kept in order: the newest call's.
    const facts = ((snap.results || {})[calls[calls.length - 1].id] || {}).text || "";
    const answer = (snap.messages || []).filter((m) => m.role === "assistant").flatMap((m) => m.content || []).filter((b) => b.type === "text").map((b) => b.text || "").pop() || "";
    check(/还没看的结果（1）/.test(answer), "简报里写着还没看的结果有 1 个", answer.slice(0, 300));
    check(facts.includes("## Results not looked at yet: 1") && facts.includes(`task_session=${second.session_id}`), "底稿里是第二次运行，带着它的链接", facts.slice(0, 600));
    await shot(page, "2-brief.png");

    // 4. All of the Agent's runs, read at once.
    await openTaskCenter(page);
    await center.getByRole("tab", { name: /运行记录/ }).click();
    await sleep(500);
    check(await center.locator(`[data-testid="task-run-list"] li[data-unread]`).count() === 1, "第二次运行是新的");
    await center.getByTestId("task-mark-all-read").click();
    await sleep(800);
    check(await center.locator(`[data-testid="task-run-list"] li[data-unread]`).count() === 0 && !(await center.getByTestId("task-mark-all-read").count()), "“全部标为已读”以后没有新结果了");
    const seen = await api("GET", "/api/tasks/inbox");
    check(seen.seen[inst.agentId] > 0, "服务端记下了这个 Agent 看过的时间", JSON.stringify(seen.seen));
    await shot(page, "3-all-read.png");
  } finally {
    await browser.close();
  }
  console.log(failed ? `${failed} 项没过` : "全部通过");
  process.exit(failed ? 1 : 0);
})().catch((e) => {
  console.error(e);
  process.exit(1);
});
