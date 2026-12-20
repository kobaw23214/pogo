#!/usr/bin/env node
// The work report, phase one (docs/work-report.md), walked on a trial
// instance with the scripted model's report scene (mock_model.py):
//
//   1. two ordinary conversations with the instance's Agent, so there is work today;
//   2. 我的助理's empty page offers "这周的工作报表" in place of its own
//      suggestion that asks the same, the others still in view;
//   3. "/" in its box lists 报表, and "/报" finds it too;
//   4. the week's suggestion puts the report card in the box with "week"
//      after it, and the line under it says which days; Enter sends the
//      request in its <work-report> tag, drawn as a card in the conversation;
//   5. the assistant calls activity_report for this week by name, and its
//      answer links both conversations and copies the totals;
//   6. an ordinary conversation's "/" has no 报表, and "/report" there says
//      where it works;
//   7. no scheduled report any more (2026-12-04): no "定时报表" in the top
//      bar, a task for the assistant is refused, "/" has no 简报 and
//      "/简报" is no command;
//   8. today's report says what stands now: with a scheduled task on the
//      instance's Agent whose run failed (and one due later today), its facts
//      and its answer have it under "not working";
//   9. "做成网页": the assistant saves the report as a page from the
//      work-report Skill's template (report_page) and the answer shows it.
//
// Usage: node pogo/scripts/trial/work-report.cjs <port-base> <workdir> [--shots <dir>]
// The instance is one up.sh started (single-user) whose 我的助理 has not been
// used yet: its empty page is step 2. The conversations it makes are left
// for a look.
const fs = require("fs");
const path = require("path");
const lib = require("./lib.cjs");

const args = lib.parseArgs(process.argv.slice(2), {});
const [base, work] = args._;
if (!base || !work) {
  console.error("usage: work-report.cjs <port-base> <workdir> [--shots <dir>]");
  process.exit(2);
}
const inst = lib.instance(base, path.resolve(work));
const api = (method, route, body) => lib.call(inst, method, route, body);
const mockLog = path.join(inst.work, "logs", "mock-requests.jsonl");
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

const pad = (n) => String(n).padStart(2, "0");
const day = (d) => `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}`;
const today = new Date();
const monday = new Date(today.getFullYear(), today.getMonth(), today.getDate() - ((today.getDay() + 6) % 7));

async function shot(page, name) {
  if (shots) await page.screenshot({ path: path.join(shots, name) });
}

function logLines() {
  try {
    return fs.readFileSync(mockLog, "utf8").split("\n").filter(Boolean).map((l) => JSON.parse(l));
  } catch { return []; }
}

