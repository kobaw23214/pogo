// What the owner sees of an Agent's preview (F1), and what the Agent's native
// browser sees of it, on the walkthrough's stack. First leave a run of S29 up:
//   WALK_BROWSER_ROUTE_VERIFIED=1 python3 walk.py up ...
//   python3 walk.py run --only S29 --runs 1 --keep-runs
// then, with the same ACCEPT_PREFIX (and ACCEPT_OUT, if one was given):
//   node preview-shots.cjs <shots dir>
// Desktop 1440×900 and phone 390×844; each width is checked for a page that
// scrolls sideways. Stopping the preview from the service's page is the last
// step: the run's preview is gone afterwards.
const fs = require("fs");
const path = require("path");
const { findPlaywright } = require("../../trial/lib.cjs");

const shots = process.argv[2];
if (!shots) throw new Error("usage: node preview-shots.cjs <shots dir>");
const prefix = process.env.ACCEPT_PREFIX || "claude-ws-host-rm-";
const outDir = process.env.ACCEPT_OUT || `/private/tmp/${prefix.replace(/-$/, "")}`;
const state = JSON.parse(fs.readFileSync(path.join(outDir, "stack-product.json"), "utf8"));
const origin = `http://127.0.0.1:${state.port}`;
const token = state.tokens.accounts.bob;
const results = [];
const check = (ok, what) => { results.push([ok, what]); console.log(`${ok ? "ok  " : "FAIL"} ${what}`); };

async function api(method, route) {
  const response = await fetch(origin + route, { method, headers: { Authorization: `Bearer ${token}` } });
  const text = await response.text();
  if (!response.ok) throw new Error(`${method} ${route}: ${response.status} ${text.slice(0, 200)}`);
  return text ? JSON.parse(text) : null;
}
const rows = (value, key) => Array.isArray(value) ? value : (value && value[key]) || [];

async function shot(page, name, locator) {
  const file = path.join(shots, `${name}.png`);
  await page.waitForTimeout(600); // past fades
  if (locator) await locator.screenshot({ path: file }); else await page.screenshot({ path: file });
  console.log(`     shot ${file}`);
}
async function sideways(page, where) {
  const { scroll, client } = await page.evaluate(() => ({ scroll: document.documentElement.scrollWidth, client: document.documentElement.clientWidth }));
  check(scroll <= client, `${where}: no sideways scroll (${scroll} ≤ ${client})`);
}
const visible = (locator) => locator.isVisible().catch(() => false);
async function until(what, condition, ms = 30000) {
  const end = Date.now() + ms;
  while (Date.now() < end) { if (await condition()) return true; await new Promise((r) => setTimeout(r, 250)); }
  throw new Error(`waited for ${what}`);
}

/** Unfolds a finished run's steps: "已工作 N 秒" folds them into one line. */
async function expandSteps(page) {
  const folded = page.locator("button[aria-expanded=false]").filter({ hasText: /已工作|\d+ 步/ }).last();
  if (await visible(folded)) { await folded.click(); await page.waitForTimeout(500); }
}

async function openPanel(page, phone) {
  const entry = page.getByTestId("web-services-open");
  if (phone && !(await visible(entry))) await page.getByRole("button", { name: "打开菜单" }).first().click();
  await until("the Web services button", () => visible(entry));
  await entry.click();
  await until("the panel", () => visible(page.getByTestId("web-services-panel")));
  await page.getByTestId("web-service-row").filter({ hasText: "报表导出" }).first().click();
  await until("the service's page", () => visible(page.getByTestId("web-service-page")));
}

/** S30's conversation: the preview that did not start, opened, as the owner reads it. */
async function failedStep(browser) {
  const agents = rows(await api("GET", "/api/manage/agents"), "agents").filter((a) => String(a.name || "").startsWith("走查 S30"));
  if (!agents.length) { console.log("     (no kept run of S30: the failed step is not shot)"); return; }
  const agent = agents[agents.length - 1].id;
  const sessions = rows(await api("GET", `/api/apps/${agent}/sessions`), "sessions");
  const sid = sessions[0].id || sessions[0].session_id;
  for (const [width, height, label] of [[1440, 900, "desktop"], [390, 844, "phone"]]) {
    const phone = width < 600;
    const context = await browser.newContext({ viewport: { width, height }, locale: "zh-CN", ...(phone ? { isMobile: true, hasTouch: true, deviceScaleFactor: 2 } : {}) });
    const page = await context.newPage();
    await page.goto(`${origin}/a/${agent}?c=${sid}&token=${token}`, { waitUntil: "load" });
    await until("the run's answer", () => visible(page.getByTestId("preview-cards")));
    await expandSteps(page);
    const row = page.locator("[data-call-id]").filter({ hasText: "没起来" }).first();
    await until("the step of the preview that did not start", () => visible(row));
    const words = (await row.innerText()).replace(/\s+/g, " ");
    check(words.includes("预览") && words.includes("订单接口") && words.includes("没起来"), `${label}: the step says the preview did not start: ${words}`);
    // A step that did not work opens by itself; one that is closed is opened.
    const details = row.getByTestId("service-step-details").first();
    if (!(await visible(details))) await row.getByRole("button").first().click();
    await until("the step's details", () => visible(details));
    const said = (await details.innerText()).replace(/\s+/g, " ");
    check(said.includes("util") && said.includes("预览没起来"), `${label}: the details show the lines that failed and that the task goes on: ${said.slice(0, 160)}`);
    await row.scrollIntoViewIfNeeded();
    await shot(page, `${label}-8-failed-step`);
    await sideways(page, `${label} failed step`);
    await context.close();
  }
}

