// Walkthrough 5, 8–15, 21, 23, 25, 44, 45: the conversation page's shell and body, as alice.
const fs = require("fs");
const path = require("path");
const { P, open, sleep, focusInfo, tabTo, sideways, nameless, finish, walk } = require("./kit.cjs");
const state = require("./kit.cjs").state();
const { visible, L } = P;
const only = process.argv[2] ? process.argv[2].split(",") : null;
const want = (k) => !only || only.includes(k);
const FILES = path.join(require("./kit.cjs").WORK, "recheck-files");
fs.mkdirSync(FILES, { recursive: true });
fs.writeFileSync(path.join(FILES, "笔记.md"), "# 周会笔记\n\n- 发布排在周四\n");
fs.writeFileSync(path.join(FILES, "run.log"), "12:00 start\n12:01 done\n");
fs.writeFileSync(path.join(FILES, "tool.exe"), "MZ");

async function chat(prefix, opts = {}) {
  const t = await open(prefix, { url: state.chat, ...opts });
  const tab = L.sessionsTab(t.page);
  if (await visible(tab)) { await (await P.topmost(tab, 1500)).click({ timeout: 3000 }).catch(() => {}); await sleep(700); }
  await t.page.mouse.move(1420, 450);
  return t;
}

async function item5(t) {
  const { page } = t;
  t.step("清单 5：用鼠标点侧栏的一行，直接打字");
  const row = page.locator("aside").first().getByText("你好", { exact: true }).first();
  await t.click(row);
  await sleep(1200);
  const f = await focusInfo(page);
  const inBox = await P.focusInComposer(page);
  t.check(inBox, `点了一行之后焦点在输入框里（${f.tag} ${f.name}）`);
  await page.keyboard.type("接着说");
  const value = await (await P.composer(page)).inputValue().catch(async () => (await P.composer(page)).innerText());
  t.check(/接着说/.test(value), `直接打的字进了输入框（“${value}”）`);
  await t.shot("01-picked-and-typed");
  await (await P.composer(page)).fill("");
}

async function item8(t) {
  const { page } = t;
  t.step("清单 8：空的新会话里先选模型");
  await P.freshSession(t);
  const model = page.getByRole("button", { name: /demo-model/ }).first();
  t.check(await visible(model), "空会话里看得到模型按钮");
  const disabled = await model.isDisabled().catch(() => true);
  t.check(!disabled, "模型按钮能点（不再是灰的）");
  await t.click(model);
  await sleep(400);
  await t.shot("02-draft-model-menu");
  const option = page.getByRole("menuitemradio", { name: /demo-fast/ }).first();
  if (await visible(option)) await t.click(option); else t.check(false, "菜单里没有 demo-fast");
  await sleep(300);
  await P.send(t, "快答：现在用的哪个模型");
  await P.idle(t, 30000);
  await sleep(800);
  const text = await P.mainText(page);
  t.check(/demo-fast/.test(text), `第一句就用了选的模型（回答下面写的：${(text.match(/demo-[a-z]+/g) || []).join("、")}）`);
  await t.shot("03-draft-model-used");
}

