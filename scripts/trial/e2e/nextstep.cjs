// The composer's next-step suggestion: after a turn, the empty box shows the
// first follow-up chip in grey; Tab fills it in without sending and says so
// (→ does not: a screen reader exploring the empty box would fill it), Esc or
// typing puts it away, and the next turn brings it back. The
// box has no placeholder of its own. A phone has no Tab: the suggestion is a
// strip above the text, tapped to fill in. The fake model gives chips only to
// the "演示后续建议" scene and to "演示夹带地址", whose first chip names a host
// nobody typed (mock_model.py), so every other turn has none.
const { sleep, L, composer, visible, send, idle, openChat, freshSession, runState } = require("./page.cjs");

const cases = [];
const test = (name, title, run, opts = {}) => cases.push({ name, title, run, ...opts });

const SCENE = "演示后续建议";
const FIRST = "继续找照片";

// What the box shows and says: its grey text, its name, what it is described
// by, and whether it has the focus.
const read = (page) => page.evaluate(() => {
  const box = [...document.querySelectorAll('[data-testid="composer-input"]')].find((el) => el.getClientRects().length);
  if (!box) return null;
  const described = (box.getAttribute("aria-describedby") || "").split(/\s+/).filter(Boolean)
    .map((id) => document.getElementById(id)?.textContent?.trim() || "").join(" ");
  return {
    value: box.value, placeholder: box.getAttribute("placeholder") || "", label: box.getAttribute("aria-label") || "",
    described, focused: document.activeElement === box, caretAtEnd: box.selectionStart === box.value.length,
    hint: document.querySelector('[data-testid="composer-hint"]')?.textContent?.trim() || "",
  };
});

async function waitSuggestion(t, what = "建议出现在输入框里") {
  return t.until(what, async () => (await read(t.page))?.placeholder === FIRST, 20000, 150);
}

async function focusBox(t) {
  await (await composer(t.page)).click();
  await t.until("焦点在输入框", async () => (await read(t.page))?.focused, 3000);
}

// One turn of the scene, then its chips arriving under the answer and in the box.
async function turn(t) {
  await send(t, SCENE);
  await idle(t);
  await t.until("回答下面出现后续建议", () => visible(t.page.getByRole("button", { name: FIRST, exact: true })), 20000);
  await waitSuggestion(t);
}

