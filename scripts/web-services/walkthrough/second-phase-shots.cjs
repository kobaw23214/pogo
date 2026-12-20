// What lane 6 drew to boards 49, 50, 57 and 60 (second phase), on the walkthrough's stack. First leave
// runs of S29 and S30 up:
//   WALK_BROWSER_ROUTE_VERIFIED=1 python3 walk.py up ...
//   python3 walk.py run --only S29,S30 --runs 1 --keep-runs
// then, with the same ACCEPT_PREFIX (and ACCEPT_OUT, if one was given):
//   node second-phase-shots.cjs <shots dir>
// Desktop 1440×900 and phone 390×844, each checked for a page that scrolls sideways:
//   1 the preview card under the answer (60), 2 the preview in its tab of the right column (49, 57),
//   3 the working copy's bar with the preview's row (57), 4 the editor with the changed lines marked,
//   5 a draft whose file changed on disk meanwhile (desktop), 6 the list's second lines (50; the states
//   that need something to have gone wrong are put into the list's answer), 7 the service's page with
//   the previews that run, 8 a build that did not get its dependencies (60, F2; the failed preview of
//   S30 is read as such a build), 9 the save dialog, after 5 left a change in the copy (on a phone it
//   rises from the bottom, 66).
const fs = require("fs");
const path = require("path");
const { findPlaywright } = require("../../trial/lib.cjs");

const shots = process.argv[2];
if (!shots) throw new Error("usage: node second-phase-shots.cjs <shots dir>");
const prefix = process.env.ACCEPT_PREFIX || "claude-ws-host-rm-";
const outDir = process.env.ACCEPT_OUT || `/private/tmp/${prefix.replace(/-$/, "")}`;
const state = JSON.parse(fs.readFileSync(path.join(outDir, "stack-product.json"), "utf8"));
const origin = `http://127.0.0.1:${state.port}`;
const token = state.tokens.accounts.bob;
const results = [];
const check = (ok, what) => { results.push([ok, what]); console.log(`${ok ? "ok  " : "FAIL"} ${what}`); };

