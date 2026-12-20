#!/usr/bin/env node
// What the workflow page and its "MCP 事件触发" dialog do, done in a
// conversation with the scripted model (mock_model.py, workflow_scene):
//
//   1. "演示事件触发": the model finds the account's event source and its
//      event type, previews the mapping on a sample, saves the binding and
//      enables it — the two changes come with the usual confirmation cards,
//      which this clicks. The binding then listens.
//   2. A ticket arrives at the fake source: the bound workflow starts a Run.
//      "演示事件记录": the model reads the trigger's history and names the Run.
//   3. The workflow page's dialog shows the binding the conversation made.
//   4. "演示恢复旧版本": the model lists "日报"'s versions, restores the one
//      before (card), exports a template and writes it to the workspace.
//   5. "演示导入模板": the model imports that file as a new workflow (card).
//
// What only an administrator does stays outside the conversation, and this
// does it over the API first: the fake source in mcp.json, MCP event triggers
// turned on, the source granted to the instance's (single) account.
//
// Usage: node pogo/scripts/trial/workflow-chat.cjs <port-base> <workdir> [--out <dir>]
// The instance is one up.sh started (single-user). Build the fake source
// first: go build -o <workdir>/fakeevents ./pogo/scripts/trial/fakeevents
// It runs on port-base+5. The Agent ("工作流全接入演示") and its two workflows
// are made again on every run; mcp.json is put back at the end.
const fs = require("fs");
const net = require("net");
const path = require("path");
const crypto = require("crypto");
const { spawn } = require("child_process");
const lib = require("./lib.cjs");

const args = lib.parseArgs(process.argv.slice(2), {});
const [base, work] = args._;
if (!base || !work) {
  console.error("usage: workflow-chat.cjs <port-base> <workdir> [--out <dir>]");
  process.exit(2);
}
const inst = lib.instance(base, path.resolve(work));
const api = (method, route, body) => lib.call(inst, method, route, body);
const out = path.resolve(args.out || path.join(inst.work, "workflow-chat-shots"));
fs.mkdirSync(out, { recursive: true });
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const rid = () => crypto.randomUUID();
const results = [];
function check(ok, label, detail) {
  results.push({ ok: !!ok, label, detail: detail === undefined ? undefined : String(detail).slice(0, 600) });
  console.log(`${ok ? "✓" : "✗"} ${label}${!ok && detail ? `\n    ${String(detail).slice(0, 600)}` : ""}`);
}
async function until(label, fn, ms = 20000) {
  const end = Date.now() + ms;
  let last;
  while (Date.now() < end) {
    try { last = await fn(); if (last) return last; } catch (e) { last = e.message; }
    await sleep(300);
  }
  throw new Error(`${label}: timed out (${JSON.stringify(last)})`);
}
const portOpen = (port) => new Promise((resolve) => {
  const s = net.connect(port, "127.0.0.1");
  s.on("connect", () => { s.destroy(); resolve(true); });
  s.on("error", () => resolve(false));
});

