// The main flow in five variants, one case each: the dark skin, a phone's
// width (390), English and German (board 44), and forced colours (a place
// for a11y's checks, next on its list). The flow: Studio's home, a
// conversation with a command's confirmation card allowed, a question card
// answered from the keyboard, the answers. Every step leaves a screenshot in
// the report folder (<out>/variant-*-*.png), pass or fail.
//
// Not in the default run: the default cases already cover the behaviour, and
// these mostly look at the same pages another way. Run them with
// --with variants (added to the default run) or --only variants.
const { sleep, L, composer, visible, mainText, openChat, freshSession, send, idle, contrast, api } = require("./page.cjs");
const { namespaces, inspect } = require("./inspect.cjs");

/** Whether an element lies inside the window from left to right (and, with `whole`, top to bottom too). */
async function fits(locator, whole = false) {
  return locator.first().evaluate((el, whole) => {
    const r = el.getBoundingClientRect();
    const across = r.width > 0 && r.left >= -1 && r.right <= innerWidth + 1;
    return across && (!whole || (r.top >= -1 && r.bottom <= innerHeight + 1));
  }, whole).catch(() => false);
}

async function mainFlow(t, v) {
  const { page, inst } = t;
  const spaces = namespaces();
  const looks = [];
  const lookAt = async (where) => {
    await sleep(400);
    looks.push({ where, ...(await inspect(page, spaces)) });
    await t.shot(where);
  };
  const low = [];
  const need = async (label, locator, min = 4.5) => {
    const c = await contrast(locator);
    t.metric(`contrast.${label}`, c ? c.ratio : null);
    if (!c) low.push(`${label}：没找到`);
    else if (c.ratio < min) low.push(`${label} ${c.ratio}（rgb(${c.fg}) 在 rgb(${c.bg}) 上）`);
  };

  t.step("Studio 首页");
  await page.goto(`${inst.app}/manage`, { waitUntil: "load" });
  const card = page.getByRole("button", { name: /代码讲解/ }).filter({ hasNotText: /更多/ }).first();
  await t.until("Studio 首页列出示例 Agent", () => visible(card), 15000)
    .then(() => t.check(true, "Studio 首页列出示例 Agent"), () => t.check(false, "Studio 首页列出示例 Agent"));
  await lookAt("studio");
  if (v.narrow) t.check(await fits(card), "Agent 卡片在窗口宽度之内");

  t.step("会话页：发消息、确认卡");
  if (v.narrow) {
    // At a phone's width the page opens in assistant mode and folds the mode
    // switch away (board 13): the conversation is opened by its address.
    const made = await api(inst, "POST", `/api/apps/${inst.agentId}/sessions`, {});
    t.sessions.add(made.id || made.session_id);
    await openChat(t, `${inst.chat}?c=${made.id || made.session_id}`);
  } else {
    await openChat(t);
    await freshSession(t);
  }
  if (v.lang) {
    const lang = await page.evaluate(() => document.documentElement.lang);
    t.check(lang.toLowerCase().startsWith(v.lang), `页面是这个语言（lang=${lang}）`);
  }
  await lookAt("chat-empty");
  const box = await composer(page);
  if (v.narrow) t.check(await fits(box, true), "输入框整个在窗口里");
  await send(t, "演示只读命令");
  const allow = page.locator('[data-gate-answer="allow"]').first();
  await t.until("确认卡出现", () => visible(allow), 25000);
  await sleep(1000);
  await lookAt("chat-confirm");
  if (v.narrow) {
    await allow.scrollIntoViewIfNeeded().catch(() => {});
    t.check(await fits(allow, true), "确认卡的“允许”在窗口里点得到");
    t.check(await fits(page.locator("[data-gate-id]")), "确认卡没有超出窗口宽度");
  }
  if (v.forced) {
    // A place for a11y's checks (forced colours are next on its list): for now
    // the buttons that lose their edge when the system paints the colours.
    const bare = await page.locator("[data-gate-id] button").evaluateAll((els) => els.filter((el) => {
      const cs = getComputedStyle(el);
      return cs.borderTopStyle === "none" || parseFloat(cs.borderTopWidth) === 0;
    }).map((el) => (el.innerText || el.getAttribute("aria-label") || "").trim().slice(0, 12)));
    t.note(`强制高对比下确认卡里没有边框的按钮（只列出，不判）：${bare.join("、") || "没有"}`);
  }
  if (v.dark) {
    await need("确认卡标题", page.locator("[data-gate-id]").getByRole("heading").first());
    await need("确认卡命令", page.locator("[data-gate-id] pre").first());
  }
  await allow.click();
  await idle(t);
  t.check(/看完了/.test(await mainText(page)), "允许之后命令跑完，回答出来了");

  t.step("提问卡：用键盘答");
  await send(t, "提问并复述我的回答");
  const question = page.getByTestId("user-input-bar");
  await t.until("提问卡出现", () => visible(question), 20000);
  await sleep(800);
  await lookAt("chat-question");
  if (v.narrow) t.check(await fits(question), "提问卡没有超出窗口宽度");
  await (await composer(page)).focus();
  await page.keyboard.press("Shift+Tab");
  await page.keyboard.press("1");
  await page.keyboard.press("Enter");
  await sleep(400);
  await page.keyboard.press("1");
  await page.keyboard.press("Enter");
  await t.until("模型复述回答", async () => /收到你的回答/.test(await mainText(page)), 15000)
    .then(() => t.check(true, "用数字键和回车答完提问，回答到了模型那里"), () => t.check(false, "用数字键和回车答完提问，回答到了模型那里"));
  await idle(t);
  await lookAt("chat-answered");
  if (v.dark) {
    await need("回答正文", page.getByText(/收到你的回答/).last());
    await need("提问气泡", page.getByText("提问并复述我的回答", { exact: true }).last());
    await need("过程那一行", L.processLine(page));
    await need("输入框提示", page.getByText(/Enter 发送/).first(), 3);
    t.check(low.length === 0, `暗色皮肤下文字对比度够（正文 4.5、提示 3 以上）${low.length ? "：" + low.join("；") : ""}`);
  }

  // What every page looked like.
  const wide = looks.filter((l) => l.pageWider).map((l) => l.where);
  t.check(!wide.length, `每一页都没有横向滚动${wide.length ? "：" + wide.join("、") + " 有" : ""}`);
  if (v.lang) {
    const keys = looks.flatMap((l) => l.keys.map((k) => `${l.where}：${k.key}`));
    t.check(!keys.length, `每一页都没有原始键名${keys.length ? "：" + [...new Set(keys)].slice(0, 6).join("、") : ""}`);
  }
  // Text that does not fit is listed for a person to look at, not judged:
  // the language cases (i18n.cjs) judge it against Chinese on the same pages.
  const overflow = looks.flatMap((l) => l.overflow.map((o) => `${l.where}：“${o.text}”${o.how}`));
  t.metric("overflow", overflow.length);
  if (overflow.length) t.note(`放不下的文字 ${overflow.length} 处（只列出，不判）：${[...new Set(overflow)].slice(0, 6).join("、")}`);
}

const variant = (name, title, v, opts) => ({ name, title: `${title}：Studio 首页、确认卡、提问卡、回答走一遍`, optional: true, timeout: 90000, ...opts, run: (t) => mainFlow(t, v) });
const keep = (key, value) => ({ fn: ([k, val]) => { try { localStorage.setItem(k, val); } catch { /* private mode */ } }, arg: [key, value] });

module.exports = [
  variant("variant-dark", "暗色皮肤（Graphite）", { dark: true }, { init: keep("pogo:theme", "graphite") }),
  variant("variant-390", "390 宽（手机）", { narrow: true }, { viewport: { width: 390, height: 844 } }),
  variant("variant-en", "英语", { lang: "en" }, { locale: "en-US", init: keep("pogo-locale", "en") }),
  variant("variant-de", "德语", { lang: "de" }, { locale: "de-DE", init: keep("pogo-locale", "de") }),
  // Forced colours (Windows' contrast themes): the flow and the generic checks
  // for now; a11y adds what forced colours need of the page.
  variant("variant-forced", "强制高对比", { forced: true }, { forcedColors: "active" }),
];
