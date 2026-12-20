// The conversation page at phone width (ui-details 13): one column. The two
// icon rails are in a drawer the top bar's menu button opens; the top bar
// holds the menu, the name and a new conversation; the composer is one row
// with the model and when-to-ask in its add menu; a confirmation rises from
// the foot of the window.
const { sleep, L, composer, visible, send, waitGate, freshSession } = require("./page.cjs");

const cases = [];
const test = (name, title, run, opts = {}) => cases.push({ name, title, run, ...opts });

const box = (locator) => locator.first().evaluate((el) => {
  const r = el.getBoundingClientRect();
  return { x: Math.round(r.left), y: Math.round(r.top), w: Math.round(r.width), h: Math.round(r.height) };
});

test("phone", "390 宽：图标栏收进抽屉，顶栏是菜单、名字、新会话，输入框一行，确认从底部升起", async (t) => {
  const { page } = t;
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto(t.inst.chat, { waitUntil: "load" });
  await t.until("输入框出现", async () => (await composer(page)).isVisible(), 20000);
  const menu = page.getByRole("button", { name: "打开菜单" });
  const title = page.getByRole("button", { name: /更多操作$/ });
  const closeDrawer = page.getByRole("button", { name: "关闭菜单" });

  t.step("切到“会话”：对话模式在名字下面的菜单里");
  t.must(await visible(title), "顶栏中间是 Agent 的名字，点开是菜单");
  await title.click();
  const sessionMode = page.getByRole("menuitemradio", { name: "会话", exact: true });
  await t.until("名字下面的菜单打开", () => visible(sessionMode), 5000);
  t.check(await visible(page.getByRole("menuitem", { name: "复制路径" })), "菜单里有工作区的“复制路径”");
  if ((await sessionMode.getAttribute("aria-checked")) === "true") await page.keyboard.press("Escape");
  else await sessionMode.click();
  await t.until("会话模式下顶栏左边是“打开菜单”", () => visible(menu), 10000);
  // The page may have come back to the conversation it was last on; the case
  // starts from an empty one (the top bar's "新会话").
  await freshSession(t);

  t.step("页面骨架");
  // Leaving assistant mode slides the page; the bar is measured once it has settled.
  const topBar = page.getByRole("toolbar", { name: "顶栏" });
  await t.until("换到会话模式的动效结束", async () => (await box(topBar)).w === 390, 5000).catch(() => {});
  const bar = await box(topBar);
  t.check(bar.w === 390 && bar.h === 52, `顶栏和窗口一样宽、52 高（${bar.w}×${bar.h}）`);
  for (const [name, button] of [["打开菜单", menu], ["新会话", L.newSession(page)]]) {
    const b = await box(button);
    t.check(b.w >= 44 && b.h >= 44, `“${name}”不小于 44×44（${b.w}×${b.h}）`);
  }
  t.check(!(await visible(page.getByRole("toolbar", { name: "面板切换" }))), "右侧图标栏不在页面边上");
  t.check(!(await visible(closeDrawer)), "会话列表（抽屉）是关着的");
  t.check(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth), "没有比窗口宽的东西");

  t.step("输入框是一行：添加、文字、发送");
  const input = await composer(page);
  const add = page.getByRole("button", { name: /^添加文件/ });
  const ib = await box(input), ab = await box(add), sb = await box(L.send(page));
  t.check(ab.w === 44 && ab.h === 44 && sb.w === 44 && sb.h === 44, `“添加”和“发送”都是 44×44（${ab.w}×${ab.h}、${sb.w}×${sb.h}）`);
  t.check(ab.x < ib.x && sb.x > ib.x && Math.abs(ab.y - sb.y) <= 1 && ib.y >= ab.y - 1 && ib.y + ib.h <= ab.y + ab.h + 1, "三者在同一行");
  await add.click();
  await t.until("“添加”菜单打开", () => visible(page.getByRole("menuitemradio", { name: "只问命令" })), 5000);
  t.check((await page.getByRole("menuitemradio", { name: /demo-model/ }).count()) > 0, "“添加”菜单里有模型");
  t.check((await page.getByRole("menuitemradio", { name: "每步都问" }).count()) > 0, "“添加”菜单里有“什么时候问我”的各档");
  await page.keyboard.press("Escape");

  t.step("确认卡从底部升起");
  await send(t, "帮我评估一下这个工作区");
  await waitGate(t);
  const sheet = await box(L.gate(page).locator("[data-gate-id]"));
  t.check(sheet.x === 0 && sheet.w === 390 && sheet.y + sheet.h === 844, `确认卡和窗口一样宽、贴着底边（x ${sheet.x}，宽 ${sheet.w}，底 ${sheet.y + sheet.h}）`);
  t.check(!(await input.isVisible().catch(() => false)), "确认卡出现时输入框让位");
  const allow = await box(L.gateAllow(page));
  t.check(allow.h >= 44 && allow.w >= 300, `“允许”是一整行、不小于 44 高（${allow.w}×${allow.h}）`);
  // Two answers, full width, and one line of small text under them (ux-decisions-20261114 #2): nothing that allows for good sits beside 允许.
  const answers = (await L.gate(page).locator("button[data-gate-answer]").allInnerTexts()).map((s) => s.replace(/\s+/g, " ").trim());
  t.check(answers.length === 2, `底部面板上只有“允许”“拒绝”两个回答（${answers.join(" / ")}）`);
  const more = L.gateMore(page).first();
  if (await visible(more)) {
    const m = await box(more);
    t.check(/更多选项/.test(await more.innerText()) && m.y > allow.y, `下面一行是“更多选项”（${Math.round(m.y - allow.y)} 在“允许”下面）`);
  } else t.check(false, "下面一行是“更多选项”");
  // Answer whatever is asked until the run is over and the composer is back.
  let quiet = 0;
  await t.until("回答完确认，这一轮结束，输入框回来", async () => {
    if (await visible(L.gateAllow(page))) { await L.gateAllow(page).first().click().catch(() => {}); quiet = 0; return false; }
    const done = await (await composer(page)).isVisible().catch(() => false) && !(await visible(L.stop(page)));
    quiet = done ? quiet + 1 : 0;
    return quiet >= 3;
  }, 60000, 300);

  t.step("抽屉：会话列表和面板的入口");
  await menu.click();
  await t.until("抽屉打开", () => visible(closeDrawer), 5000);
  await sleep(400);
  const drawer = await box(L.sidebar(page));
  t.check(drawer.x === 0 && drawer.w <= 340, `抽屉从左边出来，不占满窗口（宽 ${drawer.w}）`);
  t.check(await page.evaluate(() => !!document.activeElement && !!document.activeElement.closest("aside")), "焦点进了抽屉");
  const panels = L.sidebar(page).getByRole("toolbar", { name: "面板切换" });
  t.check(await visible(panels) && (await panels.getByRole("button").count()) >= 3, "面板的入口在抽屉里");
  await page.keyboard.press("Escape");
  await t.until("Esc 关掉抽屉", async () => !(await visible(closeDrawer)), 5000);
  t.check(await page.evaluate(() => document.activeElement?.getAttribute("aria-label") === "打开菜单"), "焦点回到“打开菜单”");

  t.step("从抽屉打开一个面板");
  await menu.click();
  await t.until("抽屉打开", () => visible(closeDrawer), 5000);
  await panels.getByRole("button").first().click();
  const closePanel = page.getByRole("button", { name: "关闭", exact: true });
  await t.until("面板打开，抽屉收起", async () => (await visible(closePanel)) && !(await visible(closeDrawer)), 8000);
  const panel = await box(page.locator("[data-region='panel']"));
  t.check(panel.w === 390, `面板盖住整个窗口（宽 ${panel.w}）`);
  await closePanel.first().click();
  await t.until("关掉面板，回到会话", async () => (await composer(page)).isVisible().catch(() => false), 8000);
  const back = await box(page.getByRole("main").first());
  t.check(back.w === 390, `关掉面板后会话立刻回到整个窗口宽（${back.w}）`);
});

