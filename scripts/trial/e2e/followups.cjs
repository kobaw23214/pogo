// The follow-up chips under an answer and their preview card
// (FollowupChips.vue). Hovering a chip must not move anything on the page:
// the card used to be created at the page's bottom-left corner and carried to
// its place by the animation of its own transform, and in that first frame
// its arrow hung under the window, so the page could scroll for a frame (with
// scroll bars always shown, the whole page narrowed and widened again). Every
// frame of each hover is recorded: the chip row, the composer, the
// conversation's scroller, the document's scroll size, the card's box and
// opacity, and the layout shifts and long tasks the browser reports.
//
// The card keeps the site's tip timing (components/base/tip.ts): half a second
// of rest, at once on keyboard focus, at once on a neighbour, gone on Escape.
// A screen reader hears what it heard before: a hovered chip is described by
// the card, a focused one is read by its name, the whole question.
const { sleep, visible, send, idle, openChat, freshSession, scroller, composer, api } = require("./page.cjs");

const cases = [];
const test = (name, title, run, opts = {}) => cases.push({ name, title, run, ...opts });

// The fake model's scene whose chips each have a title shorter than their
// question, so each has a preview (mock_model.py).
const SCENE = "演示追问预览";
const EYEBROW = "追问建议 · 点击发送";

/** Installs the observers and the per-frame recorder in the page. */
function arm(page, eyebrow) {
  return page.evaluate((eyebrow) => {
    const r = (el) => { if (!el) return null; const b = el.getBoundingClientRect(); return { x: b.x, y: b.y, w: b.width, h: b.height }; };
    const cards = () => [...document.querySelectorAll('[role="tooltip"]')].filter((el) => {
      if (!el.textContent.includes(eyebrow) || !el.getClientRects().length) return false;
      const cs = getComputedStyle(el);
      return cs.display !== "none" && cs.visibility !== "hidden" && Number(cs.opacity) > 0.01;
    });
    window.__fu = { shifts: [], longtasks: [] };
    // What moved, for a failure to name: the element, and the landmark it is in.
    const name = (node) => {
      if (!node || !node.nodeName) return "?";
      const el = node.nodeType === 1 ? node : node.parentElement;
      const where = el && el.closest ? el.closest("aside, main, header, nav, [role=dialog]") : null;
      const cls = el && typeof el.className === "string" ? el.className.split(/\s+/).filter(Boolean).slice(0, 2).join(".") : "";
      return `${where ? where.nodeName.toLowerCase() + " › " : ""}${node.nodeName.toLowerCase()}${cls ? "." + cls : ""}`;
    };
    // The session list moves on its own: when the activity poll first says
    // which conversations wait for a confirmation, those go to the top of
    // their group (sessionGroups.ts). A shift made of its rows alone is kept
    // apart; a scroll bar coming and going moves the conversation column, the
    // composer and the dock, and changes the page's scroll size.
    const inList = (node) => { const el = node && (node.nodeType === 1 ? node : node.parentElement); return !!(el && el.closest && el.closest("aside.sidebar")); };
    new PerformanceObserver((list) => {
      for (const e of list.getEntries()) {
        const nodes = (e.sources || []).map((src) => src.node);
        window.__fu.shifts.push({ t: e.startTime, value: e.value, sources: nodes.map(name), listOnly: nodes.length > 0 && nodes.every(inList) });
      }
    }).observe({ type: "layout-shift" });
    new PerformanceObserver((list) => { for (const e of list.getEntries()) window.__fu.longtasks.push({ t: e.startTime, d: e.duration }); }).observe({ type: "longtask" });
    window.__fuCards = cards;
    window.__fuRecord = (ms, rowSelector) => new Promise((resolve) => {
      const frames = [];
      const start = performance.now();
      const de = document.documentElement;
      const step = () => {
        frames.push({
          t: performance.now() - start,
          row: r(document.querySelector(rowSelector)),
          composer: r(document.querySelector("[data-e2e-composer]")),
          scroller: (() => { const s = document.querySelector("[data-e2e-scroller]"); return s ? { top: s.scrollTop, height: s.scrollHeight } : null; })(),
          doc: [de.scrollWidth, de.scrollHeight, de.clientWidth, de.clientHeight, scrollX, scrollY].join(","),
          cards: cards().map((el) => ({ ...r(el), opacity: Number(getComputedStyle(el).opacity) })),
        });
        if (performance.now() - start < ms) requestAnimationFrame(step);
        else {
          const shifts = window.__fu.shifts.filter((s) => s.t >= start);
          const counted = shifts.filter((s) => !s.listOnly);
          const list = shifts.filter((s) => s.listOnly);
          const longtasks = window.__fu.longtasks.filter((l) => l.t >= start);
          resolve({
            frames, longest: Math.max(0, ...longtasks.map((l) => l.d)),
            cls: counted.reduce((sum, s) => sum + s.value, 0), shifted: [...new Set(counted.flatMap((s) => s.sources))],
            listCls: list.reduce((sum, s) => sum + s.value, 0),
          });
        }
      };
      requestAnimationFrame(step);
    });
  }, eyebrow);
}

