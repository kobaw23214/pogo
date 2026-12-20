// End-to-end walk-through of a trial instance (up.sh): every case drives the
// real page with Playwright and checks what the page shows, not just takes a
// picture. No real model and no network: the scripted model (mock_model.py)
// answers on this machine.
//
// Usage:
//   node e2e.cjs <port-base> <workdir> [--only a,b] [--skip a,b] [--with a,b] [--out dir] [--keep] [--list] [--headed]
//                [--accounts <port-base>:<workdir>] [--jobs 3]
//   --only and --skip take case or group names; --with adds a group that is
//   left out of the default run (variants) to it.
//   e2e.sh does the whole thing on a fresh instance: up, walk through, down.
//
// The cases live in e2e/*.cjs, one file per area (chat, studio, features,
// next, followups, walkthrough, i18n, account-mode, mcp, web-services, perf, search, sidebar, connection); e2e/page.cjs is how they find things on the page. Each case
// runs in its own browser context and cleans up what it made. A case passes,
// fails, is skipped (with the reason), or is a known issue: a product problem
// written down as a check that fails today — reported, but not counted
// against the exit code. When a known check starts passing the report says
// so, so it can become a plain check.
//
// Exit code: 0 when no case failed, 1 when one did, 2 when the run itself
// could not start. A failed or known case leaves <out>/<case>.png and
// <out>/<case>.txt (the address, the step it was on and the page's text);
// <out>/report.json has everything, including the measured numbers.
const fs = require("fs");
const path = require("path");
const lib = require("./lib.cjs");
const { Check, sleep } = require("./e2e/page.cjs");

const args = lib.parseArgs(process.argv.slice(2), { flags: ["keep", "list", "headed"] });
// How many cases run at once. A case marked serial (it changes something every
// case shares: the back end, a saved rule, the model settings, or it counts
// the sidebar) waits for the others and runs alone.
const JOBS = Math.max(1, Number(args.jobs || 3));
const [base, work] = args._;

// Known issues: what the page does today against what a board asks for. Each
// id is used by a t.known() check in a case; the text goes in the report.
const KNOWN = {
};

