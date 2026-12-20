// Walkthrough 6, 7, 26–31, 32 (the assistant's half), 33: the Agent's assistant and "我的助理", as alice.
const { P, open, sleep, focusInfo, tabTo, sideways, nameless, finish, walk } = require("./kit.cjs");
const state = require("./kit.cjs").state();
const { visible, L } = P;
const only = process.argv[2] ? process.argv[2].split(",") : null;
const want = (k) => !only || only.includes(k);

async function assistantPage(prefix, opts = {}) {
  const t = await open(prefix, { url: state.chat, ...opts });
  const sw = t.page.locator('[data-testid="assistant-mode-switch"]');
  await t.until("页面打开", () => visible(sw), 15000).catch(() => {});
  if ((await sw.getAttribute("data-mode").catch(() => "")) !== "assistant") {
    const b = sw.locator('button[data-mode="assistant"]');
    if (await visible(b)) await b.click(); else {
      // Phone: the switch is behind the title's menu.
      const title = t.page.locator(".phone-title").first();
      if (await visible(title)) { await title.click(); await t.page.getByRole("menuitemradio", { name: "助理" }).first().click().catch(() => {}); }
    }
    await sleep(1200);
  }
  return t;
}

async function agentAssistant(t) {
  const { page } = t;
  const box = page.getByRole("region", { name: "输入框" });
  const approvals = page.locator('[data-testid="assistant-approvals"]');
  const peek = page.locator('[data-testid="assistant-peek"]');
  const cards = () => page.getByRole("heading", { name: /^要运行这条命令吗/ }).locator("visible=true").count();
  t.step("交代一件事（清单 27、28、29）");
  await P.send(t, "帮我评估一下这个工作区");
  await t.until("会话的确认出现在输入框上方", () => visible(approvals), 40000);
  await sleep(1500);
  const gap = await page.evaluate(() => { const el = document.querySelector("main .conversation"); return el ? Math.round(el.scrollHeight - el.scrollTop - el.clientHeight) : null; });
  const pill = await visible(page.getByTestId("jump-bottom"));
  t.check(gap !== null && gap < 80 && !pill, `交办卡和确认卡出来时还在底部（离底部 ${gap}px，回到底部${pill ? "显示" : "不显示"}）`);
  await t.shot("01-handoff-and-gate", true);
  const text = (await P.mainText(page)).replace(/\s+/g, " ");
  t.check(!/工作项|\bstart\b/.test(text), "没有露出“工作项 start”");
  const hint = (await box.locator('[data-testid="composer-hint"]').innerText().catch(() => "")).replace(/\s+/g, " ");
  t.check(/Enter 允许/.test(hint) && /Esc 拒绝/.test(hint), `提示行：“${hint}”`);
  // The step, in the folded process.
  for (let i = 0; i < 4; i += 1) { const lines = L.main(page).locator("button[aria-expanded=false]").filter({ hasText: /已工作|已完成 \d+ 步/ }); if (await lines.count()) await lines.first().click().catch(() => {}); await sleep(300); }
  const steps = (await L.main(page).innerText()).split("\n").filter((l) => /交给会话|给会话带话|结束交办|查看交办/.test(l));
  t.check(steps.some((l) => /交给会话/.test(l)), `过程里派活那一步：${steps.slice(0, 3).join(" ｜ ")}`);
  await t.shot("02-handoff-step");

  t.step("点开在等确认的会话（清单 7、30、31）");
  await t.click(L.main(page).getByRole("button", { name: /^打开会话/ }).last());
  await t.until("右侧打开会话", () => visible(peek), 8000);
  await sleep(1200);
  t.check((await cards()) === 1, `右侧开着时确认卡只有一张（${await cards()} 张）`);
  const beside = (await box.locator('[data-testid="composer-hint"]').innerText().catch(() => "")).replace(/\s+/g, " ");
  t.check(/^发给助理/.test(beside), `大输入框提示行：“${beside.slice(0, 50)}”`);
  const peekText = (await peek.innerText()).replace(/\s+/g, " ");
  const notify = (peekText.match(/[^。]{0,10}(通知)[^。]{0,40}/g) || []).join(" ｜ ");
  t.check(!/有事需要你时发系统通知[\s\S]*浏览器已拒绝通知/.test(peekText), `浏览器不允许通知时，右侧底部：${notify || "（没有通知那一行）"}`);
  await t.shot("03-peek-waiting", true);
  const f = await focusInfo(page);
  t.note(`点开会话后焦点在：${f.name || f.tag}`);
  await peek.locator('[data-testid="assistant-peek-back"]').click();
  await t.until("确认卡回到输入框上方", () => visible(approvals), 5000).catch(() => {});

  t.step("空输入框里回车就是允许（清单 28）");
  const composer = page.getByRole("region", { name: "输入框" }).locator("textarea").first();
  await composer.click();
  await sleep(600);
  await t.press("Enter");
  await t.until("确认卡消失", async () => !(await visible(approvals)), 8000)
    .then(() => t.check(true, "回车就是允许"), () => t.check(false, "回车就是允许"));
  await t.until("会话做完", async () => /会话做完了/.test(await P.columnText(page)), 60000, 500).catch(() => t.check(false, "60 秒内没有“会话做完了”"));
  await t.shot("04-handoff-done");

  t.step("点开做完的会话，停在最新处（清单 6）");
  await t.click(L.main(page).getByRole("button", { name: /^打开会话/ }).last());
  await t.until("右侧打开会话", () => visible(peek), 8000);
  await sleep(1500);
  const at = await page.evaluate(() => { const el = document.querySelector('[data-testid="assistant-peek"] [data-testid="task-session-body"]'); return el ? { top: Math.round(el.scrollTop), max: el.scrollHeight - el.clientHeight } : null; });
  t.check(!!at && at.max - at.top <= 2, `停在最新处（${JSON.stringify(at)}）`);
  await t.shot("05-peek-latest");

  t.step("会话列表里，助理派的会话带记号（清单 32 另一半）");
  await page.locator('[data-testid="assistant-mode-switch"] button[data-mode="session"]').click().catch(() => {});
  await sleep(1500);
  const rows = await page.locator("aside").first().evaluate((el) => [...el.querySelectorAll("[title], [aria-label], svg, a, button")].map((x) => (x.getAttribute("title") || x.getAttribute("aria-label") || "")).filter((s) => /派的/.test(s)).slice(0, 4)).catch(() => []);
  t.check(rows.length > 0, `侧栏里有“助理派的”记号：${rows.join(" ｜ ")}`);
  await t.shot("06-delegated-row", page.locator("aside").first());
  // Leave the page in session mode as the other walks expect.
}