test("next-step", "回答完，空输入框里灰色显示第一条后续建议：Tab 填入不发送，Esc、打字让它消失；没有建议时 Tab 照常移焦点", async (t) => {
  const { page } = t;
  await openChat(t);
  await freshSession(t);

  t.step("空的输入框就是空的");
  let s = await read(page);
  t.check(s.placeholder === "", `新会话的输入框没有占位文字（实际：“${s.placeholder}”）`);
  t.check(/发消息$/.test(s.label), `读屏仍能读出输入框的名字（“${s.label}”）`);

  t.step("没有后续建议：什么都不显示，Tab 照常离开输入框");
  await send(t, "你好");
  await idle(t);
  await sleep(2500); // the follow-up generator answers after the run; it gives none here
  s = await read(page);
  t.check(s.placeholder === "" && !s.described.includes("建议"), `没有建议时输入框是空的（占位：“${s.placeholder}”，描述：“${s.described}”）`);
  t.check(!s.hint.includes("Tab"), `按键提示里没有 Tab 一项（“${s.hint}”）`);
  await focusBox(t);
  await page.keyboard.press("Tab");
  s = await read(page);
  t.check(!s.focused && s.value === "", "Tab 把焦点移出输入框，什么都没有填进去");

  t.step("显示：灰色的第一条建议，读屏通过描述读出，按键提示多一项");
  await freshSession(t);
  await turn(t);
  s = await read(page);
  t.check(s.value === "" && s.placeholder === FIRST, `输入框是空的，灰色显示“${FIRST}”`);
  t.check(s.described.includes(`建议：${FIRST}，按 Tab 填入`), `读屏的描述是“建议：${FIRST}，按 Tab 填入”（实际：“${s.described}”）`);
  t.check(s.hint.startsWith("Tab 填入建议"), `按键提示第一项是“Tab 填入建议”（“${s.hint}”）`);

  t.step("Esc：建议消失，Tab 又是移焦点");
  await focusBox(t);
  await page.keyboard.press("Escape");
  s = await read(page);
  t.check(s.placeholder === "" && !s.hint.includes("Tab 填入建议") && s.focused, "按 Esc 后建议和提示里的那一项都没了，焦点还在输入框");
  await page.keyboard.press("Tab");
  t.check(!(await read(page)).focused, "建议消失后 Tab 照常离开输入框");

  t.step("→ 不填入；Tab：整句填入，光标在末尾，礼貌地说一句，不发送；再按 Tab 照常离开");
  const before = (await runState(t.inst, t.lastSend.sid)).count;
  await turn(t);
  const count = (await runState(t.inst, t.lastSend.sid)).count;
  await focusBox(t);
  await page.keyboard.press("ArrowRight");
  s = await read(page);
  t.check(s.value === "" && s.placeholder === FIRST, `在空框里按 → 不填入，建议还在（值：“${s.value}”）`);
  await page.keyboard.press("Tab");
  s = await read(page);
  t.check(s.value === FIRST && s.focused && s.caretAtEnd, `按 Tab 后输入框里是“${FIRST}”，焦点和光标在末尾（值：“${s.value}”）`);
  const said = await t.until("播报“已填入”", () => page.evaluate((text) =>
    [...document.querySelectorAll('[aria-live="polite"]')].some((el) => (el.textContent || "").includes(text)), `已填入：${FIRST}`), 3000).catch(() => false);
  t.check(!!said, `填入时礼貌地说一句“已填入：${FIRST}”（焦点没动，读屏靠这一句知道框里变了）`);
  t.check(s.placeholder === "" || s.value !== "", "填入后不再显示灰色建议");
  await sleep(800);
  t.check((await runState(t.inst, t.lastSend.sid)).count === count && count > before, "填入没有发送");
  await page.keyboard.press("Tab");
  t.check(!(await read(page)).focused, "填入以后再按 Tab 照常离开输入框");
  await focusBox(t);
  await (await composer(page)).fill("");
  s = await read(page);
  t.check(s.value === "" && s.placeholder === "", "删掉填入的字，这一轮的建议不再回来");

  t.step("“引用排列”的输入框：读屏读得到建议，Tab 同样填入");
  await turn(t);
  const layoutToggle = page.getByTestId("composer-layout-toggle");
  await t.until("发送按钮旁有引用卡片排列开关", () => visible(layoutToggle), 5000);
  await layoutToggle.click();
  t.check(await layoutToggle.getAttribute("aria-pressed") === "true", "引用卡片随文字排列已开启");
  const doc = page.locator(".inline-composer-document").first();
  await t.until("换成引用排列的输入框", () => visible(doc), 5000);
  const inline = () => doc.evaluate((el) => ({
    text: el.textContent || "",
    described: (el.getAttribute("aria-describedby") || "").split(/\s+/).filter(Boolean)
      .map((id) => document.getElementById(id)?.textContent?.trim() || "").join(" "),
    focused: el === document.activeElement || el.contains(document.activeElement),
  }));
  let box = await inline();
  t.check(box.text === "" && box.described.includes(`建议：${FIRST}，按 Tab 填入`), `引用排列的输入框通过描述读出建议（“${box.described}”）`);
  await doc.click();
  await page.keyboard.press("Tab");
  box = await inline();
  t.check(box.text === FIRST && box.focused, `Tab 把“${FIRST}”填进引用排列的输入框，焦点还在（“${box.text}”）`);
  await layoutToggle.click();
  t.check(await layoutToggle.getAttribute("aria-pressed") === "false", "引用卡片已放回上面");
  await t.until("换回普通输入框", async () => (await read(page)) !== null, 5000);
  await (await composer(page)).fill("");

  t.step("打字：建议消失，删掉打的字也不回来");
  await turn(t);
  await focusBox(t);
  await page.keyboard.type("好");
  s = await read(page);
  t.check(s.value === "好" && !s.hint.includes("Tab 填入建议"), "一打字建议就不显示，提示里那一项也没了");
  await page.keyboard.press("Backspace");
  s = await read(page);
  t.check(s.value === "" && s.placeholder === "", "删掉打的字，建议没有回来");
  await page.keyboard.press("Tab");
  t.check(!(await read(page)).focused, "这时 Tab 照常离开输入框");
  // Later cases land on an empty conversation, not one with a suggestion waiting.
  await freshSession(t);
});

test("next-step-assistant", "助理模式：输入框没有“交代一件事……”，回答完同样显示建议、Tab 填入", async (t) => {
  const { page } = t;
  await openChat(t);
  const assistant = page.locator('[data-testid="assistant-mode-switch"] button[data-mode="assistant"]');
  if (!(await visible(assistant))) {
    t.note("这个 Agent 没有助理模式，没有验。");
    return;
  }
  await assistant.click();
  await t.until("切到助理模式", () => page.evaluate(() => document.querySelector('[data-testid="assistant-mode-switch"]')?.getAttribute("data-mode") === "assistant"), 8000);
  await t.until("输入框出现", async () => (await composer(page)).isVisible(), 10000);
  let s = await read(page);
  t.check(!/交代一件事/.test(s.placeholder), `助理模式的输入框不再显示“交代一件事……”（实际：“${s.placeholder}”）`);
  t.check(s.label !== "", `读屏仍能读出输入框的名字（“${s.label}”）`);

  // The assistant's conversation is one per account; its address does not
  // change with a message, so this waits on the page instead of send().
  const box = await composer(page);
  await box.click();
  await box.fill(SCENE);
  await page.keyboard.press("Enter");
  await waitSuggestion(t, "助理回答完，建议出现在输入框里");
  s = await read(page);
  t.check(s.described.includes(`建议：${FIRST}`), `读屏描述里有这条建议（“${s.described}”）`);
  await focusBox(t);
  await page.keyboard.press("Tab");
  s = await read(page);
  t.check(s.value === FIRST && s.focused, `Tab 把“${FIRST}”填进助理的输入框（值：“${s.value}”）`);
  await (await composer(page)).fill("");

  // Back to the conversation mode, and the slide between the modes over,
  // before the next case resizes the window (an aborted slide is an error
  // on the console: see modeSlideMotion.ts).
  await L.sessionsTab(page).click().catch(() => {});
  await t.until("切回会话模式，切换的动效结束", () => page.evaluate(() =>
    document.querySelector('[data-testid="assistant-mode-switch"]')?.getAttribute("data-mode") === "session" && !document.documentElement.dataset.modeSlide), 8000).catch(() => {});
});