test("phone-assistant", "390 宽的助理模式：顶栏下一条“会话”，点开是整屏，面板的入口在里面", async (t) => {
  const { page } = t;
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto(t.inst.chat, { waitUntil: "load" });
  await t.until("输入框出现", async () => (await composer(page)).isVisible(), 20000);
  const title = page.getByRole("button", { name: /更多操作$/ });

  t.step("切到“助理”");
  await title.click();
  const assistantMode = page.getByRole("menuitemradio", { name: "助理", exact: true });
  await t.until("名字下面的菜单打开", () => visible(assistantMode), 5000);
  if ((await assistantMode.getAttribute("aria-checked")) === "true") await page.keyboard.press("Escape");
  else await assistantMode.click();
  const strip = page.getByTestId("assistant-sessions-strip");
  await t.until("顶栏下出现“会话”那一条", () => visible(strip), 10000);
  await t.until("换到助理模式的动效结束", async () => (await box(page.getByRole("main").first())).w === 390, 5000).catch(() => {});

  t.step("页面骨架");
  const main = await box(page.getByRole("main").first());
  t.check(main.w === 390, `会话占满窗口的宽（${main.w}），右侧图标栏不在页面边上`);
  t.check(!(await visible(page.getByRole("button", { name: "打开菜单" }))), "助理模式没有抽屉，顶栏左边没有“打开菜单”");
  const sb = await box(strip);
  t.check(sb.y === 52 && sb.h >= 44 && sb.w === 390, `“会话”那一条紧贴顶栏下面、不小于 44 高（y ${sb.y}，${sb.w}×${sb.h}）`);
  t.check(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth), "没有比窗口宽的东西");

  t.step("点开是整屏，面板的入口在里面");
  await strip.click();
  const sheet = page.getByTestId("assistant-sessions");
  const back = sheet.getByRole("button", { name: "返回" });
  await t.until("整屏的会话页打开", () => visible(back), 5000);
  const sh = await box(sheet);
  t.check(sh.x === 0 && sh.y === 0 && sh.w === 390 && sh.h === 844, `它盖住整个窗口（${sh.w}×${sh.h}）`);
  const panels = sheet.getByRole("toolbar", { name: "面板切换" });
  t.check(await visible(panels) && (await panels.getByRole("button").count()) >= 3, "面板的入口在这一页里");
  await panels.getByRole("button").first().click();
  const closePanel = page.getByRole("button", { name: "关闭", exact: true });
  await t.until("面板打开", () => visible(closePanel), 8000);
  t.check((await box(page.locator("[data-region='panel']"))).w === 390, "面板盖住整个窗口");
  await closePanel.first().click();
  await t.until("关掉面板，回到会话那一页", async () => (await visible(back)) && !(await visible(closePanel)), 8000);
  await back.click();
  await t.until("返回，回到和助理的对话", async () => (await composer(page)).isVisible().catch(() => false), 8000);
});

module.exports = cases;
