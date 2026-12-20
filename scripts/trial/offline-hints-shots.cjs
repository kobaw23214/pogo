// Two things a company network meets once Pogo is set up (board 65, the last
// round), walked on the simulated intranet of intranet-model.sh and drawn at
// desktop and phone width. Run by that script's `hints` mode; not on its own.
//
//   - The company's model is connected but does not answer (a port nothing
//     listens on): the failure card at the end of the turn gives an
//     administrator the way to the Models page (board 17's card).
//   - An MCP connection started with `npx -y`: the main image has no npx, and
//     without the internet it could not download the server anyway. The row
//     says so and what to do instead; so does the dialog, under the command.
//
// Pictures go to <workdir>/shots/65r3-*.png. Every value is a test value made
// by intranet-model.sh. Usage: node offline-hints-shots.cjs <port-base> <workdir>
const fs = require("fs");
const path = require("path");
const lib = require("./lib.cjs");

const [base, work] = process.argv.slice(2);
if (!base || !work) {
  console.error("usage: node offline-hints-shots.cjs <port-base> <workdir>");
  process.exit(1);
}
const app = `http://127.0.0.1:${Number(base) + 2}`;
const token = fs.readFileSync(path.join(work, "token.txt"), "utf8").trim();
const shots = path.join(work, "shots");
fs.mkdirSync(shots, { recursive: true });
const DESKTOP = { width: 1440, height: 900 };
const PHONE = { width: 390, height: 844 };

let failed = 0;
function check(ok, what) { console.log(`${ok ? "ok  " : "FAIL"} ${what}`); if (!ok) failed += 1; }
const pause = (page, ms) => page.waitForTimeout(ms);
const visible = (locator) => locator.first().isVisible().catch(() => false);
const textIn = async (locator) => ((await locator.first().innerText().catch(() => "")) || "").replace(/\s+/g, " ").trim();
async function until(what, fn, ms = 15000) {
  const end = Date.now() + ms;
  while (Date.now() < end) { if (await fn()) return true; await new Promise((r) => setTimeout(r, 300)); }
  check(false, `${what} (waited ${ms / 1000} s)`);
  return false;
}
const clean = (text) => String(text).split(token).join("<token>");
const sideways = (page) => page.evaluate(() => {
  const root = document.scrollingElement || document.documentElement;
  return Math.max(0, root.scrollWidth - root.clientWidth);
});

/** One picture at each width; the phone one must not scroll sideways. The
 *  Studio scrolls inside its main column, so `before` scrolls to the subject. */
async function both(page, name, before) {
  for (const [size, label] of [[DESKTOP, "1440"], [PHONE, "390"]]) {
    await page.setViewportSize(size);
    await pause(page, 900);
    if (before) await before(page);
    await pause(page, 300);
    await page.screenshot({ path: path.join(shots, `${name}-${label}.png`) });
    if (label === "390") check((await sideways(page)) === 0, `${name}：手机宽度（390）下没有横向滚动`);
  }
  await page.setViewportSize(DESKTOP);
  await pause(page, 600);
}