// Console errors that are expected on a trial instance, each with the reason;
// a rule with `known` is a product problem instead (reported, not counted).
// Anything else the page logs as an error, or any uncaught exception, fails
// the "console" case. Rules are tried in order.
const CONSOLE_ALLOW = [
  { test: (m) => m.case === "compact-nothing" && /\b422\b/.test(m.text) && /\/api\/sessions\/[^/]+\/control$/.test(m.url),
    why: "两句话的对话上 /compact，服务端按设计回 422（当前无需压缩）。" },
  { test: (m) => m.case === "compact-from" && /\b422\b/.test(m.text) && /\/api\/sessions\/[^/]+\/control$/.test(m.url),
    why: "“从这里往后整理”这一项故意对着已经在摘要里的消息、对着第一条消息再整理，服务端按设计回 422（already_summarized、nothing_to_compact），页面各说一句原因。" },
  { test: (m) => m.case === "side-question" && /\b422\b/.test(m.text) && /\/api\/sessions\/[^/]+\/side-question$/.test(m.url),
    why: "旁问里故意问一个要动手查才知道的问题，服务端按设计回 422（no_answer），页面说“这要动手查才知道，请直接在对话里问”。" },
  { test: (m) => m.case === "signin" && /\b401\b/.test(m.text) && /\/api\/models$/.test(m.url),
    why: "登录页用错的密钥试一次，验证请求（/api/models）按设计回 401。" },
  { test: (m) => /^settings-(web-services|tabs)$/.test(m.case) && /\b(503|404)\b/.test(m.text) && /\/api\/(web-services\/(settings|capabilities|dependencies(\/problems)?|network)|web-units\/settings)$/.test(m.url),
    why: "试用实例没有配 Web 服务的 runner 和网关，管理员的设置页照实打开（一项专门看这一页，一项挨个走设置的标签），接口按设计回 503（FEATURE_DISABLED；还没有这条路由的服务端回 404），页面说“这里还没有开 Web 服务”，依赖和“维护”那几节不出现。" },
  { test: (m) => /^settings-(dependencies|cache)$/.test(m.case) && /\b(400|409|503)\b/.test(m.text) && /\/api\/web-services\/dependencies/.test(m.url),
    why: "依赖仓库和缓存的走查里故意让代理不收一处设置（400）、放不下一个导入（409）、整个不答（503），页面各说一句原因。" },
  { test: (m) => m.case === "accounts-signin" && /\b401\b/.test(m.text) && /\/api\/login$/.test(m.url),
    why: "账号模式的登录页用错的密码试一次，登录请求（/api/login）按设计回 401。" },
  { test: (m) => m.case === "web-services-agent-removal" && /\b403\b/.test(m.text) && /\/api\/manage\/agents\/[^/?]+$/.test(m.url),
    why: "删临时 Agent 时故意填错密钥，服务端按设计回 403，确认框允许重试。" },
  { test: (m) => m.case === "connection" && /ERR_CONNECTION_REFUSED|ERR_INCOMPLETE_CHUNKED_ENCODING/.test(m.text),
    why: "“连接”这一项故意停掉后端几秒：这段时间页面的请求连不上，停的那一刻正在传的响应被截断（ERR_INCOMPLETE_CHUNKED_ENCODING），都是预期的。" },
  { test: (m) => /\/api\/(sessions\/[^/]+\/web-services|web-units)(\?|$)/.test(m.url) && /\b(503|404)\b/.test(m.text),
    why: "试用实例没有配 Web 服务的运行器，这两个接口按设计回 503（FEATURE_DISABLED；还没有这条路由的服务端回 404）；会话页每次打开都会问一次。" },
  { test: (m) => /\/api\/sessions\/[^/]+\/web-service-copy(\?|$)/.test(m.url) && /\b(503|404)\b/.test(m.text),
    why: "同一个原因：文件面板每打开一个文件夹，会问一次它是不是从某个服务取出来的副本（/web-service-copy），试用实例没有配 Web 服务的运行器，接口按设计回 503（还没有这条路由的服务端回 404），面板照常列文件。" },
  { test: (m) => /^web-services-/.test(m.case) && (/\/api\/web-units(\/|\?|$)/.test(m.url) || /\/api\/sessions\/[^/]+\/web-services/.test(m.url)) && /\b(404|409|422|503)\b|ERR_FAILED/.test(m.text),
    why: "Web 服务这一组里故意让请求被拒绝或断掉：不能导入的包回 422，不能启动的回 409，没开通回 503，取列表断一次（ERR_FAILED）；页面各说一句原因。" },
  { test: (m) => m.case === "rules-list" && /\b400\b/.test(m.text) && /\/api\/apps\/[^/]+\/assistant\/approval-rules(\/groups\/[^/]+\/rules)?$/.test(m.url),
    why: "规则组里故意存一条带凭据的正则、一条不以 ^ 开头的允许规则，服务端按设计回 400（rule_secret、rule_anchor），页面各说一句原因。" },
  { test: (m) => m.case === "notify-webhook" && /\b400\b/.test(m.text) && /\/api\/me\/notify-webhook$/.test(m.url),
    why: "通知里故意存一个 token 是“..”的飞书地址，服务端按设计回 400（address_shape），页面说“地址不完整，请从飞书机器人的设置里整段复制”。" },
  { test: (m) => m.case === "search-content" && /\b400\b/.test(m.text) && /\/api\/apps\/[^/]+\/sessions\/search\?/.test(m.url),
    why: "Studio 侧栏搜索故意输入超长的搜索词，服务端按设计回 400（search_query_too_long），页面说“搜索词太长了”。" },
  { test: (m) => /\/api\/sessions\/[^/]+\/context$/.test(m.url) && /\b(404|409)\b/.test(m.text),
    why: "上下文面板打开时问服务器要按类别的明细：core-context 的接口还没合进来时回 404，运行还没量过时按设计回 409；两种都退回会话自带的数。接口合进来以后 404 这一半可以删。" },
];