async function items9_10(t) {
  const { page } = t;
  t.step("清单 9：附件（＋菜单、.md/.log 收不收、拒绝的提示）");
  await P.freshSession(t);
  const plus = page.getByRole("button", { name: "添加文件" }).filter({ visible: true }).first();
  const plusName = await plus.getAttribute("aria-label").catch(() => "");
  await t.click(plus);
  await sleep(400);
  const menu = (await page.getByRole("menuitem").allInnerTexts()).map((s) => s.replace(/\s+/g, " ").trim());
  t.note(`＋（${plusName}）菜单：${menu.join(" / ")}`);
  await t.shot("04-plus-menu", page.getByRole("menu").first());
  const upload = page.getByRole("menuitem", { name: /文件|上传|附件/ }).first();
  const [chooser] = await Promise.all([page.waitForEvent("filechooser", { timeout: 5000 }).catch(() => null), upload.click().catch(() => {})]);
  if (!chooser) { t.check(false, "＋菜单里点“文件”没有打开选择文件"); return; }
  await chooser.setFiles([path.join(FILES, "笔记.md"), path.join(FILES, "run.log")]);
  await sleep(1200);
  const col = await P.columnText(page);
  t.check(/笔记\.md/.test(col) && /run\.log/.test(col), ".md 和 .log 都收下了（输入框上方有两个附件）");
  t.check(!/不支持/.test(col), "没有“不支持”的提示");
  await t.shot("05-attached-text-files");
  // An unsupported kind, for the wording of the refusal.
  await t.click(plus); await sleep(300);
  const [c2] = await Promise.all([page.waitForEvent("filechooser", { timeout: 5000 }).catch(() => null), page.getByRole("menuitem", { name: /文件|上传|附件/ }).first().click().catch(() => {})]);
  if (c2) {
    await c2.setFiles([path.join(FILES, "tool.exe")]);
    await sleep(900);
    const tip = (await page.locator('[role=alert], [role=status], .el-message, .el-notification').allInnerTexts().catch(() => [])).join(" ").replace(/\s+/g, " ");
    t.note(`拒绝 .exe 的提示：${tip || "（没看到提示）"}`);
    await t.shot("06-refused-exe");
  }
  t.step("清单 10：带附件的第一句话，标题先写话");
  const box = await P.composer(page);
  await box.click();
  await box.fill("看看这份周会笔记");
  await page.keyboard.press("Enter");
  const sid = decodeURIComponent(await t.until("会话编号", async () => (page.url().match(/[?&]c=([^&#]+)/) || [])[1], 15000));
  t.sessions.add(sid); t.lastSend = { sid, before: 0 };
  await P.idle(t, 30000);
  await sleep(1500);
  const side = await page.locator("aside").first().innerText();
  const firstRow = side.split("\n").find((l) => /周会笔记|笔记\.md/.test(l)) || "";
  t.check(/^看看这份周会笔记/.test(firstRow.trim()), `侧栏里这场会话的标题：“${firstRow.trim()}”`);
  await t.shot("07-title-words-first", page.locator("aside").first());
}

async function items11_12(t) {
  const { page } = t;
  t.step("清单 11：运行中追发，排队那句的按钮");
  await P.freshSession(t);
  await P.send(t, "跑久一点");
  await sleep(1200);
  const box = await P.composer(page);
  await box.fill("顺便把结果写短一点");
  await page.keyboard.press("Enter");
  await sleep(900);
  const queued = page.getByText("顺便把结果写短一点").last();
  const bar = queued.locator("xpath=ancestor::*[.//button][1]");
  const buttons = (await bar.getByRole("button").allInnerTexts().catch(() => [])).map((s) => s.trim()).filter(Boolean);
  const labels = await bar.getByRole("button").evaluateAll((els) => els.map((e) => e.getAttribute("aria-label") || e.innerText.trim())).catch(() => []);
  t.check(labels.some((s) => /现在就说/.test(s)) && !labels.some((s) => /立即引导/.test(s)), `排队那句的按钮：${labels.join(" / ") || buttons.join(" / ")}`);
  await t.shot("08-queued-buttons");
  t.step("清单 12：停下之后（定了不改，只看现在的样子）");
  await (await P.composer(page)).focus();
  await page.keyboard.press("Escape");
  await sleep(1800);
  const col = (await P.columnText(page)).replace(/\s+/g, " ");
  t.note(`停下后：${(col.match(/(已停止[^。]{0,20}|等待你继续发送[^。]{0,10})/g) || []).join(" ｜ ") || col.slice(-160)}`);
  await t.shot("09-stopped-with-queue");
}

async function item13(t) {
  const { page, inst } = t;
  t.step("清单 13：失败后点“重试”");
  await P.freshSession(t);
  const sid = await P.send(t, "演示服务商报错");
  await P.idle(t, 40000);
  const retry = L.main(page).getByRole("button", { name: "重试", exact: true });
  t.must(await visible(retry), "失败的卡片上有“重试”");
  await t.shot("10-failed-card");
  await t.click(retry);
  await sleep(4000);
  const text = await P.mainText(page);
  t.check(/重试了这一轮/.test(text), "对话里写一行“重试了这一轮”");
  const bubbles = await page.locator("main").getByText("继续", { exact: true }).count();
  t.check(bubbles === 0, `没有一条“继续”的气泡（${bubbles} 个）`);
  await t.shot("11-after-retry");
  await P.api(inst, "POST", `/api/sessions/${sid}/control`, { action: "cancel" }).catch(() => {});
}

async function items14_15(t) {
  const { page } = t;
  t.step("清单 14、15：确认卡写在哪里跑，没有五分钟倒计时");
  await P.freshSession(t);
  await P.send(t, "演示只读命令");
  await P.waitGate(t);
  const card = L.gate(page);
  const words = (await card.innerText()).replace(/\s+/g, " ");
  t.check(!/[0-9a-f]{16}/.test(words), `卡片上没有账号编号：${words.slice(0, 160)}`);
  t.check(/工作区/.test(words), "写明在工作区的哪里跑");
  t.check(!/\d:\d\d 后按拒绝/.test(words), "没有“5:00 后按拒绝处理”的倒计时");
  await t.shot("12-gate-where", card);
  // Keyboard: Enter on an empty composer allows.
  await (await P.composer(page)).focus();
  await t.press("Enter");
  await P.idle(t, 30000);
  t.check(/看完了/.test(await P.mainText(page)), "回车允许，命令跑完");
}

async function items21_23(t) {
  const { page } = t;
  t.step("清单 21：右侧面板开着、输入框变窄时模型按钮的名字");
  await page.locator("aside").first().getByText("你好", { exact: true }).first().click();
  await sleep(800);
  const rail = page.getByRole("button", { name: /工作区文件/ }).first();
  if (await visible(rail)) await rail.click();
  await sleep(1000);
  const model = page.locator("main").getByRole("button", { name: /demo-/ }).first();
  const label = await model.evaluate((el) => ({ aria: el.getAttribute("aria-label") || "", text: el.innerText.trim(), w: Math.round(el.getBoundingClientRect().width) })).catch(() => null);
  t.check(label && (label.aria || label.text), `模型按钮有名字（aria-label “${label && label.aria}”，字 “${label && label.text}”，宽 ${label && label.w}）`);
  await t.shot("13-narrow-composer");
  if (await visible(rail)) await rail.click();
  await sleep(600);
  t.step("清单 23：上下文面板 k/K 写法");
  const ring = page.getByRole("button", { name: /^上下文用量/ }).first();
  const ringName = await ring.getAttribute("aria-label").catch(() => "");
  await t.click(ring);
  await sleep(1200);
  const panel = page.getByRole("dialog").last();
  const ptext = ((await panel.innerText().catch(() => "")) + " " + ringName).replace(/\s+/g, " ");
  const units = [...new Set(ptext.match(/\d(?:\.\d)?\s?[kK]\b/g) || [])];
  const lower = units.some((u) => /k$/.test(u)); const upper = units.some((u) => /K$/.test(u));
  t.check(!(lower && upper), `面板和圆环里的写法一致（${units.join("、")}）`);
  await t.shot("14-context-panel", panel);
  await t.press("Escape");
}

async function item25(t) {
  const { page } = t;
  t.step("清单 25：侧栏搜索的引文没有 Markdown 记号");
  await P.freshSession(t);
  await P.send(t, "很长");
  await P.idle(t, 40000);
  await sleep(600);
  const search = L.searchSessions(page);
  await search.click();
  await page.keyboard.type("下面一共", { delay: 40 });
  await sleep(2000);
  const side = (await page.locator("aside").first().innerText()).replace(/\n+/g, " ｜ ");
  t.check(/下面一共/.test(side) && !/没有标题或内容匹配/.test(side), "说过的话搜得到");
  t.check(!/#{2,3} /.test(side) && !/`/.test(side), `引文里没有 ## 和反引号：${side.slice(0, 220)}`);
  await t.shot("15-side-search-quote", page.locator("aside").first());
  await search.fill("");
}

async function item3b(t) {
  const { page } = t;
  t.step("清单 3：首页搜索结果用键盘进，落在那句话上");
  await page.goto(`${t.inst.app}/manage`, { waitUntil: "load" });
  await sleep(900);
  await page.getByRole("searchbox", { name: "搜索 Agent 和会话" }).click();
  await page.keyboard.type("下面一共", { delay: 30 });
  await sleep(1800);
  const reach = await tabTo(t, (i) => i.tag === "a" && /很长/.test(i.name), 8);
  t.check(reach.n !== null, `Tab ${reach.n ?? "＞8"} 次到结果（${reach.path.join(" → ")}）`);
  await t.press("Enter");
  await t.until("进到那场会话", () => /[?&]c=/.test(page.url()), 8000).catch(() => {});
  await sleep(2500);
  const where = await page.evaluate(() => {
    const marks = [...document.querySelectorAll("main mark, main [data-search-hit], main .search-hit, main .is-hit, main [class*=highlight]")];
    const vis = marks.filter((m) => { const r = m.getBoundingClientRect(); return r.height && r.top >= 0 && r.bottom <= innerHeight; });
    return { url: location.search, marks: marks.length, visible: vis.length, text: vis.map((m) => m.textContent.trim()).slice(0, 3) };
  });
  t.check(where.visible > 0, `落在那句话上（地址 ${where.url.slice(0, 60)}…；看得见的高亮 ${where.visible}/${where.marks}：${where.text.join("、")}）`);
  await t.shot("18-search-landed-on-sentence");
}

async function items44_45(t) {
  const { page } = t;
  t.step("清单 44：内容不满一屏时没有“回到底部”");
  await page.locator("aside").first().getByText("写几个文件", { exact: true }).first().click();
  await sleep(1000);
  const line = L.processLine(page);
  if (await visible(line)) await line.click();
  await sleep(900);
  const pill = await visible(page.getByTestId("jump-bottom"));
  const fits = await page.evaluate(() => { const el = document.querySelector("main .conversation"); return el ? el.scrollHeight <= el.clientHeight + 2 : null; });
  t.check(!(fits && pill), `展开步骤后：内容${fits ? "不满一屏" : "超过一屏"}，回到底部${pill ? "显示" : "不显示"}`);
  await t.shot("16-steps-open-no-pill");
  t.step("清单 45：左边缘的半个小按钮，快捷卡片进了＋菜单");
  const edge = await page.evaluate(() => {
    const out = [];
    for (const el of document.querySelectorAll("button")) {
      const r = el.getBoundingClientRect();
      if (r.width && r.height && r.width < 30 && r.height < 60) {
        const main = document.querySelector("main"); const m = main ? main.getBoundingClientRect() : { left: 0 };
        if (Math.abs(r.left - m.left) < 3 || r.left < 3) out.push((el.getAttribute("aria-label") || el.innerText || "?").trim().slice(0, 20));
      }
    }
    return out;
  });
  t.check(!edge.length, `对话栏左边缘没有贴边的小按钮${edge.length ? "：" + edge.join("、") : ""}`);
  const plus = page.locator("main").getByRole("button", { name: /添加|附件|更多|＋/ }).filter({ visible: true }).first();
  await plus.click().catch(() => {});
  await sleep(400);
  const menu = (await page.getByRole("menuitem").allInnerTexts()).map((s) => s.replace(/\s+/g, " ").trim());
  t.check(menu.some((s) => /快捷卡片/.test(s)), `＋菜单里有快捷卡片：${menu.join(" / ")}`);
  await t.shot("17-plus-menu-cards", page.getByRole("menu").first());
  await t.press("Escape");
}

(async () => {
  if (want("5")) await walk(item5, await chat("w05-pick"));
  if (want("8")) await walk(item8, await chat("w08-draft-model"));
  if (want("9")) await walk(items9_10, await chat("w09-attach"));
  if (want("11")) await walk(items11_12, await chat("w11-queue"));
  if (want("13")) await walk(item13, await chat("w13-retry"));
  if (want("14")) await walk(items14_15, await chat("w14-gate"));
  if (want("21")) await walk(items21_23, await chat("w21-composer"));
  if (want("25")) await walk(item25, await chat("w25-search"));
  if (want("44")) await walk(items44_45, await chat("w44-edge"));
  if (want("3")) await walk(item3b, await chat("w03-search"));
  await finish("w2.json");
})();
