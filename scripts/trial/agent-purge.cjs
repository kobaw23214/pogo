#!/usr/bin/env node
// Deleting an Agent, looked at on a throwaway instance in account mode
// (up.sh <base> <work> --accounts alice,bob): the Agents list, the delete
// dialog with what goes, and — on a page that has them — an Agent whose
// deletion stopped part way and one that is being deleted. Shots go to
// --out, as desktop light, desktop dark and phone width.
//
// Usage: node pogo/scripts/trial/agent-purge.cjs <port-base> <workdir> [--out <dir>] [--stages]
//
// The Agent ("周报助手", alice's) is made again on every run, with a
// conversation of alice's and one of bob's, a workflow, a scheduled task, a
// room with bob and a few files in alice's folder for it. An older page has
// no list in the dialog and no deleting cards; the same run then gives the
// "before" pictures. --stages goes on to delete it: bob's folder for it is
// made unwritable first, so the deletion stops at its files (the "没删完"
// card); then the folder is given back and the deletion is asked to go on
// (the "正在删除" card), and the Agent leaves the list.
const fs = require("fs");
const path = require("path");
const crypto = require("crypto");
const lib = require("./lib.cjs");

const args = lib.parseArgs(process.argv.slice(2), { flags: ["stages"] });
const [base, work] = args._;
if (!base || !work) {
  console.error("usage: agent-purge.cjs <port-base> <workdir> [--out <dir>] [--stages]");
  process.exit(2);
}
const inst = lib.instance(base, path.resolve(work), "alice");
const bobToken = fs.readFileSync(path.join(inst.work, "accounts", "bob.token"), "utf8").trim();
const api = (method, route, body, token) => lib.call(inst, method, route, body, token);
const out = path.resolve(args.out || path.join(inst.work, "agent-purge-shots"));
fs.mkdirSync(out, { recursive: true });
const rid = () => crypto.randomUUID();
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const NAME = "周报助手";
const DESCRIPTION = "每周五汇总本周进展，写成周报发给小组。";
const users = path.join(inst.work, "workspace", "users");
const roots = () => (fs.existsSync(users) ? fs.readdirSync(users).map((d) => path.join(users, d)) : []);

async function seed() {
  for (const old of ((await api("GET", "/api/manage/agents")).agents || []).filter((a) => a.name === NAME && a.description === DESCRIPTION && a.instructions === "简短回答。")) {
    await lib.removeAgent(inst, old.id).catch(() => {});
  }
  const skill = ((await api("GET", "/api/manage/capabilities")).skills || []).find((s) => s.name === "agent-workflows");
  const made = await api("POST", "/api/manage/agents", {
    name: NAME, description: DESCRIPTION, instructions: "简短回答。",
    model: "demo-model", models: ["demo-model"], status: "ready", color: "#4a90c2", icon: "compass", category: "planning",
    skills: skill ? [skill.id] : [], mcp_servers: [],
  });
  const aid = (made.agent || made).id;
  const before = new Set(roots());
  const mine = (await api("POST", `/api/apps/${aid}/sessions`)).id;
  await api("POST", `/api/sessions/${mine}/messages`, { prompt: "你好" });
  const alice = roots().find((r) => !before.has(r)) || roots()[0];
  const theirs = (await api("POST", `/api/apps/${aid}/sessions`, undefined, bobToken)).id;
  await api("POST", `/api/sessions/${theirs}/messages`, { prompt: "你好" }, bobToken);
  const bob = roots().find((r) => r !== alice);
  if (skill) {
    await api("POST", `/api/apps/${aid}/agent-workflows/edit`, {
      action: "create", request_id: rid(), name: "周报整理", description: "汇总本周进展，等确认后出周报。",
      steps: [{ id: "review", kind: "confirm", title: "本人核对", prompt: "核对本周进展。" }],
    });
  }
  await api("POST", "/api/schedule/jobs", { agent_id: aid, title: "每周五的周报", prompt: "整理本周进展", timezone: "Asia/Shanghai", kind: "cron", cron: "0 17 * * 5", name: `weekly-${Date.now().toString(36)}` }).catch((e) => console.log(`no scheduled task: ${e.message}`));
  await api("POST", `/api/apps/${aid}/rooms`, { title: "周报小组", members: ["bob"] }).catch((e) => console.log(`no room: ${e.message}`));
  const folder = path.join(alice, "agents", aid);
  fs.mkdirSync(folder, { recursive: true });
  for (const [name, text] of [["本周进展.md", "# 本周进展\n\n- 完成了接口改造\n- 修了两处界面问题\n"], ["周报模板.md", "# 周报\n\n## 进展\n\n## 下周计划\n"]]) {
    fs.writeFileSync(path.join(folder, name), text.repeat(40));
  }
  await sleep(1500);
  return { aid, alice, bob };
}

const views = [
  ["desktop-light", { viewport: "1440x900", theme: "paper" }],
  ["desktop-dark", { viewport: "1440x900", theme: "graphite" }],
  ["phone", { viewport: "390x844", theme: "paper" }],
];

async function openList(view) {
  const { browser, page } = await lib.open(inst, view);
  await page.goto(`${inst.app}/manage?token=${inst.token}`, { waitUntil: "load" });
  await page.locator(`article[data-agent-id], [data-testid="deleting-agent"]`).first().waitFor({ state: "visible", timeout: 20000 });
  await page.waitForTimeout(800);
  return { browser, page };
}
const park = async (page, phone) => { await page.mouse.move(...(phone ? [1, 843] : [1430, 890])); await page.waitForTimeout(400); };
const said = async (locator) => (await locator.innerText()).replace(/\s+/g, " ").trim();

