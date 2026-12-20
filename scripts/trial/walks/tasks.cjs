// Board 40 (schedules and watches), accepted region by region: the real panel is fed
// the board's sample plans and their previous runs,
// at the board's "now", and each element is measured against the board's
// numbers — heights, spacing, type, colour, words. Then the list by keyboard.
//
// usage: node pogo/scripts/trial/walks/tasks.cjs <port base> <workdir> <out dir> [theme] [WxH]
// Measure in Paper at 1440x900 (the default): the board's colours are Paper's.
// With another skin or size only the keyboard part runs, and the pictures are taken.
//
// What the page says differently from the board on purpose is written into the
// check that covers it ("稿写…，定为…"), so the list of differences stays empty.
const A = require("./board.cjs");
const { scheduleFixture, openScheduleCenter } = require("../tasks-files.cjs");
const [base, work, out, theme = "paper", viewport = "1440x900"] = process.argv.slice(2);
if (!base || !work || !out) { console.error("usage: tasks.cjs <port base> <workdir> <out dir> [theme] [WxH]"); process.exit(2); }
const lib = A.lib;
const inst = lib.instance(base, work);
A.fs.mkdirSync(out, { recursive: true });
const agent = inst.agentId;
const measuring = theme === "paper" && viewport === "1440x900";

const fx = scheduleFixture(agent);
const { NOW } = fx;
const { daily, weekly, listener, monthly, paused } = fx.tasks;
const P = "[data-testid=task-center] ";

async function panel(which, { narrow = true } = {}) {
  const s = await A.openAt(inst, { theme, viewport, now: NOW });
  if (narrow) await s.page.evaluate((id) => localStorage.setItem(`pogo:files-ratio:${id}`, "0.401"), agent);
  await fx.route(s.page, which);
  await s.page.goto(inst.chat, { waitUntil: "load" });
  await openScheduleCenter(s.page);
  await s.page.getByTestId(which === "empty" ? "task-empty" : "task-list").waitFor();
  return s;
}
const shot = (page, name) => A.shot(page, "[data-testid=task-center]", A.path.join(out, `${name}-${theme}-${viewport}.png`));
const all = [];
const T = (title, rows) => { all.push({ title, rows: A.table(title, rows) }); };

