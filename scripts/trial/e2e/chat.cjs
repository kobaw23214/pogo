// The conversation page: keyboard, sending, stop, confirmation and question
// cards, errors, the process line, conversations in the sidebar.
const {
  sleep, L, composer, focusInComposer, scroller, visible, mainText, columnText, rgb,
  openChat, freshSession, send, idle, watchText, seenText, watchGates, waitGate, gateMoreRows, tempAgent, api,
} = require("./page.cjs");

const cases = [];
const test = (name, title, run, opts = {}) => cases.push({ name, title, run, ...opts });

test("keyboard", "从页面顶上按 Tab 到输入框；每个停靠点都看得见焦点", async (t) => {
  const { page } = t;
  await openChat(t);
  await freshSession(t);
  await composer(page);
  // Start from the top of the document, as after a fresh load: nothing is
  // focused and the next Tab takes the first thing in the page. A click would
  // not do — it moves the starting point of Tab past whatever was clicked, and
  // the skip link is the first thing in the page, before all of it.
  const fromTop = async () => {
    await page.evaluate(() => {
      const a = document.activeElement;
      if (a && a !== document.body) a.blur();
      const mark = document.createElement("span");
      mark.tabIndex = -1;
      document.body.prepend(mark);
      mark.focus();
      mark.remove();
    });
  };
  await fromTop();
  await page.mouse.move(1300, 500);
  // One whole round of Tab, until focus comes back to the first stop: every
  // stop must be on a control that can be seen and must show its focus.
  const stops = [];
  for (let i = 1; i <= 150; i += 1) {
    await page.keyboard.press("Tab");
    await sleep(100);
    const info = await page.evaluate((index) => {
      const a = document.activeElement;
      if (!a || a === document.body) return null;
      a.setAttribute("data-e2e-stop", String(index));
      const r = a.getBoundingClientRect();
      const top = document.elementFromPoint(Math.min(innerWidth - 1, Math.max(0, r.left + r.width / 2)), Math.min(innerHeight - 1, Math.max(0, r.top + r.height / 2)));
      let opacity = 1; for (let p = a; p; p = p.parentElement) opacity *= parseFloat(getComputedStyle(p).opacity);
      const inView = r.width > 0 && r.height > 0 && r.bottom > 0 && r.right > 0 && r.top < innerHeight && r.left < innerWidth;
      const isComposer = a.hasAttribute("data-e2e-composer");
      // The composer shows focus on the card around it, so look at the box
      // that holds it (the nearest ancestor at least 12 px larger each way).
      let ring = a;
      if (isComposer) for (let p = a.parentElement; p && p !== document.body; p = p.parentElement) {
        const q = p.getBoundingClientRect();
        if (q.width >= r.width + 12 && q.height >= r.height + 12) { ring = p; break; }
      }
      const g = ring.getBoundingClientRect();
      return {
        key: a.outerHTML.slice(0, 160),
        ring: { x: g.left, y: g.top, w: g.width, h: g.height },
        name: (a.getAttribute("aria-label") || a.getAttribute("placeholder") || a.innerText || a.tagName).trim().replace(/\s+/g, " ").slice(0, 30),
        seen: inView && opacity > 0.1 && !!top && (a === top || a.contains(top) || top.contains(a)),
        composer: isComposer,
      };
    }, i);
    if (!info) continue;
    if (stops.length && info.key === stops[0].key) break; // back at the first stop: one whole round
    // Is the focus visible? The same patch of screen with and without focus
    // must differ. Two screenshots a stop, so the first 50 stops of the round.
    let focusShows = null;
    if (info.seen && stops.length < 50) {
      const pad = 4;
      const clip = { x: Math.max(0, info.ring.x - pad), y: Math.max(0, info.ring.y - pad) };
      clip.width = Math.min(1440 - clip.x, info.ring.w + pad * 2); clip.height = Math.min(900 - clip.y, info.ring.h + pad * 2);
      const focused = await page.screenshot({ clip }).catch(() => null);
      await page.evaluate(() => document.activeElement && document.activeElement.blur());
      await sleep(60);
      const plain = await page.screenshot({ clip }).catch(() => null);
      await page.evaluate((index) => { const el = document.querySelector(`[data-e2e-stop="${index}"]`); if (el) el.focus({ preventScroll: true }); }, i);
      focusShows = focused && plain ? !focused.equals(plain) : null;
    }
    stops.push({ ...info, focusShows });
  }
  const at = stops.findIndex((s) => s.composer) + 1;
  t.must(at > 0, `按 Tab 能到输入框（按了 ${stops.length} 次还没到）`);
  const conversations = await L.sidebar(page).getByRole("button").count().catch(() => 0);
  t.metric("tabsToComposer", at);
  t.metric("sidebarButtons", conversations);
  t.metric("tabStopsPerRound", stops.length);
  t.note(`一站一站按 Tab，第 ${at} 站是输入框，一圈 ${stops.length} 站（只记录；5 下以内的要求看下面的跳转链接）。`);
  const unseen = stops.filter((s) => !s.seen).map((s) => s.name);
  const noRing = stops.filter((s) => s.seen && s.focusShows === false).map((s) => s.name);
  t.metric("stopsOnUnseenControls", unseen.length);
  t.metric("stopsWithoutVisibleFocus", noRing.length);
  t.check(unseen.length === 0, `一整圈不停在看不见的控件上（${unseen.length} 站${unseen.length ? "：" + unseen.join("、") : ""}）`);
  t.check(noRing.length === 0, `每个看得见的停靠点聚焦前后画面都有变化（查了一圈的前 ${Math.min(50, stops.length)} 站，没有变化的 ${noRing.length} 站${noRing.length ? "：" + noRing.join("、") : ""}）`);

  // The ways the page offers instead of walking (board 45): the skip link,
  // the first stop in the page, and F6 between areas.
  t.step("跳转链接");
  await fromTop();
  let viaSkip = 0;
  for (let i = 1; i <= 3 && !viaSkip; i += 1) {
    await page.keyboard.press("Tab");
    const name = await page.evaluate(() => (document.activeElement && (document.activeElement.innerText || document.activeElement.getAttribute("aria-label")) || "").trim());
    if (/跳到输入框/.test(name)) {
      await page.keyboard.press("Enter");
      await sleep(200);
      if (await focusInComposer(page)) viaSkip = i + 1;
    }
  }
  t.metric("keysToComposerViaSkipLink", viaSkip || null);
  // Board 45's target: from the top of the page to the message box in five
  // keys or fewer. The skip link is how — Tab, then Enter.
  t.check(viaSkip > 0 && viaSkip <= 5, `从页面顶上到输入框不超过 5 下（${viaSkip ? `走“跳到输入框”按了 ${viaSkip} 下` : "前 3 站里没有“跳到输入框”"}）`);
  t.step("F6");
  await fromTop();
  let viaF6 = 0;
  for (let i = 1; i <= 8 && !viaF6; i += 1) {
    await page.keyboard.press("F6");
    await sleep(120);
    if (await focusInComposer(page)) viaF6 = i;
  }
  t.metric("f6ToComposer", viaF6 || null);
  t.note(`走跳转链接到输入框要按 ${viaSkip ? `${viaSkip} 下（Tab 加回车）` : "——（前 3 站里没有“跳到输入框”）"}；按 F6 ${viaF6 ? `${viaF6} 次` : "8 次内没到"}。`);
}, { timeout: 120000, serial: true });

