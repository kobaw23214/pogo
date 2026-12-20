// A call to a tool the Agent has not turned on (12-04, server 24: an Agent
// without bash, whose model ran `mkdir -p` before writing a page, and the page
// showed a red command with `Tool "bash" not found`).
// Usage: node missing-tool.cjs <port-base> <workdir> [--out dir] [--name file-prefix]
// Makes sure the instance has an Agent with write and without bash, sends it
// "演示没开的工具" (mock_model.py), opens the finished work and saves the
// conversation, with what the page said about that step.
const fs = require("fs");
const path = require("path");
const lib = require("./lib.cjs");

const args = lib.parseArgs(process.argv.slice(2), {});
const [base, work] = args._;
if (!base || !work) { console.error("usage: node missing-tool.cjs <port-base> <workdir> [--out dir] [--name prefix]"); process.exit(1); }
const out = path.resolve(args.out || path.join(work, "shots", "missing-tool"));
const prefix = args.name || "missing-tool";
fs.mkdirSync(out, { recursive: true });
const NAME = "没开命令";

async function agentWithoutBash(inst) {
  const listed = await lib.call(inst, "GET", "/api/manage/agents");
  let agent = (Array.isArray(listed) ? listed : listed.agents || listed.items || []).find((a) => a.name === NAME);
  if (!agent) {
    agent = await lib.call(inst, "POST", "/api/manage/agents", {
      name: NAME, description: "能读写文件，不能运行命令。",
      instructions: "按要求写文件，写完说明写在哪里。",
      model: "demo-model", models: ["demo-model"], status: "ready", color: "teal", icon: "spark", category: "general",
      tools: ["write"], skills: [], starters: ["演示没开的工具"],
    });
    agent = agent.agent || agent;
  }
  const tools = agent.tools || [];
  if (tools.includes("bash")) throw new Error(`the Agent ${NAME} has bash`);
  return agent.id || agent.ID;
}

(async () => {
  const inst = lib.instance(base, work);
  const id = await agentWithoutBash(inst);
  const { browser, page } = await lib.open(inst, { viewport: "1280x900" });
  try {
    await lib.openChat(page, { ...inst, chat: `${inst.app}/manage/agents/${id}/chat` });
    await lib.newSession(page);
    await lib.send(page, "演示没开的工具");
    if (!(await lib.waitForText(page, /页面写好了/, 60000))) throw new Error("the scenario did not answer");
    await page.waitForTimeout(1000);
    // The finished work folds away; open it to see the steps as they were left.
    await page.locator("main button[aria-expanded=false]").filter({ hasText: /已工作|已完成|步/ }).last().click().catch(() => {});
    await page.waitForTimeout(800);
    const report = await page.evaluate(() => {
      const work = document.querySelector("main .worklog, main .activity-runs");
      const calls = [...document.querySelectorAll("main [data-call-id]")].map((el) => ({
        state: el.querySelector("[data-tool-state]")?.getAttribute("data-tool-state") || "",
        text: el.innerText.replace(/\s+/g, " ").trim(),
      }));
      const head = document.querySelector("main .worklog .head")?.innerText.replace(/\s+/g, " ").trim() || "";
      return { head, calls, work: work ? work.innerText.replace(/\s+\n/g, "\n").trim().slice(0, 1200) : "" };
    });
    // The conversation from its top, the same frame before and after a change.
    await page.evaluate(() => { for (const el of document.querySelectorAll("main, main *")) if (el.scrollHeight > el.clientHeight + 4 && el.scrollTop > 0) el.scrollTop = 0; });
    await page.waitForTimeout(300);
    await page.screenshot({ path: path.join(out, `${prefix}.png`) });
    fs.writeFileSync(path.join(out, `${prefix}.json`), JSON.stringify(report, null, 2));
    console.log(JSON.stringify(report, null, 2));
  } finally {
    await browser.close();
  }
})().catch((err) => { console.error(err); process.exit(1); });
