// An MCP server asking the person something in the middle of a call
// (web/mcp_elicit.go, ElicitationCard.vue): a form on the question card, a
// link to open and come back from, a form asking for a secret that Pogo
// declines on the person's behalf, and a run nobody can answer.
// A legacy server's form on a connection shared by accounts is cancelled
// without a question card.
//
// The server is the trial's fake (fakemcp/, built by up.sh): each case starts
// it, adds it to mcp.json through the page's own API, and puts both back when
// it ends — so the cases run one at a time (serial). The scripted model calls its tools on "演示表单", "演示链接" and
// "演示要密钥", and once the result is in says its first line ("那一步结束了。…").
const fs = require("fs");
const path = require("path");
const net = require("net");
const { isDeepStrictEqual } = require("util");
const { spawn, execFileSync } = require("child_process");
const { sleep, L, composer, visible, mainText, openChat, freshSession, send, idle, api, tempAgent } = require("./page.cjs");
const lib = require("../lib.cjs");

const SERVER = "demoforms";

function portOpen(port) {
  return new Promise((resolve) => {
    const s = net.connect(port, "127.0.0.1");
    s.once("connect", () => { s.destroy(); resolve(true); });
    s.once("error", () => resolve(false));
  });
}

/** Starts the fake server and adds it to the instance; both undone when the case ends. */
async function withDemoServer(t, inst = t.inst, stateful = false) {
  const bin = path.join(inst.work, "fakemcp");
  if (!fs.existsSync(bin)) t.must(false, `没有 ${bin}：up.sh 会把假 MCP 服务编出来，这个实例是旧的 up.sh 起的`);
  const port = Number(inst.base) + 4;
  const listening = await portOpen(port);
  if (stateful) t.must(!listening, `127.0.0.1:${port} 空着，新起 -stateful 的假服务（被占用时，那里可能是无状态的 fakemcp）`);
  if (!listening) {
    const child = spawn(bin, ["-listen", `127.0.0.1:${port}`, ...(stateful ? ["-stateful"] : [])], { stdio: "ignore" });
    t.after(() => child.kill());
    await t.until("假 MCP 服务起来", () => portOpen(port), 10000);
  }
  const before = (await api(inst, "GET", "/api/mcp")).config || {};
  t.after(() => api(inst, "PUT", "/api/mcp", before).catch(() => {}));
  await api(inst, "PUT", "/api/mcp", { ...before, servers: { ...(before.servers || {}), [SERVER]: { url: `http://127.0.0.1:${port}/mcp`, trust: true } } });
  await connected(t, inst);
  return port;
}

async function connected(t, inst = t.inst) {
  await t.until("假 MCP 服务连上", async () => {
    const view = await api(inst, "GET", "/api/mcp");
    return (view.status || []).some((s) => s.name === SERVER && s.state === "connected");
  }, 20000);
}

const card = (page) => page.getByTestId("mcp-elicit");

/** What the conversation keeps of the call's requests (MCPDetails.elicitations), from the server's copy. */
async function elicitations(t, sid) {
  const answer = await api(t.inst, "GET", `/api/sessions/${encodeURIComponent(sid)}`);
  const results = Object.values((answer.snapshot || answer).results || {});
  const found = results.flatMap((r) => (r && r.details && r.details.elicitations) || []);
  if (!found.length) t.note(`会话接口里的工具结果：${results.length} 个（${results.map((r) => `${r.name}:${Object.keys(r.details || {}).join("/")}`).join("；").slice(0, 300)}）`);
  return found;
}

/** Opens the run's steps and the call's card, and reads its request lines. */
async function notesOnPage(t) {
  const { page } = t;
  // The run's steps fold into one line once it ends ("已工作 N 秒"), and each step
  // into one row: open both — after the fold, which closes whatever was
  // opened before it (the group stays open while the run goes, so a head
  // that is still open says the fold has not come yet).
  const head = L.processLine(page);
  const folded = async () => (await visible(head)) && (await head.getAttribute("aria-expanded")) === "false";
  await t.until("这一轮的步骤收成一行", folded, 6000).catch(() => {});
  if (await folded()) await head.click();
  const call = L.main(page).locator("[data-call-id]").last();
  await t.until("那一步出现", () => visible(call), 4000).catch(() => {});
  const notes = call.getByTestId("mcp-elicit-notes");
  if (!(await visible(notes))) {
    const row = call.locator("button[aria-expanded][aria-controls]").first();
    if (await visible(row) && (await row.getAttribute("aria-expanded")) === "false") await row.click();
  }
  // Read the lines only once they are on screen: a folded row keeps them in
  // the page (v-show), where innerText still finds them.
  return t.until("那一次调用的卡片上有请求的记录", async () => {
    if (!(await visible(notes))) return null;
    const lines = await notes.allInnerTexts().catch(() => []);
    return lines.length ? lines.join(" | ") : null;
  }, 6000).catch(() => "");
}

