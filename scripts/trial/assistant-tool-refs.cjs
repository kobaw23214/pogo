#!/usr/bin/env node
// The two reference lists an assistant reads (web/assistant_tool_refs.go),
// walked on a trial instance with the scripted model's "演示点名工具" scene
// (mock_model.py). The model there reads the lists from what it was sent —
// the newest state note, or the system prompt — and writes what it read to
// mock-requests.jsonl, which is what this checks:
//
//   1. an Agent with write (no bash) and the fake MCP server: its assistant is
//      told both lists, and is not given those tools;
//   2. "用 write …": handed to a conversation, which writes the file;
//   3. "用 demoforms/fill_profile …": handed on too; that conversation has it;
//   4. the Agent loses write and the server: the next run is told the new
//      lists, in a state note, and hands nothing on;
//   5. the server selected again but stopped: the lists say it is not
//      connected, and nothing is handed on;
//   6. "我的助理" reads every Agent's lists and hands a named tool to an Agent.
//
// Usage: node pogo/scripts/trial/assistant-tool-refs.cjs <port-base> <workdir> [--out <dir>]
// The instance is one up.sh started (single-user). It starts the fake MCP
// server on port-base+4 and puts mcp.json back when it ends; the Agent it
// makes ("点名演示 …") and its conversations are left for a look. --out
// writes the lists as the model received them at each step.
const fs = require("fs");
const net = require("net");
const path = require("path");
const crypto = require("crypto");
const { spawn } = require("child_process");
const lib = require("./lib.cjs");

const args = lib.parseArgs(process.argv.slice(2), {});
const [base, work] = args._;
if (!base || !work) {
  console.error("usage: assistant-tool-refs.cjs <port-base> <workdir> [--out <dir>]");
  process.exit(2);
}
const inst = lib.instance(base, path.resolve(work));
const api = (method, route, body) => lib.call(inst, method, route, body);
const mockLog = path.join(inst.work, "logs", "mock-requests.jsonl");
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const out = args.out ? path.resolve(args.out) : "";
if (out) fs.mkdirSync(out, { recursive: true });

let failed = 0;
function check(ok, label, detail = "") {
  console.log(`${ok ? "通过" : "没过"}  ${label}${!ok && detail ? `\n      ${detail}` : ""}`);
  if (!ok) failed += 1;
}

async function until(label, probe, ms = 20000) {
  const end = Date.now() + ms;
  for (;;) {
    const got = await probe().catch(() => null);
    if (got) return got;
    if (Date.now() > end) throw new Error(`等了 ${ms / 1000} 秒还没有：${label}`);
    await sleep(150);
  }
}

const portOpen = (port) => new Promise((resolve) => {
  const s = net.connect(port, "127.0.0.1");
  s.once("connect", () => { s.destroy(); resolve(true); });
  s.once("error", () => resolve(false));
});

/** The scripted model's log lines; scene lines are the ones the "演示点名工具" scene adds. */
function logLines() {
  try {
    return fs.readFileSync(mockLog, "utf8").split("\n").filter(Boolean).map((l) => JSON.parse(l));
  } catch { return []; }
}
const sceneLines = () => logLines().filter((l) => l.scene === "演示点名工具");

async function idle(sid) {
  await sleep(300);
  await until(`会话 ${sid} 停下`, async () => {
    const snap = (await api("GET", `/api/sessions/${encodeURIComponent(sid)}?view=lite`)).snapshot || {};
    return !((snap.live && snap.live.active) || (snap.run && snap.run.active));
  }, 30000);
}

/** Sends a message and returns the scene line the assistant's first request of that run wrote. A
 * finished work item wakes the assistant with a notice, a run of its own: the message waits for it. */
async function ask(sid, text) {
  const before = sceneLines().length;
  await until(`把“${text}”发出去`, async () => {
    await idle(sid);
    try {
      await api("POST", `/api/sessions/${encodeURIComponent(sid)}/messages`, { prompt: text });
      return true;
    } catch (e) {
      if (/: 409 /.test(String(e.message))) return null;
      throw e;
    }
  }, 60000);
  const line = await until(`假模型读到“${text}”时的清单`, async () => sceneLines()[before], 20000);
  await idle(sid);
  return line;
}

