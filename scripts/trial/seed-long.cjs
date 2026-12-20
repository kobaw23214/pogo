// A long conversation for measuring scroll performance (goal 3 of the SOTA
// programme: 200 turns scroll without dropped frames, before and after "only
// render what is on screen"). Every turn is a "快答" answer (paragraphs, a
// list, code), and every --steps-every-th turn is the eight-step "分步检查"
// run, so the page has process lines to draw as well.
//
// Two ways to fill it:
//   default  the scripted model answers every turn through the page's own API;
//            the transcript is the server's own, one turn at a time (1–2 minutes).
//   --fast   the model answers two turns (one of each kind) through the API; then
//            the back end is stopped, the conversation's transcript file gets
//            those two turns copied until it has --turns of them (new ids, the
//            chain of parents kept, call ids made unique), and the back end is
//            started again (backend.sh). The format is always the one the
//            server wrote; a few seconds instead of minutes. Only for an
//            instance started by up.sh, whose back end may be restarted.
//
// Usage: node seed-long.cjs <port-base> <workdir> [--turns 200] [--steps-every 20] [--fast]
// Writes <workdir>/long-session.json ({ session, url, turns, messages }) for scroll-fps.cjs.
// As a module: seed(base, work, { turns, stepsEvery, fast }) → that record.
const fs = require("fs");
const path = require("path");
const crypto = require("crypto");
const { execFileSync } = require("child_process");
const lib = require("./lib.cjs");

const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));
const quickPrompt = (turn) => `快答：第 ${turn} 轮，说说入口文件`;
const stepPrompt = (turn) => `分步检查（第 ${turn} 轮）`;

function client(inst) {
  const call = async (method, route, body) => {
    // A look (GET) is tried again when the connection was reset under it: the
    // client reused a kept-alive socket the server had just closed. A POST is
    // not, so a message is never sent twice.
    for (let attempt = 1; ; attempt += 1) {
      try {
        const response = await fetch(`${inst.app}${route}`, {
          method, headers: { Authorization: `Bearer ${inst.token}`, "Content-Type": "application/json" },
          body: body === undefined ? undefined : JSON.stringify(body),
        });
        const text = await response.text();
        if (!response.ok) throw new Error(`${method} ${route}: ${response.status} ${text.slice(0, 200)}`);
        return text ? JSON.parse(text) : null;
      } catch (error) {
        const reset = /ECONNRESET|EPIPE|UND_ERR_SOCKET|ECONNREFUSED/.test(String(error && error.cause && error.cause.code));
        if (method !== "GET" || !reset || attempt >= 4) throw error;
        await sleep(250 * attempt);
      }
    }
  };
  /** The conversation as the page sees it: whether a run is going on, and its messages. */
  const look = async (sid) => {
    const snap = (await call("GET", `/api/sessions/${sid}?view=lite`)).snapshot || {};
    const messages = snap.messages || [];
    const last = messages[messages.length - 1] || {};
    return { active: !!((snap.live && snap.live.active) || (snap.run && snap.run.active)), count: messages.length, answered: last.role === "assistant" };
  };
  /** One turn through the API: the question and its answer are in the transcript and no run is going on. */
  const turn = async (sid, prompt) => {
    const before = (await look(sid)).count;
    await call("POST", `/api/sessions/${sid}/messages`, { prompt });
    const until = Date.now() + 60000;
    let now = await look(sid);
    while (Date.now() < until && (now.active || now.count < before + 2 || !now.answered)) { await sleep(150); now = await look(sid); }
    if (Date.now() >= until) throw new Error(`"${prompt}" did not finish within a minute (${now.count} messages, ${now.active ? "still running" : "not running"})`);
    return now;
  };
  return { call, look, turn };
}