async function api(method, route, body) {
  const response = await fetch(origin + route, { method, headers: { Authorization: `Bearer ${token}`, ...(body ? { "Content-Type": "application/json" } : {}) }, body: body ? JSON.stringify(body) : undefined });
  const text = await response.text();
  if (!response.ok) throw new Error(`${method} ${route}: ${response.status} ${text.slice(0, 200)}`);
  return text ? JSON.parse(text) : null;
}
const rows = (value, key) => Array.isArray(value) ? value : (value && value[key]) || [];
async function shot(page, name, locator) {
  const file = path.join(shots, `${name}.png`);
  await page.waitForTimeout(700);
  if (locator) await locator.screenshot({ path: file }); else await page.screenshot({ path: file });
  console.log(`     shot ${file}`);
}
/** Sideways scrolling that a person would meet: the page itself, or a box that scrolls sideways. */
async function sideways(page, where) {
  const found = await page.evaluate(() => {
    const out = [];
    const doc = document.documentElement;
    if (doc.scrollWidth > doc.clientWidth + 1) out.push(`page ${doc.scrollWidth}>${doc.clientWidth}`);
    for (const el of document.querySelectorAll("*")) {
      const style = getComputedStyle(el);
      if (!["auto", "scroll"].includes(style.overflowX) || el.clientWidth === 0) continue;
      // Code scrolls sideways in its own box (a block, the editor, a diff's rows), as everywhere else.
      if (el.scrollWidth > el.clientWidth + 1 && el.tagName !== "PRE" && !el.closest("pre,.cm-scroller,.service-excerpt,.change-diff,.conflict-diff")) {
        // What sticks out: the furthest right of what is in it, by its own box or a pseudo-element's.
        const edge = el.getBoundingClientRect().right;
        let culprit = "";
        for (const child of el.querySelectorAll("*")) {
          const box = child.getBoundingClientRect();
          if (box.width && box.right > edge + 1) { culprit = `${child.tagName.toLowerCase()}.${String(child.className).split(" ")[0]}`; break; }
        }
        out.push(`${el.tagName.toLowerCase()}.${String(el.className).split(" ")[0]} ${el.scrollWidth}>${el.clientWidth}${culprit ? ` by ${culprit}` : " (a pseudo-element)"}`);
      }
    }
    return out;
  });
  // A button's touch area (ui-details 13: 8 px around it) can stick out of a list's edge by a few pixels; that is
  // older than this work and said apart, as known, not taken for this work's.
  const known = found.filter((line) => line.endsWith("(a pseudo-element)") && /(\d+)>(\d+)/.test(line) && Number(RegExp.$1) - Number(RegExp.$2) <= 4);
  const real = found.filter((line) => !known.includes(line));
  if (known.length) console.log(`note ${where}: a touch area sticks out (${known.join(", ")})`);
  check(real.length === 0, `${where}: no sideways scroll${real.length ? ` (${real.slice(0, 3).join(", ")})` : ""}`);
}
const visible = (locator) => locator.isVisible().catch(() => false);
async function until(what, condition, ms = 30000) {
  const end = Date.now() + ms;
  while (Date.now() < end) { if (await condition()) return true; await new Promise((r) => setTimeout(r, 250)); }
  throw new Error(`waited for ${what}`);
}
async function expandSteps(page) {
  const folded = page.locator("button[aria-expanded=false]").filter({ hasText: /已工作|\d+ 步/ }).last();
  if (await visible(folded)) { await folded.click(); await page.waitForTimeout(500); }
}
async function railButton(page, name, phone) {
  const button = page.getByRole("button", { name, exact: true }).first();
  if (phone && !(await visible(button))) await page.getByRole("button", { name: "打开菜单" }).first().click();
  await until(`the ${name} button`, () => visible(button));
  await button.click();
}
async function find(kind) {
  const agents = rows(await api("GET", "/api/manage/agents"), "agents").filter((a) => String(a.name || "").startsWith(`走查 ${kind}`));
  if (!agents.length) throw new Error(`no kept run of ${kind}`);
  const agent = agents[agents.length - 1].id;
  const sessions = rows(await api("GET", `/api/apps/${agent}/sessions`), "sessions");
  return { agent, sid: sessions[0].id || sessions[0].session_id };
}

/** What a unit's versions are called, when they were all stored as the next major version. */
const labelled = (current, latest) => ({ current_version_label: `v${current}.0.0`, previous_version_label: undefined, latest_version_label: `v${latest}.0.0`, next_version_label: `v${latest + 1}.0.0` });

/** The list's answer, with rows that show what a second line says when something went wrong (ui-details 50). */
function withNews(units, agent) {
  const base = units.find((unit) => unit.agent === agent);
  if (!base) return units;
  const at = new Date(Date.now() - 600_000).toISOString();
  const clone = (id, name, extra) => ({ ...base, id, name, service_id: `${base.service_id}-${id}`, preview: undefined, lately: undefined, pending_requests: 0, ...extra });
  return [
    ...units,
    clone("wu_shot_stopped", "行情抓取", { profile: "python-web", profile_version: "3.11", state: "failed", running: false, last_error: { code: "SERVICE_RESTART_GAVE_UP", message: "" }, lately: { id: "n-stop", kind: "gave-up", version: 2, at, wake: { state: "asked", session: "x" }, looking: true } }),
    // A clone's versions are called what versions with its numbers would be (the base's labels would not fit them).
    clone("wu_shot_back", "工单看板", { profile: "node-web", profile_version: "24", current_version: 11, latest_version: 12, ...labelled(11, 12),
      lately: { id: "n-back", kind: "rolled-back", version: 12, version_label: "v12.0.0", restored_version: 11, restored_version_label: "v11.0.0", at } }),
    clone("wu_shot_wait", "扩线原料", { profile: "java-web", profile_version: "17", current_version: 7, latest_version: 8, ...labelled(7, 8), pending_requests: 1 }),
  ];
}

/**
 * S30's failed preview, read as a build of the same copy that did not get three of its dependencies
 * (ui-details 60, F2): the conversation's stream is rewritten in the page, its snapshot's first failed
 * preview becoming that build. Nothing on the server changes.
 */