async function measureAll() {
  // ── A. the list ─────────────────────────────────────────────────────────────
  {
    const { browser, page } = await panel("list");
    await shot(page, "list");
    const box = await page.locator("[data-testid=task-center]").boundingBox();
    const m = (sel, n) => A.measure(page, P + sel, n);
    const bar = await m(".tc-bar"), on = await m(".pill.is-on"), count = await m(".pill.is-on .pill-count"), off = await m(".pill:not(.is-on)");
    const close = await m("[data-testid=task-close]"), closeIcon = await m("[data-testid=task-close] svg");
    T("40 · 列表 · 顶上一行", [
      ["面板", "宽（稿 420，仅记录）", box.width, box.width],
      ["顶栏", "h", 44, bar.h], ["顶栏", "paddingLeft", 12, bar.paddingLeft], ["顶栏", "paddingRight", 8, bar.paddingRight],
      ["顶栏", "borderBottomWidth", 1, bar.borderBottomWidth], ["顶栏", "borderBottomColor", "#f1eeea", bar.borderBottomColor], ["顶栏", "gap", 4, bar.columnGap],
      ["选中的药丸", "h", 28, on.h], ["选中的药丸", "paddingLeft", 10, on.paddingLeft], ["选中的药丸", "borderRadius", 8, on.borderRadius], ["选中的药丸", "backgroundColor", "#f2efea", on.backgroundColor],
      ["选中的药丸", "fontSize", 13, on.fontSize], ["选中的药丸", "lineHeight", 20, on.lineHeight], ["选中的药丸", "fontWeight", 500, on.fontWeight], ["选中的药丸", "gap", 6, on.columnGap],
      ["药丸里的数字", "fontSize", 12, count.fontSize], ["药丸里的数字", "fontWeight", 400, count.fontWeight], ["药丸里的数字", "color", "#6b655d", count.color],
      ["另一个药丸", "color", "#46423c", off.color], ["另一个药丸", "fontSize", 13, off.fontSize], ["另一个药丸", "fontWeight", 400, off.fontWeight], ["另一个药丸", "h", 28, off.h],
      ["关闭", "w", 28, close.w], ["关闭", "h", 28, close.h], ["关闭", "borderRadius", 8, close.borderRadius], ["关闭", "color", "#6b655d", close.color], ["关闭的叉", "w", 16, closeIcon.w],
    ]);
    // The page orders tasks by name; each row is found by its task.
    const order = await page.locator(P + ".tc-row-main").evaluateAll((els) => els.map((el) => el.getAttribute("data-task-id")));
    const R = (t) => `.tc-row:nth-child(${order.indexOf(t.id) + 1})`;
    console.log("\n页面上的顺序：" + (await page.locator(P + ".tc-name-text").allInnerTexts()).join("、") + "（稿上是：每天的行业简报、周一例会材料、盯着 CI 的结果、月度账单核对、竞品周报）");
    const row0 = await m(R(daily)), row1 = await m(".tc-row", 1), main0 = await m(R(daily) + " .tc-row-main");
    const name0 = await m(R(daily) + " .tc-name-text"), line0 = await m(R(daily) + " .tc-row-line");
    const sw = await m(R(daily) + " .el-switch__core"), knob = await m(R(daily) + " .el-switch__action"), swOff = await m(R(paused) + " .el-switch__core");
    T("40 · 列表 · 平常的一行（每天的行业简报）", [
      ["行", "h", 64, row0.h], ["第二行（含上边线）", "h", 64, row1.h], ["行", "paddingLeft", 16, row0.paddingLeft], ["行", "paddingRight", 16, row0.paddingRight],
      ["第二行", "borderTopWidth", 1, row1.borderTopWidth], ["第二行", "borderTopColor", "#f1eeea", row1.borderTopColor], ["行", "gap", 12, row0.columnGap],
      ["名字", "fontSize", 14, name0.fontSize], ["名字", "lineHeight", 22, name0.lineHeight], ["名字", "fontWeight", 500, name0.fontWeight], ["名字", "color", "#22201d", name0.color], ["名字", "文字", "每天的行业简报", name0.text],
      ["下面一句", "fontSize", 12, line0.fontSize], ["下面一句", "lineHeight", 18, line0.lineHeight], ["下面一句", "color", "#6b655d", line0.color], ["下面一句", "文字", "每天 09:00 · 下一次是明天 09:00", line0.text],
      ["开关", "w", 36, sw.w], ["开关", "h", 20, sw.h], ["开关", "两头是半圆", true, Number.parseFloat(sw.borderRadius) >= 10], ["开关（开）", "backgroundColor", "#2b2622", sw.backgroundColor],
      ["开关的圆点", "w", 16, knob.w], ["开关的圆点", "backgroundColor", "#ffffff", knob.backgroundColor], ["开关（关）", "backgroundColor", "#948d82", swOff.backgroundColor],
    ]);
    const line1 = await m(R(weekly) + " .tc-row-line"), dot = await m(R(weekly) + " .tc-row-line > :first-child"), text1 = await m(R(weekly) + " .tc-line-text");
    const act1 = await m(R(weekly) + " .link-btn"), actInLine = await page.locator(P + R(weekly) + " .tc-row-line .link-btn").count();
    T("40 · 列表 · 正在运行的一行（周一例会材料）", [
      ["下面一句", "color", "#9c4b2d", text1.color], ["下面一句", "文字（秒数随时间走）", true, /^正在运行 · 1\d 秒$/.test(text1.text)], ["下面一句", "gap", 6, line1.columnGap],
      ["点", "w", 8, dot.w], ["点", "h", 8, dot.h], ["点", "backgroundColor", "#bd5f3c", dot.backgroundColor],
      ["看进度", "在第二行里、紧跟在状态后面", 1, actInLine], ["看进度", "文字", "看进度", act1?.text], ["看进度", "fontSize", 12, act1?.fontSize], ["看进度", "lineHeight", 18, act1?.lineHeight],
      ["看进度", "color", "#46423c", act1?.color], ["看进度", "textDecorationLine", "underline", act1?.textDecorationLine], ["看进度", "textUnderlineOffset", "3px", act1?.textUnderlineOffset],
      ["看进度", "和状态的间距（gap 6 + margin 6）", 12, act1 && text1 ? act1.x - (text1.x + text1.w) : undefined],
    ]);
    const tag = await m(".tc-tag"), name2 = await m(R(listener) + " .tc-row-name"), line2 = await m(R(listener) + " .tc-row-line");
    T("40 · 列表 · 监听的一行（盯着 CI 的结果）", [
      ["监听标签", "文字", "监听", tag?.text], ["监听标签", "fontSize", 12, tag?.fontSize], ["监听标签", "lineHeight", 18, tag?.lineHeight], ["监听标签", "color", "#46423c", tag?.color],
      ["监听标签", "backgroundColor", "#f2efea", tag?.backgroundColor], ["监听标签", "borderRadius", 6, tag?.borderRadius], ["监听标签", "paddingLeft", 6, tag?.paddingLeft], ["监听标签", "paddingTop", 1, tag?.paddingTop],
      ["名字和标签", "gap", 8, name2?.columnGap], ["下面一句", "文字", "CI 失败时运行 · 上一次是昨天", line2.text], ["下面一句", "color", "#6b655d", line2.color],
    ]);
    const text3 = await m(R(monthly) + " .tc-line-text"), act3 = await m(R(monthly) + " .link-btn"), act3InLine = await page.locator(P + R(monthly) + " .tc-row-line .link-btn").count();
    T("40 · 列表 · 没跑成的一行（月度账单核对）", [
      ["下面一句", "文字", "上一次没跑成：模型没有回应", text3.text], ["下面一句", "color", "#a3271b", text3.color],
      ["重试", "在第二行里、紧跟在原因后面", 1, act3InLine], ["重试", "color", "#46423c", act3?.color], ["重试", "fontSize", 12, act3?.fontSize], ["重试", "textDecorationLine", "underline", act3?.textDecorationLine],
      ["重试", "和原因的间距", 12, act3 && text3 ? act3.x - (text3.x + text3.w) : undefined],
    ]);
    const name4 = await m(R(paused) + " .tc-name-text"), line4 = await m(R(paused) + " .tc-row-line");
    T("40 · 列表 · 已暂停的一行（竞品周报）", [
      ["名字", "color", "#6b655d", name4.color], ["名字", "fontWeight", 500, name4.fontWeight], ["下面一句", "文字", "已暂停 · 每周五 17:00", line4.text], ["下面一句", "color", "#6b655d", line4.color],
    ]);
    await browser.close();
  }

  // ── B. the run records ──────────────────────────────────────────────────────
  {
    const { browser, page } = await panel("runs");
    await page.locator("[data-testid=tasks-tab-runs]").click();
    await page.waitForTimeout(800);
    await shot(page, "runs");
    const m = (sel, n) => A.measure(page, P + sel, n);
    const row0 = await m(".tc-run", 0), row1 = await m(".tc-run", 1), name0 = await m(".tc-run .tc-name-text", 0), line0 = await m(".tc-run .tc-row-line", 0);
    const open0 = await m(".tc-run:nth-child(1) .link-btn"), chip = await m(".tc-chip.is-waiting"), line1 = await m(".tc-run .tc-row-line", 1);
    const line3 = await m(".tc-run .tc-row-line", 3), retry = await m(".tc-run:nth-child(4) .pg-btn"), line4 = await m(".tc-run .tc-row-line", 4), line2 = await m(".tc-run .tc-row-line", 2);
    await page.locator(P + ".tc-scroll").evaluate((el) => { el.scrollTop = el.scrollHeight; });
    await page.waitForTimeout(300);
    const foot = await m(".tc-foot");
    T("40 · 运行记录", [
      ["行", "h", 56, row0.h], ["第二行（含上边线）", "h", 56, row1.h], ["第二行", "borderTopColor", "#f1eeea", row1.borderTopColor],
      ["名字", "fontWeight", 400, name0.fontWeight], ["名字", "fontSize", 14, name0.fontSize], ["名字", "color", "#22201d", name0.color],
      ["下面一句", "文字", "今天 09:00 · 已完成，用了 8 秒", line0.text], ["下面一句", "fontSize", 12, line0.fontSize], ["下面一句", "color", "#6b655d", line0.color],
      ["打开会话", "文字", "打开会话", open0?.text], ["打开会话", "fontSize", 13, open0?.fontSize], ["打开会话", "lineHeight", 20, open0?.lineHeight], ["打开会话", "color", "#9c4b2d", open0?.color], ["打开会话", "textDecorationLine", "underline", open0?.textDecorationLine],
      ["等你确认的那一行", "下面一句（稿写“停在第 3 步”，数据里没有步数，定为“还没跑完”）", "今天 08:30 · 还没跑完", line1.text],
      ["等你确认", "文字", "等你确认", chip?.text], ["等你确认", "fontSize", 12, chip?.fontSize], ["等你确认", "lineHeight", 18, chip?.lineHeight], ["等你确认", "fontWeight", 500, chip?.fontWeight],
      ["等你确认", "color", "#9c4b2d", chip?.color], ["等你确认", "backgroundColor", "#f9eee8", chip?.backgroundColor], ["等你确认", "borderRadius", 6, chip?.borderRadius], ["等你确认", "paddingLeft", 6, chip?.paddingLeft], ["等你确认", "paddingTop", 1, chip?.paddingTop],
      ["监听任务的一次运行", "下面一句", "昨天 21:14 · 已完成，用了 1 分 12 秒", line2.text],
      ["没跑成", "下面一句", "昨天 09:00 · 没跑成：模型没有回应", line3.text], ["没跑成", "color", "#a3271b", line3.color],
      ["重试按钮", "h", 28, retry?.h], ["重试按钮", "paddingLeft", 10, retry?.paddingLeft], ["重试按钮", "borderTopColor", "#d3ccc2", retry?.borderTopColor], ["重试按钮", "borderRadius", 8, retry?.borderRadius], ["重试按钮", "fontSize", 13, retry?.fontSize],
      ["你停的那次", "下面一句", "11 月 10 日 09:00 · 你中途停止了", line4.text],
      ["底下那行", "文字（稿写“只留”，服务端留的不止 50 次，定为“只显示”）", "只显示最近 50 次运行", foot?.text], ["底下那行", "h", 40, foot?.h], ["底下那行", "paddingLeft", 16, foot?.paddingLeft], ["底下那行", "borderTopWidth", 1, foot?.borderTopWidth],
      ["底下那行", "fontSize", 12, foot?.fontSize], ["底下那行", "lineHeight", 18, foot?.lineHeight], ["底下那行", "color", "#6b655d", foot?.color],
    ]);
    await browser.close();
  }

  // ── C. nothing yet ──────────────────────────────────────────────────────────
  {
    const { browser, page } = await panel("empty");
    await shot(page, "empty");
    const m = (sel, n) => A.measure(page, P + sel, n);
    const box = await m(".tc-empty"), sign = await m(".tc-empty-sign"), icon = await m(".tc-empty-sign svg"), h = await m(".tc-empty h2"), p = await m(".tc-empty p");
    T("40 · 还没有定时或监听任务", [
      ["空状态", "paddingLeft", 24, box.paddingLeft], ["空状态", "paddingTop", 24, box.paddingTop],
      ["图标底", "w", 32, sign.w], ["图标底", "h", 32, sign.h], ["图标底", "borderRadius", 8, sign.borderRadius], ["图标底", "backgroundColor", "#f2efea", sign.backgroundColor], ["图标底", "color", "#46423c", sign.color], ["图标", "w", 16, icon.w],
      ["图标底", "靠左", Math.round(box.x + Number.parseFloat(box.paddingLeft)), Math.round(sign.x)],
      ["标题", "文字", "还没有定时或监听任务", h.text], ["标题", "fontSize", 14, h.fontSize], ["标题", "lineHeight", 22, h.lineHeight], ["标题", "fontWeight", 600, h.fontWeight], ["标题", "和图标的距离", 12, h.y - (sign.y + sign.h)],
      ["说明", "文字", "让 Agent 到点自己做事，或者在某件事发生的时候做事。做完会告诉你。", p.text], ["说明", "fontSize", 14, p.fontSize], ["说明", "lineHeight", 22, p.lineHeight], ["说明", "color", "#46423c", p.color], ["说明", "和标题的距离", 4, p.y - (h.y + h.h)],
    ]);
    await browser.close();
  }

  // ── D. the editor ───────────────────────────────────────────────────────────
  {
    const { browser, page } = await panel("list");
    await page.locator(`[data-task-id="${daily.id}"]`).click();
    await page.getByTestId("task-edit").click();
    await page.getByTestId("task-editor").waitFor();
    await page.locator(".te-composer [contenteditable=true]").first().click();
    await page.locator(".te-composer [contenteditable=true]").first().fill("汇总今天行业里值得看的三条消息，每条两句话。");
    await page.waitForTimeout(1200);
    await shot(page, "editor-daily");
    const m = (sel, n) => A.measure(page, P + sel, n);
    const bar = await m(".te-bar"), back = await m("[data-testid=task-editor-back]"), title = await m(".te-title"), body = await m(".te-body");
    const label = await m(".te-label", 0), input = await m("[data-testid=schedule-title]"), label2 = await m(".te-label", 1), what = await m(".te-what"), hint = await m(".te-what-foot");
    const ph = await page.locator(P + "[data-testid=schedule-title]").getAttribute("placeholder");
    T("40 · 编辑既有计划 · 顶栏、名称、做什么", [
      ["顶栏", "h", 44, bar.h], ["顶栏", "paddingLeft", 6, bar.paddingLeft], ["顶栏", "paddingRight", 8, bar.paddingRight], ["顶栏", "borderBottomColor", "#f1eeea", bar.borderBottomColor], ["顶栏", "gap", 6, bar.columnGap],
      ["返回", "w", 28, back.w], ["返回", "color", "#6b655d", back.color], ["标题", "文字", "编辑定时任务", title.text], ["标题", "fontWeight", 600, title.fontWeight], ["标题", "fontSize", 14, title.fontSize], ["标题", "lineHeight", 22, title.lineHeight],
      ["表单", "paddingLeft", 16, body.paddingLeft], ["表单", "paddingTop", 16, body.paddingTop],
      ["“名称”", "fontSize", 13, label.fontSize], ["“名称”", "lineHeight", 20, label.lineHeight], ["“名称”", "fontWeight", 500, label.fontWeight],
      ["名称输入框", "h", 36, input.h], ["名称输入框", "paddingLeft", 10, input.paddingLeft], ["名称输入框", "borderTopColor", "#d3ccc2", input.borderTopColor], ["名称输入框", "borderRadius", 8, input.borderRadius],
      ["名称输入框", "和标签的距离", 6, input.y - (label.y + label.h)], ["名称输入框", "占位文字", "不填就按内容起一个", ph], ["名称输入框", "fontSize", 14, input.fontSize],
      ["“做什么”", "和上一项的距离", 16, label2.y - (input.y + input.h)],
      ["做什么的框", "最小高", 88, what.h], ["做什么的框", "borderRadius", 8, what.borderRadius], ["做什么的框（有焦点）", "borderTopColor", "#b9b1a5", what.borderTopColor], ["做什么的框（有焦点）", "boxShadow", "rgba(189, 95, 60, 0.16) 0px 0px 0px 3px", what.boxShadow],
      ["框里底下那行", "fontSize", 12, hint?.fontSize], ["框里底下那行", "lineHeight", 18, hint?.lineHeight],
    ]);
    const seg = await m(".te-cadence"), on = await m(".te-cadence .pg-seg__item.is-on"), off = await m(".te-cadence .pg-seg__item:not(.is-on)"), label3 = await m(".te-label", 2);
    const atRow = await m(".te-at"), clock = await m(".te-at .clock-box"), clockInput = await m(".te-at .clock-input"), chev = await m(".te-at .clock-toggle svg"), zone = await m(".te-zone"), sum = await m(".te-summary");
    const more = await m(".te-more-toggle"), moreName = await m(".te-more-name"), moreHint = await m(".te-more-toggle .te-quiet"), chevron = await m(".te-chevron");
    const foot = await m(".te-foot"), cancel = await m(".te-foot .pg-btn", 0), save = await m("[data-testid=schedule-save]");
    T("40 · 编辑既有计划 · 什么时候（每天）、更多选项（收起）、底下两个按钮", [
      ["“什么时候”", "和上一项的距离", 16, label3.y - (what.y + what.h)],
      ["分段控件", "h", 32, seg.h], ["分段控件", "paddingLeft", 2, seg.paddingLeft], ["分段控件", "borderRadius", 8, seg.borderRadius], ["分段控件", "backgroundColor", "#ece8e2", seg.backgroundColor], ["分段控件", "和标签的距离", 6, seg.y - (label3.y + label3.h)],
      ["选中的一档", "h", 28, on.h], ["选中的一档", "paddingLeft", 12, on.paddingLeft], ["选中的一档", "borderRadius", 6, on.borderRadius], ["选中的一档", "backgroundColor", "#ffffff", on.backgroundColor],
      ["选中的一档", "boxShadow", "rgba(43, 35, 26, 0.08) 0px 1px 2px 0px", on.boxShadow], ["选中的一档", "fontWeight", 500, on.fontWeight], ["选中的一档", "fontSize", 13, on.fontSize], ["没选的一档", "color", "#46423c", off.color],
      ["时间那一行", "和分段控件的距离", 10, atRow.y - (seg.y + seg.h)], ["时间那一行", "gap", 10, atRow.columnGap],
      ["时间框", "w", 112, clock.w], ["时间框", "h", 36, clock.h], ["时间框", "borderTopColor", "#d3ccc2", clock.borderTopColor], ["时间框", "borderRadius", 8, clock.borderRadius], ["时间框", "数字等宽", "tabular-nums", clockInput.fontVariantNumeric], ["时间框的箭头", "w", 14, chev.w],
      ["时区", "文字", "新加坡时间", zone.text], ["时区", "fontSize", 13, zone.fontSize], ["时区", "color", "#6b655d", zone.color],
      ["摘要", "文字", "每天 09:00 运行。下一次是明天 09:00。", sum.text], ["摘要", "h", 40, sum.h], ["摘要", "paddingLeft", 12, sum.paddingLeft], ["摘要", "borderRadius", 8, sum.borderRadius], ["摘要", "backgroundColor", "#f7f5f1", sum.backgroundColor],
      ["摘要", "fontSize", 13, sum.fontSize], ["摘要", "lineHeight", 20, sum.lineHeight], ["摘要", "color", "#46423c", sum.color], ["摘要", "和时间那一行的距离", 12, sum.y - (atRow.y + atRow.h)],
      ["更多选项", "h", 32, more.h], ["更多选项", "gap", 8, more.columnGap], ["更多选项", "和摘要的距离", 16, more.y - (sum.y + sum.h)], ["更多选项的箭头", "w", 16, chevron.w], ["更多选项的箭头", "color", "#6b655d", chevron.color],
      ["“更多选项”", "fontWeight", 500, moreName.fontWeight], ["“更多选项”", "fontSize", 14, moreName.fontSize], ["后面的提示", "文字", "到期、时区、什么时候问我、最多几轮", moreHint?.text], ["后面的提示", "fontSize", 12, moreHint?.fontSize], ["后面的提示", "color", "#6b655d", moreHint?.color],
      ["底栏", "h", 56, foot.h], ["底栏", "paddingLeft", 16, foot.paddingLeft], ["底栏", "borderTopColor", "#f1eeea", foot.borderTopColor], ["底栏", "gap", 8, foot.columnGap],
      ["保存", "文字", "保存修改", save.text], ["取消", "h", 32, cancel.h], ["取消", "paddingLeft", 12, cancel.paddingLeft], ["取消", "borderTopColor", "#d3ccc2", cancel.borderTopColor], ["取消", "borderRadius", 8, cancel.borderRadius],
      ["保存修改", "h", 32, save.h], ["保存修改", "边到字（内边距加 1px 边框，每个按钮都有）", 14, parseFloat(save.paddingLeft) + parseFloat(save.borderLeftWidth)], ["保存修改", "backgroundColor", "#2b2622", save.backgroundColor], ["保存修改", "color", "#ffffff", save.color], ["保存修改", "fontWeight", 500, save.fontWeight], ["保存修改", "borderRadius", 8, save.borderRadius],
    ]);
    // weekly, Monday and Thursday, more options open
    await page.locator("[data-testid=schedule-frequency] [role=radio]").nth(1).click();
    await page.waitForTimeout(300);
    const days = page.locator(P + ".te-day");
    const pressed = async (i) => (await days.nth(i).getAttribute("aria-pressed")) === "true";
    for (const [i, want] of [[0, true], [1, false], [2, false], [3, true], [4, false], [5, false], [6, false]]) if ((await pressed(i)) !== want) await days.nth(i).click();
    await page.locator("[data-testid=schedule-more]").click();
    await page.waitForTimeout(1300);
    await page.locator(P + ".te-body").evaluate((el) => { el.scrollTop = el.scrollHeight; });
    await page.waitForTimeout(300);
    await shot(page, "editor-weekly-more");
    const dayRow = await m(".te-days"), dOn = await m(".te-day.is-on"), dOff = await m(".te-day:not(.is-on)"), seg2 = await m(".te-cadence"), at2 = await m(".te-at"), sum2 = await m(".te-summary");
    const more2 = await m(".te-more-toggle"), chevron2 = await m(".te-chevron"), grid = await m(".te-grid"), gl = await m(".te-grid > label", 0), gl1 = await m(".te-grid > label", 1);
    const sel0 = await m(".te-grid .el-select__wrapper", 0), sel1 = await m(".te-grid .el-select__wrapper", 1), sel2 = await m(".te-grid .el-select__wrapper", 2), sel3 = await m(".te-grid .el-select__wrapper", 3);
    const dayTexts = await days.allInnerTexts();
    T("40 · 编辑既有计划 · 每周、更多选项（展开）", [
      ["星期那一排", "七个字", "一 二 三 四 五 六 日", dayTexts.join(" ")], ["星期那一排", "和分段控件的距离", 10, dayRow.y - (seg2.y + seg2.h)], ["星期那一排", "gap", 6, dayRow.columnGap],
      ["选中的星期", "w", 32, dOn.w], ["选中的星期", "h", 32, dOn.h], ["选中的星期", "是个圆", true, Number.parseFloat(dOn.borderRadius) >= 16 || dOn.borderRadius === "50%"], ["选中的星期", "backgroundColor", "#2b2622", dOn.backgroundColor], ["选中的星期", "color", "#ffffff", dOn.color], ["选中的星期", "fontWeight", 500, dOn.fontWeight], ["选中的星期", "fontSize", 13, dOn.fontSize],
      ["没选的星期", "borderTopColor", "#d3ccc2", dOff.borderTopColor], ["没选的星期", "color", "#46423c", dOff.color], ["没选的星期", "w", 32, dOff.w],
      ["时间那一行", "和星期的距离", 10, at2.y - (dayRow.y + dayRow.h)],
      ["摘要（两行）", "文字", "每周一、周四 09:00 运行。下一次是 11 月 16 日 09:00。", sum2.text.replace(/\s+(?=下)/g, "")], ["摘要（稿上分两行；页面一行放不下才在两句之间换行）", "h 是 40 或 60", true, sum2.h === 40 || sum2.h === 60], ["摘要（两行）", "paddingTop", 10, sum2.paddingTop],
      ["更多选项的箭头（展开）", "color", "#22201d", chevron2.color],
      ["第一行选项", "和“更多选项”的距离", 8, sel0.y - (more2.y + more2.h)], ["选项之间", "距离", 8, sel1.y - (sel0.y + sel0.h)],
      ["选项的标签", "w", 96, gl.w], ["选项的标签", "fontSize", 13, gl.fontSize], ["选项的标签", "color", "#46423c", gl.color], ["标签和下拉", "gap", 10, sel0.x - (gl.x + gl.w)],
      ["下拉", "h", 36, sel0.h], ["下拉", "borderRadius", 8, sel0.borderRadius], ["下拉", "paddingLeft", 10, sel0.paddingLeft],
      ["到期", "已有设置", "不到期", sel0.text], ["时区", "已有设置", "新加坡时间（UTC+8）", sel1.text], ["什么时候问我", "已有设置", "不用问", sel2.text], ["最多几轮", "已有设置", "不限", sel3.text],
      ["标签", "四个", "到期 时区 什么时候问我 最多几轮", (await page.locator(P + ".te-grid > label").allInnerTexts()).join(" ")],
    ]);
    await browser.close();
  }
}