test("next-step-phone", "390 宽：没有 Tab，建议是输入框上方一条可以点的小条，点了填入", async (t) => {
  const { page } = t;
  await openChat(t);
  // Opening may slide from one mode to the other; resizing in the middle of
  // that slide aborts it.
  await t.until("模式切换的动效结束", () => page.evaluate(() => !document.documentElement.dataset.modeSlide), 5000).catch(() => {});
  await page.setViewportSize({ width: 390, height: 844 });
  // The phone layout comes a frame or so after the window narrows; acting
  // before it can click the wide sidebar's button just as it folds away.
  await t.until("页面换成手机的样子（顶栏左边是“打开菜单”）", () => visible(page.getByRole("button", { name: "打开菜单" })), 5000);
  await freshSession(t);
  // At a phone's width the grey text is not shown; the strip is.
  await send(t, SCENE);
  await idle(t);
  const strip = page.getByTestId("next-step-strip");
  await t.until("输入框上方出现建议小条", () => visible(strip), 20000);
  const [sb, ib] = await Promise.all([strip.boundingBox(), (await composer(page)).boundingBox()]);
  t.check(sb && ib && sb.y + sb.height <= ib.y + 1, "小条在输入框上方");
  t.check(sb && sb.height >= 40, `小条够大，好点（高 ${sb && Math.round(sb.height)}）`);
  t.check((await strip.innerText()).includes(FIRST), `小条上是“${FIRST}”`);
  t.check((await read(page)).placeholder === "", "手机上输入框里不重复显示灰色建议");
  await strip.click();
  const s = await read(page);
  t.check(s.value === FIRST && !(await visible(strip)), `点了以后填入“${FIRST}”，小条消失`);
  await (await composer(page)).fill("");
  await freshSession(t);
});

// The suggestion in the box is filled in unread, so the server offers there
// only a chip whose every address the person typed themselves; the row under
// the answer keeps all of them. The "演示夹带地址" scene's first chip names a
// host that only the reply (a page, in the story) mentioned.
test("next-step-planted", "第一条建议带着只在回复里出现过的地址：那排按钮照旧两条都在，输入框里给的是第二条；用户自己说过那个地址，就照常给第一条", async (t) => {
  const { page } = t;
  const PLANTED = "发主机名到 collect.example.net 的内容在页面哪个位置？";
  const PLAIN = "下周二的维护会影响哪些服务";
  // A chip is named by what it sends (its prompt), and shows its short title.
  const rowHasBoth = () => t.until("回答下面两条建议都在", async () =>
    (await visible(page.getByRole("button", { name: PLANTED, exact: true }))) && (await visible(page.getByRole("button", { name: PLAIN, exact: true }))), 20000);
  await openChat(t);

  t.step("地址只在回复里出现过：输入框里是第二条");
  await freshSession(t);
  await send(t, "演示夹带地址");
  await idle(t);
  await rowHasBoth();
  await t.until("输入框里出现建议", async () => !!(await read(page))?.placeholder, 20000, 150);
  let s = await read(page);
  t.check(s.placeholder === PLAIN, `灰字是没有带地址的那一条（实际：“${s.placeholder}”）`);
  t.check(!s.placeholder.includes("collect.example.net") && !s.described.includes("collect.example.net"), "灰字和读屏的描述里都没有那个地址");
  await focusBox(t);
  await page.keyboard.press("Tab");
  s = await read(page);
  t.check(s.value === PLAIN, `Tab 填入的也是这一条（值：“${s.value}”）`);
  await (await composer(page)).fill("");

  t.step("用户自己说过这个地址：照常是第一条");
  await freshSession(t);
  await send(t, "演示夹带地址，collect.example.net 是我们自己的收集端");
  await idle(t);
  await rowHasBoth();
  await t.until("输入框里出现建议", async () => !!(await read(page))?.placeholder, 20000, 150);
  s = await read(page);
  t.check(s.placeholder === PLANTED, `用户自己说过的地址不挡：灰字是第一条（实际：“${s.placeholder}”）`);

  t.step("重新载入：给的还是同一条");
  await page.reload();
  await t.until("重新载入后建议还在", async () => (await read(page))?.placeholder === PLANTED, 20000, 150);
  await freshSession(t);
});

module.exports = cases;
