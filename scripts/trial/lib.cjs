// Shared helpers for the trial scripts: where Playwright lives, how to open the instance.
const fs = require("fs");
const { readAgentDeleteKey } = require("../agent-delete-key.cjs");
const path = require("path");
const { execSync } = require("child_process");

function findPlaywright() {
  const pogo = path.resolve(__dirname, "../..");
  const tries = [process.env.POGO_PLAYWRIGHT, path.join(pogo, "browser-runtime/node_modules/playwright")];
  try {
    // In a worktree the dependencies live in the main checkout.
    const common = execSync("git rev-parse --git-common-dir", { cwd: pogo, encoding: "utf8" }).trim();
    tries.push(path.join(path.resolve(pogo, common), "../pogo/browser-runtime/node_modules/playwright"));
  } catch { /* not a git checkout */ }
  for (const candidate of tries) if (candidate && fs.existsSync(candidate)) return require(candidate);
  throw new Error("playwright not found: set POGO_PLAYWRIGHT, or install the dependencies of pogo/browser-runtime");
}

/** The test accounts of an instance started with --accounts; empty in single-user mode. */
function accounts(work) {
  try { return JSON.parse(fs.readFileSync(path.join(work, "accounts.json"), "utf8")).accounts || []; } catch { return []; }
}

/** account: one of the instance's test accounts; without it, the operator of the instance. */
function instance(base, work, account) {
  const operator = fs.readFileSync(path.join(work, "token.txt"), "utf8").trim();
  const token = account ? fs.readFileSync(path.join(work, "accounts", `${account}.token`), "utf8").trim() : operator;
  const app = `http://127.0.0.1:${Number(base) + 2}`;
  const agent = JSON.parse(fs.readFileSync(path.join(work, "agent.json"), "utf8"));
  return { token, operator, account: account || "", work, app, agentId: agent.id, chat: `${app}/manage/agents/${agent.id}/chat` };
}

/** A JSON call to the instance as the opened account (or the operator). */
async function call(inst, method, route, body, token) {
  const response = await fetch(`${inst.app}${route}`, {
    method, headers: { Authorization: `Bearer ${token || inst.token}`, "Content-Type": "application/json" },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  const text = await response.text();
  if (!response.ok) throw new Error(`${method} ${route}: ${response.status} ${text.slice(0, 200)}`);
  return text ? JSON.parse(text) : null;
}

function trialDeleteKey(inst) {
  return readAgentDeleteKey(path.join(inst.work, "agent-delete.key"));
}

// Only the Agent deletion endpoint receives the throwaway server's deletion key.
// Never follow redirects with the body or include it (or a response echo) in a report.
async function removeAgent(inst, id) {
  if (!inst.token || !id || id === "." || id === "..") throw new Error("Missing trial account key or Agent ID");
  const response = await fetch(`${inst.app}/api/manage/agents/${encodeURIComponent(id)}`, {
    method: "DELETE", redirect: "error",
    headers: { Authorization: `Bearer ${inst.token}`, "Content-Type": "application/json" },
    body: JSON.stringify({ credential: trialDeleteKey(inst) }),
  });
  await response.body?.cancel();
  if (!response.ok) throw Object.assign(new Error(`Delete trial Agent: ${response.status}`), { status: response.status });
}

async function confirmAgentRemoval(dialog, inst) {
  const field = dialog.getByTestId("remove-agent-credential");
  if (await field.getAttribute("type") !== "password") throw new Error("Agent deletion needs a masked field");
  // A Playwright fill error may quote the value in its call log.
  await field.fill(trialDeleteKey(inst)).catch(() => { throw new Error("Could not enter the trial deletion key"); });
  await dialog.getByTestId("remove-agent-confirm").click();
}

function parseArgs(argv, spec) {
  const out = { _: [] };
  for (let i = 0; i < argv.length; i += 1) {
    const a = argv[i];
    if (a.startsWith("--")) {
      const key = a.slice(2);
      if (spec.flags && spec.flags.includes(key)) out[key] = true;
      else { out[key] = argv[i + 1]; i += 1; }
    } else out._.push(a);
  }
  return out;
}

async function open(inst, opts = {}) {
  const { chromium } = findPlaywright();
  const [width, height] = (opts.viewport || "1440x900").split("x").map(Number);
  const browser = await chromium.launch();
  const context = await browser.newContext({
    viewport: { width, height }, deviceScaleFactor: 1, locale: opts.locale || "zh-CN",
    reducedMotion: opts.reducedMotion ? "reduce" : "no-preference",
  });
  // The skin is the page's own stored choice ("paper", "graphite", …; src/theme/themes.ts).
  if (opts.theme) await context.addInitScript((id) => { try { localStorage.setItem("pogo:theme", id); } catch { /* private mode */ } }, opts.theme);
  const page = await context.newPage();
  // The page streams events, so "networkidle" never arrives; wait for load and settle.
  await page.goto(`${inst.app}/manage?token=${inst.token}`, { waitUntil: "load" });
  await page.waitForTimeout(1200);
  return { browser, context, page };
}

async function openChat(page, inst) {
  await page.goto(inst.chat, { waitUntil: "load" });
  await page.waitForTimeout(1500);
  const tab = page.locator(".ms-option", { hasText: "会话" }).first();
  if (await tab.isVisible().catch(() => false)) { await tab.click(); await page.waitForTimeout(900); }
  else {
    // A phone-width page has no room for the two tabs: they are in the menu
    // its title opens. Without this the page stays with the assistant, and
    // what is sent next is not an ordinary conversation's run.
    const title = page.locator(".phone-title").first();
    if (await title.isVisible().catch(() => false)) {
      await title.click();
      const item = page.getByRole("menuitemradio", { name: "会话" }).first();
      if (await item.isVisible().catch(() => false)) { await item.click(); await page.waitForTimeout(900); } else await page.keyboard.press("Escape");
    }
  }
  await page.mouse.move(700, 5);
}

async function newSession(page) {
  const button = page.getByText("新会话", { exact: false }).first();
  if (await button.isVisible().catch(() => false)) { await button.click(); await page.waitForTimeout(800); }
}

function composer(page) { return page.locator(".input-card textarea, .input-card [contenteditable=true]").first(); }

async function send(page, text) {
  await composer(page).click();
  await page.keyboard.type(text, { delay: 8 });
  await page.keyboard.press("Enter");
}

async function waitForText(page, pattern, ms = 30000) {
  const end = Date.now() + ms;
  while (Date.now() < end) {
    if (await page.evaluate((source) => new RegExp(source).test(document.body.innerText), pattern.source)) return true;
    await page.waitForTimeout(400);
  }
  return false;
}

/** Clicks the allow button of a pending confirmation, if one is showing. */
async function allowOnce(page) {
  const button = page.locator("button").filter({ hasText: /^(允许|批准)/ }).first();
  if (await button.isVisible().catch(() => false)) { await button.click(); await page.waitForTimeout(600); return true; }
  return false;
}

module.exports = { findPlaywright, accounts, instance, call, removeAgent, confirmAgentRemoval, parseArgs, open, openChat, newSession, composer, send, waitForText, allowOnce };
