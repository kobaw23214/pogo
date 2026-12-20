// A screenshot of one state next to the board it should match, as one image,
// for whoever checks a board off.
//
// Usage: node compare.cjs <port-base> <workdir> <state> [board] [options] [shot.cjs options…]
//        node compare.cjs <port-base> <workdir> all [options]   every state with a usual board
//        node compare.cjs <port-base> <workdir> --list          the states, their boards, which are found
//   state   a shot.cjs state (chat-confirm, studio, models, …)
//   board   the board's number or file name ("01", "01-Approval", or a path);
//           left out, the state's usual board is used (see BOARD_OF below)
//   --shot file.png      use this screenshot instead of taking one
//   --boards dir         where the board renders are ("<number>-<name>.png");
//                        default: POGO_BOARD_RENDERS, else the directory named
//                        in pogo/docs/sota-program.md section 3
//   --board-crop a-b     show only that band of the board, as fractions of its
//                        height ("0.5-1" is the lower half, the plan)
//   --out file.png       where to write; default <workdir>/compare/<state>-vs-<board>.png
//   Anything else (--viewport 1440x900, --theme, --account, --reduced-motion) goes to shot.cjs.
const fs = require("fs");
const path = require("path");
const { execFileSync } = require("child_process");
const lib = require("./lib.cjs");

const DEFAULT_BOARDS = path.join(__dirname, "board-renders");
const BOARD_OF = {
  "chat-empty": "09", "chat-running": "02", "chat-confirm": "01", "chat-done": "02", "chat-question": "16",
  "chat-error": "17", "chat-long": "04", "chat-rich": "06", studio: "36", "create-agent": "37", models: "38", skills: "39",
  "room-chat": "29", "assistant-running": "28", "assistant-waiting": "28", "assistant-peek": "28", "assistant-done": "28", "assistant-sessions": "28",
};

const own = new Set(["shot", "boards", "board-crop", "out"]);
const positional = []; const opts = {}; const passOn = []; let listing = false;
const argv = process.argv.slice(2);
for (let i = 0; i < argv.length; i += 1) {
  const a = argv[i];
  if (!a.startsWith("--")) { positional.push(a); continue; }
  const key = a.slice(2);
  if (key === "list") { listing = true; continue; }
  const takesValue = i + 1 < argv.length && !argv[i + 1].startsWith("--");
  if (own.has(key)) { opts[key] = argv[i + 1]; i += 1; continue; }
  passOn.push(a);
  if (takesValue && key !== "reduced-motion") { passOn.push(argv[i + 1]); i += 1; }
}
const [base, work, stateArg, boardArg] = positional;
if (!base || !work || (!stateArg && !listing)) {
  console.error("usage: node compare.cjs <port-base> <workdir> <state|all> [board] [--shot file] [--boards dir] [--board-crop 0.5-1] [--out file] [--list] [shot.cjs options]");
  process.exit(1);
}
const boardsDir = () => opts.boards || process.env.POGO_BOARD_RENDERS || DEFAULT_BOARDS;

function pngSize(file) {
  const head = fs.readFileSync(file).subarray(0, 24);
  if (head.toString("ascii", 1, 4) !== "PNG") throw new Error(`${file} is not a PNG`);
  return { width: head.readUInt32BE(16), height: head.readUInt32BE(20) };
}

function findBoard(state, arg) {
  const wanted = arg || BOARD_OF[state];
  if (!wanted) throw new Error(`no board given and none known for "${state}"; pass its number, e.g. 01`);
  if (fs.existsSync(wanted)) return path.resolve(wanted);
  const dir = boardsDir();
  if (!fs.existsSync(dir)) throw new Error(`board renders not found in ${dir}; pass --boards <dir>`);
  const name = fs.readdirSync(dir).find((f) => f === wanted || f === `${wanted}.png` || f.startsWith(`${wanted.padStart(2, "0")}-`));
  if (!name) throw new Error(`no board "${wanted}" in ${dir}`);
  return path.join(dir, name);
}

function takeShot(state) {
  if (opts.shot) return path.resolve(opts.shot);
  const dir = path.join(path.resolve(work), "compare", "shots");
  const printed = execFileSync(process.execPath, [path.join(__dirname, "shot.cjs"), base, work, state, "--out", dir, ...passOn], { encoding: "utf8" });
  return printed.trim().split("\n").pop();
}