test("keyboard-layers", "键盘：新会话后焦点在输入框；切模式、开弹层、取消删除之后焦点都不丢", async (t) => {
  const { page } = t;
  const where = () => page.evaluate(() => {
    const a = document.activeElement;
    if (!a || a === document.body) return "(页面)";
    return (a.getAttribute("aria-label") || a.innerText || a.getAttribute("placeholder") || a.tagName).trim().replace(/\s+/g, " ").slice(0, 24);
  });
  const onPage = () => page.evaluate(() => !document.activeElement || document.activeElement === document.body);
  const inside = (selector) => page.evaluate((sel) => !!document.activeElement && !!document.activeElement.closest(sel), selector);
  await openChat(t);
  await freshSession(t);
  await send(t, "你好");
  await t.until("回答出现", async () => /想从哪里开始/.test(await mainText(page)));
  await idle(t);

  t.step("新会话");
  await L.newSession(page).click();
  await t.until("新会话打开", async () => !/[?&]c=/.test(page.url()));
  await t.until("焦点到输入框", () => focusInComposer(page), 3000).catch(() => {});
  t.check(await focusInComposer(page), `点“新会话”后焦点在输入框（实际在：${await where()}）`);

  t.step("模式切换");
  const tab = L.sessionsTab(page);
  if (await visible(tab)) {
    // The top bar is one stop with the arrows inside: ← from 会话 is 助理.
    await tab.focus();
    await page.keyboard.press("ArrowLeft");
    await page.keyboard.press("Enter");
    await t.until("切到助理模式", () => page.evaluate(() => document.querySelector('[data-testid="assistant-mode-switch"]')?.getAttribute("data-mode") === "assistant"), 8000);
    await sleep(600);
    t.check(await inside('[data-testid="assistant-mode-switch"]'), `用回车切到“助理”后焦点还在模式切换上（实际在：${await where()}）`);
    await page.keyboard.press("ArrowRight");
    await page.keyboard.press("Enter");
    await t.until("切回会话模式", () => page.evaluate(() => document.querySelector('[data-testid="assistant-mode-switch"]')?.getAttribute("data-mode") === "session"), 8000);
    await sleep(600);
    t.check(await inside('[data-testid="assistant-mode-switch"]'), `切回“会话”后焦点还在模式切换上（实际在：${await where()}）`);
  } else t.note("这个 Agent 没有助理模式，模式切换没有验。");

  t.step("弹层");
  // A popover opened from the keyboard takes focus, and gives it back on Esc.
  const theme = L.sidebar(page).locator(".theme-btn").first();
  await theme.focus();
  await page.keyboard.press("Enter");
  await t.until("主题弹层里有焦点", () => inside(".theme-pop"), 3000).catch(() => {});
  t.check(await inside(".theme-pop"), `在主题按钮上按回车，焦点进了弹层（实际在：${await where()}）`);
  await page.keyboard.press("Escape");
  await sleep(500);
  t.check(await theme.evaluate((el) => el === document.activeElement), `Esc 关掉后焦点回到主题按钮（实际在：${await where()}）`);
  // Opened with the pointer, focus stays on the button: Esc closes it from
  // there too, as it closes every menu (it used to stay open).
  const skins = page.locator(".theme-pop").locator("visible=true");
  await theme.click();
  await t.until("用鼠标点开主题菜单", async () => (await skins.count()) > 0, 3000);
  await page.keyboard.press("Escape");
  await t.until("主题菜单收起", async () => (await skins.count()) === 0, 3000).catch(() => {});
  t.check((await skins.count()) === 0, "用鼠标点开的主题菜单，按 Esc 也关掉");

  t.step("取消删除");
  // The dialog is opened from a menu item of the row's "更多"; neither is there
  // when it closes. Focus must come back into the sidebar, not fall to the page.
  const row = L.sidebar(page).locator("li").filter({ hasText: "你好" }).getByRole("button").first();
  await row.focus();
  await page.keyboard.press("ArrowRight");
  t.check(/更多/.test(await where()), `在会话行上按 → 到这一行的“更多”（实际在：${await where()}）`);
  await page.keyboard.press("Enter");
  await t.until("菜单打开", () => inside("[role=menu]"), 3000).catch(() => {});
  for (let i = 0; i < 8 && !/删除/.test(await where()); i += 1) await page.keyboard.press("ArrowDown");
  await page.keyboard.press("Enter");
  await t.until("删除确认框打开", () => inside("[role=dialog]"), 4000).catch(() => {});
  t.check(await inside("[role=dialog]"), `选“删除”后焦点在确认框里（实际在：${await where()}）`);
  await page.keyboard.press("Escape");
  await t.until("焦点回到页面里的某处", async () => !(await onPage()) && !(await inside("[role=dialog]")), 3000).catch(() => {});
  t.check(await inside("aside"), `Esc 取消后焦点回到侧栏（实际在：${await where()}）`);
  t.check(await visible(L.sidebar(page).getByRole("button", { name: /你好/ }).first()), "会话没有被删掉");
}, { timeout: 90000, serial: true });

test("voice", "读屏：一次运行只说开始和结束两句，回答往外写的时候不念", async (t) => {
  const { page } = t;
  await openChat(t);
  await freshSession(t);
  // Every write to the page's two announcers, and to any other live region.
  await page.evaluate(() => {
    window.__e2eSaid = []; window.__e2eOtherVoices = [];
    const seen = new WeakSet();
    const watch = (el) => {
      if (seen.has(el)) return;
      seen.add(el);
      const note = () => {
        const text = (el.textContent || "").trim().replace(/\s+/g, " ");
        if (!text) return;
        if (el.dataset.announcer) window.__e2eSaid.push({ how: el.dataset.announcer, text });
        else window.__e2eOtherVoices.push(`${el.className.toString().split(" ")[0] || el.tagName.toLowerCase()}：${text.slice(0, 40)}`);
      };
      new MutationObserver(note).observe(el, { childList: true, characterData: true, subtree: true });
    };
    const all = () => document.querySelectorAll("[aria-live], [role=status], [role=alert], [role=log]");
    all().forEach(watch);
    new MutationObserver(() => all().forEach((el) => { if (!seen.has(el)) { watch(el); if (!el.dataset.announcer && (el.textContent || "").trim()) window.__e2eOtherVoices.push(`${el.className.toString().split(" ")[0] || el.tagName.toLowerCase()}：${el.textContent.trim().replace(/\s+/g, " ").slice(0, 40)}`); } })).observe(document.body, { childList: true, subtree: true });
  });
  t.check((await page.locator("[data-announcer]").count()) === 2, "页面有一对播报区：一个等手头的话说完再说，一个马上说");
  await send(t, "你好");
  await t.until("回答出现", async () => /想从哪里开始/.test(await mainText(page)));
  await idle(t);
  await sleep(600);
  const said = await page.evaluate(() => window.__e2eSaid);
  const others = await page.evaluate(() => window.__e2eOtherVoices);
  const lines = said.map((line) => line.text);
  t.check(lines.includes("正在运行"), `开始时说“正在运行”（说了：${lines.join(" / ") || "什么都没说"}）`);
  t.check(lines.filter((line) => /^已完成/.test(line)).length === 1, `结束时说一遍“已完成…”（说了：${lines.join(" / ") || "什么都没说"}）`);
  t.check(said.every((line) => line.how === "polite"), "一次正常的运行没有“马上说”的话");
  t.check(lines.length <= 3, `从开始到结束不超过三句（${lines.length} 句）`);
  t.check(!lines.some((line) => /想从哪里开始/.test(line)) && !others.some((line) => /想从哪里开始/.test(line)), "回答的正文没有被念出来");
  t.metric("voiceLines", lines.length);
  t.metric("otherLiveRegionWrites", others.length);
  if (others.length) t.note(`页面播报区之外还有 ${others.length} 处自己在播：${others.slice(0, 4).join("；")}`);
}, { timeout: 60000 });

test("text-200", "浏览器字号 200% 时，会话页和 Studio 首页没有横向溢出，字跟着变大", async (t) => {
  const { page } = t;
  // The browser's own text size, as a person sets it: 32px instead of 16 (ui-details 46).
  const cdp = await page.context().newCDPSession(page);
  await cdp.send("Page.setFontSizes", { fontSizes: { standard: 32, fixed: 26 } });
  const look = () => page.evaluate(() => {
    const doc = document.documentElement;
    // Scrolling boxes inside the page that now scroll sideways.
    const boxes = [...document.querySelectorAll("main, main *, aside, nav")].filter((el) => {
      const cs = getComputedStyle(el);
      return (cs.overflowX === "auto" || cs.overflowX === "scroll") && el.clientWidth > 200 && el.scrollWidth > el.clientWidth + 1;
    }).map((el) => `${el.tagName.toLowerCase()}.${el.className.toString().split(" ")[0]}`);
    const text = document.querySelector("main h1, main p, main button");
    return { root: parseFloat(getComputedStyle(doc).fontSize), page: doc.scrollWidth - innerWidth, boxes, textSize: text ? parseFloat(getComputedStyle(text).fontSize) : 0 };
  });
  t.step("Studio 首页");
  await page.goto(`${t.inst.app}/manage`, { waitUntil: "load" });
  await t.until("Studio 首页出现", () => page.locator("main h1").first().isVisible());
  let r = await look();
  t.check(r.root === 32, `根字号是 32px（实际 ${r.root}px）`);
  t.check(r.textSize >= 24, `正文的字跟着变大了（实际 ${r.textSize}px）`);
  t.check(r.page <= 1, `Studio 首页没有横向溢出（多出 ${Math.max(0, r.page)}px）`);
  t.check(!r.boxes.length, `Studio 首页里没有横向滚动的框${r.boxes.length ? "：" + r.boxes.join("、") : ""}`);
  t.step("会话页");
  await openChat(t);
  await freshSession(t);
  await send(t, "你好");
  await t.until("回答出现", async () => /想从哪里开始/.test(await mainText(page)));
  await idle(t);
  r = await look();
  t.check(r.page <= 1, `会话页没有横向溢出（多出 ${Math.max(0, r.page)}px）`);
  t.check(!r.boxes.length, `会话页里没有横向滚动的框${r.boxes.length ? "：" + r.boxes.join("、") : ""}`);
  t.metric("text200SidewaysPx", Math.max(0, r.page));
});

test("forced-colors", "强制高对比（暗、亮）：焦点环、选中态、图标按钮、开关和复选框、确认卡和提问卡的按钮都看得见、分得清", async (t) => {
  const { page } = t;
  const { audit } = require("../forced.cjs");
  const states = [
    ["Studio 首页", async () => { await page.goto(`${t.inst.app}/manage`, { waitUntil: "load" }); await t.until("Studio 首页出现", () => page.locator("main h1").first().isVisible()); }],
    ["确认卡", async () => { await openChat(t); await freshSession(t); await send(t, "演示有风险的命令"); await waitGate(t); }],
    ["提问卡", async () => { await openChat(t); await freshSession(t); await send(t, "请向我提问"); await t.until("提问卡出现", () => visible(L.question(page)), 25000); await sleep(800); }],
  ];
  for (const scheme of ["dark", "light"]) {
    await page.emulateMedia({ forcedColors: "active", colorScheme: scheme, reducedMotion: "reduce" });
    for (const [name, open] of states) {
      t.step(`${scheme === "dark" ? "暗" : "亮"}色 · ${name}`);
      await open();
      await page.mouse.move(1439, 899);
      const r = await audit(page, { stops: 12 });
      t.check(!r.found.length, `${scheme === "dark" ? "暗" : "亮"}色的${name}都看得见、分得清${r.found.length ? "：" + r.found.join("；") : ""}（${r.counts}）`);
    }
  }
  await page.emulateMedia({ forcedColors: "none", colorScheme: "light", reducedMotion: "no-preference" });
}, { timeout: 180000 });