/** Records `ms` of frames while `act` runs. */
async function record(page, act, ms) {
  await page.evaluate(([ms]) => { window.__fuRun = window.__fuRecord(ms, "[data-e2e-chips]"); }, [ms]);
  await act();
  return page.evaluate(() => window.__fuRun);
}

/** What moved in a recording, against its first frame. */
function moved(rec) {
  const first = rec.frames[0];
  const off = (a, b) => (a && b ? Math.max(Math.abs(a.x - b.x), Math.abs(a.y - b.y), Math.abs(a.w - b.w), Math.abs(a.h - b.h)) : 0);
  return {
    row: Math.max(...rec.frames.map((f) => off(f.row, first.row))),
    composer: Math.max(...rec.frames.map((f) => off(f.composer, first.composer))),
    scroller: rec.frames.some((f) => JSON.stringify(f.scroller) !== JSON.stringify(first.scroller)),
    doc: [...new Set(rec.frames.map((f) => f.doc))],
  };
}

const centre = (box) => ({ x: Math.round(box.x + box.width / 2), y: Math.round(box.y + box.height / 2) });

test("followup-preview", "回答下面的追问建议：悬停时页面一点不动，卡片第一帧就在按钮上方，和别的提示一样等半秒；扫过一排不闪，换到旁边的按钮卡片跟过去；键盘聚焦也看得到，读屏读到的和以前一样；手机上点按不留卡片", async (t) => {
  const { page, inst } = t;
  await openChat(t);
  await freshSession(t);
  await send(t, SCENE);
  await idle(t);
  const sid = new URL(page.url()).searchParams.get("c");
  t.must(!!sid, "这一轮有自己的会话地址");
  t.sessions.add(sid);
  const snapshot = await t.until("服务端给了这一轮的追问建议", async () => {
    const snap = (await api(inst, "GET", `/api/sessions/${sid}?view=lite`)).snapshot || {};
    return snap.followups && snap.followups.chips && snap.followups.chips.length ? snap.followups.chips : null;
  }, 20000);
  const chips = snapshot.filter((chip) => chip.prompt && chip.prompt !== chip.title);
  t.must(chips.length >= 3, `至少三个带预览的追问建议（实际 ${chips.length} 个）`);
  const chipButton = (chip) => page.getByRole("button", { name: chip.prompt, exact: true });
  await t.until("追问建议出现在回答下面", () => visible(chipButton(chips[0])), 20000);
  await chipButton(chips[0]).evaluate((el) => el.parentElement.setAttribute("data-e2e-chips", ""));
  await composer(page);
  await scroller(page);
  await arm(page, EYEBROW);
  // The answer, the chips, the composer's suggestion and the sidebar's new
  // row all land around the end of the turn: hovering starts once the page
  // has been still for a second.
  await t.until("页面安静下来（一秒内没有布局位移）", () => page.evaluate(() => {
    const shifts = window.__fu.shifts;
    return performance.now() - (shifts.length ? shifts[shifts.length - 1].t : 0) > 1000;
  }), 8000).catch(() => t.note("页面一直有布局位移，没等到安静"));
  const boxes = [];
  for (const chip of chips) boxes.push(await chipButton(chip).boundingBox());
  const scrollBox = await page.locator("[data-e2e-scroller]").boundingBox();
  const rest = { x: Math.round(scrollBox.x + 3), y: Math.round(scrollBox.y + scrollBox.height * 0.3) };
  const size = page.viewportSize();

  t.step("一个一个悬停：页面不动，卡片第一帧就在按钮上方");
  let longest = 0;
  for (let i = 0; i < chips.length; i += 1) {
    await page.mouse.move(rest.x, rest.y);
    await sleep(700);
    const at = centre(boxes[i]);
    const rec = await record(page, () => page.mouse.move(at.x, at.y), 1300);
    longest = Math.max(longest, rec.longest);
    const m = moved(rec);
    const shownAt = rec.frames.findIndex((f) => f.cards.length > 0);
    const name = `第 ${i + 1} 个（“${chips[i].title}”）`;
    t.check(rec.cls === 0, `${name}：没有布局位移（CLS ${rec.cls.toFixed(4)}${rec.shifted.length ? `，动的是 ${rec.shifted.join("、")}` : ""}）`);
    if (rec.listCls > 0) t.note(`${name}：这段时间里侧栏的会话列表自己重排了一次（CLS ${rec.listCls.toFixed(4)}，等你确认的会话排到了组的最前面），和悬停无关，不计`);
    t.check(m.row === 0 && m.composer === 0 && !m.scroller, `${name}：按钮排、输入框、对话滚动区都没动（按钮排 ${m.row}px，输入框 ${m.composer}px，滚动区${m.scroller ? "动了" : "没动"}）`);
    t.check(m.doc.length === 1, `${name}：页面的滚动尺寸一直没变，没有冒出一帧滚动条（${m.doc.join(" → ")}）`);
    if (shownAt < 0) { t.check(false, `${name}：卡片出现了`); continue; }
    const first = rec.frames[shownAt].cards[0];
    const last = rec.frames[rec.frames.length - 1].cards[0];
    const after = Math.round(rec.frames[shownAt].t);
    t.check(after >= 400 && after <= 900, `${name}：停留约半秒后才出现，和别的提示一样（${after} 毫秒）`);
    // The point that touches the chip (the middle of the edge nearest it) is
    // where the entrance grows from, so it is still while the card scales.
    const tip = (c) => ({ x: c.x + c.w / 2, y: last && last.y + last.h <= boxes[i].y ? c.y + c.h : c.y });
    const off = last ? Math.round(Math.hypot(tip(first).x - tip(last).x, tip(first).y - tip(last).y) * 10) / 10 : -1;
    t.check(off >= 0 && off <= 2, `${name}：卡片画出来的第一帧就在它最后的位置（指着按钮的那一点差 ${off}px）`);
    t.metric(`first-frame-off-${i + 1}`, off);
    if (last) {
      const box = boxes[i];
      t.check(last.y + last.h <= box.y - 4 && last.x <= box.x + box.width / 2 && last.x + last.w >= box.x + box.width / 2, `${name}：卡片在按钮上方，正对着它`);
      t.check(last.x >= 0 && last.y >= 0 && last.x + last.w <= size.width && last.y + last.h <= size.height, `${name}：卡片整个在窗口里`);
    }
  }
  t.check(longest < 50, `悬停时没有超过 50 毫秒的长任务（最长 ${Math.round(longest)} 毫秒）`);
  t.metric("hover-longest-task-ms", Math.round(longest));

  t.step("读屏：悬停时按钮由卡片描述，内容是说明加整句问题");
  const last = chips[chips.length - 1];
  const hovered = await page.evaluate((prompt) => {
    const button = [...document.querySelectorAll("button")].find((b) => b.getAttribute("aria-label") === prompt);
    const id = button && button.getAttribute("aria-describedby");
    const card = id ? document.getElementById(id) : null;
    return { role: card ? card.getAttribute("role") : "", text: card ? card.textContent.replace(/\s+/g, "") : "" };
  }, last.prompt);
  t.check(hovered.role === "tooltip" && hovered.text === `${EYEBROW}${last.prompt}`.replace(/\s+/g, ""), `悬停的按钮由一张 role=tooltip 的卡片描述，读到“${EYEBROW}”和整句问题（${hovered.role || "没有描述"}）`);

  t.step("从一个按钮挪到旁边那个：还是一张卡片，跟过去");
  {
    const from = centre(boxes[0]);
    const to = centre(boxes[1]);
    await page.mouse.move(from.x, from.y);
    await t.until("第一个按钮的卡片出现", () => page.evaluate(() => window.__fuCards().length === 1), 3000).catch(() => {});
    const rec = await record(page, () => page.mouse.move(to.x, to.y, { steps: 3 }), 700);
    const most = Math.max(...rec.frames.map((f) => f.cards.length));
    const over = rec.frames.findIndex((f) => f.cards.length === 1 && Math.abs(f.cards[0].x + f.cards[0].w / 2 - to.x) < f.cards[0].w / 2 && f.cards[0].opacity > 0.9);
    t.check(most === 1, `任何一帧都只有一张卡片（最多 ${most} 张）`);
    t.check(over >= 0 && rec.frames[over].t < 150, `卡片马上到了第二个按钮上方，不用再等半秒（${over >= 0 ? Math.round(rec.frames[over].t) + " 毫秒" : "没到"}）`);
    const m = moved(rec);
    t.check(rec.cls === 0 && m.doc.length === 1 && m.row === 0 && m.composer === 0 && !m.scroller, `挪过去时页面也没动（CLS ${rec.cls.toFixed(4)}${rec.shifted.length ? `，动的是 ${rec.shifted.join("、")}` : ""}，滚动尺寸 ${m.doc.join(" → ")}，按钮排 ${m.row}px，输入框 ${m.composer}px）`);
  }

  t.step("从空白处一口气扫过整排：不闪");
  await page.mouse.move(rest.x, rest.y);
  await sleep(700);
  {
    const rec = await record(page, async () => {
      for (const box of boxes) {
        const at = centre(box);
        await page.mouse.move(at.x, at.y, { steps: 2 });
        await sleep(80);
      }
      await page.mouse.move(rest.x, rest.y, { steps: 2 });
    }, 1200);
    const flashed = rec.frames.filter((f) => f.cards.length > 0).length;
    t.check(flashed === 0, `扫过去的时候一张卡片也没有闪出来（有卡片的帧：${flashed}）`);
  }

  t.step("键盘：Tab 到按钮上就看得到卡片，读屏读的还是按钮名；Esc 收起");
  await page.mouse.move(rest.x, rest.y);
  await sleep(500);
  await chipButton(chips[0]).focus();
  await page.keyboard.press("Shift+Tab");
  await page.keyboard.press("Tab");
  const focused = await t.until("键盘聚焦的按钮上出现卡片", () => page.evaluate((prompt) => {
    const a = document.activeElement;
    if (!a || a.getAttribute("aria-label") !== prompt) return null;
    const card = window.__fuCards()[0];
    return card ? { describedby: a.getAttribute("aria-describedby") || "", focusVisible: a.matches(":focus-visible") } : null;
  }, chips[0].prompt), 1500).catch(() => null);
  t.check(!!focused, "Tab 到按钮上，马上看得到它的卡片");
  t.check(!!focused && focused.describedby === "", `读屏读到的还是按钮名（整句问题），没有多一段描述（aria-describedby “${focused ? focused.describedby : ""}”）`);
  await page.keyboard.press("Escape");
  const gone = await t.until("Esc 收起卡片", () => page.evaluate(() => window.__fuCards().length === 0), 1500).catch(() => false);
  t.check(!!gone, "Esc 收起卡片，焦点还在按钮上");
  t.check(await page.evaluate((prompt) => document.activeElement?.getAttribute("aria-label") === prompt, chips[0].prompt), "收起后焦点没有离开按钮");

  t.step("390 宽的手机：点按发出问题，卡片不出现，也不留在屏幕上");
  {
    const context = await t.browser.newContext({ viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true, deviceScaleFactor: 1, locale: "zh-CN" });
    t.contexts.push(context);
    const phone = await context.newPage();
    await phone.goto(`${inst.app}/manage?token=${inst.token}`, { waitUntil: "load" });
    await phone.goto(page.url(), { waitUntil: "load" });
    const button = phone.getByRole("button", { name: chips[0].prompt, exact: true });
    await t.until("手机上也有追问建议", () => visible(button), 20000);
    await arm(phone, EYEBROW);
    let seen = 0;
    await phone.evaluate(() => { window.__fuSeen = 0; const tick = () => { if (window.__fuCards().length) window.__fuSeen += 1; window.__fuTick = requestAnimationFrame(tick); }; tick(); });
    await button.tap();
    await sleep(900);
    seen = await phone.evaluate(() => { cancelAnimationFrame(window.__fuTick); return window.__fuSeen; });
    const left = await phone.evaluate(() => window.__fuCards().length);
    t.check(seen === 0, `点按时卡片一帧也没出现（出现了 ${seen} 帧）`);
    t.check(left === 0, "点按之后屏幕上没有留下卡片");
  }
  await idle(t).catch(() => {});
}, {
  timeout: 120000,
  // Alone: it counts every layout shift on a page whose sidebar lists the
  // sample Agent's conversations, and cases beside it add theirs there.
  serial: true,
});

module.exports = cases;
