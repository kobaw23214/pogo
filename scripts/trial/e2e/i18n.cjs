// Languages (board 44): switch to English and German from the page's own
// language menu, then look at the Studio home and the conversation page for
// message keys showing instead of text, and for text that no longer fits.
const { sleep, L, openChat, freshSession, send, idle, mainText } = require("./page.cjs");
const { namespaces, inspect, newOnes } = require("./inspect.cjs");

async function chooseLanguage(t, label) {
  const { page } = t;
  await L.language(page).click();
  const item = page.getByRole("menuitem", { name: new RegExp(`^(✓ )?${label}$`) });
  await t.until(`语言菜单里有 ${label}`, () => item.isVisible(), 5000);
  await item.click();
  await t.until(`切到 ${label}`, async () => (await L.language(page).innerText()).trim() === label, 8000);
  await sleep(600);
}

function languageCase(code, label) {
  return {
    name: `i18n-${code}`, title: `切到${code === "en" ? "英语" : "德语"}：首页和会话页没有原始键名、没有新的溢出`, timeout: 75000,
    async run(t) {
      const { page } = t;
      const spaces = namespaces();
      t.must(spaces.length > 50, `读到了语言包的命名空间（${spaces.length} 个）`);
      t.step("检测自检");
      await openChat(t);
      // The detector must catch a planted key and a planted overflow, or a pass means nothing.
      await page.evaluate(() => {
        const box = document.createElement("div"); box.id = "e2e-selftest";
        box.innerHTML = '<span style="display:block">agentView.e2e.selfTest</span><button style="display:block;width:40px;overflow:visible;white-space:nowrap">一段放不下的很长的文字</button>';
        document.body.appendChild(box);
      });
      const planted = await inspect(page, spaces);
      await page.evaluate(() => document.getElementById("e2e-selftest").remove());
      t.must(planted.keys.some((k) => k.key === "agentView.e2e.selfTest") && planted.overflow.some((o) => o.text.startsWith("一段放不下")), "检测能抓到放进去的原始键名和溢出");
      t.step("先看中文：空会话页、有一轮对话的会话页、Studio 首页");
      await openChat(t);
      await freshSession(t);
      const zh = { empty: await inspect(page, spaces) };
      await send(t, "分步检查");
      await idle(t, 30000);
      await t.until("回答出现", async () => /八步都做完了/.test(await mainText(page)), 10000);
      const conversation = page.url();
      zh.conversation = await inspect(page, spaces);
      await page.goto(`${t.inst.app}/manage`, { waitUntil: "load" });
      await t.until("Studio 首页", () => L.studioNav(page, "模型").isVisible(), 15000);
      await sleep(800);
      zh.home = await inspect(page, spaces);

      t.step(`切到 ${label}`);
      await openChat(t, conversation);
      await chooseLanguage(t, label);
      const lang = await page.evaluate(() => document.documentElement.lang);
      t.check(lang.toLowerCase().startsWith(code), `页面的 lang 跟着换了（${lang}）`);
      t.check(!(await page.getByRole("button", { name: "新会话", exact: true }).count()), "“新会话”按钮换成了这个语言");
      // The same three pages again; a problem counts only where Chinese had none.
      const report = (where, now, before) => {
        t.check(now.keys.length === 0, `${where}没有原始键名${now.keys.length ? "：" + now.keys.slice(0, 5).map((k) => k.key).join("、") : ""}`);
        const extra = newOnes(now, before);
        t.metric(`overflow.${where}`, extra.length);
        t.check(extra.length === 0, `${where}没有中文里没有的溢出${extra.length ? "：" + extra.slice(0, 5).map((o) => `“${o.text}”${o.how}`).join("、") : ""}`);
        t.check(!now.pageWider, `${where}没有横向滚动`);
      };
      await t.until("对话画出来", async () => /八步都做完了/.test(await mainText(page)), 10000);
      await sleep(600);
      report("会话页（有对话）", await inspect(page, spaces), zh.conversation);
      t.step("空会话页");
      await freshSession(t);
      await sleep(600);
      report("会话页（空）", await inspect(page, spaces), zh.empty);
      t.step("Studio 首页");
      await page.goto(`${t.inst.app}/manage`, { waitUntil: "load" });
      await t.until("Studio 首页", async () => (await page.getByRole("button").count()) > 8, 15000);
      await sleep(800);
      report("Studio 首页", await inspect(page, spaces), zh.home);
    },
  };
}

module.exports = [languageCase("en", "English"), languageCase("de", "Deutsch")];
