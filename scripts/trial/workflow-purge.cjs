#!/usr/bin/env node
// The workflow panel's two kinds of delete, looked at on a throwaway
// instance (up.sh): the delete dialog, the "已移除" list with its one-click
// and per-row 彻底删除, and the two confirmation boxes. Shots go to --out,
// at desktop and phone width; with --purge it then deletes one removed
// workflow and clears the rest, and shoots what the list says after.
//
// Usage: node pogo/scripts/trial/workflow-purge.cjs <port-base> <workdir> [--out <dir>] [--purge]
// The Agent ("工作流清理演示") and its workflows are made again on every run:
// two in use, two deleted (one of them with a stopped Run) and one archived.
// Older pages have no purge controls; the script notes that and goes on, so
// the same run gives the "before" pictures too.
const fs = require("fs");
const path = require("path");
const crypto = require("crypto");
const lib = require("./lib.cjs");

const args = lib.parseArgs(process.argv.slice(2), { flags: ["purge"] });
const [base, work] = args._;
if (!base || !work) {
  console.error("usage: workflow-purge.cjs <port-base> <workdir> [--out <dir>] [--purge]");
  process.exit(2);
}
const inst = lib.instance(base, path.resolve(work));
const api = (method, route, body) => lib.call(inst, method, route, body);
const out = path.resolve(args.out || path.join(inst.work, "workflow-purge-shots"));
fs.mkdirSync(out, { recursive: true });
const rid = () => crypto.randomUUID();
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

async function seed() {
  const listed = await api("GET", "/api/manage/agents");
  for (const old of (Array.isArray(listed) ? listed : listed.agents || listed.items || []).filter((a) => a.name === "工作流清理演示" && a.description?.startsWith("workflow-purge.cjs 建的"))) {
    await lib.removeAgent(inst, old.id);
  }
  const skill = ((await api("GET", "/api/manage/capabilities")).skills || []).find((s) => s.name === "agent-workflows");
  if (!skill) throw new Error("no agent-workflows Skill in the catalog");
  const made = await api("POST", "/api/manage/agents", {
    name: "工作流清理演示", description: "workflow-purge.cjs 建的：看删除工作流的两种做法。", instructions: "简短回答。",
    model: "demo-model", models: ["demo-model"], status: "ready", color: "indigo", icon: "spark", category: "general",
    skills: [skill.id], mcp_servers: [],
  });
  const aid = (made.agent || made).id;
  const wf = (group, body) => api("POST", `/api/apps/${aid}/agent-workflows/${group}`, body);
  const create = async (name, description, prompt) => (await wf("edit", {
    action: "create", request_id: rid(), name, description,
    steps: [{ id: "review", kind: "confirm", title: "本人核对", prompt }],
  })).workflow;
  // Made oldest first: the list shows the newest on top.
  const weekly = await create("旧版周报", "每周五汇总本周进展，已换成新版。", "核对本周进展。");
  const trial = (await wf("run", { action: "trial", workflow_id: weekly.id, request_id: rid(), expected_revision: weekly.revision, expected_hash: weekly.definition_hash })).run;
  for (let i = 0; i < 50; i += 1) {
    const r = (await wf("read", { action: "run", workflow_id: weekly.id, run_id: trial.id })).run;
    if (r.status === "waiting_confirmation") break;
    await sleep(200);
  }
  await wf("run", { action: "cancel", workflow_id: weekly.id, run_id: trial.id, request_id: rid() });
  await wf("edit", { action: "delete", workflow_id: weekly.id, expected_revision: weekly.revision, request_id: rid() });
  const visits = await create("客户回访（旧）", "按旧的回访名单逐个确认。", "确认回访名单。");
  await wf("edit", { action: "archive", workflow_id: visits.id, expected_revision: visits.revision, request_id: rid() });
  const scratch = await create("临时试验", "", "试一下确认节点。");
  await wf("edit", { action: "delete", workflow_id: scratch.id, expected_revision: scratch.revision, request_id: rid() });
  await create("日报", "每天汇总一次，加上明日计划。", "核对今天的日报。");
  const report = await create("资料整理与报告", "读取选定资料，整理要点，等确认后出报告。", "核对要点和来源。");
  return { aid, report, weeklyRun: trial.id };
}