(async () => {
  const { chromium } = lib.findPlaywright();
  const browser = await chromium.launch();
  try {
    const context = await browser.newContext({ viewport: DESKTOP, locale: "zh-CN" });
    const page = await context.newPage();
    page.setDefaultTimeout(10000);
    await page.goto(`${app}/manage?token=${token}`, { waitUntil: "load" });
    await pause(page, 1500);

    // 1. The company's model does not answer: the card, and for an administrator the way to its settings.
    await page.getByTestId("my-assistant").click();
    await until("我的助理的输入框", () => visible(lib.composer(page)), 15000);
    await pause(page, 1200);
    await lib.send(page, "你好");
    await until("这一轮没有完成的卡片", () => visible(page.getByTestId("run-failed")), 60000);
    const card = page.getByTestId("run-failed");
    const said = await textIn(card);
    check(/这一轮没有完成/.test(said) && /连不上模型服务/.test(said), `出错卡片说连不上模型服务：“${said.slice(0, 80)}”`);
    const settings = card.getByTestId("run-model-settings");
    check(await visible(settings) && (await textIn(settings)) === "去看模型设置", "管理员的卡片上有“去看模型设置”");
    await both(page, "65r3-1-run-failed", async (p) => { await card.scrollIntoViewIfNeeded(); await pause(p, 200); });
    await settings.click();
    await until("“去看模型设置”到模型页", async () => page.url().endsWith("/manage/models"), 8000);

    // 2. An MCP connection started with npx: the row says why it cannot start, and what to do.
    await page.goto(`${app}/manage/mcp`, { waitUntil: "load" });
    await pause(page, 1500);
    const tab = page.getByRole("tab", { name: "连接" });
    if (await visible(tab)) { await tab.first().click(); await pause(page, 600); }
    const row = page.locator(".mcp-row").filter({ hasText: "filesystem" });
    await until("filesystem 没连上", async () => /没连上/.test(await textIn(row.locator(".mcp-row__status"))), 30000);
    const status = await textIn(row.locator(".mcp-row__status"));
    check(status === "没连上：npx 每次启动都要联网下载", `状态直接说 npx 要联网下载：“${status}”`);
    const hint = await textIn(row.getByTestId("mcp-row-downloads"));
    check(/内网里请改用“远程地址”连接，或者填装好的程序的完整路径/.test(hint), `下面一行说内网里怎么办：“${hint}”`);
    await both(page, "65r3-2-mcp-row", async (p) => { await row.scrollIntoViewIfNeeded(); await pause(p, 200); });
    // At a phone's width the row wraps: the name stays readable, the hint is a couple of lines, not a column of single characters.
    await page.setViewportSize(PHONE);
    await pause(page, 800);
    const nameBox = await row.locator(".mcp-row__name-text").boundingBox();
    const hintBox = await row.getByTestId("mcp-row-downloads").boundingBox();
    check(!!nameBox && nameBox.width > 60 && !!hintBox && hintBox.height < 80, `手机宽度下名字看得见，提示不被挤成一字一行（名字宽 ${Math.round(nameBox?.width ?? 0)}，提示高 ${Math.round(hintBox?.height ?? 0)}）`);
    await page.setViewportSize(DESKTOP);
    await pause(page, 600);

    // 3. The same connection opened: the note under the command, tied to the field.
    await row.getByRole("button", { name: "编辑 filesystem" }).click();
    const note = page.getByTestId("mcp-command-downloads");
    await until("命令下面的琥珀色一条", () => visible(note), 8000);
    const noted = await textIn(note);
    check(/npx 每次启动都要联网下载，连不上外网就起不来/.test(noted) && /远程地址/.test(noted), `命令下面直接说要联网下载：“${noted.slice(0, 60)}”`);
    const noteId = await note.getAttribute("id");
    const described = await page.getByLabel("命令", { exact: true }).getAttribute("aria-describedby");
    check(!!noteId && (described || "").split(" ").includes(noteId), "这一条用 aria-describedby 连在命令一栏上");
    await both(page, "65r3-3-mcp-dialog", async (p) => { await note.scrollIntoViewIfNeeded(); await pause(p, 200); });
    await page.keyboard.press("Escape");
    await pause(page, 600);

    // 4. A new command connection: the example is an installed program; npx or uvx typed brings the note.
    await page.getByTestId("mcp-add").click();
    await pause(page, 600);
    await page.getByRole("radio", { name: "本地命令" }).or(page.getByRole("tab", { name: "本地命令" })).or(page.getByText("本地命令", { exact: true })).first().click();
    await pause(page, 500);
    const command = page.getByLabel("命令", { exact: true });
    check((await command.getAttribute("placeholder")) === "node", "命令一栏的示例是 node，不是 npx");
    const args = await page.getByLabel("参数", { exact: true }).getAttribute("placeholder");
    check(/\/work\/mcp\/filesystem\/dist\/index\.js/.test(args || ""), "参数的示例是装好的脚本的完整路径");
    check(!(await visible(page.getByTestId("mcp-command-downloads"))), "没填命令时没有那一条");
    await command.fill("uvx");
    await until("填了 uvx 就出现那一条", () => visible(page.getByTestId("mcp-command-downloads")), 4000);
    check(/uvx 每次启动都要联网下载/.test(await textIn(page.getByTestId("mcp-command-downloads"))), "那一条说的是 uvx");
    await command.fill("/opt/mcp/bin/github-mcp-server");
    await pause(page, 400);
    check(!(await visible(page.getByTestId("mcp-command-downloads"))), "填了装好的程序的完整路径，那一条就没了");
  } catch (error) {
    check(false, clean(String(error).split("\n")[0]));
    for (const context of browser.contexts()) {
      for (const p of context.pages()) await p.screenshot({ path: path.join(shots, `65r3-failed-${Date.now()}.png`) }).catch(() => {});
    }
  } finally {
    await browser.close();
  }
  console.log(failed ? `${failed} check(s) failed` : "all checks passed");
  process.exit(failed ? 1 : 0);
})();
