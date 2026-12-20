// What the recheck walks need on an account-mode trial instance, made through the page's own API:
// alice's "日常助手" (three models, the sample Agent's tools) with four conversations, and "查资料"
// (web search and fetch added). Kept in <WORK>/recheck-state.json for the walks.
//   BASE=5334 WORK=/private/tmp/pg-recheck node seed.cjs
// Web search needs <WORK>/home/.pogo/search.json and a back end restart (it is read once):
//   printf '{"backend":"searxng","base_url":"http://127.0.0.1:<BASE+3>/search"}\n' > <WORK>/home/.pogo/search.json
//   ../../backend.sh <BASE> <WORK> restart
const { P, inst, sleep, state, saveState } = require("./kit.cjs");

(async () => {
  let s = {};
  try { s = state(); } catch { /* first time */ }
  if (s.agent) { console.log("already seeded:", s.agent); return; }
  const op = inst(null);
  const a = inst("alice");
  const sample = ((await P.api(op, "GET", "/api/manage/agents")).agents || []).find((x) => x.id === op.agentId) || {};
  const base = { instructions: "简短回答。", model: "demo-model", status: "ready", icon: "spark", category: "general" };
  const made = await P.api(a, "POST", "/api/manage/agents", { ...base, name: "日常助手", description: "alice 每天用的。", models: ["demo-model", "demo-fast", "demo-small"], color: "indigo", tools: sample.tools });
  const id = (made.agent || made).id;
  const sids = [];
  for (const prompt of ["帮我评估一下这个工作区", "你好", "快答：今天先做哪件事", "写几个文件"]) {
    const sid = (await P.api(a, "POST", `/api/apps/${id}/sessions`, {})).id;
    await P.api(a, "POST", `/api/sessions/${sid}/messages`, { prompt });
    for (let i = 0; i < 80; i += 1) { const r = await P.runState(a, sid); if (!r.active && r.count > 1) break; await sleep(250); }
    sids.push(sid);
  }
  const web = await P.api(a, "POST", "/api/manage/agents", { ...base, name: "查资料", description: "能上网搜。", models: ["demo-model", "demo-fast"], color: "teal", tools: [...(sample.tools || []), "web_search", "web_fetch"] });
  saveState({ agent: id, chat: `${a.app}/manage/agents/${id}/chat`, sids, web: (web.agent || web).id });
  console.log("agent", id, "sessions", sids.length);
})().catch((e) => { console.error(e); process.exit(1); });
