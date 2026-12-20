// Screenshots for the sign-in, task, file and notification boards (ui-details 43, 40, 41, 42).
// Usage: node tasks-files.cjs <port-base> <workdir> <state|all> [--out dir] [--viewport 1440x900] [--theme graphite] [--locale zh-CN]
// It is a script of its own, beside shot.cjs, because these states need what the chat states
// do not: a page that is not signed in, an answer held back or refused on purpose, a chosen skin.
// States are listed at the bottom (run it with an unknown state to print them).
const fs = require("fs");
const path = require("path");
const lib = require("./lib.cjs");

const args = lib.parseArgs(process.argv.slice(2), { flags: [] });
const [base, work, wanted] = args._;
const viewport = args.viewport || "1440x900";
const theme = args.theme || "paper";
const locale = args.locale || "zh-CN";
const settle = (page, ms = 700) => page.waitForTimeout(ms);

/** A page of the instance in the chosen skin and language. `signedIn: false` opens it as a stranger. */
async function open(inst, { signedIn = true, to = "/manage" } = {}) {
  const { chromium } = lib.findPlaywright();
  const [width, height] = viewport.split("x").map(Number);
  const browser = await chromium.launch();
  const context = await browser.newContext({ viewport: { width, height }, deviceScaleFactor: 1, locale });
  await context.addInitScript(([skin, language]) => {
    try { localStorage.setItem("pogo:theme", skin); localStorage.setItem("pogo-locale", language); } catch { /* private mode */ }
  }, [theme, locale]);
  const page = await context.newPage();
  // The page streams events, so "networkidle" never arrives; wait for load and settle.
  await page.goto(`${inst.app}${to}${signedIn ? `${to.includes("?") ? "&" : "?"}token=${inst.token}` : ""}`, { waitUntil: "load" });
  await settle(page, 1500);
  return { browser, context, page };
}

/** Answers every gated call with 401 from now on: a key that stopped working. */
async function revokeKey(page) {
  await page.route("**/api/**", (route) => {
    const url = new URL(route.request().url());
    if (/^\/api\/(auth\/status|login|logout)/.test(url.pathname)) return route.continue();
    return route.fulfill({ status: 401, contentType: "text/plain", body: "unauthorized" });
  });
}

const loginDialog = async (page) => {
  await page.locator("button").filter({ hasText: /进入工作空间|Enter workspace|Workspace öffnen/ }).first().click();
  await settle(page, 900);
};