const MISSING_BRIEF = {
  build_id: "bld_0123456789abcdef0123456789abcdef", purpose: "build", activate: false, state: "failed", reused: false, seconds: 32, excerpt: "",
  steps: [{ step: 0, kind: "source", name: "source", state: "succeeded" }, { step: 1, kind: "build", name: "go build", state: "failed", exit_code: 1 }],
  error: { code: "BUILD_FAILED", message: "the build did not pass" },
  missing: [
    { kind: "go", name: "github.com/gorilla/mux", version: "v1.9.0", reason: "absent", available: ["v1.8.1", "v1.8.0"] },
    { kind: "go", name: "golang.org/x/text", version: "v0.31.0", reason: "no-match", available: ["v0.29.0"] },
    { kind: "go", name: "github.com/shopspring/decimal", version: "v1.4.0", reason: "absent", available: [] },
  ],
  missing_hint: "Use an available version, or tell the owner what is missing: an administrator can add it.",
};
function rewriteStream({ sid, brief }) {
  const original = window.fetch.bind(window);
  const rewrite = (data) => {
    const snapshot = data && data.snapshot;
    if (!snapshot || !snapshot.results || !Array.isArray(snapshot.messages)) return false;
    const uses = new Map();
    for (const message of snapshot.messages) for (const item of message.content || []) if (item && item.type === "tool_use" && item.name === "web_service") uses.set(item.id, item);
    for (const [id, result] of Object.entries(snapshot.results)) {
      const use = uses.get(id), details = result && result.details;
      if (!use || !use.input || use.input.action !== "preview" || !details || details.state !== "failed" || details.ready) continue;
      use.input = { action: "build", service_id: details.service_id, project_root: use.input.project_root };
      result.details = { service_id: details.service_id, build: brief };
      result.text = JSON.stringify(result.details);
      window.__missingRewritten = true;
      return true;
    }
    return false;
  };
  window.fetch = async (...args) => {
    const response = await original(...args);
    const url = String(args[0] && args[0].url ? args[0].url : args[0]);
    if (!url.includes(`/api/sessions/${sid}/stream`) || !response.body) return response;
    const decoder = new TextDecoder(), encoder = new TextEncoder();
    let buffer = "";
    const event = (text) => text.split("\n").map((line) => {
      if (!line.startsWith("data:")) return line;
      try { const data = JSON.parse(line.slice(5)); return rewrite(data) ? "data: " + JSON.stringify(data) : line; } catch { return line; }
    }).join("\n");
    const body = response.body.pipeThrough(new TransformStream({
      transform(chunk, controller) {
        buffer += decoder.decode(chunk, { stream: true });
        for (let at = buffer.indexOf("\n\n"); at >= 0; at = buffer.indexOf("\n\n")) {
          controller.enqueue(encoder.encode(event(buffer.slice(0, at + 2))));
          buffer = buffer.slice(at + 2);
        }
      },
      flush(controller) { if (buffer) controller.enqueue(encoder.encode(event(buffer))); },
    }));
    return new Response(body, { status: response.status, statusText: response.statusText, headers: response.headers });
  };
}

/** Into the working copy in the files panel: its file opened and closed again, the folder is where the panel is. */
async function intoCopy(page, phone, root) {
  if (phone) {
    // A phone's way in (ui-details 50): the list's 更多 › 在工作区打开 opens the files at the copy.
    const entry = page.getByTestId("web-services-open");
    if (!(await visible(entry))) await page.getByTestId("phone-menu").click();
    await until("the Web services button", () => visible(entry));
    await entry.click();
    const row = page.getByTestId("web-service-row").filter({ hasText: "报表导出" }).first();
    await until("the service's row", () => visible(row));
    await row.getByTestId("web-service-more").click();
    await page.getByRole("menuitem", { name: "在工作区打开" }).click();
    await until("the working copy's bar", () => visible(page.getByTestId("web-service-workspace-bar")), 20000);
    return;
  }
  const folder = page.locator(`[data-testid^="file-row-"][data-testid$="${root}"]`).first();
  const bar = page.getByTestId("web-service-workspace-bar");
  // The files panel is remembered open: give it a moment before opening it, or a press would close it.
  const shown = await until("the files panel", async () => await visible(folder) || await visible(bar), 5000).catch(() => false);
  if (!shown) await railButton(page, "工作区文件", false);
  // The file the panel had open is open again: nothing to walk to.
  if (await visible(bar) && await visible(page.getByRole("button", { name: "这个文件的更多操作" }))) return;
  const file = page.locator(`[data-testid^="file-row-"][data-testid$="${root}/app.py"]`).first();
  if (!(await visible(file))) {
    await until("the copy's folder", () => visible(folder));
    await folder.click();
  }
  await until("app.py", () => visible(file));
  await file.click();
  await until("the bar of the open file", () => visible(page.getByTestId("web-service-workspace-bar")));
}

