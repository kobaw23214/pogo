// Makes sure the trial instance has an Agent with the optional reviewer on
// (review: true in its definition), for the "演示评审" scenario of the mock
// model, and prints the address of its conversations.
// Usage: node review-agent.cjs <port-base> <workdir>
const fs = require("fs");
const path = require("path");
const [base, work] = process.argv.slice(2);
if (!base || !work) { console.error("usage: node review-agent.cjs <port-base> <workdir>"); process.exit(1); }
const token = fs.readFileSync(path.join(work, "token.txt"), "utf8").trim();
const app = `http://127.0.0.1:${Number(base) + 2}`;
const headers = { Authorization: `Bearer ${token}`, "Content-Type": "application/json" };
const NAME = "评审演示";

(async () => {
  const listed = await fetch(`${app}/api/manage/agents`, { headers });
  if (!listed.ok) throw new Error(`listing Agents failed: ${listed.status}`);
  const body = await listed.json();
  let agent = (Array.isArray(body) ? body : body.agents || body.items || []).find((a) => a.name === NAME);
  if (!agent) {
    const created = await fetch(`${app}/api/manage/agents`, {
      method: "POST", headers,
      body: JSON.stringify({
        name: NAME, description: "改完文件后，另一个只读的 Agent 核对一遍再结束。",
        instructions: "按要求写文件，写完说明写在哪里。",
        model: "demo-model", models: ["demo-model"], status: "ready", color: "teal", icon: "spark", category: "general",
        review: true, starters: ["演示评审"],
      }),
    });
    if (!created.ok) throw new Error(`creating the Agent failed: ${created.status} ${await created.text()}`);
    agent = await created.json();
    agent = agent.agent || agent;
  }
  if (agent.review !== true) throw new Error(`the Agent ${NAME} exists without review: true`);
  const id = agent.id || agent.ID;
  fs.writeFileSync(path.join(work, "review-agent.json"), JSON.stringify({ id, name: agent.name }, null, 1));
  console.log(`reviewed Agent: ${agent.name} (${id})`);
  console.log(`its conversations: ${app}/manage/agents/${id}/chat`);
})().catch((error) => { console.error(String(error)); process.exit(1); });