async function main() {
  const { aid, report } = await seed();
  inst.agentId = aid;
  inst.chat = `${inst.app}/manage/agents/${aid}/chat`;
  const notes = [];
  for (const [label, viewport] of [["desktop", "1440x900"], ["phone", "390x844"]]) {
    const { browser, page } = await lib.open(inst, { viewport });
    // The pointer is parked where nothing reacts to it: a hovered button is not how the page looks at rest.
    const shot = async (name) => { await page.mouse.move(...(label === "phone" ? [1, 843] : [1100, 880])); await page.waitForTimeout(500); await page.screenshot({ path: path.join(out, `${label}-${name}.png`) }); };
    try {
      await lib.openChat(page, inst);
      const opener = page.getByTestId("agent-workflows-open");
      if (!(await opener.isVisible().catch(() => false))) {
        // Phone width: the panels are in the drawer the menu button opens.
        await page.getByTestId("phone-menu").click();
        await page.waitForTimeout(600);
      }
      await opener.click();
      const sheet = page.getByTestId("agent-workflow-sheet");
      await sheet.waitFor({ state: "visible", timeout: 15000 });
      await sheet.locator(".af-flow-open", { hasText: "资料整理与报告" }).first().waitFor({ state: "visible", timeout: 15000 });
      await shot("1-list");

      // The delete dialog, from the open workflow's menu.
      await sheet.locator(".af-flow-open", { hasText: report.name }).first().click();
      const more = sheet.getByRole("button", { name: "更多操作", exact: true });
      await more.waitFor({ state: "visible", timeout: 15000 });
      await page.waitForTimeout(1200);
      await more.click();
      await page.locator('[data-pg-menu-key="delete"]').click();
      const dialog = page.locator('[data-testid="workflow-delete-dialog"], .el-message-box').last();
      await dialog.waitFor({ state: "visible", timeout: 10000 });
      await shot("2-delete-dialog");
      notes.push(`${label}: delete dialog says ${JSON.stringify((await dialog.innerText()).replace(/\s+/g, " ").trim())}`);
      await page.keyboard.press("Escape");
      await page.waitForTimeout(600);
      await sheet.getByRole("button", { name: "返回流程列表" }).click();
      await page.waitForTimeout(800);

      // The removed list, its controls, and the two confirmation boxes.
      await sheet.getByTestId("workflow-deleted-toggle").click();
      await sheet.locator(".af-flow-open", { hasText: "旧版周报" }).first().waitFor({ state: "visible", timeout: 15000 });
      await shot("3-removed-list");
      const row = sheet.getByTestId("workflow-purge-row").first();
      if (await row.isVisible().catch(() => false)) {
        await row.click();
        const box = page.locator(".el-message-box").last();
        await box.waitFor({ state: "visible", timeout: 10000 });
        await shot("4-purge-one-confirm");
        notes.push(`${label}: one-row box says ${JSON.stringify((await box.innerText()).replace(/\s+/g, " ").trim())}`);
        await box.getByRole("button", { name: "取消" }).click();
        await page.waitForTimeout(600);
      } else notes.push(`${label}: the removed list has no per-row purge`);
      const all = sheet.getByTestId("workflow-purge-all");
      if (await all.isVisible().catch(() => false)) {
        await all.click();
        const box = page.locator(".el-message-box").last();
        await box.waitFor({ state: "visible", timeout: 10000 });
        await shot("5-purge-all-confirm");
        notes.push(`${label}: clear-all box says ${JSON.stringify((await box.innerText()).replace(/\s+/g, " ").trim())}`);
        await box.getByRole("button", { name: "取消" }).click();
        await page.waitForTimeout(600);
      } else notes.push(`${label}: the removed list has no one-click purge`);
      const wide = await page.evaluate(() => {
        const el = document.scrollingElement;
        const before = el.scrollLeft; el.scrollLeft = 200; const moved = el.scrollLeft !== before; el.scrollLeft = before;
        return moved || el.scrollWidth > el.clientWidth + 1;
      });
      notes.push(`${label}: page scrolls sideways: ${wide}`);

      if (args.purge && label === "phone") {
        // Last, as it removes what the pictures above showed.
        await row.click();
        await page.locator(".el-message-box").last().getByRole("button", { name: "彻底删除" }).click();
        await page.waitForTimeout(1500);
        await shot("6-after-purge-one");
        await all.click();
        await page.locator(".el-message-box").last().getByRole("button", { name: /彻底删除/ }).click();
        await page.waitForTimeout(1500);
        await shot("7-after-purge-all");
      }
    } finally {
      await browser.close();
    }
  }
  fs.writeFileSync(path.join(out, "notes.txt"), notes.join("\n") + "\n");
  console.log(notes.join("\n"));
  console.log(`shots in ${out}`);
}

main().catch((e) => { console.error(e); process.exit(1); });
