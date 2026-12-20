// Started by web-service-asks.py with an Agent, its conversation and the
// scripted model's lines in place. Says each line in the conversation, waits
// for the card it brings up, takes it at a desktop's width and a phone's,
// checks that neither scrolls sideways, and answers it the way a person does:
// the secret is typed into its box, a new service is named otherwise, a
// restart is allowed for good. The last step is a scheduled run nobody is in:
// what it asked for is kept, and is found above the composer, in the panel
// and on the versions tab, and decided there.
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const { findPlaywright } = require("./lib.cjs");
const env = JSON.parse(fs.readFileSync(0, "utf8"));
const origin = new URL(env.origin);
assert.equal(origin.hostname, "127.0.0.1");
assert(!["19770", "19771"].includes(origin.port));
const pause = ms => new Promise(resolve => setTimeout(resolve, ms));
const report = [];

async function api(route, method = "GET", body) {
  const res = await fetch(new URL(route, origin), { method, headers: { Authorization: "Bearer " + env.token, "Content-Type": "application/json" },
    body: body === undefined ? undefined : JSON.stringify(body) });
  if (!res.ok) throw Error(method + " " + route.split("?")[0] + ": " + res.status);
  return res.status === 204 ? {} : res.json();
}
const brief = async () => ((await api(`/api/sessions/runs?ids=${env.session}`)).runs || {})[env.session] || {};
async function until(label, check, ms = 240000) {
  const end = Date.now() + ms;
  for (;;) {
    const value = await check();
    if (value) return value;
    if (Date.now() > end) throw Error("waited too long: " + label);
    await pause(400);
  }
}

async function open(browser, viewport, phone) {
  const context = await browser.newContext({ viewport, deviceScaleFactor: phone ? 2 : 1, isMobile: phone, hasTouch: phone, locale: "zh-CN" });
  await context.addInitScript(token => sessionStorage.setItem("pogo-token", token), env.token);
  const page = await context.newPage();
  page.setDefaultTimeout(30000);
  await page.goto(new URL(`/a/${env.agent}?c=${env.session}`, origin).href);
  return page;
}

/** How far the page scrolls sideways: 0 is none. */
const sideways = page => page.evaluate(() => {
  const root = document.scrollingElement || document.documentElement;
  return Math.max(0, root.scrollWidth - root.clientWidth);
});

async function picture(page, name, phone) {
  const bar = page.getByTestId("approval-bar");
  await bar.waitFor({ timeout: 60000 });
  await pause(600); // the card's own entrance
  const file = path.join(env.out, `${name}-${phone ? "phone" : "desktop"}.png`);
  await page.screenshot({ path: file });
  const over = await sideways(page);
  const kind = await page.locator("[data-gate-kind]").first().getAttribute("data-gate-kind");
  const title = (await page.locator(".gate-title").first().textContent() || "").trim();
  return { file: path.basename(file), sideways: over, kind, title };
}

/** The panel at a service's page, wherever the panel was left: closed, on the list, or on a page already. */
async function openUnit(page, name) {
  const visible = locator => locator.first().isVisible().catch(() => false);
  if (await visible(page.getByRole("tab", { name: "概览" }))) return;
  if (!(await visible(page.getByTestId("web-service-row")))) await page.getByTestId("web-services-open").click();
  await page.getByTestId("web-service-row").filter({ hasText: name }).first().click();
}

/** What a run nobody was in kept for the owner: above the composer, in the panel, on the versions tab; decided from there. */
async function kept(desk, phone, name) {
  const out = {};
  const here = await api(`/api/web-units/asks?session=${env.session}`);
  out.kept = { asks: (here.asks || []).map(ask => `${ask.kind}:${ask.state}`), versions: (here.requests || []).map(r => `${r.service_version}:${r.state}`) };
  assert.deepEqual(out.kept.asks, ["configure:pending"], "kept asks");
  assert.deepEqual(out.kept.versions, ["2:pending"], "kept versions");
  for (const [page, phoneSized] of [[desk, false], [phone, true]]) {
    await page.reload();
    await page.getByTestId("kept-requests").waitFor({ timeout: 60000 });
    await pause(600);
    await page.screenshot({ path: path.join(env.out, `${name}-composer-${phoneSized ? "phone" : "desktop"}.png`) });
    out[`composer${phoneSized ? "Phone" : "Desktop"}Sideways`] = await sideways(page);
  }
  out.composerTitle = (await desk.getByTestId("kept-requests").locator("h4").first().textContent() || "").trim();
  // The service's panel: what waits, counted, a card each.
  const units = (await api(`/api/web-units?agent=${env.agent}`)).units || [];
  await openUnit(desk, units[0].name);
  await desk.getByRole("tab", { name: "概览" }).click();
  await desk.getByTestId("web-service-kept").first().waitFor({ timeout: 30000 });
  await pause(400);
  await desk.screenshot({ path: path.join(env.out, `${name}-panel-desktop.png`) });
  out.panelSideways = await sideways(desk);
  await desk.getByRole("tab", { name: "版本" }).click();
  await desk.getByTestId("web-service-version-asks").waitFor({ timeout: 30000 });
  await pause(400);
  await desk.screenshot({ path: path.join(env.out, `${name}-versions-desktop.png`) });
  // Decided above the composer: version 2 is put into use; the next one comes up.
  await desk.locator('[data-testid="kept-requests"] [data-testid="web-service-kept-accept"]').click();
  await until("version 2 in use", async () => ((await api(`/api/web-units/${units[0].id}`)).current_version === 2), 240000);
  await until("the next request above the composer", async () => /配置/.test(await desk.getByTestId("kept-requests").locator("h4").first().textContent().catch(() => "") || ""), 60000);
  await pause(600);
  await desk.screenshot({ path: path.join(env.out, `${name}-next-desktop.png`) });
  // Declined in the panel: nothing is left to decide, and the step's line says what became of each.
  await desk.getByRole("tab", { name: "概览" }).click();
  await desk.getByTestId("web-service-kept-decline").first().click();
  await until("nothing waits", async () => !(await api(`/api/web-units/asks?session=${env.session}`)).asks.some(ask => ask.state === "pending"), 30000);
  await desk.reload();
  await desk.getByTestId("ask-outcome").first().waitFor({ timeout: 30000 });
  await desk.getByTestId("ask-outcome").last().scrollIntoViewIfNeeded();
  await pause(600);
  await desk.screenshot({ path: path.join(env.out, `${name}-later-desktop.png`) });
  out.lines = await desk.getByTestId("ask-outcome").allTextContents();
  return out;
}