test("reader", "读屏的替代检查：地标和标题层级、每个控件有名字；一次运行的开始、确认、提问、出错、完成、整理各说一次，不重复", async (t) => {
  const { page } = t;
  // The accessibility tree as the browser computes it for assistive technology.
  const tree = async () => {
    const yaml = await page.locator("body").ariaSnapshot();
    const lines = yaml.split("\n");
    const headings = lines.map((l) => /- heading "(.*?)" \[level=(\d)\]/.exec(l)).filter(Boolean).map((m) => ({ name: m[1], level: Number(m[2]) }));
    const landmarks = lines.map((l) => /^\s*- (main|navigation|region|complementary|banner|contentinfo|search|form)\b(?: "(.*?)")?/.exec(l)).filter(Boolean).map((m) => ({ role: m[1], name: m[2] || "" }));
    const nameless = lines.filter((l) => /^\s*- (button|link|textbox|combobox|checkbox|switch|tab|menuitem|radio|slider|spinbutton|searchbox)\s*(:|\[|$)/.test(l)).map((l) => l.trim().slice(0, 40));
    return { headings, landmarks, nameless };
  };
  const judge = (where, r) => {
    const ones = r.headings.filter((h) => h.level === 1);
    t.check(ones.length === 1, `${where}正好一个一级标题（${ones.map((h) => h.name).join("、") || "没有"}）`);
    let skips = 0; for (let i = 1; i < r.headings.length; i += 1) if (r.headings[i].level > r.headings[i - 1].level + 1) skips += 1;
    t.check(skips === 0, `${where}的标题不跳级（${r.headings.map((h) => h.level).join("")}）`);
    t.check(r.landmarks.some((l) => l.role === "main"), `${where}有正文区域（main）`);
    const repeated = ["navigation", "region", "complementary"].filter((role) => r.landmarks.filter((l) => l.role === role).length > 1);
    const unnamed = repeated.flatMap((role) => r.landmarks.filter((l) => l.role === role && !l.name).map(() => role));
    t.check(!unnamed.length, `${where}同一种区域出现多次时各有名字${unnamed.length ? "：没名字的 " + unnamed.join("、") : ""}`);
    t.check(!r.nameless.length, `${where}每个控件都有名字${r.nameless.length ? "：" + r.nameless.slice(0, 5).join("、") : ""}`);
  };
  t.step("Studio 首页");
  await page.goto(`${t.inst.app}/manage`, { waitUntil: "load" });
  await t.until("Studio 首页出现", () => page.locator("main h1").first().isVisible());
  judge("Studio 首页", await tree());

  t.step("会话页");
  await openChat(t);
  await freshSession(t);
  // Every line the page's two announcers say from here on.
  await page.evaluate(() => {
    window.__e2eSaid = [];
    for (const el of document.querySelectorAll("[data-announcer]")) {
      new MutationObserver(() => { const text = (el.textContent || "").trim(); if (text) window.__e2eSaid.push({ how: el.dataset.announcer, text }); }).observe(el, { childList: true, characterData: true, subtree: true });
    }
  });
  const said = () => page.evaluate(() => window.__e2eSaid.slice());
  const lines = (list, re) => list.filter((l) => re.test(l.text));
  await send(t, "你好");
  await t.until("回答出现", async () => /想从哪里开始/.test(await mainText(page)));
  await idle(t);
  judge("会话页", await tree());
  await sleep(500);
  let s = await said();
  t.check(lines(s, /^正在运行$/).length === 1, `开始时说一次“正在运行”（${lines(s, /^正在运行$/).length} 次）`);
  t.check(lines(s, /^已完成/).length === 1, `完成时说一次“已完成…”（${lines(s, /^已完成/).length} 次）`);

  t.step("整理（压缩）");
  // A conversation long enough to be compacted: a short one is refused (422), which is not the point here.
  await send(t, "写一个很长的回答");
  await idle(t, 40000);
  // The long answer starts at "##": its headings sit right under the turn's,
  // no level skipped (walkthrough #33).
  judge("长回答的会话页", await tree());
  // Whether the stream's own "running" card (a compaction this page did not
  // start) ever shows: if "running" is heard twice, this says which card said it.
  await page.evaluate(() => {
    window.__e2eStreamCard = 0;
    new MutationObserver(() => { if (document.querySelector('[data-testid="compaction-running"]')) window.__e2eStreamCard += 1; }).observe(document.body, { childList: true, subtree: true });
  });
  const box = await composer(page);
  await box.click();
  await page.keyboard.type("/compact", { delay: 8 });
  // Enter in the open command menu turns the command into a chip in the box,
  // and a second Enter sends it; a second Enter on an empty box does nothing,
  // so the command is never sent twice. Waiting for the menu keeps the first
  // Enter from sending the bare words on a busy machine.
  await t.until("命令菜单打开", () => page.evaluate(() => !!document.querySelector(".composer-command-popover")), 3000).catch(() => {});
  await page.keyboard.press("Enter");
  await sleep(500);
  await page.keyboard.press("Enter");
  await t.until("压缩结束", async () => (await said()).some((l) => /上下文已压缩|当前无需压缩|压缩未完成/.test(l.text)), 30000);
  await sleep(1500);
  s = await said();
  const streamCard = await page.evaluate(() => window.__e2eStreamCard);
  t.check(lines(s, /^正在(压缩上下文|整理前面的对话)$/).length === 1, `开始整理时说一次（${lines(s, /^正在(压缩上下文|整理前面的对话)$/).length} 次${streamCard ? "；流里那张“正在压缩”的卡（compaction-running）出现过：页面自己的压缩说完结果以后，流还报着在压缩" : ""}）`);
  t.check(lines(s, /^上下文已压缩/).length === 1, `整理完说一次“上下文已压缩…”（${lines(s, /^(上下文已压缩|当前无需压缩|压缩未完成)/).map((l) => l.text.slice(0, 12)).join("、") || "没说"}）`);

  t.step("确认");
  await freshSession(t);
  await send(t, "演示有风险的命令");
  await waitGate(t);
  s = await said();
  t.check(lines(s, /^等你确认/).length === 1 && lines(s, /^等你确认/)[0].how === "assertive", `等确认时马上说一次（${lines(s, /^等你确认/).map((l) => l.how).join("、") || "没说"}）`);

  t.step("提问");
  await freshSession(t);
  await send(t, "请向我提问");
  await t.until("提问卡出现", () => visible(L.question(page)), 25000);
  await sleep(600);
  s = await said();
  t.check(lines(s, /^等你回答/).length === 1 && lines(s, /^等你回答/)[0].how === "assertive", `有问题时马上说一次（${lines(s, /^等你回答/).map((l) => l.how).join("、") || "没说"}）`);

  t.step("出错");
  await freshSession(t);
  await send(t, "演示服务商报错");
  await idle(t, 40000);
  await sleep(600);
  s = await said();
  t.check(lines(s, /^出错停下了/).length === 1 && lines(s, /^出错停下了/)[0].how === "assertive", `出错停下时马上说一次（${lines(s, /^出错停下了/).map((l) => l.how).join("、") || "没说"}）`);
  t.check(lines(s, /正在重试/).length <= 1, `重试只说一次（${lines(s, /正在重试/).length} 次）`);

  // Nothing said twice in a row, and the answer's own words never.
  let twice = 0; for (let i = 1; i < s.length; i += 1) if (s[i].text === s[i - 1].text) twice += 1;
  t.check(twice === 0, `没有接连说两遍的话（${twice} 处）`);
  t.check(!s.some((l) => /想从哪里开始/.test(l.text)), "回答的正文没有被念出来");
  t.metric("readerLines", s.length);
  t.note(`这一路说了 ${s.length} 句：${s.map((l) => (l.how === "assertive" ? "！" : "") + l.text.slice(0, 14)).join(" / ")}`);
}, { timeout: 180000 });

// A window too narrow for the panel beside the conversation (a 1440 window at
// 200% zoom is 720 wide): the open sheet covers the page. Tab stays out of what
// it covers (the page under it is inert), and Esc closes it with focus back on
// the rail button that opened it.
test("panel-covering", "窄窗口（720×450，相当于放大到 200%）：右侧面板盖住会话时，Tab 不会走到被盖住的地方；Esc 关上，焦点回到打开它的按钮", async (t) => {
  const { page } = t;
  await openChat(t);
  await freshSession(t);
  const files = page.getByRole("button", { name: "工作区文件" }).first();
  await t.until("“工作区文件”按钮", () => visible(files), 8000);
  await files.focus();
  await page.keyboard.press("Enter");
  await t.until("面板打开，盖住会话", () => page.evaluate(() => !!document.querySelector(".dock.open") && !!document.querySelector("main[inert]")), 6000)
    .then(() => t.check(true, "面板盖住会话时，下面的会话和输入框不能用键盘走到（inert）"), () => t.check(false, "面板盖住会话时，下面的会话和输入框不能用键盘走到（inert）"));
  const hidden = [];
  for (let i = 0; i < 25; i++) {
    await page.keyboard.press("Tab");
    const r = await page.evaluate(() => {
      const a = document.activeElement;
      if (!a || a === document.body || a.closest(".dock")) return null;
      const b = a.getBoundingClientRect();
      const hit = document.elementFromPoint(b.left + b.width / 2, b.top + b.height / 2);
      return hit && !a.contains(hit) && !hit.contains(a) ? (a.getAttribute("aria-label") || a.textContent || a.tagName).trim().slice(0, 16) : null;
    });
    if (r) hidden.push(r);
  }
  t.check(hidden.length === 0, `按 25 下 Tab，没有一下停在被面板盖住的控件上（${[...new Set(hidden)].join("、") || "没有"}）`);
  await files.focus();
  await page.keyboard.press("Enter");
  await page.keyboard.press("Enter");
  await t.until("面板又打开", () => page.evaluate(() => !!document.querySelector(".dock.open")), 4000).catch(() => {});
  await page.locator(".dock.open button").first().focus();
  await page.keyboard.press("Escape");
  await t.until("Esc 关上面板", () => page.evaluate(() => !document.querySelector(".dock.open")), 4000)
    .then(() => t.check(true, "Esc 关上盖住会话的面板"), () => t.check(false, "Esc 关上盖住会话的面板"));
  const at = await page.evaluate(() => document.activeElement?.getAttribute("aria-label") || "");
  t.check(at === "工作区文件", `焦点回到打开它的“工作区文件”（实际：${at || "页面"}）`);
  t.check(await page.evaluate(() => !document.querySelector("main[inert]")), "关上以后会话又能用了");
}, { viewport: { width: 720, height: 450 } });

// A short window (a 1440 window at 200% zoom is 450 high) with a confirmation
// waiting and a message queued behind it: the queued message's 现在就说 /
// 编辑 / 撤回 used to be drawn over by the card. Each is seen when it has focus,
// and the card and the input card stay whole.
test("queue-short-window", "450 高的窗口（相当于放大到 200%）：确认在等、后面排着一条消息时，排队消息的“现在就说 / 编辑 / 撤回”拿到焦点时看得见，确认卡和输入框都完整", async (t) => {
  const { page } = t;
  const seen = (loc) => loc.evaluate((el) => { const r = el.getBoundingClientRect(); if (r.bottom > innerHeight || r.top < 0) return false; const hit = document.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2); return !!hit && (el.contains(hit) || hit.contains(el)); }).catch(() => false);
  await openChat(t);
  await freshSession(t);
  await send(t, "演示只读命令");
  await waitGate(t);
  const box = page.locator('[data-testid="composer-input"]').first();
  await box.click();
  await page.keyboard.type("排在后面的一句");
  await page.keyboard.press("Enter");
  const support = page.locator('[data-testid="composer-support"]');
  await t.until("排队的消息出现", () => visible(support.getByRole("button", { name: /撤回/ }).first()), 8000).catch(() => {});
  for (const name of ["现在就说", "编辑", "撤回"]) {
    const button = support.getByRole("button", { name: new RegExp(name) }).first();
    await button.focus().catch(() => {});
    await sleep(250);
    t.check(await seen(button), `排队消息的“${name}”拿到焦点时看得见，没有被确认卡盖住`);
  }
  t.check(await seen(page.locator('[data-gate-answer="allow"]').first()), "确认卡的“允许”在窗口里，看得见");
  t.check(await seen(box), "输入框在窗口里，没有被挤出去");
}, { viewport: { width: 720, height: 450 } });