async function conversation(browser, width, height, label, s29) {
  const phone = width < 600;
  const context = await browser.newContext({ viewport: { width, height }, locale: "zh-CN", ...(phone ? { isMobile: true, hasTouch: true, deviceScaleFactor: 2 } : {}) });
  const page = await context.newPage();
  await page.route((url) => url.pathname === "/api/web-units", async (route) => {
    const response = await route.fetch();
    const body = await response.json();
    body.units = withNews(body.units || [], s29.agent);
    await route.fulfill({ response, json: body });
  });
  await page.goto(`${origin}/a/${s29.agent}?c=${s29.sid}&token=${token}`, { waitUntil: "load" });
  await until("the preview card", () => visible(page.getByTestId("preview-card").first()));
  await expandSteps(page);
  const card = page.getByTestId("preview-card").first();
  const words = (await card.innerText()).replace(/\s+/g, " ");
  check(/报表导出 · 预览/.test(words) && /在运行 · \d\d:\d\d 自动停止/.test(words), `${label}: the card says which copy, that it runs and when it stops: ${words}`);
  await card.scrollIntoViewIfNeeded();
  await shot(page, `${label}-1-card`);
  await sideways(page, `${label} card`);

  // 2 — in its tab of the right column.
  await card.getByTestId("preview-card-open").click();
  const pane = page.getByTestId("workspace-preview-pane");
  await until("the preview's tab", () => visible(pane));
  await until("the page in it", () => visible(page.getByTestId("workspace-preview-frame")));
  await page.waitForTimeout(1500);
  const line = (await pane.innerText()).replace(/\s+/g, " ");
  check(line.includes("预览") && (phone || line.includes("/_pogo/workspace/wp_")) && /只有你和协作者能看 · \d\d:\d\d 自动停止/.test(line), `${label}: the tab says it is a preview, who sees it and when it stops: ${line.slice(0, 160)}`);
  let title = "";
  await until("the preview's page", async () => {
    // The viewer frames the page once more: the title is in whichever frame of the preview has it.
    for (const frame of page.frames().filter((f) => f.url().includes("/_pogo/workspace/wp_"))) {
      title = await frame.locator("h1").first().innerText({ timeout: 1000 }).catch(() => "");
      if (title) return true;
    }
    return false;
  }, 20000).catch(() => {});
  check(title.includes("报表（试）"), `${label}: the tab shows the changed page: ${title.slice(0, 60)}`);
  await shot(page, `${label}-2-preview-tab`);
  await sideways(page, `${label} preview tab`);

  // 3 — the working copy's bar, from the files panel: a file of it opened, then back to its folder.
  if (phone) {
    // On a phone the tab fills the screen: the bar is shot on a page of its own.
    await context.close();
    const fresh = await browser.newContext({ viewport: { width, height }, locale: "zh-CN", isMobile: true, hasTouch: true, deviceScaleFactor: 2 });
    const next = await fresh.newPage();
    await next.goto(`${origin}/a/${s29.agent}?c=${s29.sid}&token=${token}`, { waitUntil: "load" });
    await next.waitForTimeout(1500);
    await intoCopy(next, true, "report-export");
    const said = (await next.getByTestId("web-service-workspace-bar").innerText()).replace(/\s+/g, " ");
    check(said.includes("工作副本") && said.includes("存成第") && said.includes("预览在运行"), `${label}: the bar on a phone: ${said.slice(0, 200)}`);
    await shot(next, `${label}-3-bar`);
    await sideways(next, `${label} bar`);
    await fresh.close();
    return;
  }
  await intoCopy(page, phone, "report-export");
  if (!phone) await page.getByRole("button", { name: "返回文件列表" }).first().click();
  const bar = page.getByTestId("web-service-workspace-bar");
  await until("the working copy's bar", () => visible(bar));
  await until("the preview's row", () => visible(page.getByTestId("workspace-preview-row")));
  const said = (await bar.innerText()).replace(/\s+/g, " ");
  check(said.includes("工作副本") && /从第 \d+ 版改起|和第 \d+ 版一样/.test(said) && said.includes("存成第") && said.includes("预览在运行"), `${label}: the bar names the copy, where it started, the two buttons and the preview's row: ${said.slice(0, 200)}`);
  await shot(page, `${label}-3-bar`);
  await sideways(page, `${label} bar`);
  if (!phone) {
    await page.getByTestId("workspace-more").click();
    await page.waitForTimeout(300);
    const menu = (await page.getByRole("menu").last().innerText()).replace(/\s+/g, " ");
    check(menu.includes("构建") && menu.includes("测试") && menu.includes("停止预览"), `${label}: building and testing are under 更多: ${menu}`);
    await shot(page, `${label}-3b-more`);
    await page.keyboard.press("Escape");
    // 9 — the save dialog.
    const save = page.getByTestId("workspace-save");
    if ((await save.getAttribute("aria-disabled")) !== "true") {
      await save.click();
      await until("the save dialog", () => visible(page.getByTestId("workspace-save-dialog")));
      await shot(page, `${label}-9-save-dialog`);
      await page.getByRole("button", { name: "取消" }).last().click();
    } else {
      check(true, `${label}: the copy has nothing to store since its version was made; the main button is grey and says why`);
    }
  }
  await context.close();
}