async function main() {
  // The fake event source, on port-base+5, in mcp.json the way the page puts it.
  const port = Number(base) + 5;
  let source = null;
  if (!(await portOpen(port))) {
    const binary = path.join(inst.work, "fakeevents");
    if (!fs.existsSync(binary)) throw new Error(`build it first: go build -o ${binary} ./pogo/scripts/trial/fakeevents`);
    source = spawn(binary, ["-listen", `127.0.0.1:${port}`], { stdio: "ignore" });
    await until("假事件来源起来", () => portOpen(port), 10000);
  }
  const before = (await api("GET", "/api/mcp")).config || {};
  const emit = async (ticket) => {
    const r = await fetch(`http://127.0.0.1:${port}/fake/emit`, { method: "POST", body: JSON.stringify(ticket) });
    if (!r.ok) throw new Error(`emit: ${r.status}`);
  };
  try {
    await api("PUT", "/api/mcp", { ...before, servers: { ...(before.servers || {}), tickets: { url: `http://127.0.0.1:${port}/mcp`, transport: "streamable" } } });
    // The administrator's part: events on, the source granted to this account.
    await api("PUT", "/api/mcp/events/settings", { enabled: true });
    await api("POST", "/api/mcp/events/grants", { username: "", source_name: "tickets", identity_mode: "operator" });

    // An Agent with the agent-workflows Skill (the workflow tools come with it).
    const listed = await api("GET", "/api/manage/agents");
    for (const old of (Array.isArray(listed) ? listed : listed.agents || listed.items || []).filter((a) => a.name === "工作流全接入演示" && a.description?.startsWith("workflow-chat.cjs 建的"))) {
      await lib.removeAgent(inst, old.id);
    }
    const skill = ((await api("GET", "/api/manage/capabilities")).skills || []).find((s) => s.name === "agent-workflows");
    if (!skill) throw new Error("no agent-workflows Skill in the catalog");
    const made = await api("POST", "/api/manage/agents", {
      name: "工作流全接入演示", description: "workflow-chat.cjs 建的：在对话里配工作流的事件触发、恢复版本、导入导出模板。", instructions: "简短回答。",
      model: "demo-model", models: ["demo-model"], status: "ready", color: "indigo", icon: "spark", category: "general",
      skills: [skill.id], mcp_servers: [],
    });
    const aid = (made.agent || made).id;
    inst.agentId = aid;
    inst.chat = `${inst.app}/manage/agents/${aid}/chat`;
    const wf = (group, body) => api("POST", `/api/apps/${aid}/agent-workflows/${group}`, body);

    // Two workflows the conversation works on: a dataflow one, enabled, and
    // one saved twice.
    let triage = (await wf("edit", {
      action: "create", request_id: rid(), name: "工单分诊", start_mode: "dataflow",
      inputs: [{ key: "title", label: "标题", required: true }, { key: "requester", label: "提单人" }, { key: "urgent", label: "紧急", type: "boolean" }],
      steps: [{ id: "triage", kind: "confirm", title: "分诊确认", prompt: "工单：{{ inputs.title }}（提单人 {{ inputs.requester }}，紧急：{{ inputs.urgent }}）。请确认分派。" }],
    })).workflow;
    triage = (await wf("enable", { action: "enable", workflow_id: triage.id, expected_revision: triage.revision, expected_hash: triage.definition_hash })).workflow;
    let daily = (await wf("edit", {
      action: "create", request_id: rid(), name: "日报", description: "每天汇总一次",
      steps: [{ id: "review", kind: "confirm", title: "核对日报", prompt: "核对今天的日报。" }],
    })).workflow;
    const firstDaily = daily;
    daily = (await wf("edit", {
      action: "patch", request_id: rid(), workflow_id: daily.id, expected_revision: daily.revision,
      operations: [{ op: "set_metadata", description: "每天汇总一次，加上明日计划" }, { op: "update_step", step_id: "review", patch: { prompt: "核对今天的日报和明日计划。" } }],
    })).workflow;
    console.log(`Agent ${aid}，工单分诊 ${triage.id}（启用 ${triage.enabled_version.slice(0, 8)}），日报 ${daily.id}（第 ${daily.revision} 次保存）`);

    const { browser, page } = await lib.open(inst, { viewport: "1440x900" });
    const shot = (name) => page.screenshot({ path: path.join(out, name) });
    // Sends a line and answers each confirmation card with "allow" until the
    // answer that ends the scene is on the page. The first card is kept.
    const converse = async (line, done, cardShot) => {
      await lib.send(page, line);
      const end = Date.now() + 90000;
      let cards = 0;
      while (Date.now() < end) {
        if (await page.evaluate((source) => new RegExp(source).test(document.body.innerText), done.source)) return cards;
        const allow = page.locator("button").filter({ hasText: /^(允许|批准)/ }).first();
        if (await allow.isVisible().catch(() => false)) {
          if (cards === 0 && cardShot) { await page.waitForTimeout(500); await shot(cardShot); }
          await allow.click();
          cards += 1;
          await page.waitForTimeout(700);
        }
        await page.waitForTimeout(300);
      }
      throw new Error(`no answer for ${line}`);
    };
    try {
      await lib.openChat(page, inst);
      await lib.newSession(page);

      // 1. The trigger, set up in the conversation.
      const cards = await converse("演示事件触发：把“工单分诊”接到工单系统的新工单事件上，只收 IT 组的", /已经接到工单系统/, "1a-trigger-card.png");
      await page.waitForTimeout(800);
      await shot("1-trigger-chat.png");
      check(cards === 2, "绑定和启用各出一张确认卡，点了允许才做", `cards=${cards}`);
      const subs = async () => ((await api("GET", `/api/me/mcp-events/subscriptions?agent_id=${aid}`)).subscriptions || []);
      const listening = await until("绑定开始监听", async () => (await subs()).find((s) => s.workflow_id === triage.id && s.state === "active"), 30000).catch((e) => e);
      check(listening && listening.state === "active", "对话里建的绑定在监听（账号接口看到 active）", listening && listening.state || listening);
      check(listening && listening.mapping && listening.mapping.title === "/data/ticket/title" && JSON.parse(listening.arguments_text || "{}").team === "IT",
        "映射和订阅参数是对话里定的", listening && JSON.stringify({ mapping: listening.mapping, arguments: listening.arguments_text }));

      // 2. A ticket arrives and starts a Run; the conversation reads the history.
      await emit({ id: "T-1001", title: "打印机卡纸", requester: "王五", urgent: true });
      const run = await until("工单起了运行", async () => ((await wf("read", { action: "runs", workflow_id: triage.id })).runs || []).find((r) => r.status === "waiting_confirmation"), 30000).catch((e) => e);
      check(run && run.inputs && run.inputs.title === "打印机卡纸" && run.inputs.urgent === "yes", "新工单按映射起了一次运行，停在分诊确认", run && JSON.stringify(run.inputs || run));
      await converse("演示事件记录", /收到 \d+ 张新工单/);
      await page.waitForTimeout(800);
      await shot("2-history-chat.png");
      check(await page.evaluate((id) => document.body.innerText.includes(id), run && run.id || "none"), "对话里报出了这次运行的编号", run && run.id);

      // 3. The workflow page's dialog shows what the conversation made.
      await page.getByTestId("agent-workflows-open").click();
      const sheet = page.getByTestId("agent-workflow-sheet");
      await sheet.waitFor({ state: "visible", timeout: 15000 });
      await sheet.locator(".af-flow-open", { hasText: "工单分诊" }).first().click();
      await page.locator(".af-head-floating").waitFor({ state: "visible", timeout: 15000 });
      await page.waitForTimeout(1200);
      await page.getByRole("button", { name: "更多操作" }).click();
      await page.locator('[data-pg-menu-key="events"]').click();
      const dialog = page.locator(".el-dialog").filter({ hasText: "MCP" }).last();
      await dialog.waitFor({ state: "visible", timeout: 10000 });
      await page.waitForTimeout(1500);
      await shot("3-panel-binding.png");
      const dialogText = await dialog.innerText();
      check(/ticket\.created/.test(dialogText), "工作流页的事件触发弹框里有对话建的绑定", dialogText.slice(0, 300));
      await page.keyboard.press("Escape");
      await page.waitForTimeout(400);
      await page.keyboard.press("Escape");
      await page.waitForTimeout(600);
      await lib.openChat(page, inst);

      // 4. An old version back, and the workflow out as a template.
      const restoreCards = await converse("演示恢复旧版本：把“日报”恢复到上一版，再导出模板", /已经恢复成上一版/, "4a-restore-card.png");
      await page.waitForTimeout(800);
      await shot("4-restore-chat.png");
      check(restoreCards >= 1, "恢复旧版本出确认卡，点了允许才做", `cards=${restoreCards}`);
      const restored = (await wf("read", { action: "get", workflow_id: daily.id })).workflow;
      check(restored.revision === daily.revision + 1 && restored.description === firstDaily.description && restored.steps[0].prompt === firstDaily.steps[0].prompt,
        "“日报”的草稿回到了第一版的内容，存成新的一次保存", JSON.stringify({ revision: restored.revision, description: restored.description }));
      const exported = path.join(inst.work, "workspace", "agents", aid, "exports", "日报.workflow.json");
      check(fs.existsSync(exported) && fs.readFileSync(exported, "utf8").includes("pogo.workflow-template"), "模板写进了对话的工作区", exported);

      // 5. The template in as a new workflow.
      const importCards = await converse("演示导入模板", /导入好了/, "5a-import-card.png");
      await page.waitForTimeout(800);
      await shot("5-import-chat.png");
      check(importCards >= 1, "导入模板出确认卡，点了允许才做", `cards=${importCards}`);
      const flows = (await wf("read", { action: "list" })).workflows || [];
      check(flows.filter((f) => f.name === "日报").length === 2, "导入出一个新的“日报”，原来的不变", flows.map((f) => `${f.name}:${f.id}`).join(", "));

      // The same conversation at phone width.
      await page.setViewportSize({ width: 390, height: 844 });
      await page.waitForTimeout(1200);
      await shot("6-phone.png");
      const overflow = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
      check(overflow <= 4, "手机宽度没有横向滚动", `overflow=${overflow}`);
    } finally {
      await browser.close();
    }
  } finally {
    await api("PUT", "/api/mcp", before).catch((e) => console.log("mcp.json 没放回：", e.message));
    if (source) source.kill();
    fs.writeFileSync(path.join(out, "walk.json"), JSON.stringify(results, null, 2));
  }
  const failed = results.filter((r) => !r.ok).length;
  console.log(failed ? `${failed} 项没过` : `${results.length} 项全过`);
  process.exit(failed ? 1 : 0);
}

main().catch((e) => {
  console.error(e);
  fs.writeFileSync(path.join(out, "walk.json"), JSON.stringify([...results, { ok: false, label: "走查中断", detail: String(e.stack || e) }], null, 2));
  process.exit(1);
});
