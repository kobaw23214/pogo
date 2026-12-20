// A 200-turn conversation scrolls at no less than a set frame rate (goal 3).
// The conversation is made with seed-long.cjs --fast (two real turns copied in
// the transcript file while the back end is stopped for a moment), so this
// group restarts the back end and runs after the others.
const { seed } = require("../seed-long.cjs");
const { measure, drawn, summary } = require("../scroll-fps.cjs");

// The floor, in frames per second; E2E_MIN_FPS changes it. On a busy machine
// one headless run is noisy: 40 leaves room under the 54–59 measured on
// 2026-11-13 with the turn rail kept out of the transcript (a8cbbaa4).
const MIN_FPS = Number(process.env.E2E_MIN_FPS || 40);

module.exports = [{
  name: "long-scroll", timeout: 150000, serial: true,
  title: `200 轮的长会话：打开、从底滚到顶再回来，帧率不低于 ${MIN_FPS}；轨道跳到早先的问题、回到底部都落得准`,
  async run(t) {
    const { page, inst } = t;
    const record = await seed(inst.base, inst.work, { turns: 200, stepsEvery: 20, fast: true });
    t.sessions.add(record.session);
    t.metric("seedSeconds", record.seconds);
    t.check(record.messages >= 400, `预置出 200 轮（${record.messages} 条消息，用了 ${record.seconds} 秒）`);
    const opened = Date.now();
    await page.goto(record.url, { waitUntil: "load" });
    const height = await drawn(page);
    t.metric("openMs", Date.now() - opened);
    t.check(height > 20000, `200 轮都画出来了（页面高 ${height} 像素）`);
    const result = await measure(page, { cpu: 1, rounds: 1 });
    for (const key of ["fps", "framesOver50ms", "longTasks", "longTaskMs"]) t.metric(key, result[key]);
    t.metric("frameMedianMs", result.frameMs.median);
    t.metric("frameP95Ms", result.frameMs.p95);
    t.metric("domNodes", result.dom.nodes);
    t.metric("domNodesInConversation", result.dom.inConversation);
    t.note(summary(result));
    t.check(result.reachedTop && result.reachedBottom, "滚轮从底滚到了顶，又滚回了底");
    t.check(result.fps >= MIN_FPS, `滚动帧率不低于 ${MIN_FPS}（${result.fps} 帧/秒）`);

    // Jumping inside it (conv-shell): a turn off screen is not drawn and has a
    // guessed height until it comes near, which is what a jump can trip over.
    t.step("轮次轨道跳到第 1、100、190 问，再回到底部");
    const scroller = page.locator("[data-e2e-scroller]");
    const askTop = (n) => page.evaluate((n) => { const box = document.querySelector("[data-e2e-scroller]"); const a = box.querySelectorAll(".ask")[n - 1]; return a ? Math.round(a.getBoundingClientRect().top - box.getBoundingClientRect().top) : null; }, n);
    const rail = page.getByTestId("turn-rail");
    for (const n of [1, 100, 190]) {
      if (!(await page.getByTestId("turn-rail-list").isVisible().catch(() => false))) await rail.click();
      await page.locator(`[data-rail-row="${n - 1}"]`).click();
      const top = await t.until(`跳到第 ${n} 问`, async () => { const v = await askTop(n); return v !== null && v >= -2 && v <= 120 ? v : null; }, 6000).catch(() => null);
      t.check(top !== null, `轨道跳到第 ${n} 问，它在视口顶部（离顶 ${top ?? await askTop(n)} 像素）`);
    }
    await page.getByRole("button", { name: /回到底部/ }).click();
    const gap = await t.until("回到最底下", async () => { const g = await scroller.evaluate((el) => Math.round(el.scrollHeight - el.clientHeight - el.scrollTop)); return g <= 2 ? String(g) : null; }, 6000).catch(() => null);
    t.check(gap !== null, `“回到底部”落在最底下（离底 ${gap ?? await scroller.evaluate((el) => Math.round(el.scrollHeight - el.clientHeight - el.scrollTop))} 像素）`);
  },
}];
