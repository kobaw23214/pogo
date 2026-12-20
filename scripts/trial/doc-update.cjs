#!/usr/bin/env node
// Keeping a document current (docs/work-report.md, phase seven), walked on a
// trial instance with the scripted model's document scene:
//
//   1. the task center's "定期更新文档" opens a dialog that refuses a path
//      outside the workspace, says what the task will do, and makes a task
//      that the list shows;
//   2. run now, the update goes in and the person's first version is kept;
//   3. run again with the person changing the document meanwhile: theirs
//      stays, and the update is put beside it.
//
// Usage: node pogo/scripts/trial/doc-update.cjs <port-base> <workdir> [--shots <dir>]
// The instance is one up.sh started (single-user). The document is written
// and changed on disk, as a person editing it would.
const fs = require("fs");
const path = require("path");
const lib = require("./lib.cjs");

const args = lib.parseArgs(process.argv.slice(2), {});
const [base, work] = args._;
if (!base || !work) {
  console.error("usage: doc-update.cjs <port-base> <workdir> [--shots <dir>]");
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

const agent = inst.agentId;
const runsOf = async (taskId) => ((await api("GET", `/api/tasks?agent_id=${encodeURIComponent(agent)}`)).runs || []).filter((r) => r.task_id === taskId);
// A run of the task, waited for until it ended; act runs while it goes.
async function runNow(job, act) {
  const before = (await runsOf(`schedule:${job.id}`)).length;
  await api("POST", `/api/schedule/jobs/${encodeURIComponent(job.id)}/run-now`);
  if (act) await act();
  return until("那次运行结束", async () => {
    const runs = await runsOf(`schedule:${job.id}`);
    const ended = runs.filter((r) => ["completed", "failed", "interrupted", "cancelled"].includes(r.status));
    return ended.length > before ? ended.sort((a, b) => b.created_at - a.created_at)[0] : null;
  }, 60000);
}

(async () => {
  const talk = (await api("POST", `/api/apps/${encodeURIComponent(agent)}/sessions`, {})).id;
  const list = await api("GET", `/api/apps/${encodeURIComponent(agent)}/sessions`);
  const cwd = (Array.isArray(list) ? list : list.sessions || []).find((s) => s.id === talk).cwd;
  const tag = String(Date.now() % 100000);
  const rel = `notes/weekly-${tag}.md`;
  const doc = path.join(cwd, rel);
  fs.mkdirSync(path.dirname(doc), { recursive: true });
  fs.writeFileSync(doc, "# 周报\n\n人写的第一版\n");

  const { browser, page } = await lib.open(inst);
  try {
    // 1. The dialog.
    await page.goto(`${inst.app}/a/${encodeURIComponent(agent)}?c=${encodeURIComponent(talk)}`, { waitUntil: "load" });
    await page.locator('button[data-mode="session"]:visible, [data-testid="attach-add"]:visible').first().waitFor();
    const sessionMode = page.locator('button[data-mode="session"]');
    if (await sessionMode.isVisible() && (await sessionMode.getAttribute("aria-pressed")) !== "true") await sessionMode.click();
    await page.locator('[data-testid="attach-add"]:visible').click();
    await page.locator('[data-pg-menu-key="automations"]').click();
    const center = page.getByTestId("task-center");
    await center.waitFor();
    await center.getByTestId("doc-update-open").click();
    const dialog = page.getByTestId("doc-update-dialog");
    await dialog.waitFor();
    await dialog.getByTestId("doc-update-path").fill("../outside.md");
    await sleep(200);
    check(await dialog.getByText("要写成工作区里文本文档的路径").isVisible(), "工作区外的路径当场被指出");
    await dialog.getByTestId("doc-update-path").fill(rel);
    await dialog.getByTestId("doc-update-request").fill("补上这周的进展（演示慢一点）");
    const summary = await dialog.getByTestId("doc-update-summary").innerText();
    check(summary.includes(`每周一 09:00 新开一场对话更新 ${rel}`) && summary.includes("被人改过，就不覆盖"), "说明里写了什么时候、更新哪份、被人改过时怎么办", summary);
    await shot(page, "1-dialog.png");
    await dialog.getByTestId("doc-update-submit").click();
    check(await lib.waitForText(page, new RegExp(`设好了：每周一 09:00 更新 weekly-${tag}\\.md`), 8000), "设好后有提示");
    const name = `定期更新 · weekly-${tag}.md`;
    check(await lib.waitForText(page, new RegExp(name.replace(/[.·]/g, ".")), 8000), "任务列表里有这个任务");
    await shot(page, "2-listed.png");
    const job = ((await api("GET", `/api/schedule/jobs?agent_id=${encodeURIComponent(agent)}`)).jobs || []).find((j) => (j.title || "").startsWith(name));
    check(!!job && !job.continue_session_id && (job.prompt || "").startsWith(`定期更新文档：${rel}\n`), "建出的是每次新开对话、提示第一行写着文档的任务", JSON.stringify(job || null).slice(0, 300));

    // 2. Run now: the update goes in, the person's version kept once.
    const first = await runNow(job);
    const updated = fs.readFileSync(doc, "utf8");
    check(first.status === "completed" && updated.includes("更新于") && updated.includes("补上这周的进展"), "跑完以后文档换成了新的", JSON.stringify({ status: first.status, error: first.error, updated }));
    check(fs.readFileSync(path.join(cwd, ".pogo/doc-updates", `${rel}.previous`), "utf8").includes("人写的第一版"), "替换下来的上一版留在 .pogo/doc-updates 里");
    check((first.summary || "").startsWith(`已更新 ${rel}`), "这次运行的摘要写着已更新", first.summary);

    // 3. A person changes the document while the next run works on it.
    const second = await runNow(job, async () => {
      await sleep(1000);
      fs.writeFileSync(doc, "# 周报\n\n人在这一轮里改的\n");
    });
    const beside = fs.readdirSync(path.dirname(doc)).filter((f) => f.startsWith(`weekly-${tag}.update-`));
    check(second.status === "completed" && fs.readFileSync(doc, "utf8").includes("人在这一轮里改的"), "这一轮里被人改过：文档还是人改的", JSON.stringify({ status: second.status, error: second.error }));
    check(beside.length === 1 && fs.readFileSync(path.join(path.dirname(doc), beside[0]), "utf8").includes("更新于"), "这次的更新放在了文档旁边", JSON.stringify(beside));
    check((second.summary || "").includes("被人改过，没有覆盖"), "摘要写着没有覆盖、另存在哪", second.summary);
    await page.reload({ waitUntil: "load" });
    await sleep(1500);
  } finally {
    await browser.close();
  }
  console.log(failed ? `${failed} 项没过` : "全部通过");
  process.exit(failed ? 1 : 0);
})().catch((e) => {
  console.error(e);
  process.exit(1);
});