async function answered(t, pattern, label) {
  await idle(t);
  await t.until(label, async () => pattern.test(await mainText(t.page)), 10000);
}

module.exports = [
  {
    name: "mcp-shared-legacy", group: "mcp", timeout: 90000, serial: true, noSignIn: true,
    title: "旧协议服务在多账号共用的连接上要填表：不出卡，服务收到 cancel，调用里记下分不清给谁而取消",
    skip(inst, run) {
      if (!lib.accounts || lib.instance.length < 3) return "没有账号模式的试用脚本（lib.accounts、lib.instance 的账号参数），这条用例需要至少两个账号。";
      // The main instance itself may have been started with --accounts.
      if (!run.accounts && lib.accounts(inst.work).length >= 2) run.accounts = { base: inst.base, work: inst.work };
      const where = run.accounts;
      if (!where) return "没有账号模式的实例：用 e2e.sh 跑会自动起一个，或者加 --accounts <端口基数>:<工作目录>（那个实例要用 up.sh … --accounts alice,bob 起）。";
      if (lib.accounts(where.work).length < 2) return `${where.work} 不是用 --accounts 起的实例（要两个账号）。`;
      return null;
    },
    async run(t) {
      const { base, work } = t.accounts;
      const admin = { ...lib.instance(base, work), base };
      const person = lib.instance(base, work, lib.accounts(work)[0]);
      await withDemoServer(t, admin, true);
      const page = await t.newPage({ token: person.token, app: person.app });
      const who = { ...t, page, inst: person, sessions: new Set() };
      // The sample Agent belongs to the administrator; the person needs one of
      // their own, with the fake server picked: a new Agent starts with none.
      const agent = await tempAgent(who, { name: "MCP 共享旧协议", mcp_servers: [SERVER] });
      who.inst = { ...person, agentId: agent.id, chat: `${person.app}/manage/agents/${agent.id}/chat` };
      t.after(async () => {
        for (const sid of who.sessions) {
          await api(person, "POST", `/api/sessions/${encodeURIComponent(sid)}/control`, { action: "cancel" }).catch(() => {});
          await api(person, "DELETE", `/api/sessions/${encodeURIComponent(sid)}`).catch(() => {});
        }
      });
      await openChat(who);
      await freshSession(who);
      // Observe before sending so a card removed before the run ends is still recorded.
      await page.evaluate(() => {
        const selector = '[data-testid="mcp-elicit"]';
        const hasCard = (node) => node instanceof Element && (node.matches(selector) || node.querySelector(selector));
        window.__e2eMcpElicitShown = !!document.querySelector(selector);
        new MutationObserver((changes) => {
          if (document.querySelector(selector) || changes.some((change) => [...change.addedNodes, ...change.removedNodes].some(hasCard))) window.__e2eMcpElicitShown = true;
        }).observe(document.body, { childList: true, subtree: true });
      });
      const sid = await send(who, "演示表单");
      await answered(who, /服务收到：取消了，这次没有填/, "服务收到取消");
      t.check(true, "旧协议服务收到 cancel");
      const records = await elicitations(who, sid);
      t.check(isDeepStrictEqual(records, [{ mode: "form", outcome: "shared" }]), `只记下一次表单因共用连接而取消，没有 fields 和 host（${JSON.stringify(records)}）`);
      const notes = await notesOnPage(who);
      t.check(notes.trim() === "demoforms 发来一张表：这条连接由几个账号共用，分不清是给谁的，已取消", `调用的卡片上写明（${notes || "没找到"}）`);
      t.check(!(await page.evaluate(() => window.__e2eMcpElicitShown)), "共用连接上的旧协议表单从未出现在页面上");
      await sleep(400); // the row finishes opening before the picture
      await t.shot("shared-legacy", page);
    },
  },
  {
    name: "mcp-form", group: "mcp", timeout: 120000, serial: true,
    title: "MCP 服务中途要填表：提问卡上一张表，键盘过去、先挡住空着的必填项、填好提交，服务收到，模型拿不到填的内容以外的东西",
    async run(t) {
      const { page } = t;
      await withDemoServer(t);
      await openChat(t);
      await freshSession(t);
      const sid = await send(t, "演示表单");
      t.step("表单出现");
      await t.until("表单卡出现", () => visible(card(page)), 25000);
      const text = (await card(page).innerText()).replace(/\s+/g, " ");
      t.check(new RegExp(`${SERVER} 请你填写`).test(text), `卡上写明是哪个服务在要（“${text.slice(0, 40)}…”）`);
      t.check(/MCP 服务 · 127\.0\.0\.1:\d+/.test(text), "卡上写着服务在哪");
      t.check(/你填的内容只发给这个服务/.test(text), "卡上说填的内容只发给这个服务");
      t.check(/姓名\s*必填/.test(text) && /小组\s*必填/.test(text), "必填项标着“必填”");
      t.check(await card(page).getByLabel("熟练程度").inputValue() === "3", "默认值预先填好（熟练程度 3）");
      t.check(await card(page).getByRole("radio", { name: "是" }).isChecked(), "布尔项的默认值选好了（有更新时通知我：是）");
      t.check(await card(page).getByRole("radiogroup", { name: /小组/ }).count() === 1 || await card(page).getByText("界面", { exact: true }).isVisible(), "三个选项的单选画成行");
      await t.shot("form");

      t.step("从输入框 Shift+Tab 到表上");
      await (await composer(page)).focus();
      await page.keyboard.press("Shift+Tab");
      const focused = await page.evaluate(() => {
        const el = document.activeElement;
        return { inCard: !!el?.closest('[data-testid="mcp-elicit"]'), tag: el?.tagName, text: (el?.textContent || "").trim().slice(0, 30) };
      });
      t.check(focused.inCard && focused.tag === "H3", `Shift+Tab 从输入框到了卡的标题上（${focused.tag}：${focused.text}）`);

      t.step("空着必填项提交");
      await page.getByTestId("mcp-elicit-submit").click();
      await t.until("说哪几项要改", async () => /有 2 项要改/.test(await card(page).innerText()), 4000)
        .then(() => t.check(true, "空着两项必填就提交：卡上说“有 2 项要改”"), () => t.check(false, "空着两项必填就提交：卡上说“有 2 项要改”"));
      const invalid = await card(page).locator('[aria-invalid="true"]').count();
      t.check(invalid >= 2, `要改的两项标成 aria-invalid（${invalid} 个）`);
      const onFirst = await page.evaluate(() => document.activeElement?.id || "");
      t.check(/-name$/.test(onFirst), `焦点到了第一项要改的“姓名”上（${onFirst}）`);

      t.step("填好提交");
      await card(page).getByLabel("姓名").fill("Ada Lovelace");
      await card(page).getByLabel("邮箱").fill("ada@example.com");
      await card(page).getByText("界面", { exact: true }).click();
      await card(page).getByText("安全", { exact: true }).click();
      await page.getByTestId("mcp-elicit-submit").click();
      await answered(t, /服务收到：email="ada@example\.com"，level=3，name="Ada Lovelace"，notify=true，team="ui"，topics=\["safety"\]/, "服务收到填的内容");
      t.check(!(await visible(card(page))), "提交以后卡收起");
      const records = await elicitations(t, sid);
      t.check(records.length === 1 && records[0].mode === "form" && records[0].outcome === "accepted" && (records[0].fields || []).includes("姓名"),
        `这次调用记下了问了什么、怎么结束的（${JSON.stringify(records)}）`);
      t.check(!JSON.stringify(records).includes("Ada"), "记录里没有填的内容");
      const notes = await notesOnPage(t);
      t.check(/demoforms 请你填写（.*姓名.*）：已提交/.test(notes), `调用的卡片上写着“请你填写（…）：已提交”（${notes || "没找到"}）`);
      await t.shot("form-done");
    },
  },
  {
    name: "mcp-form-decline", group: "mcp", timeout: 90000, serial: true,
    title: "表单可以拒绝，也可以用 Esc 先不填（取消），服务分别收到 decline 和 cancel",
    async run(t) {
      const { page } = t;
      await withDemoServer(t);
      await openChat(t);
      await freshSession(t);
      await send(t, "演示表单");
      await t.until("表单卡出现", () => visible(card(page)), 25000);
      await page.getByTestId("mcp-elicit-decline").click();
      await answered(t, /服务收到：你拒绝了/, "服务收到拒绝");
      t.check(true, "点“拒绝”，服务收到 decline");

      await send(t, "演示表单");
      await t.until("表单卡又出现", () => visible(card(page)), 25000);
      await (await composer(page)).focus();
      await page.keyboard.press("Shift+Tab");
      await page.keyboard.press("Escape");
      await answered(t, /服务收到：取消了，这次没有填/, "服务收到取消");
      t.check(true, "在卡上按 Esc，服务收到 cancel");
    },
  },
  {
    name: "mcp-secret", group: "mcp", timeout: 90000, serial: true,
    title: "服务在表单里要 API 密钥：不出卡，Pogo 替用户拒绝，对话里写明为什么",
    async run(t) {
      const { page } = t;
      await withDemoServer(t);
      await openChat(t);
      await freshSession(t);
      const sid = await send(t, "演示要密钥");
      let shown = false;
      const watch = (async () => { const end = Date.now() + 15000; while (Date.now() < end && !shown) { shown = await visible(card(page)); await sleep(100); } })();
      await answered(t, /服务收到：你拒绝了/, "服务收到拒绝");
      await watch;
      t.check(!shown, "要密钥的表单没有出现在页面上");
      const records = await elicitations(t, sid);
      t.check(records.length === 1 && records[0].outcome === "refused_secret" && (records[0].fields || []).includes("API 密钥"), `记下了是 Pogo 替你拒绝的（${JSON.stringify(records)}）`);
      const notes = await notesOnPage(t);
      t.check(/它要的是密码一类的信息，Pogo 替你拒绝了/.test(notes), `调用的卡片上写明为什么（${notes || "没找到"}）`);
      await t.shot("secret");
    },
  },
  {
    name: "mcp-link", group: "mcp", timeout: 90000, serial: true,
    title: "服务请你打开一个链接：完整地址、域名加重、警告；先打开才能点“我做完了”，新标签页里那一页看不到 Pogo",
    async run(t) {
      const { page } = t;
      const port = await withDemoServer(t);
      await openChat(t);
      await freshSession(t);
      await send(t, "演示链接");
      await t.until("链接卡出现", () => visible(card(page)), 25000);
      const url = await page.getByTestId("mcp-elicit-url").innerText();
      t.check(url.startsWith(`http://127.0.0.1:${port}/link/`), `完整显示要打开的地址（${url.replace(/[a-f0-9]{16}$/, "…")}）`);
      t.check(await page.getByTestId("mcp-elicit-url").locator("strong").innerText() === "127.0.0.1", "地址里的主机加重");
      const warnings = await page.getByTestId("mcp-elicit-warnings").innerText();
      t.check(/IP 地址/.test(warnings) && /没有加密/.test(warnings), `说出值得多看一眼的地方（${warnings.replace(/\s+/g, " ")}）`);
      t.check(await page.getByTestId("mcp-elicit-url").locator("a").count() === 0, "地址不是可点的链接");
      t.check(await page.getByTestId("mcp-elicit-done").isDisabled(), "没打开之前“我做完了”点不了");
      await t.shot("link");
      const [tab] = await Promise.all([page.context().waitForEvent("page"), page.getByTestId("mcp-elicit-open").click()]);
      await tab.waitForLoadState().catch(() => {});
      t.check(await tab.getByTestId("fake-page-done").isVisible().catch(() => false), "点“打开链接”在新标签页里打开那一页");
      t.check(await tab.evaluate(() => window.opener === null).catch(() => false), "新标签页拿不到 Pogo 这一页（window.opener 是 null）");
      await tab.close();
      t.check(!(await page.getByTestId("mcp-elicit-done").isDisabled()), "打开以后“我做完了”可以点了");
      await page.getByTestId("mcp-elicit-done").click();
      await answered(t, /服务收到：外部页面那一步已经完成/, "服务确认那一步完成了");
      t.check(true, "点“我做完了”，服务收到 accept 并确认那一页打开过");
    },
  },
  {
    name: "mcp-unattended", group: "mcp", timeout: 120000, serial: true,
    title: "没人能填的运行（-unattended）：不出卡，立即取消，对话里写明",
    async run(t) {
      const { page, inst } = t;
      await withDemoServer(t);
      const flags = path.join(inst.work, "backend-flags");
      const backend = path.join(__dirname, "..", "backend.sh");
      const restart = async () => {
        execFileSync(backend, [String(inst.base), inst.work, "restart"], { stdio: "ignore" });
        await t.until("后端重新起来", async () => portOpen(Number(inst.base) + 2), 20000);
        await connected(t);
      };
      t.after(async () => { if (fs.existsSync(flags)) { fs.rmSync(flags, { force: true }); execFileSync(backend, [String(inst.base), inst.work, "restart"], { stdio: "ignore" }); } });
      fs.writeFileSync(flags, "-unattended\n");
      await restart();
      await openChat(t);
      await freshSession(t);
      const sid = await send(t, "演示表单");
      let shown = false;
      const watch = (async () => { const end = Date.now() + 15000; while (Date.now() < end && !shown) { shown = await visible(card(page)); await sleep(100); } })();
      await answered(t, /服务收到：取消了，这次没有填/, "服务收到取消");
      await watch;
      t.check(!shown, "没人能填的运行里不出表单");
      const records = await elicitations(t, sid);
      t.check(records.length === 1 && records[0].outcome === "no_one", `记下了是没人能填（${JSON.stringify(records)}）`);
      const notes = await notesOnPage(t);
      t.check(/这次运行没人能填，已取消/.test(notes), `调用的卡片上写明（${notes || "没找到"}）`);
    },
  },
  {
    name: "mcp-form-390", group: "mcp", timeout: 90000, serial: true, optional: true,
    title: "手机宽度（390）、暗色皮肤（Graphite）：表单卡整个在窗口里，没有横向滚动，填得进去",
    viewport: { width: 390, height: 844 },
    init: { fn: ([k, v]) => { try { localStorage.setItem(k, v); } catch { /* private mode */ } }, arg: ["pogo:theme", "graphite"] },
    async run(t) {
      const { page } = t;
      await withDemoServer(t);
      await openChat(t);
      await freshSession(t);
      await send(t, "演示表单");
      await t.until("表单卡出现", () => visible(card(page)), 25000);
      await sleep(600);
      await t.shot("form-390");
      const box = await card(page).boundingBox();
      const wide = await page.evaluate(() => document.documentElement.scrollWidth - innerWidth);
      t.check(box && box.x >= 0 && box.x + box.width <= 390 + 0.5, `表单卡整个在窗口里（${box ? Math.round(box.x) + "–" + Math.round(box.x + box.width) : "?"}）`);
      t.check(wide <= 0, `没有横向滚动（多出 ${wide}px）`);
      await card(page).getByLabel("姓名").fill("Ada");
      await card(page).getByText("内核", { exact: true }).click();
      await page.getByTestId("mcp-elicit-submit").click();
      await answered(t, /服务收到：.*name="Ada"/, "服务收到填的内容");
      t.check(true, "在 390 宽、暗色皮肤下填完提交");
    },
  },
  {
    name: "mcp-form-en", group: "mcp", timeout: 90000, serial: true,
    title: "英文界面：表单卡说英文",
    init: { fn: ([k, v]) => { try { localStorage.setItem(k, v); } catch { /* private mode */ } }, arg: ["pogo-locale", "en"] },
    locale: "en-US",
    async run(t) {
      const { page } = t;
      await withDemoServer(t);
      await openChat(t);
      await freshSession(t);
      await send(t, "演示表单");
      await t.until("表单卡出现", () => visible(card(page)), 25000);
      const text = (await card(page).innerText()).replace(/\s+/g, " ");
      t.check(/demoforms asks you to fill this in/.test(text) && /Required/.test(text) && /Decline/.test(text) && /Submit/.test(text), `卡上的字是英文（${text.slice(0, 60)}…）`);
      await page.getByTestId("mcp-elicit-cancel").click();
      await answered(t, /服务收到：取消了/, "服务收到取消");
    },
  },
];
