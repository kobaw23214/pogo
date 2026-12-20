#!/usr/bin/env node
// What each account did, for an administrator (docs/work-report.md, phase
// five), walked on a trial instance in account mode:
//
//   1. alice uses her assistant, so she has model calls; bob does nothing;
//   2. alice may not read the numbers (403), the operator may;
//   3. the operator's usage page shows "各账号的活动": alice first, bob after,
//      numbers only, a total line, and the table as a CSV file;
//   4. alice's own usage page has no such section.
//
// Usage: node pogo/scripts/trial/usage-activity.cjs <port-base> <workdir> [--shots <dir>]
// The instance is one up.sh started with --accounts alice,bob.
const fs = require("fs");
const path = require("path");
const lib = require("./lib.cjs");

const args = lib.parseArgs(process.argv.slice(2), {});
const [base, work] = args._;
if (!base || !work) {
  console.error("usage: usage-activity.cjs <port-base> <workdir> [--shots <dir>]");
  process.exit(2);
}
const operator = lib.instance(base, path.resolve(work));
const alice = lib.instance(base, path.resolve(work), "alice");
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
    await sleep(200);
  }
}

async function shot(page, name) {
  if (shots) await page.screenshot({ path: path.join(shots, name), fullPage: true });
}

(async () => {
  // 1. alice asks her assistant something: model calls of hers.
  const mine = await lib.call(alice, "POST", "/api/me/assistant");
  await lib.call(alice, "POST", `/api/sessions/${encodeURIComponent(mine.session_id)}/messages`, { prompt: "快答：今天先做什么？" });
  await until("alice 的助理答完", async () => {
    const snap = (await lib.call(alice, "GET", `/api/sessions/${encodeURIComponent(mine.session_id)}?view=lite`)).snapshot || {};
    return !((snap.live && snap.live.active) || (snap.run && snap.run.active)) && (snap.messages || []).some((m) => m.role === "assistant");
  }, 30000);

  // 2. Who may read the numbers.
  const refused = await lib.call(alice, "GET", "/api/usage/activity").then(() => "", (e) => String(e.message));
  check(/: 403 /.test(refused), "alice 读不到各账号的活动（403）", refused);
  const reply = await lib.call(operator, "GET", "/api/usage/activity");
  const byName = Object.fromEntries((reply.rows || []).map((r) => [r.name, r]));
  check(byName.alice && byName.alice.calls >= 1 && byName.bob && byName.bob.calls === 0, "管理员读得到：alice 有模型调用，bob 没有", JSON.stringify(reply.rows));
  check(!JSON.stringify(reply).includes("今天先做什么"), "返回里没有 alice 说过的话");

  // 3. The operator's usage page.
  const { browser, page } = await lib.open(operator);
  try {
    await page.goto(`${operator.app}/manage/usage`, { waitUntil: "load" });
    const table = page.locator("[data-testid=usage-activity-table]");
    await until("各账号的活动表", async () => (await table.count()) > 0 && (await table.isVisible()));
    check(await page.getByText("各账号的活动").first().isVisible(), "用量页上有“各账号的活动”");
    const names = await table.locator("tbody th").allInnerTexts();
    check(names[0] === "alice" && names.includes("bob"), "做了事的账号在前：alice 在前，bob 在后", JSON.stringify(names));
    const foot = await table.locator("tfoot").innerText();
    check(/合计/.test(foot), "最后一行是合计", foot);
    check(await page.getByText("只有数字：不含会话标题、消息和文件名").first().isVisible(), "写明了只有数字");
    await shot(page, "1-operator.png");
    const [download] = await Promise.all([page.waitForEvent("download"), page.locator("[data-testid=usage-activity-download]").click()]);
    const file = await download.path();
    const csv = fs.readFileSync(file, "utf8");
    check(csv.startsWith("\ufeff账号,会话,新开的会话,用到的 Agent,") && /\r\nalice,/.test(csv) && /\r\n合计,/.test(csv), "下载的 CSV 有表头、alice 和合计", JSON.stringify(csv.slice(0, 160)));
    check(/^pogo-activity-\d{4}-\d{2}-\d{2}-\d{4}-\d{2}-\d{2}\.csv$/.test(download.suggestedFilename()), "文件名带着时间段", download.suggestedFilename());
  } finally {
    await browser.close();
  }

  // 4. alice's own usage page: her usage, no one else's activity.
  const as = await lib.open(alice);
  try {
    await as.page.goto(`${alice.app}/manage/usage`, { waitUntil: "load" });
    await until("alice 的用量页", async () => as.page.locator("[data-testid=usage-page]").isVisible());
    await sleep(1500);
    check((await as.page.locator("[data-testid=usage-activity]").count()) === 0, "alice 的用量页上没有各账号的活动");
    await shot(as.page, "2-alice.png");
  } finally {
    await as.browser.close();
  }
  console.log(failed ? `${failed} 项没过` : "全部通过");
  process.exit(failed ? 1 : 0);
})().catch((e) => {
  console.error(e);
  process.exit(1);
});
