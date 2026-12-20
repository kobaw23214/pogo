#!/usr/bin/env node
// What only the service panel did for a standing service, done in a
// conversation with the scripted model (mock_model.py, service_scene):
//
//   1. "演示服务备份": a backup of 请假's data (the usual confirmation card).
//   2. "演示服务导出": a package of 请假 written into the workspace; "演示服务版本":
//      its versions by their labels, and what the newest changed.
//   3. "演示恢复数据": the backup put back, on the owner's own card.
//   4. "演示删除服务": 考勤 deleted, on the owner's own card (red, Enter does not delete).
//   5. "演示服务申请": what the conversation asked for that waits.
//
// Usage: node pogo/scripts/trial/web-service-manage.cjs <port-base> <workdir> [--out <dir>]
// The instance is one up.sh started on the fake platform, as for
// service-wake.cjs (scripts/trial/README.md, "常驻服务"): the fake platform
// keeps data backups in memory. It makes the Agent "服务管理演示" and the
// services 请假 and 考勤 again on every run.
const fs = require("fs");
const os = require("os");
const path = require("path");
const { execFileSync } = require("child_process");
const lib = require("./lib.cjs");

const args = lib.parseArgs(process.argv.slice(2), {});
const [base, work] = args._;
if (!base || !work) {
  console.error("usage: web-service-manage.cjs <port-base> <workdir> [--out <dir>]");
  process.exit(2);
}
const inst = lib.instance(base, path.resolve(work));
const out = path.resolve(args.out || path.join(inst.work, "web-service-manage-shots"));
fs.mkdirSync(out, { recursive: true });
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const results = [];
function check(ok, label, detail) {
  results.push({ ok: !!ok, label, detail: detail === undefined ? undefined : String(detail).slice(0, 600) });
  console.log(`${ok ? "✓" : "✗"} ${label}${!ok && detail ? `\n    ${String(detail).slice(0, 600)}` : ""}`);
}
async function call(method, route, body, kind = "application/json") {
  const response = await fetch(`${inst.app}${route}`, { method, headers: { Authorization: `Bearer ${inst.token}`, ...(body !== undefined ? { "Content-Type": kind } : {}) }, body: body === undefined ? undefined : kind === "application/json" ? JSON.stringify(body) : body });
  const text = await response.text();
  if (!response.ok) throw new Error(`${method} ${route}: ${response.status} ${text.slice(0, 300)}`);
  return text ? JSON.parse(text) : null;
}

const APP_PY = `import os
from http.server import BaseHTTPRequestHandler, HTTPServer


class App(BaseHTTPRequestHandler):
    def do_GET(self):
        self.send_response(200)
        self.end_headers()
        self.wfile.write(b"ok")


HTTPServer(("0.0.0.0", int(os.environ.get("PORT", "8080"))), App).serve_forever()
`;

function zipped(name) {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), "wsm-zip-"));
  fs.writeFileSync(path.join(dir, "pogo-web.json"), JSON.stringify({ schema: 1, name, profile: "python-web", version: "3.11", start: ["python3", "app.py"], health: "/health" }));
  fs.writeFileSync(path.join(dir, "app.py"), APP_PY);
  const file = path.join(dir, "p.zip");
  execFileSync("zip", ["-q", "-j", file, path.join(dir, "pogo-web.json"), path.join(dir, "app.py")]);
  const data = fs.readFileSync(file);
  fs.rmSync(dir, { recursive: true, force: true });
  return data;
}

async function service(agent, name) {
  const checked = await call("POST", `/api/web-units/import?agent=${agent}`, zipped(name), "application/zip");
  const made = await call("POST", `/api/web-units/import/${checked.token}/confirm`, { mode: "new", name, start: true });
  for (let i = 0; i < 100; i += 1) {
    if ((await call("GET", `/api/web-units/${made.id}`)).state === "ready") return made.id;
    await sleep(200);
  }
  throw new Error(`${name} did not start`);
}