// /compact on a conversation too short to gain anything: the host says so in
// English ("nothing to compact yet: …"), which the card showed and read out on
// a Chinese page. Its title, 当前无需压缩, says it in the reader's language.
test("compact-nothing", "两句话的对话上 /compact：卡片和读屏只说“当前无需压缩”，不出现服务端的英文原话", async (t) => {
  const { page } = t;
  await openChat(t);
  await freshSession(t);
  await page.evaluate(() => {
    window.__e2eSaid = [];
    for (const el of document.querySelectorAll("[data-announcer]")) new MutationObserver(() => { const text = (el.textContent || "").trim(); if (text) window.__e2eSaid.push(text); }).observe(el, { childList: true, characterData: true, subtree: true });
  });
  await send(t, "你好");
  await idle(t);
  const box = await composer(page);
  await box.click();
  await page.keyboard.type("/compact", { delay: 8 });
  await t.until("命令菜单打开", () => page.evaluate(() => !!document.querySelector(".composer-command-popover")), 3000).catch(() => {});
  await page.keyboard.press("Enter");
  await sleep(500);
  await page.keyboard.press("Enter");
  const said = () => page.evaluate(() => window.__e2eSaid.filter((line) => /当前无需压缩/.test(line)));
  await t.until("说出“当前无需压缩”", async () => (await said()).length > 0, 15000)
    .then(() => t.check(true, "读屏听到“当前无需压缩”"), () => t.check(false, "读屏听到“当前无需压缩”"));
  const heard = (await said()).join(" / ");
  t.check(!/[A-Za-z]{3,}/.test(heard), `读屏听到的没有英文（${heard || "没听到"}）`);
  const card = await page.evaluate(() => [...document.querySelectorAll(".compaction-card")].map((el) => el.innerText).join(" / "));
  t.check(/当前无需压缩/.test(card) && !/nothing to compact|would not be smaller/i.test(card), `卡片上是“当前无需压缩”，没有服务端的英文（${card.replace(/\s+/g, " ").slice(0, 80)}）`);
});

// The visitor page (no key): its top links, chapter dots and footer links
// were 19 to 22 high, and its heading's decorative ✳ was read out.
test("visitor-targets", "没登录时的介绍页：顶上的链接、章节点、页脚链接都不小于 24；大标题里装饰的 ✳ 不念", async (t) => {
  const page = await t.newPage();
  await page.goto(`${t.inst.app}/manage`, { waitUntil: "load" });
  await sleep(1200);
  await page.keyboard.press("Escape");
  await sleep(600);
  const small = await page.evaluate(() => [...document.querySelectorAll(".desktop-nav a, .chapter-nav a, .site-footer a")].filter((el) => { const r = el.getBoundingClientRect(); return r.width && r.height && (r.width < 24 || r.height < 24); }).map((el) => `${(el.getAttribute("aria-label") || el.textContent || "").trim().slice(0, 10)} ${Math.round(el.getBoundingClientRect().width)}×${Math.round(el.getBoundingClientRect().height)}`));
  t.check(small.length === 0, `介绍页上可以点的链接都不小于 24×24（${small.join("、") || "都够"}）`);
  const heading = await page.locator("#opening-title").ariaSnapshot().catch(() => "");
  t.check(heading !== "" && !heading.includes("✳"), `大标题读出来没有“✳”（${heading.replace(/\s+/g, " ").slice(0, 60)}）`);
});

test("bash-task-controls", "后台任务只能由 Agent 发起，可以从会话查看和停止", async (t) => {
  const { page } = t;
  await openChat(t);
  await freshSession(t);
  await send(t, "请运行一条后台命令");
  await t.until("Agent 已发起后台命令", async () => {
    const allow = L.gateAllow(page);
    if (await visible(allow)) await allow.click().catch(() => {});
    return visible(page.getByTestId("background-running"));
  }, 25000);
  const opener = page.getByTestId("background-tasks-open");
  await opener.click();
  const panel = page.getByTestId("background-bash-panel");
  const row = panel.locator("[data-command-id]").first();
  await row.waitFor();
  t.check(!(await panel.getByRole("button", { name: /新建|创建|定时/ }).count()), "面板只列出 Agent 的命令");
  t.check(!(await page.getByTestId("schedule-from-message").count()), "消息没有手动创建任务入口");
  await row.click();
  await panel.getByRole("button", { name: "停止命令", exact: true }).click();
  const stopped = panel.locator("[data-group=stopped]");
  await stopped.waitFor();
  t.check((await stopped.count()) === 1, "真实 Bash 命令已停止");
  await panel.getByTestId("bash-clear").click();
  t.check((await stopped.count()) === 0, "清除后列表收起已结束的命令");
  await panel.getByRole("button", { name: /显示已清/ }).click();
  await stopped.waitFor();
  t.check((await stopped.count()) === 1, "清除后的记录仍能恢复");
  await panel.getByTestId("bash-close").click();
  await freshSession(t);
  await send(t, "你好");
  await opener.click();
  await panel.getByRole("heading", { name: "这个会话还没有后台任务" }).waitFor();
  t.check(!(await panel.locator("[data-command-id]").count()), "切换会话不会带入已停止的命令或日志");
});

test("starter-save-no-session", "Agent 首页没有打开会话时，也能修改并保存开场建议", async (t) => {
  const { page, inst } = t;
  // A throwaway Agent of the case's own: its starters belong to its
  // definition, so nothing shared is changed and nothing needs restoring.
  const agent = await tempAgent(t, { name: "开场建议无会话", starters: [{ title: "帮我梳理研究思路", prompt: "帮我梳理这个问题的研究思路" }, { title: "提炼要点", prompt: "把这份资料提炼成要点" }] });
  await page.goto(`${inst.app}/manage/agents/${agent.id}/chat`, { waitUntil: "load" });
  t.must(!/[?&]c=/.test(page.url()), "停在 Agent 首页，没有打开任何会话");
  // A new Agent opens in 助理; its own starters are on the 会话 side.
  let mode = null;
  await t.until("顶栏有“会话”", async () => {
    for (const role of ["radio", "tab", "button"]) {
      const candidate = page.getByRole(role, { name: "会话", exact: true }).first();
      if (await visible(candidate)) { mode = candidate; return true; }
    }
    return false;
  }, 10000);
  // Pressed at once, before the page has opened on either: it opens there (mode-early).
  await mode.click();
  const edit = page.getByRole("button", { name: /编辑开场建议/ }).first();
  await t.until("首页的“编辑开场建议”", () => visible(edit), 8000);
  await edit.click();
  const panel = page.getByTestId("starter-dialog");
  await t.until("开场建议面板打开", () => visible(panel), 5000);
  await panel.locator(".card-wrap").first().hover();
  await panel.getByRole("button", { name: /^编辑：/ }).first().click();
  const form = page.getByTestId("starter-edit-dialog");
  await t.until("第一张卡片的编辑框打开", () => visible(form), 5000);
  const title = `无会话保存 ${Date.now().toString(36)}`;
  await form.getByTestId("starter-form-title").fill(title); // el-input puts the test id on the <input>
  await form.getByTestId("starter-form-save").click();
  const error = page.getByTestId("starter-save-error");
  await t.until("保存完成或显示错误", async () => await visible(error) || !(await visible(form)), 10000);
  const failed = await visible(error);
  t.must(!failed, `保存没有报错${failed ? `（${await error.textContent()}）` : ""}`);
  t.check(!(await visible(form)), "保存成功，卡片编辑框关闭");
  const stored = (await api(inst, "GET", `/api/apps/${agent.id}`)).starters || [];
  t.check(stored.some((c) => (typeof c === "string" ? c : c.title) === title), "服务端存下了新标题");
  await page.keyboard.press("Escape");
  await t.until("回到 Agent 首页", async () => !(await visible(panel)), 5000);
  const suggestion = page.getByTestId("empty-suggestions").locator(".suggestion-text").first();
  await t.until("首页卡片显示新标题", async () => (await suggestion.textContent().catch(() => "")).trim() === title, 8000);
  t.check((await suggestion.textContent()).trim() === title, "首页卡片显示保存后的新标题");
  t.check(!/[?&]c=/.test(page.url()), "保存后仍没有打开会话");
});