async function editing(browser, s29) {
  const context = await browser.newContext({ viewport: { width: 1440, height: 900 }, locale: "zh-CN" });
  const open = async () => {
    const page = await context.newPage();
    await page.goto(`${origin}/a/${s29.agent}?c=${s29.sid}&token=${token}`, { waitUntil: "load" });
    await intoCopy(page, false, "report-export");
    await page.getByRole("button", { name: "这个文件的更多操作" }).click();
    await page.getByRole("menuitem", { name: /^编辑/ }).first().click();
    await until("the editor", () => visible(page.getByTestId("code-editor")));
    await page.waitForTimeout(1200);
    return page;
  };
  const page = await open();
  // One line changed, one added: what the bar left of the numbers marks.
  // Near the line's start: a line wider than the panel pressed in its middle would scroll the editor sideways.
  await page.locator(".cm-line").filter({ hasText: "TITLE =" }).first().click({ position: { x: 24, y: 6 } });
  await page.keyboard.press("End");
  await page.keyboard.type("  # 标题");
  await page.keyboard.press("Enter");
  await page.keyboard.type("SUBTITLE = \"本月\"");
  await page.waitForTimeout(900);
  const marks = await page.locator(".cm-change-mark").count();
  const kinds = await page.locator(".cm-change-mark").evaluateAll((els) => els.map((el) => el.className.replace("cm-change-mark ", "")).join(","));
  check(kinds.includes("cm-change-modified") && kinds.includes("cm-change-added"), `the editor marks a changed line and an added one: ${kinds}`);
  const bar = (await page.getByTestId("web-service-workspace-bar").innerText()).replace(/\s+/g, " ");
  check(bar.includes("工作副本") && !bar.includes("存成第"), `the bar is one row while a file is open: ${bar}`);
  await shot(page, "desktop-4-editor");
  // 5 — another tab saves the file while this one has a draft.
  const other = await open();
  await other.locator(".cm-content").click({ position: { x: 24, y: 6 } });
  await other.keyboard.press("End");
  await other.keyboard.type("  # 另一边先存了");
  await other.keyboard.press(process.platform === "darwin" ? "Meta+S" : "Control+S");
  await other.waitForTimeout(1200);
  await other.close();
  await page.bringToFront();
  await page.keyboard.press(process.platform === "darwin" ? "Meta+S" : "Control+S");
  const conflict = page.getByTestId("file-conflict");
  await until("the bar that says the file changed", () => visible(conflict));
  const words = (await conflict.innerText()).replace(/\s+/g, " ");
  check(words.includes("也改了这个文件") && words.includes("用我的盖掉它的") && words.includes("丢掉我的改动"), `the draft is not written over what is on disk: ${words}`);
  await page.getByTestId("file-conflict-theirs").click();
  await page.waitForTimeout(500);
  await shot(page, "desktop-5-conflict");
  await sideways(page, "desktop conflict");
  await page.getByTestId("file-conflict-drop").click();
  await context.close();
}

