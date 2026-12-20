// Walkthrough 34–37: a new group, its first look, the in-place confirmation's key caps, as alice (and bob's Agent).
const { P, open, sleep, focusInfo, tabTo, sideways, nameless, finish, walk, inst } = require("./kit.cjs");
const rooms = require("../../rooms.cjs");
const { visible } = P;
const only = process.argv[2] ? process.argv[2].split(",") : null;
const want = (k) => !only || only.includes(k);

async function newRoom(t) {
  const { page } = t;
  t.step("清单 34：新建群聊");
  await t.click(page.getByRole("button", { name: "群聊" }).first());
  await sleep(1500);
  await t.shot("01-rooms", true);
  const create = page.getByRole("button", { name: /新建群聊/ }).first();
  t.must(await visible(create), "群聊页有“新建群聊”");
  await t.click(create);
  await sleep(900);
  const dialog = page.getByRole("dialog").last();
  const f = await focusInfo(page);
  t.check(/群名称|名称/.test(f.name) || (f.tag === "input" && !/搜索/.test(f.name)), `打开就聚焦群名称（${f.tag} ${f.name}）`);
  await t.shot("02-new-room-dialog", dialog);
  const bob = dialog.getByRole("checkbox", { name: /bob/ }).or(dialog.getByRole("option", { name: /bob/ })).or(dialog.getByRole("button", { name: /bob/ })).first();
  if (await visible(bob)) await t.click(bob); else await t.click(dialog.getByText("bob", { exact: true }).first());
  await sleep(600);
  const name = dialog.getByRole("textbox").first();
  const ph = (await name.getAttribute("placeholder").catch(() => "")) || "";
  t.check(/alice.{0,2}bob/.test(ph), `选了人之后名称框的灰字：“${ph}”`);
  await t.shot("03-new-room-picked", dialog);
  const ok = dialog.getByRole("button", { name: /^(创建|建群|创建群聊|确定|开始群聊)/ }).last();
  await t.click(ok);
  await t.until("进到新群", async () => !(await visible(page.getByRole("dialog"))), 8000).catch(() => {});
  await sleep(2000);
  t.step("清单 35、37：进新群焦点在输入框；侧栏顶上是“新建群聊”");
  const inBox = await P.focusInComposer(page);
  const g = await focusInfo(page);
  t.check(inBox, `焦点在输入框里（${g.tag} ${g.name}）`);
  const top = (await page.locator("main").first().innerText().catch(() => "")).split("\n").slice(0, 3).join(" ｜ ");
  t.check(!/群聊\s*群聊/.test(top), `顶上：${top}`);
  t.check(await visible(page.locator("aside").first().getByRole("button", { name: /新建群聊/ })), "侧栏顶上有“新建群聊”");
  await t.shot("04-new-room", true);
  t.metric("url", page.url());
}

async function peerGate(t) {
  const { page } = t;
  t.step("清单 36：就地确认卡的键帽只在卡片有焦点时画");
  const a = inst("alice"), b = inst("bob");
  const list = (await P.api(a, "GET", "/api/rooms")).rooms || [];
  const newest = list.sort((x, y) => String(y.created || y.updated || "").localeCompare(String(x.created || x.updated || "")))[0];
  t.must(!!newest, "alice 有一个群");
  const room = await rooms.roomFor(a, newest.title);
  await page.goto(room.page, { waitUntil: "load" });
  await sleep(2500);
  await rooms.ask(a, room, "帮我汇总一下这周的周报", b.account);
  const card = page.getByRole("region", { name: /\S\s*等你确认$/ }).filter({ has: page.locator('[data-gate-answer="allow"]') }).first();
  await t.until("就地的确认卡", () => visible(card), 40000);
  await sleep(1200);
  const box = await P.composer(page);
  await box.click();
  await sleep(400);
  const caps = async () => card.locator("kbd").evaluateAll((els) => els.filter((e) => { const r = e.getBoundingClientRect(); const cs = getComputedStyle(e); return r.width > 0 && cs.visibility !== "hidden" && cs.display !== "none" && cs.opacity !== "0"; }).map((e) => e.textContent.trim()));
  const blurred = await caps();
  t.check(!blurred.length, `焦点在输入框时卡片上不画键帽（${blurred.join(" ") || "没有"}）`);
  await t.shot("05-peer-gate-blurred", card);
  await card.locator('[data-gate-answer="allow"]').focus();
  await sleep(300);
  const focused = await caps();
  t.check(focused.length > 0, `卡片有焦点时画键帽（${focused.join(" ") || "没有"}）`);
  await t.shot("06-peer-gate-focused", card);
  await t.press("Enter");
  await t.until("卡片走了", async () => !(await visible(card)), 10000).then(() => t.check(true, "在卡片上回车就是允许"), () => t.check(false, "在卡片上回车就是允许"));
  await sleep(2500);
  await t.shot("07-peer-gate-done", true);
}

async function looks(t) {
  const { page } = t;
  t.step("群聊页在这个形态下");
  const a = inst("alice");
  const list = (await P.api(a, "GET", "/api/rooms")).rooms || [];
  const room = await rooms.roomFor(a, list[0].title);
  await page.goto(room.page, { waitUntil: "load" });
  await sleep(2500);
  await t.shot("08-room", true);
  const s = await sideways(page);
  t.check(!s.pageWider && !s.over.length, `没有横向溢出${s.over.length ? "：" + s.over.join("、") : ""}`);
  const nn = await nameless(page);
  t.check(!nn.length, `没有无名按钮${nn.length ? "：" + nn.join(" ｜ ") : ""}`);
}

(async () => {
  if (want("new")) await walk(newRoom, await open("w34-room"));
  if (want("gate")) await walk(peerGate, await open("w36-peer-gate"));
  if (want("looks")) { await walk(looks, await open("w34-room", { variant: "narrow" })); await walk(looks, await open("w34-room", { variant: "forced" })); }
  await finish("w5.json");
})();