function save(name, line) {
  if (!out) return;
  fs.writeFileSync(path.join(out, name), [
    `点名的工具：${line.named || "（清单里没有）"}`,
    `读自：${line.from_note ? "最新的状态说明（state note）" : "系统提示里的基线"}`,
    `助理自己被声明的工具：${(line.own_tools || []).join(", ")}`,
    "",
    line.tool_refs,
    "",
  ].join("\n"));
}

const items = async (aid) => (await api("GET", `/api/apps/${aid}/assistant`)).work_items || [];
const itemDone = (aid, id) => until(`工作项 ${id} 做完`, async () => (await items(aid)).find((it) => it.id === id && it.state === "done" && it.last_report), 30000);

async function agentSelection(aid, tools, servers) {
  const listed = await api("GET", "/api/manage/agents");
  const a = (Array.isArray(listed) ? listed : listed.agents || listed.items || []).find((x) => x.id === aid);
  if (!a) throw new Error(`没有 Agent ${aid}`);
  await api("PATCH", `/api/manage/agents/${aid}`, {
    name: a.name, description: a.description, instructions: a.instructions, model: a.model, status: "ready",
    color: a.color, icon: a.icon, category: a.category, starters: a.starters || [],
    revision: a.revision, tools, skills: [], mcp_servers: servers,
  });
}