(async () => {
  const { chromium } = findPlaywright();
  const browser = await chromium.launch();
  const desk = await open(browser, { width: 1440, height: 900 }, false);
  const phone = await open(browser, { width: 390, height: 844 }, true);
  try {
    for (const step of env.steps) {
      const row = { step: step.name, said: step.say };
      const before = new Set(((await brief()).gates || []).map(gate => gate.gate_id));
      if (step.schedule) await api(`/api/schedule/jobs/${env.job}/run-now`, "POST", {});
      else await api(`/api/sessions/${env.session}/messages`, "POST", { prompt: step.say });
      if (step.card) {
        const [tool, kind] = step.card.split(":");
        const gate = await until(step.name + " card", async () => ((await brief()).gates || []).find(one => !before.has(one.gate_id)));
        row.tool = gate.tool;
        assert.equal(gate.tool, tool === "ask" ? "web-service-request" : "web-service-swap", step.name);
        await desk.reload();
        row.desktop = await picture(desk, step.name, false);
        await phone.reload();
        row.phone = await picture(phone, step.name, true);
        if (kind) assert.equal(row.desktop.kind, "ask", step.name);
        if (step.fill) {
          const box = desk.getByTestId("ask-secret");
          await box.fill(step.fill);
          row.boxType = await box.getAttribute("type");
          await desk.screenshot({ path: path.join(env.out, `${step.name}-typed-desktop.png`) });
        }
        if (step.rename) {
          const box = desk.getByTestId("ask-name");
          await box.fill(step.rename);
          await desk.screenshot({ path: path.join(env.out, `${step.name}-renamed-desktop.png`) });
        }
        if (step.always) {
          await desk.getByTestId("ask-restart-always").click();
          await pause(400);
          await desk.screenshot({ path: path.join(env.out, `${step.name}-always-desktop.png`) });
        } else await desk.locator("[data-gate-primary]").first().click();
      }
      if (step.schedule) {
        // The scheduled run starts in a moment, and nobody answers in it.
        await until(step.name + " start", async () => (await brief()).active, 60000).catch(() => undefined);
      }
      // Any other card on the way (none is expected in auto mode) is allowed, as a person asking for it would.
      await until(step.name + " end", async () => {
        const now = await brief();
        for (const gate of now.gates || []) {
          if (gate.tool === "web-service-request" || gate.tool === "web-service-swap") continue;
          await api(`/api/sessions/${env.session}/control`, "POST", { action: "gate_decide", gate_id: gate.gate_id, allow: true });
          (row.otherCards ||= []).push(gate.tool);
        }
        return !now.active && !(now.gates || []).length;
      }, 600000);
      await desk.reload();
      await pause(800);
      await desk.screenshot({ path: path.join(env.out, `${step.name}-after-desktop.png`) });
      row.afterSideways = await sideways(desk);
      if (step.rename) {
        const units = (await api(`/api/web-units?agent=${env.agent}`)).units || [];
        row.names = units.map(unit => unit.name);
        assert(row.names.includes(step.rename), "made under the name on the card: " + row.names.join(", "));
      }
      if (step.always) {
        const units = (await api(`/api/web-units?agent=${env.agent}`)).units || [];
        const config = await api(`/api/web-units/${units[0].id}/config`);
        row.agentRestart = config.agent_restart;
        assert.equal(config.agent_restart, true, "allowed for good");
      }
      if (step.schedule) Object.assign(row, await kept(desk, phone, step.name));
      report.push(row);
      console.log(JSON.stringify(row));
    }
    // The owner's switch in the service's settings.
    const units = (await api(`/api/web-units?agent=${env.agent}`)).units || [];
    if (units.length) {
      await openUnit(desk, units[0].name);
      await desk.getByRole("tab", { name: "配置" }).click();
      await desk.getByTestId("web-service-config-agent-restart").waitFor({ timeout: 15000 });
      await desk.getByTestId("web-service-config-agent-restart").scrollIntoViewIfNeeded();
      await desk.screenshot({ path: path.join(env.out, "9-config-switch-desktop.png") });
    }
  } finally {
    fs.writeFileSync(path.join(env.out, "pages.json"), JSON.stringify(report, null, 1));
    await browser.close();
  }
  const wide = report.filter(row => [row.desktop, row.phone].some(shot => shot && shot.sideways > 4) || row.afterSideways > 4);
  assert.deepEqual(wide.map(row => row.step), [], "pages that scroll sideways");
})().catch(error => { console.error(error); process.exit(1); });
