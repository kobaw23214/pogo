// Walkthrough 1, 2, 3, 4, 32 (yesterday's rows), 38, 39, 40 on alice's pages.
const fs = require("fs");
const { P, open, sleep, focusInfo, tabTo, sideways, nameless, finish, walk, WORK } = require("./kit.cjs");
const state = require("./kit.cjs").state();
const { visible } = P;
const only = process.argv[2] ? process.argv[2].split(",") : null;
const want = (k) => !only || only.includes(k);

async function signIn(t) {
  const { page } = t;
  const heading = page.getByRole("heading", { name: /回到你的\s*工作空间/ });
  await t.until("落地页或登录框", async () => (await visible(heading)) || (await visible(page.getByRole("button", { name: /^进入工作空间/ }))), 15000);
  if (!(await visible(heading))) await t.click(page.getByRole("button", { name: /^进入工作空间/ }).first());
  await t.until("登录框", () => visible(heading), 5000);
  await sleep(500);
  const f0 = await focusInfo(page);
  t.check(/账号/.test(f0.name) || f0.tag === "input", `登录框一打开焦点就在账号框（${f0.name || f0.tag}）`);
  await t.shot("01-door", page.getByRole("dialog").first());
  const password = fs.readFileSync(`${WORK}/accounts/alice.password`, "utf8").trim();
  await page.keyboard.type("alice"); await t.press("Tab");
  await page.keyboard.type(password); await t.press("Enter");
  await t.until("进到首页", () => visible(page.getByRole("heading", { name: "我的 Agent", level: 1 })), 15000);
  await sleep(900);
}

async function item1(t) {
  t.step("清单 1：回车登录后标题上不画焦点环");
  await signIn(t);
  const f = await focusInfo(t.page);
  t.check(f.tag === "h1" || /我的 Agent/.test(f.name), `焦点落在“我的 Agent”标题上（${f.tag} ${f.name}）`);
  t.check(!f.ring, `标题上没有画焦点环（outline/box-shadow：${f.ring ? "有" : "没有"}）`);
  await t.shot("02-home-after-enter", t.page.getByRole("main"));
  // F6 or the skip link brings the ring back on purpose.
  await t.press("Tab");
  const g = await focusInfo(t.page);
  t.note(`登录后第一次 Tab 落在：${g.name || g.tag}（有环：${g.ring}）`);
}

async function items23(t) {
  const { page } = t;
  t.step("清单 2：首页最近的会话，一次点开");
  const region = page.getByRole("region", { name: "最近的会话" });
  t.check(await visible(region), "首页有“最近的会话”");
  const rows = region.getByRole("link");
  const n = await rows.count();
  const texts = (await rows.allInnerTexts()).map((s) => s.replace(/\s+/g, " "));
  t.check(n >= 4, `列出 ${n} 场：${texts.join(" ｜ ")}`);
  t.check(texts.some((s) => /等你确认/.test(s)), "等确认的那场写“等你确认”");
  await t.shot("03-home-recent", region);
  // Keyboard: from the search box, how many Tabs to the first row.
  await page.getByRole("searchbox", { name: "搜索 Agent 和会话" }).focus();
  const reach = await tabTo(t, (i) => i.tag === "a" && /日常助手/.test(i.name), 12);
  t.check(reach.n !== null, `从搜索框按 Tab ${reach.n ?? "＞12"} 次到第一行（${reach.path.join(" → ")}）`);
  if (reach.n !== null) t.check(reach.info.ring, "那一行有焦点环");
  await t.shot("04-home-recent-focused");
  await t.press("Enter");
  await t.until("进到那场会话", () => /[?&]c=/.test(page.url()), 8000);
  await sleep(1200);
  const mode = await page.locator('[data-testid="assistant-mode-switch"] button[aria-pressed="true"], [data-testid="assistant-mode-switch"] [aria-checked="true"], [data-testid="assistant-mode-switch"] .is-active').first().innerText().catch(() => "?");
  t.check(/会话/.test(mode), `落在会话模式（选中的是：${mode.trim()}）`);
  const inBox = await P.focusInComposer(page);
  t.note(`从首页打开会话后焦点${inBox ? "在" : "不在"}输入框里`);
  await t.shot("05-opened-from-home");

  t.step("清单 3：首页搜索也搜说过的话");
  await page.goto(`${t.inst.app}/manage`, { waitUntil: "load" });
  await sleep(900);
  const search = page.getByRole("searchbox", { name: "搜索 Agent 和会话" });
  await search.click();
  await page.keyboard.type("测试入口", { delay: 30 });
  await sleep(1800);
  await t.shot("06-home-search", page.getByRole("main"));
  const hits = await page.getByRole("main").innerText();
  t.check(/日常助手/.test(hits) && /工作区/.test(hits), "搜到会话里说过的话，并写明是哪个 Agent 的");
  const options = page.getByRole("option");
  t.note(`搜索结果的选项 ${await options.count()} 个；ARIA 里是 option/listbox：${await options.count() > 0}`);
  await t.press("ArrowDown");
  await t.press("Enter");
  await sleep(1500);
  t.check(/[?&]c=/.test(page.url()), `键盘选中结果进到那场会话（${page.url().replace(/.*\/chat/, "…/chat")}）`);
  await t.shot("07-search-landed");
}