// Nothing to press is smaller than 24 (ui-details 45): the two that were, the
// empty page's 编辑开场建议 (18 high) and the assistant's compact filter (22).
test("small-targets", "可以点的东西不小于 24 像素：空会话页的“编辑开场建议”、助理里“进行中”的分段", async (t) => {
  const { page } = t;
  const measure = async (loc) => { const b = await loc.boundingBox().catch(() => null); return b ? { w: Math.round(b.width), h: Math.round(b.height) } : null; };
  await openChat(t);
  await freshSession(t);
  const edit = page.getByRole("button", { name: /编辑开场建议/ }).first();
  await t.until("空白页的“编辑开场建议”", () => visible(edit), 8000);
  const e = await measure(edit);
  t.check(!!e && e.h >= 24, `“编辑开场建议”至少 24 高（${e ? `${e.w}×${e.h}` : "没找到"}）`);
  await page.locator('[data-testid="assistant-mode-switch"] [data-mode="assistant"]').click({ force: true });
  const filter = page.getByRole("radio", { name: /^进行中/ }).first();
  await t.until("助理里的“进行中”", () => visible(filter), 8000);
  const f = await measure(filter);
  t.check(!!f && f.h >= 24, `助理里“进行中”的分段至少 24 高（${f ? `${f.w}×${f.h}` : "没找到"}）`);
  // A heading in an answer has a "链接到此标题" stop, which was 9×17 under a small heading.
  await openChat(t);
  await freshSession(t);
  await send(t, "写一个很长的回答");
  await idle(t, 40000);
  const anchor = page.locator(".heading-anchor").first();
  const a = await measure(anchor);
  t.check(!!a && a.w >= 24 && a.h >= 24, `回答里标题旁的“链接到此标题”至少 24×24（${a ? `${a.w}×${a.h}` : "没找到"}）`);
}, { timeout: 90000 });

// The composer's next-step suggestion (conv-shell, 2f6dc054) from the keyboard
// and a screen reader's side: it is read as the box's description, never said
// as news; Tab takes it in only from an empty box, Esc puts it away so the next
// Tab leaves; in forced colours it still differs from typed words.
test("next-step-reader", "下一句建议（键盘与读屏）：只作为输入框的描述读一次，不播报；Esc 收起后 Tab 直接离开；强制高对比下和打的字分得清", async (t) => {
  const { page } = t;
  const SCENE = "演示后续建议", FIRST = "继续找照片";
  const box = () => page.locator('[data-testid="composer-input"]').first();
  const read = () => page.evaluate(() => {
    const el = [...document.querySelectorAll('[data-testid="composer-input"]')].find((e) => e.getClientRects().length);
    const ids = (el?.getAttribute("aria-describedby") || "").split(/\s+/).filter(Boolean);
    return { value: el?.value ?? "", ghost: el?.getAttribute("placeholder") || "", focused: document.activeElement === el,
      described: ids.map((id) => document.getElementById(id)?.textContent?.trim() || "").join(" | ") };
  });
  await openChat(t);
  await freshSession(t);
  await page.evaluate(() => {
    window.__e2eSaid = [];
    for (const el of document.querySelectorAll("[data-announcer]")) {
      new MutationObserver(() => { const text = (el.textContent || "").trim(); if (text) window.__e2eSaid.push({ how: el.dataset.announcer, text }); }).observe(el, { childList: true, characterData: true, subtree: true });
    }
  });
  const said = () => page.evaluate(() => window.__e2eSaid.slice());
  const turn = async () => {
    await send(t, SCENE);
    await idle(t);
    await t.until("输入框里出现建议", async () => (await read()).ghost === FIRST, 20000);
  };

  t.step("建议出现：读屏从哪里听到");
  await turn();
  await sleep(1500);
  let s = await read();
  const mentions = s.described.split(FIRST).length - 1;
  t.check(mentions === 1, `输入框的描述里正好有一次建议（“${s.described}”）`);
  t.check(/Tab/.test(s.described), "描述里说了怎么填入（Tab）");
  t.check(!(await said()).some((l) => l.text.includes(FIRST)), "建议没有当作消息播报出来（只在焦点到输入框时随描述读）");

  t.step("强制高对比下还分得清");
  for (const scheme of ["dark", "light"]) {
    await page.emulateMedia({ forcedColors: "active", colorScheme: scheme });
    const c = await page.evaluate(() => { const el = document.querySelector('[data-testid="composer-input"]'); return { ghost: getComputedStyle(el, "::placeholder").color, typed: getComputedStyle(el).color }; });
    t.check(c.ghost !== c.typed, `${scheme === "dark" ? "暗" : "亮"}色下建议的颜色和打的字不一样（建议 ${c.ghost}，打的字 ${c.typed}）`);
  }
  await page.emulateMedia({ forcedColors: "none", colorScheme: "light" });

  t.step("Tab 填入：读屏听得到吗");
  await box().focus();
  const before = (await said()).length;
  await page.keyboard.press("Tab");
  await t.until("填进框里", async () => (await read()).value === FIRST, 3000);
  s = await read();
  t.check(s.focused, "填入以后焦点还在输入框（再按一次 Tab 才离开，见 next-step）");
  await sleep(800);
  const heard = (await said()).slice(before);
  // The focus stays put, so the polite announcer says what went in ("已填入：…").
  t.check(heard.some((l) => l.text.includes(FIRST)), `填入以后读屏听到填了什么（实际：${heard.map((l) => l.text).join(" / ") || "什么也没说"}）`);

  t.step("Esc 收起以后，Tab 直接离开，框里还是空的");
  await page.keyboard.press(process.platform === "darwin" ? "Meta+A" : "Control+A");
  await page.keyboard.press("Backspace");
  await turn();
  await box().focus();
  await page.keyboard.press("Escape");
  await t.until("建议收起", async () => (await read()).ghost !== FIRST, 3000);
  await page.keyboard.press("Tab");
  await sleep(300);
  s = await read();
  t.check(!s.focused && s.value === "", `Esc 以后按 Tab 离开了输入框，框里没有被填（焦点在输入框：${s.focused}，框里：“${s.value}”）`);
}, { timeout: 120000 });

test("chat-send", "发一条消息并拿到回答", async (t) => {
  const { page } = t;
  await openChat(t);
  await freshSession(t);
  await send(t, "你好");
  await t.until("回答出现", async () => /想从哪里开始/.test(await mainText(page)));
  await idle(t);
  const text = await mainText(page);
  t.check(text.includes("你好"), "提问出现在对话里");
  t.check(/可以帮你读代码、跑命令、写文件/.test(text), "回答完整出现");
  t.check((await (await composer(page)).inputValue().catch(() => "")) === "", "发出后输入框是空的");
  t.check(!(await visible(L.gate(page))) && !(await visible(L.question(page))), "没有多余的确认卡或提问卡");
  t.check(!(await visible(L.stop(page))), "这一轮结束后没有“停止”按钮");
});

test("chat-scroll", "长回答时“回到底部”可用", async (t) => {
  const { page } = t;
  await openChat(t);
  await freshSession(t);
  await send(t, "写一个很长的回答");
  await idle(t, 40000);
  t.step("往上翻");
  const box = await scroller(page);
  t.must(await box.evaluate((el) => el.scrollHeight > el.clientHeight + 400), "回答比一屏长");
  await box.hover();
  await page.mouse.wheel(0, -2500);
  await t.until("“回到底部”出现", () => visible(L.jumpBottom(page)), 5000);
  t.step("点“回到底部”");
  await L.jumpBottom(page).click();
  const gap = await t.until("滚到底", async () => {
    const g = await box.evaluate((el) => el.scrollHeight - el.clientHeight - el.scrollTop);
    return g <= 4 ? { g } : null;
  }, 5000);
  t.check(gap.g <= 4, "点了之后停在最底下");
  await t.until("按钮在底部时消失", async () => !(await visible(L.jumpBottom(page))), 3000).catch(() => {});
  t.check(!(await visible(L.jumpBottom(page))), "到底之后按钮消失");
});

test("chat-stop", "流式输出中途按停止", async (t) => {
  const { page } = t;
  await openChat(t);
  await freshSession(t);
  await send(t, "慢慢写");
  await t.until("回答开始流出", async () => /下面一共 8 节/.test(await mainText(page)), 20000);
  await sleep(1200);
  const written = ((await mainText(page)).match(/下面一共 8 节[^\n]*/) || [""])[0].trim();
  t.step("按停止");
  t.must(await visible(L.stop(page)), "运行中有停止按钮");
  await L.stop(page).click();
  await idle(t, 8000);
  t.check(true, "按停止后这一轮在 8 秒内结束");
  const a = await mainText(page); await sleep(1500); const b = await mainText(page);
  t.check(a === b, "停止之后不再有新字出现");
  t.check(await (await composer(page)).isEditable(), "停止之后可以接着输入");
  t.check(/已停止/.test(b), "这一轮末尾写着“已停止”");
  t.check(await visible(L.main(page).getByRole("button", { name: "继续", exact: true })), "“已停止”旁边有“继续”");
  t.check(b.includes(written), `停止之后保留已写出的内容（“${written.slice(0, 16)}”）`);
});