async function superAssistant(t) {
  const { page } = t;
  t.step("我的助理派活之后，顶栏马上有标签（清单 26）");
  await page.goto(`${t.inst.app}/manage`, { waitUntil: "load" }); await sleep(800);
  await t.click(page.getByRole("button", { name: "我的助理" }).first());
  await sleep(1500);
  await t.shot("07-super-empty", true);
  const box = await P.composer(page);
  await box.click();
  await box.fill("让日常助手帮我评估一下这个工作区");
  const t0 = Date.now();
  await t.press("Enter");
  let seen = null;
  for (let i = 0; i < 60; i += 1) {
    const head = await page.locator("header, main").first().innerText().catch(() => "");
    const m = head.match(/(\d+ ?件[^\n]{0,12}|在跑[^\n]{0,10}|等你确认|进行中[^\n]{0,8}|交给[^\n]{0,16})/);
    if (m) { seen = { text: m[0], ms: Date.now() - t0 }; break; }
    await sleep(250);
  }
  t.check(!!seen, `顶栏的交办标签：${seen ? `“${seen.text}”，发出后 ${(seen.ms / 1000).toFixed(1)} 秒` : "15 秒内没看到"}`);
  await sleep(1500);
  await t.shot("08-super-handed-off", true);
}

async function english(t) {
  const { page } = t;
  t.step("英文界面里的“我的助理”（清单 33）");
  await page.goto(`${t.inst.app}/manage`, { waitUntil: "load" }); await sleep(1000);
  await t.click(page.getByRole("button", { name: /My assistant|我的助理/ }).first());
  await sleep(1800);
  const main = (await page.getByRole("main").innerText().catch(() => "")).replace(/\s+/g, " ");
  const head = (await page.locator("h1, h2").first().innerText().catch(() => "")).trim();
  t.check(!/我的助理/.test(main), `页面里没有“我的助理”（标题：${head}）`);
  const box = await P.composer(page);
  t.note(`输入框的名字：${await box.getAttribute("aria-label").catch(() => "") || await box.getAttribute("placeholder").catch(() => "")}`);
  await t.shot("09-super-english", true);
}

async function looks(t) {
  const { page } = t;
  t.step("助理页在这个形态下");
  await sleep(800);
  await t.shot("10-assistant", true);
  const s = await sideways(page);
  t.check(!s.pageWider && !s.over.length, `没有横向溢出${s.over.length ? "：" + s.over.join("、") : ""}`);
  const nn = await nameless(page);
  t.check(!nn.length, `没有无名按钮${nn.length ? "：" + nn.join(" ｜ ") : ""}`);
}

(async () => {
  if (want("agent")) await walk(agentAssistant, await assistantPage("w06-assistant"));
  if (want("super")) await walk(superAssistant, await open("w26-super"));
  if (want("en")) await walk(english, await open("w33-english", { lang: "en", locale: "en-US", theme: "graphite" }));
  if (want("looks")) {
    await walk(looks, await assistantPage("w06-assistant", { variant: "narrow", theme: "graphite" }));
    await walk(looks, await assistantPage("w06-assistant", { variant: "forced" }));
  }
  await finish("w4.json");
})();