(async () => {
  // 1. Two conversations with the instance's Agent.
  const talks = [];
  for (const prompt of ["快答：整理一下周报模板", "快答：查一下天坛的门票"]) {
    const sid = (await api("POST", `/api/apps/${inst.agentId}/sessions`, {})).id;
    await api("POST", `/api/sessions/${encodeURIComponent(sid)}/messages`, { prompt });
    await idle(sid);
    talks.push(sid);
  }
  const mine = await api("POST", "/api/me/assistant");
  console.log(`两场会话 ${talks.join("、")}；我的助理 ${mine.agent_id} / ${mine.session_id}`);

  const { browser, page } = await lib.open(inst);
  try {
    await page.goto(`${inst.app}/a/${encodeURIComponent(mine.agent_id)}`, { waitUntil: "load" });
    await page.waitForTimeout(1800);

    // 2. The empty page's suggestions.
    const suggestions = page.locator("[data-testid=empty-suggestions] .suggestion");
    const labels = await suggestions.allInnerTexts().catch(() => []);
    check(labels[0] && labels[0].includes("这周的工作报表"), "空页面第一条建议是“这周的工作报表”", JSON.stringify(labels));
    check(!labels.some((l) => l.includes("我最近在各个 Agent 里都做了些什么")) && labels.some((l) => l.includes("交给哪个 Agent")),
      "它替下了意思相同的“我最近在各个 Agent 里都做了些什么？”，“交给哪个 Agent”还在", JSON.stringify(labels));
    await shot(page, "1-empty.png");

    // 3. "/" lists 报表, and so does "/报".
    const box = lib.composer(page);
    await box.click();
    await page.keyboard.type("/", { delay: 20 });
    await page.waitForTimeout(500);
    const menu = await page.locator(".slash-command-menu").first().innerText().catch(() => "");
    check(/报表/.test(menu), "“/”的菜单里有“报表”", menu.slice(0, 200));
    await shot(page, "2-slash.png");
    await page.keyboard.type("报", { delay: 20 });
    await page.waitForTimeout(400);
    const menu2 = await page.locator(".slash-command-menu").first().innerText().catch(() => "");
    check(/报表/.test(menu2) && /\/report/.test(menu2), "打“/报”也找得到，行上写的是 /report", menu2.slice(0, 200));
    await page.keyboard.press("Escape");
    await box.fill("");

    // 4. The week's suggestion fills the box: the report card, "week" after
    //    it, and the days it will ask for under it. Sent, it is a card again.
    await page.locator("[data-testid=empty-suggestions] .suggestion", { hasText: "这周的工作报表" }).first().click();
    await page.waitForTimeout(400);
    const filled = await lib.composer(page).inputValue().catch(async () => lib.composer(page).innerText());
    const card = page.locator("[data-testid=composer-token][data-kind=report]");
    const asked = `生成本周（${day(monday)} 至 ${day(today)}）的工作报表`;
    const preview = await page.locator("[data-testid=report-preview]").innerText().catch(() => "");
    check(await card.count() === 1 && filled.trim() === "week", "点“这周的工作报表”后输入框里是报表卡片，后面是 week", filled);
    check(preview.trim() === asked, `卡片下面写着“${asked}”`, preview);
    await shot(page, "3-filled.png");
    const before = logLines().length;
    await lib.composer(page).click();
    await page.keyboard.press("End");
    await page.keyboard.press("Enter");
    const sentCard = page.locator("[data-testid=report-request-card]").last();
    await until("对话里的报表卡片", async () => (await sentCard.count()) > 0, 15000).catch(() => {});
    const cardText = await sentCard.innerText().catch(() => "");
    check(/工作报表\s*本周/.test(cardText) && cardText.includes(`${day(monday)} – ${day(today)}`), "发出去在对话里是一张卡片：工作报表 · 本周和日子", cardText);

    // 5. The answer, from activity_report's facts.
    check(await lib.waitForText(page, /的工作报表\*{0,2}[\s\S]*活跃的会话/, 30000), "回答里有报表和数字表");
    await idle(mine.session_id);
    await page.waitForTimeout(800);
    await shot(page, "4-report.png");
    const requests = logLines().slice(before);
    const declared = requests.some((l) => (l.tool_names || []).includes("activity_report"));
    check(declared, "我的助理的请求里声明了 activity_report");
    const snap = (await api("GET", `/api/sessions/${encodeURIComponent(mine.session_id)}`)).snapshot || {};
    const raw = JSON.stringify(snap);
    // The call's arguments are kept as an object in the snapshot.
    const call = JSON.stringify((snap.messages || []).flatMap((m) => m.content || []).find((b) => b.type === "tool_use" && b.name === "activity_report") || {});
    check(call.includes(`"period":"this_week"`), "它按名字要了本周的底稿（period=this_week）", call);
    const sent = (snap.messages || []).flatMap((m) => m.role === "user" ? m.content || [] : []).map((b) => b.text || "").find((t) => t.startsWith("<work-report"));
    check(!!sent && sent.includes(`period="this_week" since="${day(monday)}" until="${day(today)}"`) && sent.includes(asked), "发出去的是带日子的请求，包在 <work-report> 里", sent || "");
    const answerText = await page.locator("body").innerText();
    check(talks.every((sid) => raw.includes(`?c=${sid}`)), "报表里链接了两场会话");
    // A rendered table's cells come out of innerText with tabs between them.
    check(/活跃的会话\s+\d+（新开 \d+）/.test(answerText), "数字表照抄了底稿", answerText.slice(-600));

    // 6. An ordinary conversation: no 报表 in "/", and /report says where it works.
    await page.goto(`${inst.app}/a/${encodeURIComponent(inst.agentId)}?c=${encodeURIComponent(talks[0])}`, { waitUntil: "load" });
    await page.waitForTimeout(1500);
    const plain = lib.composer(page);
    await plain.click();
    await page.keyboard.type("/", { delay: 20 });
    await page.waitForTimeout(500);
    const plainMenu = await page.locator(".slash-command-menu").first().innerText().catch(() => "");
    check(!/报表/.test(plainMenu), "普通会话的“/”菜单里没有报表", plainMenu.slice(0, 200));
    await page.keyboard.press("Escape");
    await plain.fill("");
    await plain.click();
    await page.keyboard.type("/report week", { delay: 10 });
    await page.keyboard.press("Enter");
    check(await lib.waitForText(page, /报表在“我的助理”里用/, 5000), "普通会话里打 /report 会说去我的助理用");
    await shot(page, "5-elsewhere.png");

    // 7. No scheduled report any more: nothing in the top bar, a task for
    //    the assistant is refused, and the brief is no command.
    await page.goto(`${inst.app}/a/${encodeURIComponent(mine.agent_id)}`, { waitUntil: "load" });
    await page.waitForTimeout(1500);
    check(await page.locator("[data-testid=report-schedule-open]").count() === 0 && !/定时报表/.test(await page.locator("header, .topbar").first().innerText().catch(() => "")), "页头没有“定时报表”");
    const tz = Intl.DateTimeFormat().resolvedOptions().timeZone;
    const refused = await fetch(`${inst.app}/api/schedule/jobs`, { method: "POST", headers: { Authorization: `Bearer ${inst.token}`, "Content-Type": "application/json" },
      body: JSON.stringify({ agent_id: mine.agent_id, source_session_id: mine.session_id, continue_session: true, name: "weekly-report", title: "工作报表", prompt: "生成本周的工作报表", timezone: tz, kind: "cron", cron: "0 17 * * 5" }) });
    check(refused.status === 400 && /我的助理不接定时任务/.test(await refused.text()), "给我的助理建定时任务被拒绝", String(refused.status));
    const box7 = lib.composer(page);
    await box7.click();
    await page.keyboard.type("/简", { delay: 20 });
    await page.waitForTimeout(400);
    const menu7 = await page.locator(".slash-command-menu").first().innerText().catch(() => "");
    check(!/简报|\/brief/.test(menu7), "打“/简”找不到简报", menu7.slice(0, 200));
    await page.keyboard.press("Escape");
    await box7.fill("");
    await box7.click();
    await page.keyboard.type("/简报 只看失败的", { delay: 10 });
    await page.keyboard.press("Escape");
    await page.keyboard.press("Enter");
    check(await lib.waitForText(page, /未知命令|unknown command/i, 5000), "“/简报”是未知命令");
    await box7.fill("");

    // 8. Today's report says what stands now. A scheduled task on the
    //    instance's Agent whose run fails at once (the scripted model refuses
    //    "演示运行失败"), and one due an hour from now when that is still today.
    const tag = String(Date.now() % 100000);
    const failing = (await api("POST", "/api/schedule/jobs", { agent_id: inst.agentId, source_session_id: talks[0], name: `digest-${tag}`, title: "日报整理",
      prompt: "演示运行失败：整理今天的日报", timezone: tz, kind: "cron", cron: "0 3 * * *" })).job;
    await api("POST", `/api/schedule/jobs/${encodeURIComponent(failing.id)}/run-now`);
    await until("那次定时运行失败", async () => ((await api("GET", "/api/tasks")).runs || []).some((r) => r.task_id === `schedule:${failing.id}` && r.status === "failed"), 30000);
    const later = new Date(Date.now() + 3600_000);
    const dueLater = later.getDate() === new Date().getDate();
    if (dueLater) {
      await api("POST", "/api/schedule/jobs", { agent_id: inst.agentId, source_session_id: talks[0], name: `later-${tag}`, title: "今天稍后的汇总",
        prompt: "快答：今天稍后的汇总", timezone: tz, kind: "cron", cron: `${later.getMinutes()} ${later.getHours()} * * *` });
    }
    const turns = async () => ((await api("GET", `/api/sessions/${encodeURIComponent(mine.session_id)}`)).snapshot || {}).messages || [];
    const before8 = (await turns()).length;
    await box7.click();
    await page.keyboard.type("/报表 今天", { delay: 20 });
    await page.keyboard.press("Escape");
    await page.keyboard.press("Enter");
    check(await lib.waitForText(page, /没在正常运行（1）/, 30000), "回答里有“没在正常运行（1）”");
    await idle(mine.session_id);
    await page.waitForTimeout(800);
    await shot(page, "5-today-now.png");
    const blocks8 = (await turns()).slice(before8).flatMap((m) => (m.content || []).map((b) => ({ role: m.role, ...b })));
    const call8 = blocks8.find((b) => b.type === "tool_use" && b.name === "activity_report");
    check(!!call8 && JSON.stringify(call8.input) === JSON.stringify({ period: "today" }), "助理要的是今天的底稿（period=today）", JSON.stringify(call8 || null));
    // A tool's result is kept apart from the messages, under its call's id.
    const snap8 = (await api("GET", `/api/sessions/${encodeURIComponent(mine.session_id)}`)).snapshot || {};
    const facts8 = call8 ? (((snap8.results || {})[call8.id] || {}).text || "") : "";
    check(facts8.includes("## Not working now: 1") && facts8.includes("日报整理") && facts8.includes("its latest run failed") && facts8.includes("模拟的失败"),
      "底稿里“没在正常运行”是那个失败的定时任务和它的错误", facts8.slice(0, 600));
    if (dueLater) check(facts8.includes("## Due later today") && facts8.includes("今天稍后的汇总"), "底稿的“今天稍后”里有一小时后的任务", facts8.slice(0, 600));
    check(facts8.indexOf("## Waiting for the user now") < facts8.indexOf("## Totals"), "“现在”的几块在底稿最前面");

    // 9. The web page: the work-report Skill's template, saved by report_page.
    const before9 = logLines().length;
    await box7.click();
    await page.keyboard.type("把本周的报表做成网页", { delay: 10 });
    await page.keyboard.press("Enter");
    const artifact = page.locator(".html-artifact").last();
    await until("对话里的网页预览", async () => (await artifact.count()) > 0, 30000).catch(() => {});
    await idle(mine.session_id);
    await page.waitForTimeout(2500);
    await artifact.scrollIntoViewIfNeeded().catch(() => {});
    await page.waitForTimeout(1500);
    await shot(page, "6-web-page.png");
    const declared9 = logLines().slice(before9).some((l) => (l.tool_names || []).includes("report_page"));
    check(declared9, "我的助理的请求里声明了 report_page");
    const reports = path.join(inst.work, "workspace", "reports");
    const pages = fs.existsSync(reports) ? fs.readdirSync(reports).filter((f) => f.endsWith(".html")) : [];
    const saved = pages.length ? fs.readFileSync(path.join(reports, pages[0]), "utf8") : "";
    check(pages.some((f) => f.startsWith(`${day(today)}-`)) && saved.includes("prefers-color-scheme: dark") && saved.includes("<!-- report:start -->") && !saved.includes("官网首页改版"),
      "网页存进了 reports/，套的是模板，示例换成了这次的内容", pages.join(", "));
    check(await artifact.count() > 0, "回答里是这页网页的预览");
  } finally {
    await browser.close();
  }
  console.log(failed ? `${failed} 项没过` : "全部通过");
  process.exit(failed ? 1 : 0);
})().catch((e) => {
  console.error(e);
  process.exit(1);
});