test("confirm-readonly", "只读命令直接运行不出卡；写文件的命令出卡，点“允许”后运行", async (t) => {
  const { page } = t;
  await openChat(t);
  await freshSession(t);
  await watchGates(page);
  await send(t, "演示只读命令");
  await waitGate(t);
  const gates = await page.evaluate(() => window.__e2eGates);
  t.check(!gates.some((g) => /pwd && ls -la/.test(g.text)), "只读的那条（pwd、ls、uname）没有出确认卡");
  const card = await L.gate(page).innerText();
  t.check(/mkdir -p build/.test(card), "写文件的那条出了确认卡");
  t.check(await visible(L.gate(page).getByRole("heading", { name: "要运行这条命令吗？" })), "卡片标题问“要运行这条命令吗？”");
  t.step("点“允许”");
  await L.gateAllow(page).click();
  await t.until("卡片消失", async () => !(await visible(L.gate(page))), 8000);
  await idle(t);
  const text = await mainText(page);
  t.check(/看完了/.test(text), "允许之后跑完并给出回答");
  t.check(!/已拒绝/.test(text), "过程里没有“已拒绝”");
  t.check(await focusInComposer(page), "答完焦点在输入框");
});

test("confirm-deny", "确认卡点“拒绝”", async (t) => {
  const { page } = t;
  await openChat(t);
  await freshSession(t);
  await send(t, "演示只读命令");
  await waitGate(t);
  await L.gateReject(page).click();
  await t.until("卡片消失", async () => !(await visible(L.gate(page))), 8000);
  await idle(t);
  t.check(/已拒绝/.test(await mainText(page)), "过程里记下“已拒绝”");
  t.check(await focusInComposer(page), "答完焦点在输入框");
});

test("confirm-keys", "输入框空着时 Enter 是允许、Esc 是拒绝；提示行写着这两个键", async (t) => {
  const { page } = t;
  await openChat(t);
  await freshSession(t);
  await send(t, "演示只读命令");
  await waitGate(t);
  const hint = await columnText(page);
  t.check(/Enter 允许/.test(hint) && /Esc 拒绝/.test(hint), "输入框下的提示写着“Enter 允许 · Esc 拒绝”");
  t.check(/允许/.test(await L.gatePrimary(page).innerText()), "卡片上的主按钮是“允许”");
  t.step("Enter");
  await (await composer(page)).focus();
  await page.keyboard.press("Enter");
  await t.until("Enter 之后卡片消失", async () => !(await visible(L.gate(page))), 8000);
  await idle(t);
  t.check(!/已拒绝/.test(await mainText(page)), "Enter 是允许（过程里没有“已拒绝”）");

  t.step("Esc，换一个会话");
  await freshSession(t);
  await send(t, "演示只读命令");
  await waitGate(t);
  await (await composer(page)).focus();
  await page.keyboard.press("Escape");
  await t.until("Esc 之后卡片消失", async () => !(await visible(L.gate(page))), 8000);
  await idle(t);
  t.check(/已拒绝/.test(await mainText(page)), "Esc 是拒绝（过程里记下“已拒绝”）");
});

test("confirm-risky", "有风险的命令标红，回车是拒绝，没有“不再问”", async (t) => {
  const { page } = t;
  await openChat(t);
  await freshSession(t);
  await send(t, "演示有风险的命令");
  await waitGate(t);
  t.check(await visible(L.gateRisk(page)), "危险的那一段被标出来");
  t.check(/rm -rf/.test(await L.gateRisk(page).first().innerText().catch(() => "")), "标出来的是 rm -rf");
  const color = await L.gateRisk(page).first().evaluate((el) => getComputedStyle(el).color).catch(() => "");
  const [r, g, b] = rgb(color);
  t.check(r > g + 40 && r > b + 40, `标出的文字是红色（${color}）`);
  const rows = await gateMoreRows(page);
  t.check(!rows.some((row) => /不再问|以后都允许/.test(row)), `没有“本会话不再问”“以后都允许”（更多里：${rows.join(" / ") || "没有“更多”"}）`);
  t.check(/拒绝/.test(await L.gatePrimary(page).innerText().catch(() => "")), "主按钮是“拒绝”");
  t.step("回车");
  await (await composer(page)).focus();
  await page.keyboard.press("Enter");
  await t.until("回车之后卡片消失", async () => !(await visible(L.gate(page))), 8000);
  await idle(t);
  const text = await mainText(page);
  t.check(/已拒绝/.test(text), "回车是拒绝（过程里记下“已拒绝”）");
  t.check(/这条命令没有运行/.test(text), "模型知道命令没有运行");
});

/** Answers the two questions of the "复述" scenario; choose(card, index) picks for each. */
async function answerQuestion(t, choose) {
  const { page } = t;
  const card = L.question(page);
  await t.until("提问卡出现", () => visible(card), 20000);
  await sleep(500);
  for (let index = 0; index < 2; index += 1) {
    await choose(card, index);
    await L.questionNext(page).click();
    if (index === 0) await t.until("翻到第二个问题", async () => /需要多细/.test(await card.innerText()), 5000);
  }
  await t.until("提问卡消失", async () => !(await visible(card)), 8000);
}
const heardLine = async (page) => ((await mainText(page)).match(/收到你的回答：.*/) || [""])[0];

test("question-option", "提问卡只用键盘答：Shift+Tab 到卡片、数字键选、回车提交，答完焦点回输入框", async (t) => {
  const { page } = t;
  await openChat(t);
  await freshSession(t);
  await send(t, "提问并复述我的回答");
  const card = L.question(page);
  await t.until("提问卡出现", () => visible(card), 20000);
  await sleep(800);
  t.check(/可多选/.test(await card.innerText()), "第一个问题写着可多选");
  t.check((await card.getByRole("checkbox").count()) >= 3, "可多选的问题用方框（复选）");
  t.step("Shift+Tab 到卡片");
  await (await composer(page)).focus();
  await page.keyboard.press("Shift+Tab");
  t.check(await card.evaluate((el) => el.contains(document.activeElement)), "输入框里按 Shift+Tab 到提问卡");
  t.step("数字键 2、3，回车");
  await page.keyboard.press("2"); await page.keyboard.press("3");
  const ticked = await card.getByRole("checkbox").evaluateAll((els) => els.map((el) => el.checked));
  t.check(ticked[1] && ticked[2] && !ticked[0], `数字键选中第 2、3 项（${ticked.map((v) => (v ? "■" : "□")).join("")}）`);
  await page.keyboard.press("Enter");
  await t.until("翻到第二个问题", async () => /需要多细/.test(await card.innerText()), 5000);
  t.check((await card.getByRole("radio").count()) >= 2, "单选的问题用圆圈");
  t.step("数字键 1，回车");
  await page.keyboard.press("1");
  await page.keyboard.press("Enter");
  await t.until("提问卡消失", async () => !(await visible(card)), 8000);
  await sleep(300);
  t.check(await focusInComposer(page), "答完焦点回到输入框");
  await t.until("模型复述回答", async () => /收到你的回答/.test(await mainText(page)), 15000);
  await idle(t);
  const heard = await heardLine(page);
  t.check(/测试/.test(heard) && /文档/.test(heard) && /快速浏览/.test(heard) && !/代码结构|完整评估/.test(heard), `选的三项、且只有这三项到了模型那里（“${heard.slice(0, 60)}”）`);
  const chosen = ((await mainText(page)).match(/你的选择[\s\S]{0,40}/) || [""])[0].replace(/\s+/g, " ");
  t.check(/测试/.test(chosen) && /快速浏览/.test(chosen), `对话里留下“你的选择”一行（“${chosen}”）`);
});

test("question-custom", "提问卡：填自定义回答", async (t) => {
  const { page } = t;
  await openChat(t);
  await freshSession(t);
  await send(t, "提问并复述我的回答");
  const mine = ["只看入口文件", "十分钟以内"];
  await answerQuestion(t, async (card, index) => {
    await card.locator("label", { hasText: /^\s*(其他|自定义回答)/ }).first().click();
    const box = card.getByRole("textbox", { name: "输入你的回答…" });
    await box.waitFor({ timeout: 3000 });
    t.check(await box.evaluate((el) => el === document.activeElement), `第 ${index + 1} 个问题选“自定义回答”后焦点在输入框里`);
    await box.fill(mine[index]);
  });
  await sleep(300);
  t.check(await focusInComposer(page), "答完焦点回到输入框");
  await t.until("模型复述回答", async () => /收到你的回答/.test(await mainText(page)), 15000);
  await idle(t);
  const heard = await heardLine(page);
  t.check(mine.every((m) => heard.includes(m)), `两条自定义回答原样到了模型那里（“${heard.slice(0, 60)}”）`);
});