async function item4(t) {
  const { page } = t;
  t.step("清单 4：记住上次的模式");
  await page.goto(state.chat, { waitUntil: "load" });
  await sleep(1500);
  const sw = page.locator('[data-testid="assistant-mode-switch"]');
  const pressed = async () => (await sw.locator('button[aria-pressed="true"]').first().innerText().catch(() => "")).trim();
  t.note(`这次进来落在：${await pressed()}`);
  await t.click(sw.locator('button[data-mode="assistant"]'));
  await sleep(800);
  await page.goto(`${t.inst.app}/manage`, { waitUntil: "load" }); await sleep(800);
  await t.click(page.getByRole("button", { name: "日常助手", exact: true }));
  await sleep(1500);
  t.check(/助理/.test(await pressed()), `切到助理后再进来落在助理（${await pressed()}）`);
  await t.click(sw.locator('button[data-mode="session"]'));
  await sleep(800);
  await page.goto(`${t.inst.app}/manage`, { waitUntil: "load" }); await sleep(800);
  await t.click(page.getByRole("button", { name: "日常助手", exact: true }));
  await sleep(1500);
  t.check(/会话/.test(await pressed()), `切到会话后再进来落在会话（${await pressed()}）`);
  await t.shot("08-mode-remembered");
}

async function items38to40(t) {
  const { page } = t;
  t.step("清单 40：账号菜单第一项是“我的账号”");
  await page.goto(`${t.inst.app}/manage`, { waitUntil: "load" }); await sleep(800);
  await t.click(page.getByRole("button", { name: "alice", exact: true }));
  await sleep(500);
  const items = (await page.getByRole("menuitem").allInnerTexts()).map((s) => s.trim());
  t.check(/我的账号/.test(items[0] || ""), `菜单：${items.join(" / ")}`);
  await t.shot("09-account-menu", page.getByRole("menu").first());
  await t.press("Escape");

  t.step("清单 38：普通账号的技能页第一句");
  await page.goto(`${t.inst.app}/manage/skills`, { waitUntil: "load" }); await sleep(1200);
  const first = await page.getByRole("main").locator("p").first().innerText();
  t.check(/这里是可以用的技能/.test(first), `第一句：${first}`);

  t.step("清单 39：发布与嵌入里改回草稿");
  await page.goto(`${t.inst.app}/manage`, { waitUntil: "load" }); await sleep(800);
  await t.click(page.getByRole("button", { name: "日常助手 更多操作" }));
  await sleep(400);
  const menu = (await page.getByRole("menuitem").allInnerTexts()).map((s) => s.trim());
  t.note(`卡片的更多操作：${menu.join(" / ")}`);
  const pub = page.getByRole("menuitem", { name: /发布/ }).first();
  if (await visible(pub)) {
    await t.click(pub); await sleep(800);
    const dialog = page.getByRole("dialog").last();
    await t.shot("10-publish-dialog", dialog);
    const back = dialog.getByRole("button", { name: /改回草稿/ });
    t.check(await visible(back), "“发布与嵌入”里有“改回草稿”");
    if (await visible(back)) {
      await t.click(back); await sleep(600);
      const ask = page.getByRole("dialog").last();
      const words = (await ask.innerText()).replace(/\s+/g, " ");
      t.check(/草稿/.test(words), `先问一句：${words.slice(0, 160)}`);
      await t.shot("11-unpublish-ask", ask);
      const cancel = ask.getByRole("button", { name: /^取消$/ });
      if (await visible(cancel)) await t.click(cancel);
      await sleep(500);
      t.check(await visible(page.getByRole("dialog").filter({ hasText: /发布与嵌入/ })), "答“取消”回到“发布与嵌入”");
      await t.press("Escape");
    }
  } else t.check(false, "卡片菜单里没找到“发布与嵌入”");
}

async function item32(t) {
  const { page } = t;
  t.step("清单 32：昨天的行写钟点（页面时钟拨后一天）");
  await page.goto(state.chat, { waitUntil: "load" });
  await sleep(1800);
  const sw = page.locator('[data-testid="assistant-mode-switch"]');
  if (await visible(sw.locator('button[data-mode="session"]'))) await sw.locator('button[data-mode="session"]').click().catch(() => {});
  await sleep(1000);
  const side = await page.locator("aside").first().innerText().catch(() => "");
  const yest = side.split("\n").filter((l) => /昨天/.test(l));
  t.check(/昨天[\s\S]{0,200}\d{1,2}:\d{2}/.test(side), `侧栏“昨天”的行写钟点：${yest.slice(0, 4).join(" ｜ ") || side.slice(0, 200).replace(/\n/g, " / ")}`);
  await t.shot("12-yesterday-rows", page.locator("aside").first());
}

async function looks(t) {
  t.step("首页在这个形态下");
  await sleep(600);
  await t.shot("13-home", t.page.getByRole("main"));
  const s = await sideways(t.page);
  t.check(!s.pageWider && !s.over.length, `没有横向溢出${s.over.length ? "：" + s.over.join("、") : ""}`);
  const nn = await nameless(t.page);
  t.check(!nn.length, `没有无名按钮${nn.length ? "：" + nn.join(" ｜ ") : ""}`);
}

(async () => {
  if (want("1")) { await walk(item1, await open("w01-signin", { noToken: true })); await walk(item1, await open("w01-signin", { noToken: true, variant: "narrow" })); }
  if (want("2")) await walk(items23, await open("w02-home"));
  if (want("4")) await walk(item4, await open("w04-mode"));
  if (want("38")) await walk(items38to40, await open("w38-studio"));
  if (want("32")) await walk(item32, await open("w32-yesterday", { clock: Date.now() + 24 * 3600 * 1000 }));
  if (want("looks")) for (const variant of ["forced", "narrow"]) await walk(looks, await open("w02-home", { variant }));
  await finish("w1.json");
})();
