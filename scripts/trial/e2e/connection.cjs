// The connection to the server (board 17, rule 17 of the SOTA programme): a
// healthy conversation shows no reconnect, retry or error bar at all; when
// the back end goes away the thin bar says so, and when it is back the bar
// says that and goes. The back end is really stopped and started again
// (backend.sh), so this group runs last.
const path = require("path");
const { execFileSync } = require("child_process");
const { sleep, L, composer, visible, mainText, openChat, freshSession, send, idle } = require("./page.cjs");

const BACKEND = path.resolve(__dirname, "..", "backend.sh");
const backend = (inst, what) => execFileSync(BACKEND, [String(inst.base), inst.work, what], { encoding: "utf8", stdio: ["ignore", "pipe", "pipe"] });
const backendUp = async (inst) => { try { return (await fetch(`${inst.app}/api/manage/agents`, { headers: { Authorization: `Bearer ${inst.token}` } })).ok; } catch { return false; } };

/**
 * Records every bar that shows up from now on: the connection bar with its
 * state, the retry line, the card of an unfinished turn, and any alert in
 * the middle column, each once, with when it appeared.
 */
async function watchBars(page) {
  await page.evaluate(() => {
    window.__e2eBars = [];
    const t0 = performance.now();
    const look = () => {
      const found = [
        ...document.querySelectorAll('[data-testid="connection-bar"], [data-testid="run-retry"], [data-testid="run-failed"]'),
        ...document.querySelectorAll("main [role=alert]"),
      ];
      for (const el of found) {
        const r = el.getBoundingClientRect();
        if (r.width < 2 || r.height < 2) continue;
        const kind = el.getAttribute("data-testid") || "alert";
        const what = `${kind}${el.getAttribute("data-state") ? ":" + el.getAttribute("data-state") : ""} ${el.innerText.replace(/\s+/g, " ").trim().slice(0, 40)}`;
        if (!window.__e2eBars.some((b) => b.what === what)) window.__e2eBars.push({ what, at: Math.round(performance.now() - t0) });
      }
    };
    look();
    if (window.__e2eBarWatch) window.__e2eBarWatch.disconnect();
    window.__e2eBarWatch = new MutationObserver(look);
    window.__e2eBarWatch.observe(document.documentElement, { subtree: true, childList: true, attributes: true, characterData: true });
  });
}
const bars = (page) => page.evaluate(() => window.__e2eBars || []);
const barState = (page) => page.evaluate(() => { const b = document.querySelector('[data-testid="connection-bar"]'); return b ? b.getAttribute("data-state") || "shown" : null; });

module.exports = [{
  name: "connection", timeout: 120000, serial: true,
  title: "健康的会话里没有断线、重试、出错的提示条；后端断开时出现，恢复后消失",
  async run(t) {
    const { page, inst } = t;
    t.after(async () => { if (!(await backendUp(inst))) backend(inst, "start"); });
    t.step("健康的会话");
    // Watch from the moment the page is up, through the switch to 会话 (rule 17), one turn and five quiet seconds.
    await page.goto(inst.chat, { waitUntil: "load" });
    await t.until("输入框出现", async () => (await composer(page)).isVisible(), 20000);
    await watchBars(page);
    await openChat(t, page.url());
    await watchBars(page);
    await freshSession(t);
    await send(t, "你好");
    await idle(t);
    await t.until("回答出现", async () => /想从哪里开始/.test(await mainText(page)), 10000);
    await sleep(5000);
    const healthy = await bars(page);
    t.metric("barsInHealthySession", healthy.length);
    t.check(healthy.length === 0, `健康的会话里，一轮对话加 5 秒内没有任何提示条${healthy.length ? "（出现了：" + healthy.map((b) => `${b.what} @${b.at}ms`).join("；") + "）" : ""}`);

    t.step("后端断开");
    await watchBars(page);
    backend(inst, "stop");
    const down = await t.until("提示条说连接断开", async () => (await barState(page)) === "reconnecting", 15000).catch(() => false);
    t.check(!!down, "后端断开后，对话上方出现“连接断开，正在重连”");
    if (down) t.check(/连接断开/.test(await page.getByTestId("connection-bar").innerText()), "提示条写着“连接断开，正在重连”");
    t.check(/想从哪里开始/.test(await mainText(page)), "断开时对话照常看得见，没有被整页遮住");

    t.step("后端恢复");
    backend(inst, "start");
    const gone = await t.until("提示条消失", async () => (await barState(page)) === null, 30000).catch(() => false);
    t.check(!!gone, "后端恢复后，提示条在 30 秒内消失");
    const seen = (await bars(page)).map((b) => b.what);
    t.check(seen.some((w) => /connection-bar:back/.test(w)), `恢复时说了“已重新连接”（这段时间出现过：${seen.join("；") || "无"}）`);
    t.step("恢复后再说一句");
    await send(t, "你好");
    await idle(t);
    t.check((((await mainText(page)).match(/想从哪里开始/g)) || []).length >= 2, "恢复后能接着对话");
  },
}];