function scheduleFixture(agent) {
  const NOW = "2026-11-12T10:05:00+08:00"; // the board's "today": Thursday, after nine
  const at = (s) => Date.parse(s);

  const task = (id, title, extra = {}) => ({
    id: `schedule:${id}`, source: "schedule", source_id: id, title, description: title, agent_id: agent, agent_name: "代码讲解",
    trigger: "time", executor: "agent", enabled: true, state: "scheduled", next_run: null, queued_count: 0, running_count: 0,
    pending_events: 0, attention: false, result_url: `/manage/agents/${agent}/chat?task_session=s-${id}`, revision: 1, can_manage: true, ...extra,
  });
  const run = (id, t, extra = {}) => ({
    id, task_id: t.id, source: t.source, source_id: t.source_id, title: t.title, agent_id: agent, trigger: "schedule", status: "completed",
    revision: 1, attempt: 1, cancel_requested: false, created_at: 0, started_at: 0, finished_at: 0, session_id: `s-${id}`,
    result_url: `/manage/agents/${agent}/chat?task_session=s-${id}`, summary: "", end_reason: "completed", can_cancel: false, can_retry: false, waiting_human: false, ...extra,
  });
  const job = (id, title, cron, extra = {}) => ({
    id, title, agent_id: agent, parts: [{ type: "text", text: title }], input_layout: "inline", timezone: "Asia/Singapore", revision: 1, prompt: title,
    kind: "cron", cron, turn_limit_mode: "unlimited", approval_mode: "auto", enabled: true, created_at: "2026-11-01T09:00:00+08:00",
    last_run_status: "ok", agent_name: "代码讲解", agent_model: "demo-model", scope: "agent", effective_timezone: "Asia/Singapore", effective_timezone_label: "Asia/Singapore", execution_mode: "agent", ...extra,
  });

  const daily = task("a1", "每天的行业简报", { next_run: "2026-11-13T09:00:00+08:00" });
  const weekly = task("a2", "周一例会材料", { next_run: "2026-11-16T09:00:00+08:00" });
  const listener = { ...task("s1", "盯着 CI 的结果", { description: "CI 失败时运行" }), id: "sentinel:s1", source: "sentinel", trigger: "condition", state: "active" };
  const monthly = task("a4", "月度账单核对", { next_run: "2026-12-01T09:00:00+08:00" });
  const paused = task("a5", "竞品周报", { enabled: false, state: "paused" });
  const jobs = [job("a1", daily.title, "0 9 * * *"), job("a2", weekly.title, "0 9 * * 1,4"), job("a4", monthly.title, "0 9 1 * *"), job("a5", paused.title, "0 17 * * 5", { enabled: false })];

  const r = {
    dailyDone: run("r1", daily, { created_at: at("2026-11-12T09:00:00+08:00"), started_at: at("2026-11-12T09:00:00+08:00"), finished_at: at("2026-11-12T09:00:08+08:00") }),
    weeklyRunning: run("r2", weekly, { status: "running", end_reason: "", created_at: at(NOW) - 12000, started_at: at(NOW) - 12000, finished_at: 0, can_cancel: true }),
    weeklyWaiting: run("r2w", weekly, { status: "running", end_reason: "", waiting_human: true, created_at: at("2026-11-12T08:30:00+08:00"), started_at: at("2026-11-12T08:30:00+08:00"), finished_at: 0 }),
    listenerDone: run("r3", listener, { trigger: "sentinel", created_at: at("2026-11-11T21:14:00+08:00"), started_at: at("2026-11-11T21:14:00+08:00"), finished_at: at("2026-11-11T21:15:12+08:00") }),
    monthlyFailed: run("r4", monthly, { status: "failed", end_reason: "error", error: "模型没有回应", can_retry: true, created_at: at("2026-11-11T09:00:00+08:00"), started_at: at("2026-11-11T09:00:00+08:00"), finished_at: at("2026-11-11T09:00:30+08:00") }),
    dailyStopped: run("r5", daily, { status: "cancelled", end_reason: "cancelled", created_at: at("2026-11-10T09:00:00+08:00"), started_at: at("2026-11-10T09:00:00+08:00"), finished_at: at("2026-11-10T09:00:20+08:00") }),
  };
  const older = Array.from({ length: 48 }, (_, i) => run(`old${i}`, daily, { created_at: at("2026-11-09T09:00:00+08:00") - i * 86400000, started_at: at("2026-11-09T09:00:00+08:00") - i * 86400000, finished_at: at("2026-11-09T09:00:09+08:00") - i * 86400000 }));
  const FIX = {
    list: { tasks: [daily, weekly, listener, monthly, paused], runs: [r.dailyDone, r.weeklyRunning, r.listenerDone, r.monthlyFailed] },
    runs: { tasks: [daily, weekly, listener, monthly, paused], runs: [r.dailyDone, r.weeklyWaiting, r.listenerDone, r.monthlyFailed, r.dailyStopped, ...older] },
    empty: { tasks: [], runs: [] },
  };

  /** The next few times a "m h * * dow" or "m h dom * *" rule fires after the board's now, +08:00. */
  function nextRuns(cron) {
    const [m, h, dom, , dow] = cron.split(" ");
    const days = dow === "*" ? null : dow.split(",").map(Number);
    const outRuns = [];
    for (let d = 0; d < 62 && outRuns.length < 3; d += 1) {
      const day = new Date(at("2026-11-12T00:00:00+08:00") + d * 86400000);
      const local = new Date(day.getTime() + 8 * 3600000); // read its +08:00 calendar fields through UTC
      if (days && !days.includes(local.getUTCDay())) continue;
      if (dom !== "*" && Number(dom) !== local.getUTCDate()) continue;
      const when = day.getTime() + Number(h) * 3600000 + Number(m) * 60000;
      if (when > at(NOW)) outRuns.push(new Date(when).toISOString());
    }
    return outRuns;
  }


  /** Scope the sample jobs and their history to this browser page. */
  async function route(page, which) {
    await page.route((url) => url.pathname === "/api/tasks", (r) => which === "error"
      ? r.fulfill({ status: 500, body: "队列数据库没有响应" })
      : r.fulfill({ json: FIX[which] }));
    await page.route((url) => url.pathname === "/api/schedule/jobs", (r) => r.request().method() === "GET" ? r.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({ jobs }) }) : r.fulfill({ status: 405 }));
    await page.route(/\/api\/schedule\/jobs\/[^/?]+(?:\/runs)?(?:\?|$)/, (r) => {
      const [, id, history] = new URL(r.request().url()).pathname.match(/^\/api\/schedule\/jobs\/([^/]+)(\/runs)?$/);
      const item = jobs.find(job => job.id === id);
      if (!item || r.request().method() !== "GET") return r.fulfill({ status: 404 });
      return r.fulfill({ json: history ? { runs: [], log_path: "", log_tail: [] } : { job: item } });
    });
    await page.route((url) => url.pathname === "/api/schedule/preview", async (r) => {
      const body = JSON.parse(r.request().postData() || "{}");
      await r.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({ next_runs: body.cron ? nextRuns(body.cron) : [], timezone: "Asia/Singapore", current_time: NOW }) });
    });
  }
  return { NOW, FIX, jobs, route, tasks: { daily, weekly, listener, monthly, paused } };
}