test("error-retry", "服务商连续报错：这一轮末尾一行说在重试第几次，最后留一张卡片，有“重试”和“换个模型重试”", async (t) => {
  const { page } = t;
  await openChat(t);
  await freshSession(t);
  await watchText(page, /正在重[试问]|第 \d+ 次(，共 \d+ 次)?/);
  await send(t, "演示服务商报错");
  await idle(t, 30000);
  const seen = await seenText(page);
  const attempts = seen.filter((s) => /^第/.test(s));
  t.metric("retryAttemptsSeen", attempts.length);
  t.check(seen.some((s) => /正在重试/.test(s)) && attempts.length >= 2, `看得到“正在重试”和第几次（见到 ${attempts.length} 个：${attempts.slice(0, 4).join("；")}）`);
  const turn = await mainText(page);
  t.check(/这一轮没有完成/.test(turn), "失败显示在这一轮里：“这一轮没有完成”");
  t.check(/你的消息和已经保存的结果都在/.test(turn), "失败的卡片说内容还在");
  t.check(await visible(L.main(page).getByRole("button", { name: "重试", exact: true })), "有“重试”");
  t.check(await visible(L.main(page).getByRole("button", { name: /^换个模型重试/ })), "有“换个模型重试”");
  const column = await columnText(page);
  t.check(!/after \d+ attempts|Service Unavailable|server_error/.test(column), "看得见的地方没有英文原始错误");
  t.step("技术详情");
  await L.main(page).getByRole("button", { name: /^技术详情/ }).click();
  await t.until("技术详情展开", async () => /Service Unavailable|server_error|upstream overloaded/.test(await columnText(page)), 3000)
    .then(() => t.check(true, "原始错误收在“技术详情”里，点开看得到"), () => t.check(false, "原始错误收在“技术详情”里，点开看得到"));
});

test("mode-slide-resize", "切换助理和会话的滑动当中改窗口宽度，控制台不报错", async (t) => {
  // The browser aborts a view transition whose viewport changes size (a phone
  // turned, a window dragged); the slide catches that rather than leaving an
  // unhandled "InvalidStateError: Transition was aborted" for the console.
  // Headless Chromium's emulated resize does not abort the transition, so this
  // case passes on the old code too: it watches the path for any error, and
  // modeSlideMotion.test.ts is what fails without the catch.
  const { page } = t;
  await openChat(t);
  const sw = page.locator('[data-testid="assistant-mode-switch"]');
  if (!(await visible(sw))) { t.note("这个 Agent 没有助理模式，没有验。"); return; }
  const errors = [];
  const onError = (error) => errors.push(String(error).split("\n")[0]);
  page.on("pageerror", onError);
  const size = page.viewportSize();
  const mode = () => page.evaluate(() => document.querySelector('[data-testid="assistant-mode-switch"]')?.getAttribute("data-mode"));
  try {
    for (const [to, width] of [["assistant", 1100], ["session", 1440], ["assistant", 900], ["session", 1440]]) {
      t.step(`切到${to === "assistant" ? "助理" : "会话"}，同时把窗口宽度改成 ${width}`);
      await sw.locator(`button[data-mode="${to}"]`).click();
      await sleep(80);
      await page.setViewportSize({ width, height: size.height });
      await t.until(`切到${to}`, async () => (await mode()) === to, 8000);
      await sleep(500);
    }
  } finally {
    page.off("pageerror", onError);
    await page.setViewportSize(size);
  }
  t.check(errors.length === 0, `滑动当中改窗口宽度，页面没有未捕获的异常${errors.length ? "：" + errors.slice(0, 2).join("；") : ""}`);
});

test("process-fold", "过程：运行中显示当前一步，跑完折成一行，点开能看到每一步", async (t) => {
  const { page } = t;
  await openChat(t);
  await freshSession(t);
  await send(t, "分步检查");
  t.step("运行中");
  const live = await t.until("运行中显示当前一步", async () => {
    const text = await mainText(page);
    return /已完成 \d+ 步/.test(text) ? text : null;
  }, 15000);
  t.check(/已完成 \d+ 步/.test(live) && /思考中|正在|查找|列出|等待模型|\d+ 秒/.test(live), "运行中：前面的步骤折成“已完成 N 步”，下面一行是当前这一步");
  await idle(t, 30000);
  await t.until("回答出现", async () => /八步都做完了/.test(await mainText(page)), 10000);
  t.step("跑完");
  const head = L.processLine(page);
  await t.until("折成一行", async () => (await head.getAttribute("aria-expanded")) === "false", 8000);
  const line = (await head.innerText()).replace(/\s+/g, " ");
  // The folded line says how long it worked; the model wait, the step count
  // and the files changed moved into its hover on 2026-11-20.
  t.check(/已工作/.test(line) && !/等模型|\d+ 步(?!失败)|改动 \d+ 个文件/.test(line), `折起来的那一行只写用时，等模型、步数、改动文件都在悬停说明里（“${line}”）`);
  const stepRows = () => L.main(page).getByRole("button", { name: /^(列出目录|查找文件|查看了|搜索了)/ });
  const shownSteps = await stepRows().evaluateAll((els) => els.filter((el) => el.getBoundingClientRect().height > 0).length);
  t.check(shownSteps === 0, `步骤默认收起（看得见的步骤行 ${shownSteps} 个）`);
  t.step("点开");
  await head.click();
  await t.until("展开", async () => (await head.getAttribute("aria-expanded")) === "true", 3000);
  // Opening the line shows every step at once (board 02): a group of steps has
  // its summary above it, already open — no second click to get to the rows.
  const group = L.main(page).getByRole("button", { name: /查看了|搜索了/ }).last();
  t.check(await visible(group) && (await group.getAttribute("aria-expanded")) === "true", `展开后步骤的摘要在、而且是打开的（“${(await group.innerText().catch(() => "")).replace(/\s+/g, " ")}”）`);
  const shownLabels = async () => {
    const rows = L.main(page).getByRole("button", { name: /^(列出目录|查找文件)/ });
    return rows.evaluateAll((els) => els.filter((el) => el.getBoundingClientRect().height > 0).map((el) => el.innerText.replace(/\s+/g, " ")));
  };
  const labels = await t.until("每一步一行", async () => { const all = await shownLabels(); return all.length >= 8 ? all : null; }, 4000).catch(() => []);
  t.check(labels.length >= 8, `点开就是每一步一行，写的是做了什么而不是工具名（数到 ${labels.length} 行：${labels.slice(0, 3).join("、")}…）`);
  t.step("收起步骤的摘要");
  await group.click();
  const folded = await t.until("这一组收起", async () => ((await shownLabels()).length === 0 ? true : null), 3000).catch(() => false);
  t.check(folded && (await group.getAttribute("aria-expanded")) === "false", "点一下摘要，这一组步骤收起来");
});

test("sessions", "会话：新建、切换、搜索标题、刷新后还在", async (t) => {
  const { page } = t;
  const tag = `走查${Date.now().toString(36).slice(-4)}`;
  const side = () => L.sidebar(page);
  // How many titles in the sidebar carry this text: one row per conversation
  // (board 07 dropped the "最近会话" panel that listed each one again).
  const titles = (text) => side().getByText(text, { exact: false }).evaluateAll((els) => els.filter((el) => el.getBoundingClientRect().height > 0 && el.children.length === 0).length);
  await openChat(t);
  await freshSession(t);
  await send(t, `你好 ${tag}甲`);
  await idle(t);
  const first = page.url();
  t.step("新建第二个");
  await freshSession(t);
  t.check(!/[?&]c=/.test(page.url()) && !(await mainText(page)).includes(`${tag}甲`), "新会话是空的");
  await send(t, `你好 ${tag}乙`);
  await idle(t);
  const second = page.url();
  t.check(first !== second, "两个会话的地址不同");
  await t.until("侧栏里有第一个会话", async () => (await titles(`${tag}甲`)) > 0, 8000);
  t.step("切换");
  await side().getByRole("button", { name: new RegExp(`${tag}甲`) }).first().click();
  const switched = await t.until("切到第一个", async () => {
    const text = await mainText(page);
    return text.includes(`${tag}甲`) && !text.includes(`${tag}乙`);
  }, 8000).catch(() => false);
  t.check(switched && page.url() === first, "切过去显示的是第一个会话的内容，地址也是它的");
  t.step("搜索");
  const before = { a: await titles(`${tag}甲`), b: await titles(`${tag}乙`) };
  await L.searchSessions(page).fill(`${tag}乙`);
  const filtered = await t.until("搜索结果里没有第一个", async () => {
    const now = { a: await titles(`${tag}甲`), b: await titles(`${tag}乙`) };
    return now.a < before.a && now.b >= 1 ? now : null;
  }, 5000).catch(() => null);
  t.check(!!filtered, `按标题搜索只留下匹配的会话（搜索前“甲”出现 ${before.a} 次，搜索后 ${filtered ? filtered.a : "没变"}）`);
  await L.searchSessions(page).fill("");
  t.step("刷新");
  await page.reload({ waitUntil: "load" });
  await t.until("刷新后内容还在", async () => (await mainText(page)).includes(`${tag}甲`), 15000);
  t.check(await visible(side().getByRole("button", { name: new RegExp(`${tag}乙`) })), "刷新后两个会话都还在侧栏");
});

