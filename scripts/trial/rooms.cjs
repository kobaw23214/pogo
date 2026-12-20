// A group conversation for the trial instance: made through the same API the
// page uses, between the test accounts of an instance started with
// `up.sh … --accounts`. Each member brings their own Agent; the scripted model
// answers in it (mock_model.py, the "room" branch).
// As a script it (re)makes the sample room and fills it:
//   node rooms.cjs <port-base> <workdir> [--title 周报小组] [--keep]
// As a module it gives shot.cjs the same pieces.
const lib = require("./lib.cjs");

const TITLE = "周报小组";
const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));

/** The room as one member sees it: its Agents, and that member's own page in it. */
async function roomFor(inst, title = TITLE) {
  const rooms = (await lib.call(inst, "GET", "/api/rooms")).rooms || [];
  const found = rooms.find((room) => room.title === title);
  if (!found) return null;
  const room = (await lib.call(inst, "GET", `/api/rooms/${found.id}`)).room;
  const mine = room.agents.find((agent) => agent.member === inst.account);
  return { ...room, page: mine ? `${inst.app}/a/${mine.agent_id}?c=${mine.session_id}` : "" };
}

/** A fresh room: the first account owns it, the rest are members. An earlier one of the same title is dissolved. */
async function makeRoom(base, work, title = TITLE) {
  const names = lib.accounts(work);
  if (names.length < 2) throw new Error("group conversations need an instance started with `up.sh … --accounts a,b`");
  const owner = lib.instance(base, work, names[0]);
  const old = await roomFor(owner, title);
  if (old) {
    // A room is not dissolved while one of its Agents works: stop each
    // member's own Agent first, as that member.
    for (const name of names) {
      const agent = old.agents.find((a) => a.member === name);
      if (agent) await lib.call(lib.instance(base, work, name), "POST", `/api/sessions/${agent.session_id}/control`, { action: "cancel" }).catch(() => {});
    }
    for (let attempt = 0; ; attempt += 1) {
      try { await lib.call(owner, "DELETE", `/api/sessions/${old.session_id}`); break; } catch (error) {
        if (attempt >= 20) throw error;
        await sleep(500);
      }
    }
  }
  await lib.call(owner, "POST", "/api/rooms", { title, members: names.slice(1) });
  return roomFor(owner, title);
}

const sessionOf = (room, name) => room.agents.find((agent) => agent.member === name).session_id;

/** A line said to everyone. Returns the room's record of it. */
async function say(inst, room, text) {
  const out = await lib.call(inst, "POST", `/api/sessions/${sessionOf(room, inst.account)}/messages`, { prompt: text });
  return out && out.room_message;
}

/** A request to a member's Agent (one's own unless `owner` names another member). */
function ask(inst, room, text, owner) {
  return lib.call(inst, "POST", `/api/sessions/${sessionOf(room, owner || inst.account)}/messages`, { prompt: text, to_agent: true });
}

function recall(inst, room, id) {
  return lib.call(inst, "POST", `/api/sessions/${sessionOf(room, inst.account)}/room-log/${id}/recall`, {});
}

/**
 * The sample conversation (ui-details 29): two members talk, one asks their
 * Agent and gets an answer, one takes a line back, and the other's Agent is
 * left waiting for its owner to confirm a file — so the first member's page
 * shows another's Agent at work and waiting.
 */
async function seedRoom(base, work, title = TITLE) {
  const [first, second] = lib.accounts(work);
  const a = lib.instance(base, work, first), b = lib.instance(base, work, second);
  const room = await makeRoom(base, work, title);
  await say(a, room, "大家好，这周的周报谁来汇总？"); await sleep(300);
  await say(b, room, "我来吧，先让 Agent 看看大家都写了什么。"); await sleep(300);
  await ask(a, room, "群里现在有哪些人？各自带了哪个 Agent？");
  await sleep(7000);
  const wrong = await say(a, room, "这条说错了"); await sleep(300);
  if (wrong && wrong.id) await recall(a, room, wrong.id);
  await ask(b, room, "帮我汇总一下这周的周报");
  await sleep(7000); // by now it has listed the folder and waits for the owner's confirmation
  await say(b, room, "我这边的已经放进共享文件夹了。");
  await sleep(800);
  return room;
}

module.exports = { TITLE, roomFor, makeRoom, seedRoom, say, ask, recall, sessionOf };

if (require.main === module) {
  const args = lib.parseArgs(process.argv.slice(2), { flags: ["keep"] });
  const [base, work] = args._;
  if (!base || !work) { console.error("usage: node rooms.cjs <port-base> <workdir> [--title name] [--keep]"); process.exit(1); }
  (async () => {
    const title = args.title || TITLE;
    const owner = lib.instance(base, work, lib.accounts(work)[0]);
    const room = args.keep ? (await roomFor(owner, title)) || (await seedRoom(base, work, title)) : await seedRoom(base, work, title);
    for (const name of lib.accounts(work)) console.log(`${name}: ${(await roomFor(lib.instance(base, work, name), title)).page}`);
    console.log(`room "${room.title}" is ready; open a member's page with that member's token (?token=…)`);
  })().catch((error) => { console.error(String(error).split("\n")[0]); process.exit(1); });
}