/** Whether an entry of the transcript is a question the person asked (not a tool result or a host notice). */
function isQuestion(entry) {
  const message = entry.type === "message" && entry.message;
  if (!message || message.role !== "user" || !Array.isArray(message.content)) return false;
  const text = message.content.find((part) => part && part.type === "text");
  return !!text && !/^\s*[<[]/.test(text.text || "");
}

/**
 * The transcript with its turns copied: the lines before the first question
 * stay, then `turns` turns, each a copy of `quick` or `step`. Every copy gets
 * new entry ids, its parent the entry before it, later times, and call and
 * batch ids of its own. A quick turn's question names its number twice, the
 * second time as a word no other turn says ("R003").
 */
function replicate(lines, turns, stepsEvery) {
  const entries = lines.map((line) => JSON.parse(line));
  const starts = entries.map((entry, i) => (isQuestion(entry) ? i : -1)).filter((i) => i >= 0);
  if (starts.length < 2) throw new Error(`expected two turns to copy, found ${starts.length}`);
  const head = entries.slice(0, starts[0]);
  const quick = lines.slice(starts[0], starts[1]);
  const step = lines.slice(starts[1]);
  const out = head.map((entry) => JSON.stringify(entry));
  let parent = head[head.length - 1].id;
  const t0 = head[head.length - 1].time || Date.now() - turns * 60000;
  for (let n = 1; n <= turns; n += 1) {
    const template = stepsEvery > 0 && n % stepsEvery === 0 ? step : quick;
    template.forEach((line, i) => {
      const copied = line
        .replace(/\bcall_[A-Za-z0-9_]+/g, (id) => `${id}_r${n}`)
        .replace(/"batchId":"([^"]+)"/g, (_, id) => `"batchId":"${id}-r${n}"`)
        // "R003": a word only this turn says, for searching one early turn (e2e search-long).
        .replace(/快答：第 \d+ 轮/g, `快答：第 ${n} 轮（R${String(n).padStart(3, "0")}）`)
        .replace(/分步检查（第 \d+ 轮）/g, `分步检查（第 ${n} 轮）`);
      const entry = JSON.parse(copied);
      entry.id = crypto.randomBytes(8).toString("hex");
      entry.parentId = parent;
      entry.time = t0 + n * 30000 + i * 100;
      parent = entry.id;
      out.push(JSON.stringify(entry));
    });
  }
  return out;
}

async function seed(base, work, { turns = 200, stepsEvery = 20, fast = false, log = () => {} } = {}) {
  const inst = lib.instance(base, work);
  const { call, look, turn } = client(inst);
  const made = await call("POST", `/api/apps/${inst.agentId}/sessions`, {});
  const sid = made.id || made.session_id;
  const started = Date.now();
  if (fast) {
    await turn(sid, quickPrompt(1));
    await turn(sid, stepPrompt(2));
    const file = path.join(work, "home", ".pogo", "sessions", `${sid}.jsonl`);
    const backend = path.join(__dirname, "backend.sh");
    execFileSync(backend, [String(base), path.resolve(work), "stop"], { stdio: "ignore" });
    try {
      const lines = fs.readFileSync(file, "utf8").split("\n").filter((line) => line.trim());
      fs.writeFileSync(file, replicate(lines, turns, stepsEvery).join("\n") + "\n");
    } finally {
      execFileSync(backend, [String(base), path.resolve(work), "start"], { stdio: "ignore" });
    }
  } else {
    for (let n = 1; n <= turns; n += 1) {
      const now = await turn(sid, stepsEvery > 0 && n % stepsEvery === 0 ? stepPrompt(n) : quickPrompt(n));
      if (n % 20 === 0 || n === turns) log(`  ${n}/${turns} turns, ${now.count} messages, ${Math.round((Date.now() - started) / 1000)} s`);
    }
    // A last look: the run of the final turn must be over before anyone measures.
    for (let i = 0; i < 100 && (await look(sid)).active; i += 1) await sleep(200);
  }
  const url = `${inst.app}/manage/agents/${inst.agentId}/chat?c=${sid}`;
  const messages = (await look(sid)).count;
  const record = { session: sid, url, turns, messages, fast, seconds: Math.round((Date.now() - started) / 1000), at: new Date().toISOString() };
  fs.writeFileSync(path.join(work, "long-session.json"), JSON.stringify(record, null, 1));
  return record;
}

module.exports = { seed, replicate };

if (require.main === module) {
  const args = lib.parseArgs(process.argv.slice(2), { flags: ["fast"] });
  const [base, work] = args._;
  if (!base || !work) { console.error("usage: node seed-long.cjs <port-base> <workdir> [--turns 200] [--steps-every 20] [--fast]"); process.exit(1); }
  seed(base, work, { turns: Number(args.turns || 200), stepsEvery: Number(args["steps-every"] || 20), fast: !!args.fast, log: (line) => console.log(line) })
    .then((r) => console.log(`long conversation ${r.session}: ${r.turns} turns, ${r.messages} messages, ${r.seconds} s; ${r.url}`))
    .catch((error) => { console.error(String(error && error.message || error).split("\n")[0]); process.exit(1); });
}