async function main() {
  const listed = await call("GET", "/api/manage/agents");
  for (const old of (Array.isArray(listed) ? listed : listed.agents || listed.items || []).filter((a) => a.name === "服务管理演示" && a.description?.startsWith("web-service-manage.cjs 建的"))) {
    for (const unit of (await call("GET", `/api/web-units?agent=${old.id}`)).units || []) await call("DELETE", `/api/web-units/${unit.id}`).catch(() => {});
    await lib.removeAgent(inst, old.id);
  }
  const made = await call("POST", "/api/manage/agents", {
    name: "服务管理演示", description: "web-service-manage.cjs 建的：在对话里备份、导出、恢复、删除常驻服务。", instructions: "帮用户管理他们的服务。",
    model: "demo-model", models: ["demo-model"], status: "ready", color: "teal", icon: "spark", category: "general",
    tools: ["web_service", "read", "write", "ls"],
  });
  const aid = (made.agent || made).id;
  inst.agentId = aid;
  inst.chat = `${inst.app}/manage/agents/${aid}/chat`;
  const leave = await service(aid, "请假");
  const attendance = await service(aid, "考勤");
  console.log(`Agent ${aid}，请假 ${leave}，考勤 ${attendance}`);

  const { browser, page } = await lib.open(inst, { viewport: "1440x900" });
  const shot = (name) => page.screenshot({ path: path.join(out, name) });
  // Sends a line and answers each card with its own yes until the answer is there.
  const converse = async (line, done, cardShot) => {
    await lib.send(page, line);
    const end = Date.now() + 90000;
    let cards = 0;
    while (Date.now() < end) {
      if (await page.evaluate((source) => new RegExp(source).test(document.body.innerText), done.source)) return cards;
      // The card's own yes, however it is worded ("允许", "仍然恢复", "仍然删除").
      const yes = page.locator('section.gate [data-gate-answer="allow"]').first();
      if (await yes.isVisible().catch(() => false)) {
        if (cards === 0 && cardShot) { await page.waitForTimeout(500); await shot(cardShot); }
        await yes.click();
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

    let cards = await converse("演示服务备份：给“请假”做个备份", /做好了备份/, "1a-backup-card.png");
    await page.waitForTimeout(600);
    await shot("1-backup-chat.png");
    const backups = (await call("GET", `/api/web-units/${leave}/data/backups`)).backups || [];
    check(backups.length === 1 && cards === 1, "对话里做了一份备份（普通确认卡点了允许）", `backups=${backups.length} cards=${cards}`);

    await converse("演示服务导出：把“请假”导出一份服务包", /服务包放在工作区/);
    await page.waitForTimeout(600);
    await shot("2-export-chat.png");
    const deliveries = path.join(inst.work, "workspace", "agents", aid, "deliveries");
    const files = fs.existsSync(deliveries) ? fs.readdirSync(deliveries) : [];
    check(files.some((f) => f.endsWith(".zip") && fs.statSync(path.join(deliveries, f)).size > 0), "服务包写进了对话的工作区 deliveries/", files.join(", "));

    // Versions by their labels, and what the newest changed (no card: reads).
    const versionCards = await converse("演示服务版本：看看“请假”有哪些版本", /有 \d+ 个版本/);
    await page.waitForTimeout(600);
    await shot("2b-versions-chat.png");
    const versionsText = await page.evaluate(() => document.body.innerText);
    check(versionCards === 0 && /v1\.0\.0（在用）/.test(versionsText), "对话里列出版本（按版本号，标出在用的），不出确认卡", versionsText.slice(-300));

    cards = await converse("演示恢复数据：把“请假”的数据恢复到刚才的备份", /你同意了/, "3a-restore-card.png");
    await page.waitForTimeout(600);
    await shot("3-restore-chat.png");
    const after = await call("GET", `/api/web-units/${leave}/data/backups`);
    check(after.restore && after.restore.backup_id === backups[0].id, "主人在卡上同意后，数据换成了那份备份", JSON.stringify(after.restore));
    check((after.backups || []).length === 2, "换下来的数据另存了一份备份", (after.backups || []).map((b) => b.id).join(", "));

    cards = await converse("演示删除服务：把“考勤”删掉", /删掉了/, "4a-delete-card.png");
    await page.waitForTimeout(600);
    await shot("4-delete-chat.png");
    const card = fs.existsSync(path.join(out, "4a-delete-card.png"));
    const left = ((await call("GET", `/api/web-units?agent=${aid}`)).units || []).filter((u) => u.id === attendance && u.state !== "deleting");
    check(card && left.length === 0, "删除服务出了主人的卡（红色、默认不删），点了删除才删", `left=${JSON.stringify(left)}`);

    await converse("演示服务申请", /等你定的事/);
    await page.waitForTimeout(600);
    await shot("5-requests-chat.png");
    check(true, "对话里能读自己提过、在等主人定的事");

    await page.setViewportSize({ width: 390, height: 844 });
    await page.waitForTimeout(1200);
    await shot("6-phone.png");
    const overflow = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
    check(overflow <= 4, "手机宽度没有横向滚动", `overflow=${overflow}`);
  } finally {
    await browser.close();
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