/** Opens the schedules sheet from a session composer at either viewport width. */
async function openScheduleCenter(page) {
  await page.locator('button[data-mode="session"]:visible, [data-testid="phone-title"]:visible').first().waitFor();
  const desktopMode = page.locator('button[data-mode="session"]');
  if (await desktopMode.isVisible()) {
    if (await desktopMode.getAttribute("aria-pressed") !== "true") await desktopMode.click();
  } else {
    await page.getByTestId("phone-title").click();
    await page.locator('[data-pg-menu-key="mode:session"]').click();
  }
  await page.locator('[data-testid="attach-add"]:visible').click();
  await page.locator('[data-pg-menu-key="automations"]').click();
  await page.getByTestId("task-center").waitFor();
}

async function openTasks(inst, which = "list") {
  const s = await open(inst, { to: `/manage/agents/${inst.agentId}/chat` });
  const fx = scheduleFixture(inst.agentId);
  await s.page.clock.install({ time: new Date(fx.NOW) });
  await fx.route(s.page, which);
  await openScheduleCenter(s.page);
  const panel = s.page.getByTestId("task-center");
  if (which === "error") await panel.getByRole("alert").waitFor();
  else await panel.getByTestId(which === "empty" ? "task-empty" : "task-list").waitFor();
  return s;
}

/**
 * A workspace with something in it for the file panel: folders a few levels
 * deep, a folder of 150 files, a binary, hidden entries. Written straight into
 * the sample Agent's folder of the trial workspace, once.
 */
function seedFiles(work, agentId) {
  const root = path.join(work, "workspace", "agents", agentId);
  if (fs.existsSync(path.join(root, "docs"))) return;
  const put = (rel, body) => { const abs = path.join(root, rel); fs.mkdirSync(path.dirname(abs), { recursive: true }); fs.writeFileSync(abs, body); };
  put("docs/report.md", "# 工作区评估\n\n结论在前。\n");
  put("docs/notes.md", "- 待办\n".repeat(200));
  put("data/sales.csv", "month,amount\n2026-10,120\n");
  put("src/main.go", "package main\n\nfunc main() {}\n");
  put("src/util.go", "package main\n");
  put("dashboard.html", "<!doctype html><title>看板</title><h1>看板</h1>");
  put("a/b/c/d/e/deep.txt", "deep\n");
  for (let i = 1; i <= 150; i++) put(`vendor/pkg-${String(i).padStart(3, "0")}.js`, `export const n = ${i};\n`);
  put("archive.zip", Buffer.alloc(600 * 1024, 7));
  put(".env.example", "KEY=\n");
}

/** The conversation page with the file panel open. */
async function openFiles(inst, work) {
  seedFiles(work, inst.agentId);
  const s = await open(inst, { to: `/manage/agents/${inst.agentId}/chat` });
  await s.page.locator(".rail .rail-btn").first().click();
  await settle(s.page, 1500);
  return s;
}

