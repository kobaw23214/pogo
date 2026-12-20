// Makes sure the trial instance has one sample Agent, through the same API the page uses.
// Usage: node seed.cjs <port-base> <workdir>
const fs = require("fs");
const path = require("path");
const [base, work] = process.argv.slice(2);
if (!base || !work) { console.error("usage: node seed.cjs <port-base> <workdir>"); process.exit(1); }
const token = fs.readFileSync(path.join(work, "token.txt"), "utf8").trim();
const app = `http://127.0.0.1:${Number(base) + 2}`;
const headers = { Authorization: `Bearer ${token}`, "Content-Type": "application/json" };

(async () => {
  let listed = await fetch(`${app}/api/manage/agents`, { headers });
  if (!listed.ok) throw new Error(`listing Agents failed: ${listed.status}`);
  const body = await listed.json();
  const agents = Array.isArray(body) ? body : body.agents || body.items || [];
  let agent = agents.find((a) => a.name === "代码讲解") || agents[0];
  if (!agent) {
    const created = await fetch(`${app}/api/manage/agents`, {
      method: "POST", headers,
      body: JSON.stringify({
        name: "代码讲解", description: "把代码讲明白：整体思路、关键逻辑与风险点。",
        instructions: "你是一个帮人读懂代码的 Agent。先说结论，再给依据。",
        model: "demo-model", models: ["demo-model", "demo-fast"], status: "ready", color: "indigo", icon: "spark", category: "general",
        starters: ["帮我评估一下这个工作区", "先向我提问，再评估工作区"],
      }),
    });
    if (!created.ok) throw new Error(`creating the sample Agent failed: ${created.status} ${await created.text()}`);
    agent = await created.json();
    agent = agent.agent || agent;
  }
  fs.writeFileSync(path.join(work, "agent.json"), JSON.stringify({ id: agent.id || agent.ID, name: agent.name }, null, 1));
  console.log(`sample Agent: ${agent.name} (${agent.id || agent.ID})`);
})().catch((error) => { console.error(String(error)); process.exit(1); });