async function openDialog(page, aid) {
  const card = page.locator(`article[data-agent-id="${aid}"]`).first();
  await card.hover();
  await card.locator(".card-more").click();
  await page.locator('[data-pg-menu-key="remove"]').click();
  const dialog = page.locator("dialog.delete-dialog");
  await dialog.waitFor({ state: "visible", timeout: 10000 });
  // A page with the list waits until it is counted.
  await page.waitForFunction(() => !document.querySelector("dialog.delete-dialog [aria-busy=true]"), null, { timeout: 15000 }).catch(() => {});
  await page.waitForTimeout(500);
  return dialog;
}

async function main() {
  const { aid, bob } = await seed();
  const notes = [];
  for (const [label, view] of views) {
    const phone = label === "phone";
    const { browser, page } = await openList(view);
    try {
      await park(page, phone);
      await page.screenshot({ path: path.join(out, `${label}-1-list.png`) });
      const dialog = await openDialog(page, aid);
      await park(page, phone);
      await page.screenshot({ path: path.join(out, `${label}-2-dialog.png`) });
      notes.push(`${label}: dialog says ${JSON.stringify(await said(dialog))}`);
      await page.keyboard.press("Escape");
      await page.waitForTimeout(400);
      const wide = await page.evaluate(() => document.scrollingElement.scrollWidth > document.scrollingElement.clientWidth + 1);
      notes.push(`${label}: page scrolls sideways: ${wide}`);
    } finally {
      await browser.close();
    }
  }

  if (args.stages) {
    const deletingCard = (page) => page.locator(`[data-testid="deleting-agent"][data-agent-id="${aid}"]`);
    // The deletion stops at the files: bob's folder for the Agent cannot be
    // removed while its parent is not writable.
    const locked = bob && path.join(bob, "agents");
    if (locked) {
      fs.mkdirSync(path.join(locked, aid), { recursive: true });
      fs.writeFileSync(path.join(locked, aid, "草稿.md"), "bob 的草稿\n");
      fs.chmodSync(locked, 0o555);
    }
    try {
      const { browser, page } = await openList(views[0][1]);
      try {
        const dialog = await openDialog(page, aid);
        await lib.confirmAgentRemoval(dialog, inst);
        await page.locator("dialog.delete-dialog .form-error").waitFor({ state: "visible", timeout: 60000 });
        await page.waitForTimeout(400);
        await page.screenshot({ path: path.join(out, "desktop-light-3-stopped-dialog.png") });
        notes.push(`stopped: dialog says ${JSON.stringify(await said(dialog))}`);
        await page.keyboard.press("Escape");
      } finally {
        await browser.close();
      }
      for (const [label, view] of views) {
        const { browser, page } = await openList(view);
        try {
          await deletingCard(page).waitFor({ state: "visible", timeout: 10000 });
          await park(page, label === "phone");
          await page.screenshot({ path: path.join(out, `${label}-4-stopped-card.png`) });
          notes.push(`${label}: stopped card says ${JSON.stringify(await said(deletingCard(page)))}`);
        } finally {
          await browser.close();
        }
      }
    } finally {
      if (locked) fs.chmodSync(locked, 0o755);
    }
    // Given back, the deletion is asked to go on: the card says it is being
    // deleted until the list no longer has it. The request is held a moment
    // so the card can be shot while it waits; on all but the last view it is
    // then dropped, so the next view still has a deletion to go on with.
    for (const [index, [label, view]] of views.entries()) {
      const last = index === views.length - 1;
      const { browser, page } = await openList(view);
      try {
        const card = deletingCard(page);
        if (!(await card.isVisible().catch(() => false))) { notes.push(`${label}: nothing being deleted any more`); continue; }
        let release;
        const held = new Promise((resolve) => { release = resolve; });
        await page.route(`**/api/manage/agents/${aid}`, async (route) => {
          if (route.request().method() !== "DELETE") return route.continue();
          await held;
          return last ? route.continue() : route.abort();
        });
        await card.getByTestId("deleting-agent-resume").click();
        const dialog = page.locator("dialog.delete-dialog");
        await dialog.waitFor({ state: "visible" });
        if (!(await dialog.getByTestId("remove-agent-confirm").isDisabled())) throw new Error("Resume needs a new confirmation");
        await lib.confirmAgentRemoval(dialog, inst);
        await page.waitForTimeout(300);
        await park(page, label === "phone");
        await page.screenshot({ path: path.join(out, `${label}-5-resuming-card.png`) });
        notes.push(`${label}: resuming card says ${JSON.stringify(await said(card))}`);
        release();
        if (last) {
          await card.waitFor({ state: "detached", timeout: 60000 });
          await page.waitForTimeout(800);
          await park(page, true);
          await page.screenshot({ path: path.join(out, `${label}-6-gone.png`) });
          notes.push(`${label}: after it went, the list has ${await page.locator("article[data-agent-id]").count()} Agent cards and ${await page.locator('[data-testid="deleting-agent"]').count()} being deleted`);
        } else await page.waitForTimeout(500);
      } finally {
        await browser.close();
      }
    }
  }
  fs.writeFileSync(path.join(out, "notes.txt"), notes.join("\n") + "\n");
  console.log(notes.join("\n"));
  console.log(`shots in ${out}`);
}

main().catch((e) => { console.error(e); process.exit(1); });