// ── by keyboard ───────────────────────────────────────────────────────────────
async function keyboard() {
  const { all: results, check } = A.checks();
  const s = await panel("list");
  const { page } = s;
  const here = () => page.evaluate(() => {
    const el = document.activeElement; if (!el) return null;
    const row = el.closest(".tc-row");
    const cs = row ? getComputedStyle(row) : null;
    return { tag: el.tagName, cls: String(el.className).split(" ").filter((c) => /tc-|link-btn|el-switch|pill|pg-/.test(c)).join("."), text: (el.innerText || el.getAttribute("aria-label") || "").trim().slice(0, 30), role: el.getAttribute("role"),
      rowOutline: cs ? `${cs.outlineStyle} ${cs.outlineWidth}` : "", describedby: el.getAttribute("aria-describedby") ? document.getElementById(el.getAttribute("aria-describedby"))?.innerText.trim().slice(0, 40) : "" };
  });
  await page.locator(P + ".pill.is-on").focus();
  const stops = [];
  for (let i = 0; i < 16; i += 1) { await page.keyboard.press("Tab"); const h = await here(); if (!h || !/tc-|link-btn|el-switch|pg-/.test(h.cls + h.tag)) break; stops.push(h); if (stops.length > 14) break; }
  console.log(stops.map((h, i) => `   ${i + 1}. ${h.text || h.tag}${h.role ? ` [${h.role}]` : ""}${h.describedby ? `  （说明：${h.describedby}）` : ""}`).join("\n"));
  const names = stops.filter((h) => /tc-row-main/.test(h.cls));
  check("每一行先到名字（它是进这一行的按钮）", names.length === 5, `${names.length} 个`);
  check("名字带着下面那句当说明，读屏听得到状态", names.every((h) => !!h.describedby), names.map((h) => h.describedby).join(" | "));
  check("焦点在名字上时，整行有 2px 的焦点环", names.every((h) => h.rowOutline === "solid 2px"), [...new Set(names.map((h) => h.rowOutline))].join(","));
  const order = stops.map((h) => /tc-row-main/.test(h.cls) ? "名" : /link-btn/.test(h.cls) ? "链" : /INPUT/.test(h.tag) || h.role === "switch" ? "开" : "?").join("");
  check("顺序是 名字 →（这一行的“看进度/重试”）→ 开关，一行一行来", /^(名链?开){5}/.test(order.replace(/\?/g, "")), order);
  // Enter on a name opens the task; back returns to the same row.
  await page.locator(P + ".tc-row-main").nth(1).focus();
  const title = await page.locator(P + ".tc-row-main").nth(1).innerText();
  await page.keyboard.press("Enter");
  await page.waitForTimeout(600);
  check("在名字上按回车打开这个任务", (await page.locator(P + ".tc-page-title").innerText().catch(() => "")) === title, title);
  await page.keyboard.press("Escape");
  await page.waitForTimeout(600);
  const back = await here();
  check("Esc 回到列表，焦点回到原来那一行的名字上", !!back && /tc-row-main/.test(back.cls) && back.text === title, back ? back.text : "");
  // The link in the second line is its own control: Enter on it does not open the task page.
  const link = page.locator(P + ".tc-row-line .link-btn").first();
  if (await link.count()) {
    const word = await link.innerText();
    await link.focus();
    const box = await link.boundingBox();
    check(`“${word}”有自己的点击区域，不被整行的按钮盖住`, await page.evaluate(([x, y]) => document.elementFromPoint(x, y)?.closest(".link-btn") !== null, [box.x + box.width / 2, box.y + box.height / 2]));
    // On a phone the target is 44 high, but the box (and so its focus ring) stays the line's.
    if (Number(viewport.split("x")[0]) <= 600) {
      const hits = await page.evaluate(([x, top, bottom]) => [top - 12, bottom + 12].map((y) => document.elementFromPoint(x, y)?.closest(".link-btn") !== null), [box.x + box.width / 2, box.y, box.y + box.height]);
      check(`手机上“${word}”的框和字一样高（焦点环贴着字），上下各多 12 也点得到`, box.height <= 24 && hits.every(Boolean), JSON.stringify({ h: box.height, hits }));
    }
  }
  const sw = page.locator(P + ".tc-row .el-switch").first();
  const sb = await sw.boundingBox();
  check("开关有自己的点击区域", await page.evaluate(([x, y]) => document.elementFromPoint(x, y)?.closest(".el-switch") !== null, [sb.x + sb.width / 2, sb.y + sb.height / 2]));
  const rowBox = await page.locator(P + ".tc-row").nth(1).boundingBox();
  check("点这一行的空白处也是打开它（名字的点击区域铺满整行）", await page.evaluate(([x, y]) => document.elementFromPoint(x, y)?.closest(".tc-row-main") !== null, [rowBox.x + rowBox.width * 0.55, rowBox.y + rowBox.height - 6]));
  await shot(page, "keys");
  await s.browser.close();
  return results;
}

(async () => {
  if (measuring) await measureAll();
  else console.log(`(${theme} ${viewport}: 只走键盘、拍图；量尺寸用默认的 paper 1440x900)`);
  console.log("\n## 40 · 只用键盘");
  const keys = await keyboard();
  const rows = all.flatMap((t) => t.rows);
  A.fs.writeFileSync(A.path.join(out, `tasks-${theme}-${viewport}.json`), JSON.stringify({ measured: all, keyboard: keys }, null, 1));
  const off = rows.filter((x) => !x.same).length, failed = keys.filter((k) => !k.ok).length;
  if (measuring) console.log(`\n合计 ${rows.length - off}/${rows.length} 处和稿一致，${off} 处不一样；键盘 ${keys.length - failed}/${keys.length}`);
  else console.log(`\n键盘 ${keys.length - failed}/${keys.length}`);
  if (off || failed) process.exitCode = 1;
})().catch((error) => { console.error(error); process.exit(1); });