async function panel(browser, width, height, label, s29) {
  const phone = width < 600;
  const context = await browser.newContext({ viewport: { width, height }, locale: "zh-CN", ...(phone ? { isMobile: true, hasTouch: true, deviceScaleFactor: 2 } : {}) });
  const page = await context.newPage();
  await page.route((url) => url.pathname === "/api/web-units", async (route) => {
    const response = await route.fetch();
    const body = await response.json();
    body.units = withNews(body.units || [], s29.agent);
    await route.fulfill({ response, json: body });
  });
  await page.goto(`${origin}/a/${s29.agent}?c=${s29.sid}&token=${token}`, { waitUntil: "load" });
  const entry = page.getByTestId("web-services-open");
  if (phone && !(await visible(entry))) await page.getByRole("button", { name: "打开菜单" }).first().click();
  await until("the Web services button", () => visible(entry));
  await entry.click();
  await until("the list", () => visible(page.getByTestId("web-services-panel")));
  await page.waitForTimeout(800);
  const lines = await page.getByTestId("web-service-line").allInnerTexts();
  const all = lines.join(" | ");
  check(/预览在跑/.test(all) && all.includes("停了，") && all.includes("正在排查") && all.includes("v12.0.0 没起来，已退回 v11.0.0") && all.includes("提交了 v8.0.0"), `${label}: second lines: ${all}`);
  await shot(page, `${label}-6-list`);
  await sideways(page, `${label} list`);
  await page.getByTestId("web-service-row").filter({ hasText: "报表导出" }).first().locator("button.main").click();
  await until("the service's page", () => visible(page.getByTestId("web-service-page")));
  const strip = page.getByTestId("agent-previews");
  await until("the previews that run", () => visible(strip));
  const said = (await strip.innerText()).replace(/\s+/g, " ");
  check(/的预览在运行/.test(said) && /自动停止/.test(said), `${label}: the service's page lists whose preview runs, where and until when: ${said}`);
  await shot(page, `${label}-7-service-page`);
  await sideways(page, `${label} service page`);
  await context.close();
}

async function missing(browser, width, height, label) {
  const phone = width < 600;
  const s30 = await find("S30");
  const context = await browser.newContext({ viewport: { width, height }, locale: "zh-CN", ...(phone ? { isMobile: true, hasTouch: true, deviceScaleFactor: 2 } : {}) });
  const page = await context.newPage();
  await page.addInitScript(rewriteStream, { sid: s30.sid, brief: MISSING_BRIEF });
  await page.goto(`${origin}/a/${s30.agent}?c=${s30.sid}&token=${token}`, { waitUntil: "load" });
  await until("the run's answer", () => visible(page.getByTestId("preview-cards")), 30000).catch(() => {});
  await expandSteps(page);
  const block = page.getByTestId("step-missing").first();
  await until("the missing dependencies", () => visible(block), 15000).catch(() => {});
  const rewritten = await page.evaluate(() => !!window.__missingRewritten);
  if (!rewritten || !(await visible(block))) { check(false, `${label}: a build that did not get its dependencies (rewritten: ${rewritten})`); await context.close(); return; }
  const row = page.locator("[data-call-id]").filter({ has: block }).first();
  const words = (await row.innerText()).replace(/\s+/g, " ");
  check(words.includes("缺 3 个依赖") && words.includes("github.com/gorilla/mux") && words.includes("一个版本也没有") && words.includes("一定要原来的版本"), `${label}: the build step says what is missing and what next: ${words.slice(0, 220)}`);
  await row.scrollIntoViewIfNeeded();
  await shot(page, `${label}-8-missing`);
  await sideways(page, `${label} missing`);
  await context.close();
}