// "perf" and "connection" stop and restart the back end, so they go last.
// "next" holds the features of the latest wave and the ones about to land
// (skipped, saying which lane they wait for, until they do). "variants" (the
// main flow in the dark skin, at a phone's width, in English and German) is
// not in the default run: its cases are optional, run with --with variants.
const GROUPS = ["chat", "phone", "nextstep", "followups", "walkthrough", "studio", "features", "next", "i18n", "variants", "account-mode", "mcp", "web-services", "perf", "search", "sidebar", "connection", "background"];
const cases = [];
for (const group of GROUPS) for (const c of require(`./e2e/${group}.cjs`)) cases.push({ group, timeout: 60000, ...c });
cases.push({
  group: "console", name: "console", timeout: 5000,
  title: "整个走查过程中页面没有报错（已知无害的有白名单）",
  noPage: true,
  async run(t) {
    const allowed = []; const bad = []; const known = {};
    for (const m of t.consoleLog) {
      const rule = m.kind === "console" && CONSOLE_ALLOW.find((r) => r.test(m));
      if (rule && rule.known) (known[rule.known] = known[rule.known] || []).push(m);
      else (rule ? allowed : bad).push(rule ? { ...m, why: rule.why } : m);
    }
    // A known problem is only looked for when the case that shows it ran.
    for (const rule of CONSOLE_ALLOW.filter((r) => r.known && (!r.when || [].concat(r.when).some((name) => t.ran.has(name))))) {
      const hits = known[rule.known] || [];
      t.known(rule.known, hits.length === 0, `${rule.why}（${hits.length} 条：${[...new Set(hits.map((m) => m.url.replace(/^https?:\/\/[^/]+/, "")))].join("、")}）`);
    }
    t.metric("allowedConsoleErrors", allowed.length);
    t.metric("consoleErrors", bad.length);
    for (const rule of CONSOLE_ALLOW.filter((r) => !r.known)) {
      const n = allowed.filter((m) => m.why === rule.why).length;
      if (n) t.note(`白名单里的 ${n} 条：${rule.why}`);
    }
    const shown = bad.slice(0, 8).map((m) => `[${m.case}] ${m.kind === "pageerror" ? "未捕获的异常" : "控制台"}：${m.text.split("\n")[0].slice(0, 160)}${m.url ? `（${m.url.slice(0, 80)}）` : ""}`);
    t.check(bad.length === 0, `控制台没有白名单之外的报错（${bad.length} 条${shown.length ? "：\n        " + shown.join("\n        ") : ""}）`);
  },
});

// ---------------------------------------------------------------------------
// The runner.

