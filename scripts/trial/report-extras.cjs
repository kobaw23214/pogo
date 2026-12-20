#!/usr/bin/env node
// The work report's phase four (docs/work-report.md), walked on a trial
// instance with the scripted model's report and brief scenes:
//
//   1. a request made in three conversations is in the report as one that
//      could become a Skill, with a link; the report shows the calls by day
//      as a chart, and no longer offers to be made on a schedule (taken out
//      2026-12-04);
//   2. the Skill link opens the Agent with the request in its box, sending
//      nothing;
//   3. the usage page's "我这段时间的工作报表" opens the assistant with the
//      report card in its box and "7d" after it.
//
// Usage: node pogo/scripts/trial/report-extras.cjs <port-base> <workdir> [--shots <dir>]
// The instance is one up.sh started (single-user).
const fs = require("fs");
const path = require("path");
const lib = require("./lib.cjs");

const args = lib.parseArgs(process.argv.slice(2), {});
const [base, work] = args._;
if (!base || !work) {
  console.error("usage: report-extras.cjs <port-base> <workdir> [--shots <dir>]");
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

async function idle(sid) {
  await sleep(300);
  await until(`会话 ${sid} 停下`, async () => {
    const snap = (await api("GET", `/api/sessions/${encodeURIComponent(sid)}?view=lite`)).snapshot || {};
    return !((snap.live && snap.live.active) || (snap.run && snap.run.active));
  }, 30000);
}

async function shot(page, name) {
  if (shots) await page.screenshot({ path: path.join(shots, name) });
}

const boxText = async (box) => box.inputValue().catch(async () => box.innerText());
const sessionsOf = async (agent) => {
  const got = await api("GET", `/api/apps/${encodeURIComponent(agent)}/sessions`);
  return (Array.isArray(got) ? got : got.sessions || []).map((s) => s.id);
};

// Clicks a link of the answer: a link in a conversation is the browser's,
// and the page it opens loads in place.
async function follow(page, link) {
  await Promise.all([page.waitForNavigation({ waitUntil: "load" }), link.click()]);
  return page;
}

(async () => {
  const agent = inst.agentId;
  const request = "快答：把这段话翻译成英文";
  for (let i = 0; i < 3; i++) {
    const sid = (await api("POST", `/api/apps/${encodeURIComponent(agent)}/sessions`, {})).id;
    await api("POST", `/api/sessions/${encodeURIComponent(sid)}/messages`, { prompt: request });
    await idle(sid);
  }
  const mine = await api("POST", "/api/me/assistant");
  const { browser, page } = await lib.open(inst);
  try {
    // 1. The report: a Skill for the repeated request, the chart, the offer.
    await page.goto(`${inst.app}/a/${encodeURIComponent(mine.agent_id)}`, { waitUntil: "load" });
    await sleep(1500);
    const box = lib.composer(page);
    await box.click();
    await page.keyboard.type("/report 7d", { delay: 10 });
    await page.keyboard.press("Enter");
    check(await lib.waitForText(page, /可以存成技能/, 30000), "报表里有“可以存成技能”");
    await idle(mine.session_id);
    await sleep(1000);
    const skill = page.locator("a", { hasText: "存成技能" }).last();
    const skillHref = (await skill.getAttribute("href")) || "";
    const asked = new URL(skillHref, inst.app).searchParams.get("prompt") || "";
    check(skillHref.startsWith(`/a/${encodeURIComponent(agent)}?prompt=`) && asked.includes(`“${request}”`) && asked.includes("整理成一个技能"),
      "链接指向那个 Agent，预填的是把这件事整理成技能", skillHref);
    check(await page.locator(".echarts-diagram").count() > 0, "报表里有按天的调用图");
    check(await page.locator("a[href*='schedule=']").count() === 0, "报表末尾不再有设成定时的链接");
    await shot(page, "1-report.png");

    // 2. The Skill link: the Agent, a new conversation, the words in its box.
    const before = (await sessionsOf(agent)).length;
    const tab = await follow(page, skill);
    const tabBox = lib.composer(tab);
    const filled = await until("Agent 的输入框里有预填", async () => {
      const text = await boxText(tabBox);
      return text.includes("整理成一个技能") ? text : null;
    }).catch(() => "");
    check(filled.startsWith("我最近反复让你做这件事：“快答：把这段话翻译成英文”"), "打开的 Agent 输入框里是那句请求", filled);
    check(!new URL(tab.url()).searchParams.has("prompt"), "地址里不再有 prompt=", tab.url());
    await sleep(600);
    check((await sessionsOf(agent)).length === before, "什么也没发");
    await shot(tab, "2-skill-link.png");
    await page.goto(`${inst.app}/a/${encodeURIComponent(mine.agent_id)}`, { waitUntil: "load" });
    await sleep(1500);

    // 3. The usage page's button: the assistant with the report card and
    //    "7d" in its box.
    await page.goto(`${inst.app}/manage/usage`, { waitUntil: "load" });
    await page.locator("[data-testid=usage-report]").click();
    await until("到了助理页", async () => new URL(page.url()).pathname === `/a/${encodeURIComponent(mine.agent_id)}`);
    const usageBox = lib.composer(page);
    const fromUsage = await until("助理的输入框里有报表卡片和 7d", async () => {
      const text = await boxText(usageBox);
      return text && (await page.locator("[data-testid=composer-token][data-kind=report]").count()) > 0 ? text : null;
    }).catch(() => "");
    check(fromUsage.trim() === "7d", "用量页的按钮打开我的助理，输入框里是报表卡片和 7d", fromUsage);
    check(!new URL(page.url()).searchParams.has("prompt"), "地址里不再有 prompt=", page.url());
    await shot(page, "3-usage-report.png");
  } finally {
    await browser.close();
  }
  console.log(failed ? `${failed} 项没过` : "全部通过");
  process.exit(failed ? 1 : 0);
})().catch((e) => {
  console.error(e);
  process.exit(1);
});