function commit() {
  try { return execFileSync("git", ["rev-parse", "--short", "HEAD"], { cwd: __dirname, encoding: "utf8" }).trim(); } catch { return ""; }
}

async function compare(state, boardArg) {
  const board = findBoard(state, boardArg);
  const shot = takeShot(state);
  const boardSize = pngSize(board); const shotSize = pngSize(shot);
  const column = 1240; const gap = 32; const pad = 24;
  const [from, to] = (opts["board-crop"] || "0-1").split("-").map(Number);
  const boardScale = column / boardSize.width;
  const bandTop = Math.round(from * boardSize.height * boardScale);
  const bandHeight = Math.round((to - from) * boardSize.height * boardScale);
  const shotHeight = Math.round(shotSize.height * (column / shotSize.width));
  const data = (file) => `data:image/png;base64,${fs.readFileSync(file).toString("base64")}`;
  const esc = (s) => String(s).replace(/[&<>"]/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;" }[c]));
  const at = passOn.indexOf("--viewport");
  const viewport = at >= 0 ? passOn[at + 1] : `${shotSize.width}x${shotSize.height}`;
  const html = `<!doctype html><meta charset="utf-8"><style>
    body { margin: 0; padding: ${pad}px; background: #ececea; font: 14px/1.5 -apple-system, "PingFang SC", sans-serif; color: #222; }
    .row { display: flex; gap: ${gap}px; align-items: flex-start; }
    .col { width: ${column}px; }
    h2 { margin: 0 0 8px; font-size: 16px; } p { margin: 0 0 12px; color: #666; }
    .frame { background: #fff; box-shadow: 0 1px 4px rgba(0,0,0,.15); overflow: hidden; }
    .band { height: ${bandHeight}px; overflow: hidden; } .band img { display: block; width: ${column}px; margin-top: -${bandTop}px; }
    .shot img { display: block; width: ${column}px; height: ${shotHeight}px; }
  </style><div class="row">
    <div class="col"><h2>现在：${esc(state)}</h2><p>${esc(viewport)}${commit() ? ` · 提交 ${esc(commit())}` : ""} · ${esc(new Date().toLocaleString("zh-CN", { hour12: false }))}</p><div class="frame shot"><img src="${data(shot)}"></div></div>
    <div class="col"><h2>稿：${esc(path.basename(board, ".png"))}</h2><p>${from === 0 && to === 1 ? "整张稿：上半是当时的现状，下半“方案”是要做成的样子" : `稿的 ${Math.round(from * 100)}%–${Math.round(to * 100)}%`}</p><div class="frame band"><img src="${data(board)}"></div></div>
  </div>`;
  const out = path.resolve((stateArg !== "all" && opts.out) || path.join(work, "compare", `${state}-vs-${path.basename(board, ".png")}.png`));
  fs.mkdirSync(path.dirname(out), { recursive: true });
  const { chromium } = lib.findPlaywright();
  const browser = await chromium.launch();
  try {
    const page = await browser.newPage({ viewport: { width: column * 2 + gap + pad * 2, height: 800 }, deviceScaleFactor: 1 });
    await page.setContent(html, { waitUntil: "load" });
    await page.screenshot({ path: out, fullPage: true });
  } finally { await browser.close(); }
  return out;
}

(async () => {
  if (listing) {
    const dir = boardsDir();
    const files = fs.existsSync(dir) ? fs.readdirSync(dir) : [];
    console.log(`board renders: ${dir}${files.length ? "" : " (not found)"}`);
    for (const [state, board] of Object.entries(BOARD_OF)) {
      const file = files.find((f) => f.startsWith(`${board}-`));
      console.log(`${state.padEnd(20)} ${board}  ${file || "(no render)"}${state === "room-chat" ? "  needs --account" : ""}`);
    }
    return;
  }
  if (stateArg !== "all") { console.log(await compare(stateArg, boardArg)); return; }
  // Every state with a usual board, one after another; a state that fails is
  // reported and the rest go on. room-chat needs an account: name it alone.
  let failed = 0;
  for (const state of Object.keys(BOARD_OF).filter((s) => s !== "room-chat")) {
    try { console.log(await compare(state)); } catch (error) { failed += 1; console.error(`${state}: ${String(error && error.message || error).split("\n")[0]}`); }
  }
  if (failed) process.exitCode = 1;
})().catch((error) => { console.error(String(error && error.message || error).split("\n")[0]); process.exit(1); });