// What came after the sixth candidate, by keyboard and as a reader hears it
// (studio-config's second batch, item 3): the sidebar's archive, its view of
// what waits on you, and copying a conversation into a new one.
const activeText = (page) => page.evaluate(() => {
  const a = document.activeElement;
  if (!a || a === document.body) return "页面";
  return (a.getAttribute("aria-label") || a.textContent || a.getAttribute("data-testid") || a.tagName).replace(/\s+/g, " ").trim().slice(0, 40);
});
async function listen(page) {
  await page.evaluate(() => {
    window.__heard = [];
    for (const region of document.querySelectorAll("[aria-live]")) {
      new MutationObserver(() => { const said = (region.textContent || "").trim(); if (said) window.__heard.push(said); })
        .observe(region, { childList: true, subtree: true, characterData: true });
    }
  });
}
const heard = (page) => page.evaluate(() => window.__heard || []);
const inMenu = (page) => page.evaluate(() => !!document.activeElement?.closest('[role="menu"]'));
/** Opens a sidebar row's menu by keyboard: → to its 更多, Enter. */
async function openRowMenu(t, sid) {
  const { page } = t;
  await page.locator(`aside li.srow[data-session="${sid}"] button.srow-open`).focus();
  await page.keyboard.press("ArrowRight");
  const onMore = await page.evaluate((id) => document.activeElement?.matches(`li.srow[data-session="${id}"] button.menu-btn`), sid);
  t.must(onMore, `→ 从行走到它的“更多”（实际：${await activeText(page)}）`);
  await page.keyboard.press("Enter");
  await t.until("菜单打开、焦点在菜单里", () => inMenu(page), 3000);
}
/** Opens a sidebar row's menu by keyboard and picks an item by the arrows; never Enter on another row. */
async function rowMenuByKeys(t, sid, name) {
  const { page } = t;
  await openRowMenu(t, sid);
  for (let i = 0; i < 12; i += 1) {
    const at = await page.evaluate(() => (document.activeElement?.textContent || "").trim());
    if (at.startsWith(name)) break;
    await page.keyboard.press("ArrowDown");
  }
  t.must(await page.evaluate((want) => !!document.activeElement?.closest('[role="menu"]') && (document.activeElement?.textContent || "").trim().startsWith(want), name),
    `方向键走到“${name}”（实际：${await activeText(page)}）`);
  await page.keyboard.press("Enter");
}

test("keys-archive", "键盘和读屏：侧栏的归档、已归档、在等我的、复制到新会话，焦点都落在看得见的地方，做完了有一句话；行的菜单开着时别处滚动不收起它", async (t) => {
  const { page } = t;
  const row = (sid) => page.locator(`aside li.srow[data-session="${sid}"]`);
  // An Agent of its own: the archive and the waiting view are the Agent's,
  // and other cases add to the sample Agent's list while this one walks it
  // (and one that stopped halfway would leave its row in their archive).
  const agent = await tempAgent(t, { name: "走查归档键盘" });
  await openChat(t, agent.chat(await agent.session()));
  const older = await send(t, "你好");
  await idle(t);
  await freshSession(t);
  const done = await send(t, "你好");
  await idle(t);
  await listen(page);

  // The keyboard-archive flake of 11-16: the list's scroll, reported a frame
  // after the row's menu opened, closed it (PgMenu closed on any scroll).
  t.step("菜单开着时滚动");
  await openRowMenu(t, older);
  await page.evaluate(() => {
    for (const el of [document.querySelector("aside .sessions-scroll"), document.querySelector("main")]) el?.dispatchEvent(new Event("scroll"));
  });
  await sleep(300);
  t.check(await inMenu(page), `列表和对话报了一次滚动、行没有动：菜单还开着，焦点还在里面（实际：${await activeText(page)}）`);
  await page.keyboard.press("Escape");
  // A list too short to scroll is made to: 48 high, under its two rows.
  await page.locator("aside .sessions-scroll").evaluate((el) => { el.style.maxHeight = "48px"; });
  await openRowMenu(t, older);
  // Whichever way there is room: focusing the row may have scrolled it to the end.
  const moved = await page.locator("aside .sessions-scroll").evaluate((el) => { const from = el.scrollTop; el.scrollTop = from > 12 ? 0 : from + 24; return Math.round(Math.abs(el.scrollTop - from)); });
  t.must(moved > 4, `列表真的滚了（${moved} 像素）`);
  await t.until("行被滚走，菜单收起", async () => !(await visible(page.locator(".pg-menu"))), 3000).catch(() => {});
  t.check(!(await visible(page.locator(".pg-menu"))), "行被滚走了，菜单收起");
  t.check(await page.evaluate((id) => !!document.activeElement?.matches(`li.srow[data-session="${id}"] button.menu-btn`), older),
    `收起以后焦点回到这一行的“更多”，没有掉到页面上（实际：${await activeText(page)}）`);
  await page.locator("aside .sessions-scroll").evaluate((el) => { el.style.maxHeight = ""; el.scrollTop = 0; });

  t.step("归档");
  await rowMenuByKeys(t, done, "归档");
  await t.until("这一行收起", async () => !(await visible(row(done))), 8000);
  await sleep(300);
  t.check(await page.evaluate(() => !!document.activeElement?.closest("aside li.srow")), `归档以后焦点在相邻的一行上（实际：${await activeText(page)}）`);
  await t.until("说了一句", async () => (await heard(page)).some((s) => /归档/.test(s)), 4000)
    .then(() => t.check(true, "读屏听得到已经归档"), async () => t.check(false, `读屏听得到已经归档（听到：${(await heard(page)).join(" | ") || "没有"}）`));

  t.step("已归档：进去、放回、出来");
  const line = page.getByTestId("sidebar-archived");
  await line.focus();
  await page.keyboard.press("Enter");
  await t.until("已归档打开", () => visible(page.getByRole("heading", { name: "已归档" })), 5000);
  t.check(await page.evaluate(() => !!document.activeElement?.closest("aside") && document.activeElement !== document.body), `进去以后焦点还在侧栏里（实际：${await activeText(page)}）`);
  await rowMenuByKeys(t, done, "取消归档");
  await t.until("已归档空了", () => visible(page.getByTestId("view-empty")), 8000);
  await sleep(300);
  t.check(await page.evaluate(() => !!document.activeElement?.closest("aside") && document.activeElement !== document.body), `放回以后焦点还在侧栏里（实际：${await activeText(page)}）`);
  await page.keyboard.press("Escape");
  await t.until("回到全部会话", () => visible(row(done)), 5000);
  await sleep(300);
  t.check(await page.evaluate(() => document.activeElement !== document.body), `Esc 回到全部会话，焦点没有掉到页面上（实际：${await activeText(page)}）`);

  t.step("在等我的");
  const entry = page.getByTestId("sidebar-waiting");
  await entry.focus();
  await page.keyboard.press("Enter");
  t.check((await entry.getAttribute("aria-pressed")) === "true", "回车按下“在等我的”，读屏读得出按下了");
  await sleep(300);
  t.check(await page.evaluate(() => document.activeElement !== document.body), `焦点没有掉到页面上（实际：${await activeText(page)}）`);
  await page.keyboard.press("Escape");
  await t.until("回到全部会话", () => visible(row(older)), 5000);

  t.step("复制到新会话");
  await rowMenuByKeys(t, older, "复制到新会话");
  await t.until("新会话打开", async () => !page.url().includes(older) && /[?&]c=/.test(page.url()), 10000);
  const copy = decodeURIComponent((page.url().match(/[?&]c=([^&#]+)/) || [])[1] || "");
  if (copy) t.sessions.add(copy);
  await t.until("说了一句", async () => (await heard(page)).some((s) => /复制/.test(s)), 4000)
    .then(() => t.check(true, "读屏听得到复制好了"), async () => t.check(false, `读屏听得到复制好了（听到：${(await heard(page)).join(" | ") || "没有"}）`));
  await sleep(500);
  t.check(await page.evaluate(() => document.activeElement?.getAttribute("data-testid") === "composer-input"), `复制以后焦点在新会话的输入框里，可以接着说（实际：${await activeText(page)}）`);
});

test("keys-plus-cards", "键盘和读屏：输入框＋菜单里的“快捷卡片”，回车打开面板、焦点在里面；“存为卡片”按不了时也走得到、说得出为什么；Esc 回到＋", async (t) => {
  const { page } = t;
  await openChat(t);
  await freshSession(t);
  const plus = page.locator('[data-testid="attach-add"]').first();
  await plus.focus();
  await page.keyboard.press("Enter");
  await t.until("菜单打开、焦点在菜单里", () => page.evaluate(() => !!document.activeElement?.closest('[role="menu"]')), 3000);
  for (let i = 0; i < 12; i += 1) {
    if (/快捷卡片/.test(await page.evaluate(() => document.activeElement?.textContent || ""))) break;
    await page.keyboard.press("ArrowDown");
  }
  t.check(/快捷卡片/.test(await page.evaluate(() => document.activeElement?.textContent || "")), "方向键走到“快捷卡片”");
  await page.keyboard.press("Enter");
  const panel = page.locator('[data-testid="starter-dialog"]');
  await t.until("面板打开", () => visible(panel), 5000);
  await sleep(300);
  t.check(await panel.evaluate((el) => el.contains(document.activeElement)), `焦点在面板里（实际：${await activeText(page)}）`);
  const save = page.locator('[data-testid="starter-save-draft"]');
  let reached = false;
  for (let i = 0; i < 30 && !reached; i += 1) {
    reached = await save.evaluate((el) => el === document.activeElement).catch(() => false);
    if (!reached) await page.keyboard.press("Tab");
  }
  t.check(reached, "输入框空着时，Tab 也走得到“存为卡片”");
  t.check((await save.getAttribute("aria-disabled")) === "true", "它标着按不了（aria-disabled）");
  const why = await save.evaluate((el) => (el.getAttribute("aria-describedby") || "").split(/\s+/).map((id) => document.getElementById(id)?.textContent || "").join("").trim());
  t.check(/先输入/.test(why), `读屏念得到为什么按不了（“${why}”）`);
  await page.keyboard.press("Enter");
  t.check(await visible(panel), "按了也不会存，面板还在");
  await page.keyboard.press("Escape");
  await t.until("面板关上", async () => !(await visible(panel)), 5000);
  await sleep(300);
  t.check(await page.evaluate(() => document.activeElement?.getAttribute("data-testid") === "attach-add"), `Esc 关上以后焦点回到＋（实际：${await activeText(page)}）`);
});

module.exports = cases;