/** 9 — storing the copy, once the editing step left a change in it: a dialog, rising from the bottom of a phone (57, 66). */
async function saving(browser, width, height, label, s29) {
  const phone = width < 600;
  const context = await browser.newContext({ viewport: { width, height }, locale: "zh-CN", ...(phone ? { isMobile: true, hasTouch: true, deviceScaleFactor: 2 } : {}) });
  const page = await context.newPage();
  await page.goto(`${origin}/a/${s29.agent}?c=${s29.sid}&token=${token}`, { waitUntil: "load" });
  await page.waitForTimeout(1500);
  await intoCopy(page, phone, "report-export");
  const back = page.getByRole("button", { name: "返回文件列表" }).first();
  if (await visible(back)) await back.click();
  const save = page.getByTestId("workspace-save");
  await until("the main button", () => visible(save));
  await until("something to store", async () => (await save.getAttribute("aria-disabled")) !== "true", 15000);
  await save.click();
  const dialog = page.getByTestId("workspace-save-dialog");
  await until("the save dialog", () => visible(dialog));
  await page.waitForTimeout(500);
  const box = await page.locator(".el-dialog.pg-sheet").first().boundingBox();
  const said = (await page.locator(".el-dialog.pg-sheet").first().innerText()).replace(/\s+/g, " ");
  check(/把改动存成第 \d+ 版/.test(said) && said.includes("改了什么") && said.includes("存好就换上") && said.includes("只存下来，先不换"), `${label}: the save dialog asks what changed, lists the files and the two choices: ${said.slice(0, 160)}`);
  if (phone) {
    const yes = await page.getByTestId("workspace-save-yes").boundingBox(), no = await page.getByTestId("workspace-save-cancel").boundingBox();
    check(!!box && Math.abs(box.y + box.height - height) <= 2 && box.width >= width - 1, `${label}: it rises from the bottom, as wide as the screen: ${JSON.stringify(box)}`);
    check(!!yes && !!no && yes.y < no.y && yes.height >= 47, `${label}: 存成第 N 版 above 取消, 48 high: ${JSON.stringify([yes, no])}`);
  } else {
    check(!!box && box.y > 40 && box.y + box.height < height - 40, `${label}: a dialog in the middle: ${JSON.stringify(box)}`);
  }
  await shot(page, `${label}-9-save-dialog`);
  await sideways(page, `${label} save dialog`);
  await page.getByRole("button", { name: "取消" }).last().click();
  await context.close();
}

(async () => {
  fs.mkdirSync(shots, { recursive: true });
  const s29 = await find("S29");
  const { chromium } = findPlaywright();
  const browser = await chromium.launch();
  try {
    for (const [width, height, label] of [[1440, 900, "desktop"], [390, 844, "phone"]]) {
      for (const step of [conversation, panel]) {
        try { await step(browser, width, height, label, s29); } catch (e) { check(false, `${label} ${step.name}: ${e.message}`); }
      }
      try { await missing(browser, width, height, label); } catch (e) { check(false, `${label} missing: ${e.message}`); }
    }
    try { await editing(browser, s29); } catch (e) { check(false, `editing: ${e.message}`); }
    for (const [width, height, label] of [[1440, 900, "desktop"], [390, 844, "phone"]]) {
      try { await saving(browser, width, height, label, s29); } catch (e) { check(false, `${label} saving: ${e.message}`); }
    }
  } finally {
    await browser.close();
  }
  const failed = results.filter(([ok]) => !ok).length;
  console.log(`${results.length - failed}/${results.length} ok`);
  process.exitCode = failed ? 1 : 0;
})();