const states = {
  // ── 43 登录 ────────────────────────────────────────────────────────────────
  /** The landing page's login dialog, as a stranger meets it. */
  async login(inst) {
    const s = await open(inst, { signedIn: false });
    await loginDialog(s.page);
    return s;
  },
  /** A wrong key: the border goes red, the line says why, what was typed stays. */
  async "login-wrong"(inst) {
    const s = await states.login(inst);
    await s.page.keyboard.type("not-the-key-123");
    await s.page.keyboard.press("Enter");
    await settle(s.page, 1200);
    return s;
  },
  /** While the key is being checked: the answer is held back for the picture. */
  async "login-busy"(inst) {
    const s = await states.login(inst);
    await s.page.route("**/api/models", () => { /* never answered */ });
    await s.page.keyboard.type("not-the-key-123");
    await s.page.keyboard.press("Enter");
    await settle(s.page, 600);
    return s;
  },
  /** A link whose key is no longer good: the dialog opens on which key was refused. */
  async "login-link"(inst) {
    const s = await open(inst, { signedIn: false, to: "/manage?token=a-key-that-was-replaced" });
    await settle(s.page, 900);
    return s;
  },
  /** The workbench's own gate: a conversation opened by a stranger. */
  async gate(inst) {
    const s = await open(inst, { signedIn: false, to: `/manage/agents/${inst.agentId}/chat` });
    await settle(s.page, 1200);
    return s;
  },
  async "gate-wrong"(inst) {
    const s = await states.gate(inst);
    await s.page.keyboard.type("not-the-key-123");
    await s.page.keyboard.press("Enter");
    await settle(s.page, 1200);
    return s;
  },
  /** First visit, as the sample instance is: a model and an Agent, nothing said yet. */
  async "first-steps"(inst) { return open(inst); },
  /** First visit with no Agent yet: the list is answered empty for the picture. */
  async "first-steps-new"(inst) {
    const s = await open(inst, { signedIn: false, to: "/blank-for-routes" });
    await s.page.route("**/api/manage/agents", (route) => route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({ agents: [], can_manage: true, admin: true }) }));
    await s.page.goto(`${inst.app}/manage?token=${inst.token}`, { waitUntil: "load" });
    await settle(s.page, 1500);
    return s;
  },
  /** An ordinary account in a workspace with no model: whom to ask. */
  async "first-steps-blocked"(inst) {
    const s = await open(inst, { signedIn: false, to: "/blank-for-routes" });
    const json = (body) => ({ status: 200, contentType: "application/json", body: JSON.stringify(body) });
    await s.page.route("**/api/auth/status", (route) => route.fulfill(json({ mode: "password", password: true, user: "lin", admin: false })));
    await s.page.route("**/api/models", (route) => route.fulfill(json({ models: [], default: "" })));
    await s.page.route("**/api/manage/agents", (route) => route.fulfill(json({ agents: [], can_manage: true, admin: false })));
    await s.page.goto(`${inst.app}/manage?token=${inst.token}`, { waitUntil: "load" });
    await settle(s.page, 1500);
    return s;
  },
  // ── 40 任务 ────────────────────────────────────────────────────────────────
  async tasks(inst) { return openTasks(inst); },
  async "tasks-runs"(inst) {
    const s = await openTasks(inst, "runs");
    await s.page.locator("[data-testid=tasks-tab-runs]").click();
    await settle(s.page);
    return s;
  },
  async "tasks-detail"(inst) {
    const s = await states.tasks(inst);
    await s.page.locator(".tc-row-main").first().click();
    await settle(s.page, 1000);
    return s;
  },
  async "tasks-editor"(inst) {
    const s = await states.tasks(inst);
    await s.page.locator('[data-task-id="schedule:a1"]').click();
    await s.page.getByTestId("task-edit").click();
    await s.page.getByTestId("task-editor").waitFor();
    await s.page.locator("[data-testid=schedule-frequency] [role=radio]").nth(1).click();
    await s.page.locator(".te-day").nth(3).click();
    await s.page.locator("[data-testid=schedule-more]").click();
    await settle(s.page, 1200);
    return s;
  },
  async "tasks-empty"(inst) { return openTasks(inst, "empty"); },
  async "tasks-error"(inst) { return openTasks(inst, "error"); },

  // ── 41 文件 ────────────────────────────────────────────────────────────────
  async files(inst) { return openFiles(inst, work); },
  async "files-open-folders"(inst) {
    const s = await openFiles(inst, work);
    for (const name of ["docs", "src"]) { await s.page.locator(`[data-testid="file-row-agents/${inst.agentId}/${name}"]`).click(); await settle(s.page, 500); }
    await s.page.locator(`[data-testid="file-row-agents/${inst.agentId}/src/main.go"]`).hover();
    await settle(s.page, 300);
    return s;
  },
  async "files-menu"(inst) {
    const s = await openFiles(inst, work);
    await s.page.locator(`[data-testid="file-row-agents/${inst.agentId}/dashboard.html"]`).click({ button: "right" });
    await settle(s.page, 500);
    return s;
  },
  async "files-big"(inst) {
    const s = await openFiles(inst, work);
    await s.page.locator(`[data-testid="file-row-agents/${inst.agentId}/vendor"]`).click();
    await settle(s.page, 800);
    await s.page.locator(".scroll").first().evaluate((el) => { el.scrollTop = el.scrollHeight; });
    await settle(s.page, 400);
    return s;
  },
  async "files-hidden"(inst) {
    const s = await openFiles(inst, work);
    await s.page.locator("[data-testid=files-more]").click();
    await settle(s.page, 300);
    await s.page.getByRole("menuitemcheckbox").first().click();
    await settle(s.page, 800);
    return s;
  },
  async "files-binary"(inst) {
    const s = await openFiles(inst, work);
    await s.page.locator(`[data-testid="file-row-agents/${inst.agentId}/archive.zip"]`).click();
    await settle(s.page, 1200);
    return s;
  },
  async "files-drop"(inst) {
    const s = await openFiles(inst, work);
    const row = s.page.locator(`[data-testid="file-row-agents/${inst.agentId}/docs"]`);
    const data = await s.page.evaluateHandle(() => { const dt = new DataTransfer(); dt.items.add(new File(["x"], "report-v2.pdf", { type: "application/pdf" })); return dt; });
    await row.dispatchEvent("dragenter", { dataTransfer: data });
    await row.dispatchEvent("dragover", { dataTransfer: data });
    await settle(s.page, 400);
    return s;
  },
  /** After the scripted model has written files in a conversation: their marks. */
  async "files-marks"(inst) {
    seedFiles(work, inst.agentId);
    const s = await open(inst, { to: `/manage/agents/${inst.agentId}/chat` });
    await lib.openChat(s.page, inst); await lib.newSession(s.page);
    await lib.send(s.page, "帮我评估一下这个工作区");
    const end = Date.now() + 90000;
    while (Date.now() < end) {
      await lib.allowOnce(s.page);
      if (await s.page.evaluate(() => /下一步|建议的测试入口/.test(document.body.innerText))) break;
      await s.page.waitForTimeout(500);
    }
    await settle(s.page, 3000);
    await s.page.locator(".rail .rail-btn").first().click();
    await settle(s.page, 1500);
    return s;
  },
  async "files-uploading"(inst) {
    const s = await openFiles(inst, work);
    await s.page.route("**/api/files/upload**", () => { /* held: the row stays "uploading" */ });
    const input = s.page.locator(".panel input[type=file]").first();
    await input.setInputFiles([{ name: "report-v2.pdf", mimeType: "application/pdf", buffer: Buffer.alloc(200 * 1024, 1) }]);
    await settle(s.page, 800);
    return s;
  },

  /** The Studio, signed in, when the key stops working: asked for again in place. */
  async "again-studio"(inst) {
    const s = await open(inst);
    await revokeKey(s.page);
    await s.page.locator("button[aria-label='刷新'], button[aria-label='Refresh']").first().click().catch(() => {});
    await settle(s.page, 1500);
    return s;
  },
};

module.exports = { scheduleFixture, openScheduleCenter };

if (require.main === module) (async () => {
  if (!base || !work || !wanted) throw new Error("usage: node tasks-files.cjs <port-base> <workdir> <state|all> [--out dir] [--viewport WxH] [--theme id] [--locale tag]");
  const out = path.resolve(args.out || path.join(work, "shots"));
  fs.mkdirSync(out, { recursive: true });
  const names = wanted === "all" ? Object.keys(states) : [wanted];
  if (names.some((name) => !states[name])) { console.error(`unknown state "${wanted}". Known: all, ${Object.keys(states).join(", ")}`); process.exit(1); }
  const inst = lib.instance(base, work);
  for (const name of names) {
    const { browser, page } = await states[name](inst);
    try {
      const file = path.join(out, `${name}-${theme}-${viewport}${locale === "zh-CN" ? "" : `-${locale}`}.png`);
      await page.screenshot({ path: file });
      console.log(file);
    } finally { await browser.close(); }
  }
})().catch((error) => { console.error(String(error).split("\n")[0]); process.exit(1); });