(async () => {
  fs.mkdirSync(shots, { recursive: true });
  const agents = rows(await api("GET", "/api/manage/agents"), "agents").filter((a) => String(a.name || "").startsWith("走查 S29"));
  if (!agents.length) throw new Error("no kept run of S29: run walk.py run --only S29 --runs 1 --keep-runs first");
  const agent = agents[agents.length - 1].id;
  const sessions = rows(await api("GET", `/api/apps/${agent}/sessions`), "sessions");
  const sid = sessions[0].id || sessions[0].session_id;
  const units = rows(await api("GET", `/api/web-units?agent=${agent}`), "units");
  const report = units.find((u) => u.name === "报表导出");
  const previews = rows(await api("GET", `/api/web-units/${report.id}/previews`), "previews");
  check(previews.some((p) => p.agent && p.ready), `the service's previews: ${JSON.stringify(previews).slice(0, 200)}`);
  const transcript = JSON.stringify(await api("GET", `/api/sessions/${sid}/transcript`));
  const found = transcript.match(/browser_url\\*"\s*:\s*\\*"(http[^"\\]+)/);
  const browserURL = found ? found[1] : "";
  check(browserURL.startsWith(`${origin}/api/web-service-previews/`), `the Agent was given a browser address: ${browserURL.slice(0, 90)}`);

  const { chromium } = findPlaywright();
  const browser = await chromium.launch();
  try {
    await failedStep(browser);
    // ---- the Agent's native browser: no account, only the address ----
    const bare = await browser.newContext({ viewport: { width: 1280, height: 800 }, locale: "zh-CN" });
    const agentPage = await bare.newPage();
    await agentPage.goto(browserURL, { waitUntil: "load" });
    await agentPage.waitForTimeout(2500);
    const appText = (await Promise.all(agentPage.frames().map((f) => f.evaluate(() => document.body ? document.body.innerText : "").catch(() => "")))).join("\n");
    check(agentPage.url() === `${origin}/_pogo/workspace/${previews[0].preview_id}/`, `the address leads to the preview: ${agentPage.url()}`);
    check(appText.includes("报表（试）"), "the native browser sees the changed copy (报表（试）) inside the preview");
    await shot(agentPage, "agent-browser-preview");
    await bare.close();

    for (const [width, height, label] of [[1440, 900, "desktop"], [390, 844, "phone"]]) {
      const phone = width < 600;
      const context = await browser.newContext({ viewport: { width, height }, locale: "zh-CN", ...(phone ? { isMobile: true, hasTouch: true, deviceScaleFactor: 2 } : {}) });
      const page = await context.newPage();
      await page.goto(`${origin}/a/${agent}?c=${sid}&token=${token}`, { waitUntil: "load" });
      const cards = page.getByTestId("preview-cards");
      await until("the preview's card", () => visible(cards));
      await cards.scrollIntoViewIfNeeded();
      const words = (await cards.innerText()).replace(/\s+/g, " ");
      check(words.includes("报表导出 · 预览") && words.includes("在运行") && words.includes("自动停止"), `${label}: the card says whose preview it is and how it does: ${words}`);
      await shot(page, `${label}-1-conversation`);
      await shot(page, `${label}-2-preview-card`, cards);
      await sideways(page, `${label} conversation`);
      await expandSteps(page);
      await shot(page, `${label}-3-steps`);
      await page.getByTestId("preview-card-open").first().click();
      const frame = page.getByTestId("preview-frame");
      await until("the preview's frame", () => visible(frame));
      await page.waitForTimeout(2500);
      await shot(page, `${label}-4-preview-dialog`);
      await sideways(page, `${label} preview dialog`);
      await page.keyboard.press("Escape");
      await page.waitForTimeout(400);
      await openPanel(page, phone);
      const strip = page.getByTestId("agent-previews");
      await until("the strip on the service's page", () => visible(strip));
      const said = (await strip.innerText()).replace(/\s+/g, " ");
      check(said.includes("Agent 的预览在跑") && said.includes("停止") && said.includes("打开"), `${label}: the service's page says the Agent's preview runs: ${said}`);
      await shot(page, `${label}-5-panel-strip`);
      await sideways(page, `${label} service page`);
      if (phone) {
        // The last step: the owner stops it from the service's page.
        await strip.getByTestId("agent-preview-stop").click();
        await until("the strip to go", async () => !(await visible(strip)), 20000);
        check(true, "phone: stopped from the service's page, the strip went away");
        await shot(page, `${label}-6-panel-after-stop`);
        const left = rows(await api("GET", `/api/web-units/${report.id}/previews`), "previews");
        check(left.length === 0, "nothing runs any more");
      }
      await context.close();
    }
    // The conversation's card follows: stopped.
    const after = await browser.newContext({ viewport: { width: 1440, height: 900 }, locale: "zh-CN" });
    const page = await after.newPage();
    await page.goto(`${origin}/a/${agent}?c=${sid}&token=${token}`, { waitUntil: "load" });
    const cards = page.getByTestId("preview-cards");
    await until("the stopped card", async () => (await visible(cards)) && (await cards.innerText()).includes("已停止"));
    await cards.scrollIntoViewIfNeeded();
    await shot(page, "desktop-7-card-stopped", cards);
    check(!(await visible(page.getByTestId("preview-card-open"))), "a stopped preview's card offers nothing to open or stop");
    await after.close();
  } finally {
    await browser.close();
  }
  const failed = results.filter(([ok]) => !ok).length;
  console.log(`${results.length - failed} ok, ${failed} failed`);
  process.exit(failed ? 1 : 0);
})().catch((error) => { console.error(error); process.exit(2); });
