// Walkthrough 24 (⌘K finds what was said) and 26 (the label beside 我的助理 right after a hand-off).
const { P, open, sleep, focusInfo, finish, walk } = require("./kit.cjs");
const state = require("./kit.cjs").state();
(async () => {
  await walk(async (t) => {
    const { page } = t;
    t.step("清单 24：⌘K 也搜说过的话");
    await t.until("输入框", async () => (await P.composer(page)).isVisible(), 20000);
    await t.press("Meta+k"); await sleep(600);
    await page.keyboard.type("下面一共", { delay: 40 });
    await sleep(1800);
    const dialog = page.getByRole("dialog").last();
    const text = (await dialog.innerText().catch(() => "")).replace(/\s+/g, " ");
    t.check(/说过的/.test(text) && /很长/.test(text), `⌘K 里有“会话里说过的”：${text.slice(0, 160)}`);
    await t.shot("01-palette-said", dialog);
    const opts = page.getByRole("option");
    const names = (await opts.allInnerTexts()).map((s) => s.replace(/\s+/g, " ").slice(0, 50));
    t.note(`选项：${names.slice(0, 5).join(" ｜ ")}`);
    for (let i = 0; i < 8; i += 1) { const sel = await page.locator('[role=option][aria-selected=true]').innerText().catch(() => ""); if (/下面一共/.test(sel)) break; await t.press("ArrowDown"); }
    await t.press("Enter");
    await sleep(2000);
    t.check(/[?&]c=/.test(page.url()) && /很长的回答/.test(await P.mainText(page)), `回车进到“很长”那场（${page.url().replace(/.*\?/, "?").slice(0, 60)}）`);
    await t.shot("02-palette-landed");
  }, await open("w24-palette", { url: state.chat }));
  await walk(async (t) => {
    const { page } = t;
    t.step("清单 26：我的助理派活后顶栏的标签多久出来");
    await t.click(page.getByRole("button", { name: "我的助理" }).first());
    await t.until("输入框", async () => (await P.composer(page)).isVisible(), 20000);
    await sleep(1000);
    const box = await P.composer(page);
    await box.fill("让日常助手帮我评估一下这个工作区");
    const t0 = Date.now();
    await t.press("Enter");
    let seen = null;
    for (let i = 0; i < 80; i += 1) {
      const tag = await page.evaluate(() => { const h = document.querySelector("header, .topbar, [class*=top-bar], [class*=topbar]"); const scope = h || document.body; const m = (scope.innerText || "").match(/\d+ ?(件)?(进行中|在跑|在等你|等你确认)[^\n]{0,8}/); return m ? m[0] : ""; });
      if (tag) { seen = { tag, ms: Date.now() - t0 }; break; }
      await sleep(200);
    }
    t.check(!!seen, `名字旁的交办标签：${seen ? `“${seen.tag}”，发出后 ${(seen.ms / 1000).toFixed(1)} 秒` : "16 秒内没看到"}`);
    await t.shot("03-super-label");
  }, await open("w26-super-label"));
  await finish("w8.json");
})();