async function main() {
  // The fake MCP server, picked in mcp.json the way the page does it.
  const port = Number(base) + 4;
  let server = null;
  const startServer = async () => {
    if (await portOpen(port)) return;
    server = spawn(path.join(inst.work, "fakemcp"), ["-listen", `127.0.0.1:${port}`], { stdio: "ignore" });
    await until("假 MCP 服务起来", () => portOpen(port), 10000);
  };
  const state = async () => ((await api("GET", "/api/mcp")).status || []).find((s) => s.name === "demoforms");
  await startServer();
  const before = (await api("GET", "/api/mcp")).config || {};
  try {
    await api("PUT", "/api/mcp", { ...before, servers: { ...(before.servers || {}), demoforms: { url: `http://127.0.0.1:${port}/mcp`, trust: true } } });
    await until("假 MCP 服务连上", async () => (await state() || {}).state === "connected", 20000);

    const made = await api("POST", "/api/manage/agents", {
      name: `点名演示 ${crypto.randomBytes(2).toString("hex")}`, description: "assistant-tool-refs.cjs 建的", instructions: "简短回答。",
      model: "demo-model", status: "ready", color: "indigo", icon: "spark", category: "general",
      tools: ["write"], skills: [], mcp_servers: ["demoforms"],
    });
    const aid = (made.agent || made).id;
    const router = (await api("POST", `/api/apps/${aid}/assistant`)).router_session_id;
    console.log(`Agent ${aid}，助理会话 ${router}`);

    // 1–2. The lists, and a built-in the person names.
    let line = await ask(router, "演示点名工具：用 write 在 notes/hello.md 写一句问候");
    save("1-助理第一次.md", line);
    const refs = line.tool_refs || "";
    check(refs.includes("# Tools of this Agent's conversations") && refs.includes("# MCP servers of this Agent's conversations"), "助理第一次请求里有两份清单");
    check(refs.includes("- write: 创建或整体重写文件") && refs.includes("- read: 读取工作区文件内容") && !refs.includes("- bash:"), "工具清单跟着 Agent 的勾选：有 write、没有 bash", refs);
    check(/- demoforms: 3 tools\n {2}- ask_token: [^\n]+\n {2}- fill_profile: [^\n]+\n {2}- sign_in: /.test(refs), "MCP 清单列出 demoforms 和它的三个工具（名字和一句说明）", refs);
    check(!/input_schema|"properties"|"required"/.test(refs), "清单里没有参数结构");
    check(!line.from_note, "第一次读的是系统提示里的基线（建会话前就算好了）");
    check(line.named === "write", "点名的 write 在清单里找到了", `named=${line.named}`);
    const own = line.own_tools || [];
    check(!own.includes("write") && !own.includes("mcp_demoforms_fill_profile") && !own.includes("bash"), "助理自己没有被声明 write、bash 和 MCP 工具", own.join(","));
    const w1 = await itemDone(aid, "w1");
    const file = path.join(inst.work, "workspace", "agents", aid, "notes", "hello.md");
    check(fs.existsSync(file) && fs.readFileSync(file, "utf8").includes("会话用 write 写的"), "转给会话以后，会话用 write 写好了 notes/hello.md", file);
    // The conversation's request: its first message is the brief, titled after the item.
    const workerAsked = logLines().find((l) => (l.users || []).some((u) => u.startsWith("用 write\n") && u.includes("助理转来的任务 w1")) && !(l.tool_names || []).includes("work_item"));
    check(!!workerAsked && workerAsked.tool_names.includes("write"), "接手的会话被声明了 write", workerAsked ? workerAsked.tool_names.join(",") : "没找到那个会话的请求");
    check(w1.title === "用 write", `工作项 w1「${w1.title}」：${(w1.last_report || {}).summary || ""}`);

    // 3. An MCP tool the person names, as server/tool.
    line = await ask(router, "演示点名工具：用 demoforms/fill_profile 帮我填一下资料");
    save("2-点名MCP工具.md", line);
    check(line.named === "demoforms/fill_profile", "点名的 demoforms/fill_profile 在 MCP 清单里找到了", `named=${line.named}`);
    const w2 = await itemDone(aid, "w2");
    check(((w2.last_report || {}).summary || "").includes("这个会话有 `mcp_demoforms_fill_profile`"), "转给会话；那个会话有这个 MCP 工具", JSON.stringify(w2.last_report));

    // 4. The Agent loses write and the server.
    await agentSelection(aid, [], []);
    line = await ask(router, "演示点名工具：用 write 写个文件");
    save("3-改了配置以后.md", line);
    check(line.from_note, "改了配置以后，下一轮读的是新的状态说明");
    check(!(line.tool_refs || "").includes("- write:") && (line.tool_refs || "").includes("None: this Agent's conversations have no MCP server."), "新清单里没有 write，MCP 一节写着没有服务", line.tool_refs);
    check(line.named == null && (await items(aid)).length === 2, "清单里没有的工具不转交");

    // 5. The server picked again, but stopped.
    await agentSelection(aid, ["write"], ["demoforms"]);
    if (server) { server.kill(); server = null; }
    // A stateless HTTP server that stopped is noticed when the pool next talks
    // to it; the operator's "reconnect" has it dial now (and fail).
    await until("假 MCP 服务停下", async () => !(await portOpen(port)), 10000);
    await api("POST", "/api/mcp/reconnect", { name: "demoforms" });
    await until("连接池认出服务断开", async () => (await state() || {}).state === "disconnected", 30000);
    line = await ask(router, "演示点名工具：用 demoforms/fill_profile 填资料");
    save("4-服务没连上.md", line);
    check(/- demoforms: not connected; its tools cannot be used until it is back/.test(line.tool_refs || ""), "服务停了：清单写它没连上、不列工具", line.tool_refs);
    check((line.tool_refs || "").includes("- write: 创建或整体重写文件"), "write 又回到了清单里");
    check(line.named == null && (await items(aid)).length === 2, "没连上的服务的工具不转交");

    // 6. 我的助理.
    const mine = await api("POST", "/api/me/assistant");
    line = await ask(mine.session_id, "演示点名工具：用 write 在 notes/super.md 写一句话");
    save("5-我的助理.md", line);
    const sup = line.tool_refs || "";
    check(sup.includes("# Tools of your Agents' conversations") && sup.includes("# MCP servers of your Agents' conversations"), "我的助理的请求里有两份清单");
    check(sup.includes("- write: 创建或整体重写文件") && sup.includes("- demoforms: not connected"), "我的助理的清单里有 write 和 demoforms（没连上）", sup);
    check(!(line.own_tools || []).includes("write"), "我的助理自己没有被声明 write");
    const done = await until("我的助理的工作项做完", async () => ((await api("GET", "/api/me/assistant")).items || []).find((it) => it.state === "done" && it.last_report), 30000);
    check(!!done.agent_name, `我的助理把它交给了「${done.agent_name}」：${(done.last_report || {}).summary || ""}`);
  } finally {
    await api("PUT", "/api/mcp", before).catch(() => {});
    if (server) server.kill();
  }
  console.log(failed ? `${failed} 项没过` : "全部通过");
  process.exit(failed ? 1 : 0);
}

main().catch((e) => { console.error(e.stack || String(e)); process.exit(1); });