/** What a case gets: the page, the instance, and the ways to say what it found. */
function harness(c, page, context, inst, run) {
  const t = {
    page, context, inst, name: c.name, accounts: run.accounts, consoleLog: run.consoleLog, browser: run.browser, ran: run.ran,
    checks: [], metrics: {}, notes: [], shots: [], sessions: new Set(), cleanups: [], contexts: [], stepLabel: "开始",
    step(label) { t.stepLabel = label; },
    /** A plain check: recorded, and the case goes on. */
    check(ok, message) { t.checks.push({ ok: !!ok, message }); return !!ok; },
    /** A check the rest of the case depends on: stops the case when false. */
    must(ok, message) { t.check(ok, message); if (!ok) throw new Check(message, true); return true; },
    /** A product problem known today: a failure here is reported, not counted. */
    known(id, ok, message) { t.checks.push({ ok: !!ok, message, known: id }); return !!ok; },
    metric(key, value) { t.metrics[key] = value; },
    note(text) { t.notes.push(text); },
    /** Something to undo when the case ends, pass or fail. */
    after(fn) { t.cleanups.push(fn); },
    /** A screenshot kept whatever the outcome: <out>/<case>-<label>.png. */
    async shot(label, target = page) {
      const file = path.join(run.out, `${c.name}-${label}.png`);
      await target.screenshot({ path: file }).then(() => t.shots.push(file), () => {});
    },
    /** Waits for fn() to give something truthy; looks every `every` ms. */
    async until(label, fn, ms = 20000, every = 150) {
      const end = Date.now() + ms;
      while (Date.now() < end) {
        let value;
        try { value = await fn(); } catch { value = undefined; }
        if (value) return value;
        await sleep(every);
      }
      throw new Check(`等了 ${Math.round(ms / 1000)} 秒还没有：${label}`);
    },
    /** Another browser context (another person), closed when the case ends. */
    async newPage(options = {}) {
      const other = await run.browser.newContext(contextOptions(c));
      other.setDefaultTimeout(10000);
      if (c.init) await other.addInitScript(c.init.fn, c.init.arg);
      t.contexts.push(other);
      const p = await other.newPage();
      listen(p, c, run.consoleLog);
      if (options.token) await p.goto(`${options.app || inst.app}/manage?token=${options.token}`, { waitUntil: "load" });
      return p;
    },
  };
  return t;
}

function contextOptions(c) {
  return { viewport: c.viewport || { width: 1440, height: 900 }, deviceScaleFactor: 1, locale: c.locale || "zh-CN", reducedMotion: "no-preference", forcedColors: c.forcedColors || "none" };
}

function listen(page, c, consoleLog) {
  page.on("console", (message) => {
    if (message.type() !== "error") return;
    const location = message.location() || {};
    consoleLog.push({ case: c.name, kind: "console", text: message.text().slice(0, 400), url: (location.url || "").replace(/token=[^&]+/, "token=…") });
  });
  page.on("pageerror", (error) => consoleLog.push({ case: c.name, kind: "pageerror", text: String(error && error.stack || error).slice(0, 600), url: page.url().replace(/token=[^&]+/, "token=…") }));
}

async function runCase(run, c) {
  const { inst, out } = run;
  const started = Date.now();
  const result = { name: c.name, group: c.group, title: c.title, status: "pass", ms: 0, checks: [], metrics: {}, notes: [] };
  const skip = c.skip && (await c.skip(inst, run));
  if (skip) { result.status = "skip"; result.reason = skip; return result; }
  const context = c.noPage ? null : await run.browser.newContext(contextOptions(c));
  // Fail a look in seconds, not Playwright's 30: a case waits on purpose with t.until.
  if (context) context.setDefaultTimeout(10000);
  // Set before the first page loads: a skin or a language kept in the browser.
  if (context && c.init) await context.addInitScript(c.init.fn, c.init.arg);
  const page = context ? await context.newPage() : null;
  if (page) listen(page, c, run.consoleLog);
  const t = harness(c, page, context, inst, run);
  let crash = null;
  try {
    if (page && !c.noSignIn) await signIn(t);
    let timer;
    await Promise.race([
      c.run(t),
      new Promise((_, reject) => { timer = setTimeout(() => reject(new Check(`超时（${c.timeout / 1000} 秒）`)), c.timeout); }),
    ]).finally(() => clearTimeout(timer));
  } catch (error) {
    crash = error instanceof Check ? error.message : `脚本出错：${String(error && error.message || error).split("\n")[0]}`;
    if (!(error instanceof Check && error.recorded)) t.checks.push({ ok: false, message: crash });
  }
  result.checks = t.checks; result.metrics = t.metrics; result.notes = t.notes;
  if (t.shots.length) result.shots = t.shots;
  const failed = t.checks.filter((k) => !k.ok && !k.known);
  const known = t.checks.filter((k) => !k.ok && k.known);
  result.status = failed.length ? "fail" : known.length ? "known" : "pass";
  if (crash) result.stoppedAt = `${t.stepLabel}：${crash}`;
  if (result.status !== "pass" && page) {
    const shot = path.join(out, `${c.name}.png`);
    await page.screenshot({ path: shot }).catch(() => {});
    const text = await page.evaluate(() => document.body.innerText).catch(() => "");
    fs.writeFileSync(path.join(out, `${c.name}.txt`), [`url: ${page.url().replace(/token=[^&]+/, "token=…")}`, `step: ${t.stepLabel}`, "", text.slice(0, 4000)].join("\n"));
    result.artifacts = { screenshot: shot, text: path.join(out, `${c.name}.txt`) };
  }
  // Close the pages first: a page still open on a conversation that is being
  // deleted asks for it and logs a 404.
  for (const other of t.contexts) await other.close().catch(() => {});
  if (context) await context.close().catch(() => {});
  if (!args.keep) {
    for (const fn of t.cleanups.reverse()) await Promise.resolve().then(fn).catch(() => {});
    // Conversations are deleted when the whole run is over, not now: another
    // case running at the same time may have landed on one of them (the
    // page opens on the latest conversation) and would see it vanish.
    for (const sid of t.sessions) run.leftovers.add(sid);
  }
  result.ms = Date.now() - started;
  return result;
}

/** Opening any page with the token once lets the context in; the page then takes the key out of the address. */
async function signIn(t) {
  await t.page.goto(`${t.inst.app}/manage?token=${t.inst.token}`, { waitUntil: "load" });
  // Studio: its "模型" in the languages a case starts in, or, where the left
  // navigation is folded away (a phone's width), its "新建 Agent".
  await t.until("进入 Studio", async () => (await t.page.getByRole("button", { name: /^(模型|Models|Modelle)/ }).first().isVisible())
    || t.page.locator('[data-testid="agents-create"]').first().isVisible(), 20000);
}

/**
 * Deletes the conversations a case made, through the same API the page uses.
 * A conversation can be written once more just after its run ends (its title,
 * the follow-up chips), so the list is looked at again and anything still
 * there is deleted a second time.
 */
async function forget(inst, sessions) {
  if (!sessions.size) return;
  const del = (sid) => fetch(`${inst.app}/api/sessions/${sid}`, { method: "DELETE", headers: { Authorization: `Bearer ${inst.token}` } }).catch(() => {});
  for (const sid of sessions) await del(sid);
  await sleep(1500);
  try {
    const listed = await (await fetch(`${inst.app}/api/sessions`, { headers: { Authorization: `Bearer ${inst.token}` } })).json();
    const left = (listed.sessions || []).map((s) => s.id).filter((id) => sessions.has(id));
    for (const sid of left) await del(sid);
  } catch { /* the instance is going away */ }
}

// ---------------------------------------------------------------------------

async function main() {
  if (args.list) {
    for (const c of cases) console.log(`${c.group.padEnd(13)} ${c.name.padEnd(20)} ${c.optional ? "（不在默认里）" : ""}${c.title}`);
    return 0;
  }
  if (!base || !work) { console.error("usage: node e2e.cjs <port-base> <workdir> [--only a,b] [--skip a,b] [--with a,b] [--out dir] [--keep] [--list] [--headed] [--accounts base:workdir] [--jobs 3]"); return 2; }
  const inst = lib.instance(base, work);
  inst.work = path.resolve(work);
  inst.base = Number(base);
  const out = path.resolve(args.out || path.join(work, "e2e"));
  fs.rmSync(out, { recursive: true, force: true });
  fs.mkdirSync(out, { recursive: true });
  const pick = (list) => (list ? list.split(",").map((s) => s.trim()).filter(Boolean) : null);
  const only = pick(args.only); const skip = pick(args.skip) || []; const extra = pick(args.with) || [];
  const named = (list, c) => list.includes(c.name) || list.includes(c.group);
  // An optional case runs when it is named: in --only, or added with --with.
  const chosen = cases.filter((c) => !named(skip, c) && (only ? named(only, c) : !c.optional || named(extra, c)));
  const accounts = args.accounts ? (() => { const [b, ...w] = args.accounts.split(":"); return { base: b, work: path.resolve(w.join(":")) }; })() : null;
  const { chromium } = lib.findPlaywright();
  const browser = await chromium.launch({ headless: !args.headed });
  const run = { inst, out, browser, accounts, consoleLog: [], ran: new Set(), leftovers: new Set() };
  const results = [];
  const started = Date.now();
  try {
    const running = new Set();
    const start = (c) => {
      const job = runCase(run, c).then((r) => {
        if (r.status !== "skip") run.ran.add(c.name);
        results.push(r);
        printResult(r);
        running.delete(job);
      });
      running.add(job);
      return job;
    };
    for (const c of chosen) {
      if (c.serial || c.name === "console") {
        await Promise.all(running);
        await start(c);
        continue;
      }
      while (running.size >= JOBS) await Promise.race(running);
      start(c);
    }
    await Promise.all(running);
  } finally {
    await browser.close();
    if (!args.keep) await forget(inst, run.leftovers);
  }
  // The report keeps the cases' own order, whatever order they finished in.
  const order = new Map(chosen.map((c, i) => [c.name, i]));
  results.sort((a, b) => order.get(a.name) - order.get(b.name));
  return summarize(results, run.consoleLog, out, Date.now() - started);
}

const MARK = { pass: "通过", fail: "失败", known: "已知", skip: "跳过" };
function printResult(r) {
  console.log(`${MARK[r.status]}  ${r.name.padEnd(20)} ${`${(r.ms / 1000).toFixed(1)}s`.padStart(6)}  ${r.title}`);
  if (r.status === "skip") console.log(`      ${r.reason}`);
  for (const k of r.checks) if (!k.ok) console.log(`      ${k.known ? "已知" : "✗"} ${k.message}${k.known ? `  [${k.known}]` : ""}`);
  for (const k of r.checks) if (k.ok && k.known) console.log(`      ! 已知问题这次通过了，可能已经修好，可以改成普通检查：${k.message}  [${k.known}]`);
  if (r.stoppedAt) console.log(`      停在：${r.stoppedAt}`);
  for (const n of r.notes) console.log(`      · ${n}`);
  if (r.artifacts) console.log(`      截图 ${r.artifacts.screenshot}`);
  if (r.shots) console.log(`      每一步的截图 ${r.shots.length} 张：${path.join(path.dirname(r.shots[0]), `${r.name}-*.png`)}`);
}

function summarize(results, consoleLog, out, ms) {
  const count = (s) => results.filter((r) => r.status === s).length;
  const report = {
    at: new Date().toISOString(), ms, counts: { pass: count("pass"), fail: count("fail"), known: count("known"), skip: count("skip") },
    known: KNOWN, results, console: consoleLog,
  };
  fs.writeFileSync(path.join(out, "report.json"), JSON.stringify(report, null, 1));
  // One line per case, to compare runs: `diff <(jq …) <(jq …)` or by eye.
  fs.writeFileSync(path.join(out, "outcome.txt"), results.map((r) => `${r.name} ${r.status} ${r.checks.filter((k) => !k.ok).map((k) => k.known || "fail").join(",")}`).join("\n") + "\n");
  console.log(`\n合计 ${results.length} 项：通过 ${report.counts.pass}，失败 ${report.counts.fail}，已知问题 ${report.counts.known}，跳过 ${report.counts.skip}；用时 ${Math.round(ms / 1000)} 秒。`);
  console.log(`报告 ${path.join(out, "report.json")}`);
  return report.counts.fail ? 1 : 0;
}

// A promise a case left behind (a wait that outlived its page) must not end the run.
process.on("unhandledRejection", (error) => { console.error(`(一个用例留下的等待出错，已忽略：${String(error && error.message || error).split("\n")[0]})`); });

main().then((code) => { process.exitCode = code; }, (error) => { console.error(String(error && error.stack || error)); process.exitCode = 2; });
