// What the e2e cases share: how the page is found, and the few moves every
// case makes (open a conversation, send, wait for the run to end).
//
// Elements are found the way a person or a screen reader finds them: by role
// and accessible name, by a label or a placeholder, by visible text. Class
// names are avoided: the conversation page is being split into components and
// several lanes are reworking its sidebar, composer and cards. Where nothing
// else is available the page's own data-* attributes are used (the
// confirmation card's data-gate-answer / data-gate-primary). The wording is the
// page's Chinese (34 号稿的用词); when it changes, this file is the place to
// follow it.
const crypto = require("crypto");
const lib = require("../lib.cjs");
const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));

class Check extends Error {
  constructor(message, recorded = false) { super(message); this.recorded = recorded; }
}

// The composer's two buttons in the languages the cases switch to.
const SEND = ["发送", "Send", "Senden"];
const STOP = ["停止", "Stop", "Stoppen"];
const NEW_SESSION = ["新会话", "New session", "Neue Sitzung"];
const exactly = (words) => new RegExp(`^(${words.join("|")})$`);

const L = {
  main: (p) => p.getByRole("main").first(),
  sidebar: (p) => p.locator("aside").first(),
  send: (p) => p.getByRole("button", { name: exactly(SEND) }),
  stop: (p) => p.getByRole("button", { name: exactly(STOP) }),
  newSession: (p) => p.getByRole("button", { name: exactly(NEW_SESSION) }).first(),
  /** The top bar's switch to session mode (assistant mode is an Agent's default way in). */
  sessionsTab: (p) => p.locator('[data-testid="assistant-mode-switch"] button[data-mode="session"]'),
  /** The confirmation card that is waiting (board 01). */
  gate: (p) => p.getByRole("region", { name: "等你确认" }),
  gateAllow: (p) => L.gate(p).locator('[data-gate-answer="allow"]'),
  gateReject: (p) => L.gate(p).getByRole("button", { name: /^拒绝/ }),
  // Everything but allowing and refusing is under "更多" (ux-decisions-20261114 #1, #2): read it with gateMoreRows().
  gateMore: (p) => L.gate(p).locator("[data-gate-more]"),
  gatePrimary: (p) => L.gate(p).locator("[data-gate-primary]"),
  gateRisk: (p) => L.gate(p).locator("mark"),
  /** The question card (board 16). */
  question: (p) => p.getByRole("region", { name: /^需要你选/ }),
  questionNext: (p) => L.question(p).getByRole("button", { name: /^(继续|提交|提交回答)$/ }),
  /** How a run went, at the end of its turn (board 17): the retry line, the card of a run that did not finish. */
  runRetry: (p) => p.getByTestId("run-retry"),
  jumpBottom: (p) => p.getByRole("button", { name: "回到底部" }),
  /** The process line of the latest turn: a disclosure button (board 02). */
  // The work line: 已工作 …, 已完成 N 步 while it runs, or, for a run with
  // no recorded duration, what it opens (展开 / 收起工作过程). The step count
  // and the files changed live in its hover since 2026-11-20.
  processLine: (p) => L.main(p).locator("button[aria-expanded][aria-controls]").filter({ hasText: /已工作|已完成 \d+ 步|展开工作过程|收起工作过程/ }).last(),
  searchSessions: (p) => p.getByPlaceholder("搜索会话", { exact: true }),
  /** Studio's left navigation: 我的 Agent, 模型, MCP, 技能… */
  studioNav: (p, name) => p.getByRole("button", { name: new RegExp(`^${name}`) }).first(),
  /** The language menu's button: what it is and the language in use ("语言: 简体中文"; LanguagePicker.vue). */
  language: (p) => p.getByRole("button", { name: /: (简体中文|繁體中文|English|日本語|한국어|Deutsch|Français|Español)$/ }).first(),
};

/**
 * The composer. The page marks it (data-testid="composer-input"); without the
 * mark, the text box in the middle column that is not part of the
 * confirmation card, the question card or a dialog. Marked with
 * data-e2e-composer so later steps can find it again.
 */
async function composer(page) {
  await page.evaluate(() => {
    for (const old of document.querySelectorAll("[data-e2e-composer]")) old.removeAttribute("data-e2e-composer");
    const shown = (el) => { const r = el.getBoundingClientRect(); return r.width > 0 && r.height > 0; };
    const marked = [...document.querySelectorAll('[data-testid="composer-input"]')].filter(shown);
    const boxes = marked.length ? marked : [...document.querySelectorAll("main textarea, main [contenteditable=true]")]
      .filter((el) => shown(el) && !el.closest('[data-testid="user-input-bar"], [data-testid="approval-bar"], [role=dialog]'));
    const box = boxes[boxes.length - 1];
    if (box) box.setAttribute("data-e2e-composer", "");
  });
  return page.locator("[data-e2e-composer]");
}

async function focusInComposer(page) {
  await composer(page);
  return page.evaluate(() => { const box = document.querySelector("[data-e2e-composer]"); const a = document.activeElement; return !!box && !!a && (box === a || box.contains(a)); });
}

/** The conversation's scrolling box: the tallest scrollable element in the middle column. */
async function scroller(page) {
  await page.evaluate(() => {
    for (const old of document.querySelectorAll("[data-e2e-scroller]")) old.removeAttribute("data-e2e-scroller");
    const main = document.querySelector("main");
    if (!main) return;
    const boxes = [...main.querySelectorAll("*")].filter((el) => /(auto|scroll)/.test(getComputedStyle(el).overflowY) && el.clientHeight > 200);
    boxes.sort((a, b) => b.scrollHeight - a.scrollHeight);
    if (boxes[0]) boxes[0].setAttribute("data-e2e-scroller", "");
  });
  return page.locator("[data-e2e-scroller]");
}

async function visible(locator) { return locator.first().isVisible().catch(() => false); }

/** The conversation itself: messages, process and answers (the scrolling box); "" while there is none. */
async function mainText(page) {
  await scroller(page);
  return page.evaluate(() => { const box = document.querySelector("[data-e2e-scroller]"); return box ? box.innerText : ""; }).catch(() => "");
}
/** The middle column: notices above the conversation, the conversation, the composer and its hint. */
async function columnText(page) {
  return page.evaluate(() => { const main = document.querySelector("main"); return main ? main.innerText : ""; }).catch(() => "");
}
async function pageText(page) { return page.evaluate(() => document.body.innerText).catch(() => ""); }

/** An rgb triple from a computed color, in either of the forms Chromium reports. */
function rgb(color) {
  const srgb = /color\(srgb ([\d.]+) ([\d.]+) ([\d.]+)/.exec(color);
  if (srgb) return srgb.slice(1, 4).map((v) => Math.round(Number(v) * 255));
  return (color.match(/[\d.]+/g) || []).slice(0, 3).map(Number);
}

async function openChat(t, url) {
  const { page } = t;
  await page.goto(url || t.inst.chat, { waitUntil: "load" });
  await t.until("输入框出现", async () => (await composer(page)).isVisible(), 20000);
  // Only when a click reaches it: at a phone's width the switch is in the page
  // but folded away behind the Agent's menu.
  const tab = L.sessionsTab(page);
  if (await visible(tab)) await (await topmost(tab, 1500)).click({ timeout: 3000 }).catch(() => {});
  // The pointer off every control, near the window's right edge.
  const size = page.viewportSize() || { width: 1440, height: 900 };
  await page.mouse.move(size.width - 20, size.height / 2);
}

/**
 * Of the elements a locator matches, the first a click would reach: on screen,
 * and the topmost element at its centre. At a phone's width the folded
 * sidebar keeps its buttons under the rail's, and both count as visible.
 */
async function topmost(locator, ms = 3000) {
  // Looked at again while the layout settles (a sidebar sliding shut).
  for (const end = Date.now() + ms; ;) {
    const n = await locator.count();
    for (let i = 0; i < n; i += 1) {
      const ok = await locator.nth(i).evaluate((el) => {
        const r = el.getBoundingClientRect();
        const x = r.left + r.width / 2; const y = r.top + r.height / 2;
        if (!r.width || !r.height || x < 0 || y < 0 || x > innerWidth || y > innerHeight) return false;
        const hit = document.elementFromPoint(x, y);
        return !!hit && (hit === el || el.contains(hit));
      }).catch(() => false);
      if (ok) return locator.nth(i);
    }
    if (Date.now() > end) return locator.first();
    await sleep(150);
  }
}

/** An empty conversation: the page with no ?c= and nothing in it. */
async function freshSession(t) {
  const { page } = t;
  if (/[?&]c=/.test(page.url())) {
    await (await topmost(page.getByRole("button", { name: exactly(NEW_SESSION) }))).click();
    await t.until("新会话打开", async () => !/[?&]c=/.test(page.url()));
  }
  await t.until("输入框出现", async () => (await composer(page)).isVisible(), 10000);
}

/** The conversation as the server sees it: whether a run is going on, and how many messages it holds. */
async function runState(inst, sid) {
  // Tried again when the connection was reset under it (a kept-alive socket the server had just closed).
  for (let attempt = 1; ; attempt += 1) {
    try {
      const response = await fetch(`${inst.app}/api/sessions/${encodeURIComponent(sid)}?view=lite`, { headers: { Authorization: `Bearer ${inst.token}` } });
      const snap = (await response.json()).snapshot || {};
      return { active: !!((snap.live && snap.live.active) || (snap.run && snap.run.active)), count: (snap.messages || []).length };
    } catch (error) {
      if (attempt >= 4) throw error;
      await sleep(250 * attempt);
    }
  }
}

/** Sends a message from the composer and remembers the conversation it made. */
async function send(t, text) {
  const { page } = t;
  const known = (page.url().match(/[?&]c=([^&#]+)/) || [])[1];
  const before = known ? (await runState(t.inst, decodeURIComponent(known)).catch(() => ({ count: 0 }))).count : 0;
  const box = await composer(page);
  await box.click();
  await box.fill(text);
  await page.keyboard.press("Enter");
  const sid = decodeURIComponent(await t.until("地址里出现会话编号", async () => (page.url().match(/[?&]c=([^&#]+)/) || [])[1], 15000, 100));
  t.sessions.add(sid);
  t.lastSend = { sid, before };
  return sid;
}

/**
 * Waits for the run the last send() started to be over, as the server sees
 * it: the conversation holds more messages than before and no run is going
 * on, on three looks in a row. Synchronising on the server rather than on the
 * composer's buttons keeps the cases working when the composer is redrawn;
 * what the page shows is checked by the cases themselves.
 */
async function idle(t, ms = 30000) {
  const { sid, before } = t.lastSend || {};
  if (!sid) throw new Check("idle() 之前没有 send()");
  let quiet = 0;
  await t.until("这一轮结束（接口里这场会话多了消息，并且不在跑了）", async () => {
    const now = await runState(t.inst, sid);
    quiet = !now.active && now.count > before ? quiet + 1 : 0;
    return quiet >= 3;
  }, ms, 180);
}

/**
 * A case's `init` that lets it have the page read its conversation's stream
 * one event at a time, a pause after each, from the moment the case asks
 * (pullEventsApart). The page reads the stream a network read at a time and
 * draws between reads, so events that usually share a read — a run's
 * run_start and the user_message it answers, a tool's start and its end —
 * usually share a frame too. On a slower line they do not, and whatever the
 * page concludes from the first without the second shows for a moment. A case
 * that depends on such a pair asks for it apart, and checks every time what
 * otherwise fails one run in several. Until asked, the stream is untouched.
 */
const eventsApart = {
  arg: 30,
  fn: (gap) => {
    const realFetch = window.fetch.bind(window);
    window.fetch = async (input, init) => {
      const res = await realFetch(input, init);
      const url = typeof input === "string" ? input : (input && input.url) || "";
      if (!/\/api\/sessions\/[^/]+\/stream(\?|$)/.test(url) || !res.body) return res;
      const reader = res.body.getReader();
      const decoder = new TextDecoder(), encoder = new TextEncoder();
      let buffer = "", apart = false;
      const body = new ReadableStream({
        start(controller) {
          (async () => {
            try {
              for (;;) {
                const { done, value } = await reader.read();
                if (done) break;
                if (!apart && !window.__eventsApart) { controller.enqueue(value); continue; }
                apart = true; // for the rest of this response: a frame cut in two must not be handed on whole
                buffer += decoder.decode(value, { stream: true });
                let end;
                while ((end = buffer.indexOf("\n\n")) !== -1) {
                  controller.enqueue(encoder.encode(buffer.slice(0, end + 2)));
                  buffer = buffer.slice(end + 2);
                  await new Promise((resolve) => setTimeout(resolve, gap));
                }
              }
              if (buffer) controller.enqueue(encoder.encode(buffer));
              controller.close();
            } catch (error) { try { controller.error(error); } catch { /* the page let go of it */ } }
          })();
        },
        cancel(reason) { return reader.cancel(reason); },
      });
      return new Response(body, { status: res.status, statusText: res.statusText, headers: res.headers });
    };
  },
};

/** From now on this page's stream comes one event at a time (the case was given eventsApart as its init). */
async function pullEventsApart(page) {
  await page.evaluate(() => { window.__eventsApart = true; });
}

/** Records every text that matched `pattern` while the case runs, so a line that flashes by is not missed. */
async function watchText(page, pattern) {
  await page.evaluate((src) => {
    const re = new RegExp(src, "g");
    window.__e2eSeen = window.__e2eSeen || [];
    const look = () => { const found = (document.body.innerText || "").match(re); if (found) for (const f of found) if (!window.__e2eSeen.includes(f)) window.__e2eSeen.push(f); };
    look();
    new MutationObserver(look).observe(document.body, { subtree: true, childList: true, characterData: true });
  }, pattern.source);
}
async function seenText(page) { return page.evaluate(() => window.__e2eSeen || []); }

/** Records every confirmation card that showed up, with its text. */
async function watchGates(page) {
  await page.evaluate(() => {
    window.__e2eGates = [];
    const look = () => {
      for (const card of document.querySelectorAll('[role=region] [data-gate-id]')) {
        const id = card.getAttribute("data-gate-id");
        if (!window.__e2eGates.some((g) => g.id === id)) window.__e2eGates.push({ id, text: card.innerText.replace(/\s+/g, " ").slice(0, 200) });
      }
    };
    new MutationObserver(look).observe(document.body, { subtree: true, childList: true });
  });
}

/** Waits for a confirmation card, then a moment more: a key pressed within 400 ms of it appearing is swallowed on purpose. */
async function waitGate(t, ms = 25000) {
  await t.until("确认卡出现", () => visible(L.gate(t.page)), ms);
  await sleep(1000);
}

/**
 * The contrast ratio (WCAG) of an element's text against what is behind it:
 * the background is laid up from the element's ancestors, each colour read
 * through a canvas so any CSS colour form works. Background images are not
 * counted. Returns { ratio, fg, bg } or null when the element is not there.
 */
async function contrast(locator) {
  if (!(await locator.first().isVisible().catch(() => false))) return null;
  return locator.first().evaluate((el) => {
    const ctx = document.createElement("canvas").getContext("2d");
    ctx.canvas.width = ctx.canvas.height = 1;
    const rgba = (css) => { ctx.clearRect(0, 0, 1, 1); ctx.fillStyle = "rgba(0,0,0,0)"; ctx.fillStyle = css; ctx.fillRect(0, 0, 1, 1); const d = ctx.getImageData(0, 0, 1, 1).data; return [d[0], d[1], d[2], d[3] / 255]; };
    const over = (top, under) => [0, 1, 2].map((i) => top[i] * top[3] + under[i] * (1 - top[3])).concat(1);
    const layers = []; for (let e = el; e; e = e.parentElement) layers.push(rgba(getComputedStyle(e).backgroundColor));
    let bg = [255, 255, 255, 1];
    for (const layer of layers.reverse()) bg = over(layer, bg);
    const fg = over(rgba(getComputedStyle(el).color), bg);
    const lum = (c) => { const [r, g, b] = c.slice(0, 3).map((v) => { v /= 255; return v <= 0.03928 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4; }); return 0.2126 * r + 0.7152 * g + 0.0722 * b; };
    const [a, b] = [lum(fg), lum(bg)];
    return { ratio: Math.round(((Math.max(a, b) + 0.05) / (Math.min(a, b) + 0.05)) * 100) / 100, fg: fg.slice(0, 3).map(Math.round), bg: bg.slice(0, 3).map(Math.round), bgLuminance: Math.round(b * 1000) / 1000 };
  });
}

/** A JSON call to the instance's API, as the token's owner. */
async function api(inst, method, route, body, token) {
  const response = await fetch(`${inst.app}${route}`, {
    method, headers: { Authorization: `Bearer ${token || inst.token}`, "Content-Type": "application/json" },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  const text = await response.text();
  if (!response.ok) throw new Error(`${method} ${route}: ${response.status} ${text.slice(0, 200)}`);
  return text ? JSON.parse(text) : null;
}

/** The rows under a confirmation card's "更多", as their text (empty when it has none). The menu is closed again with Esc, which the menu keeps to itself. */
async function gateMoreRows(page) {
  const more = L.gateMore(page).first();
  if (!(await visible(more))) return [];
  await more.click();
  const rows = page.getByRole("menuitem");
  await rows.first().waitFor({ state: "visible", timeout: 3000 }).catch(() => {});
  const texts = (await rows.allInnerTexts()).map((text) => text.replace(/\s+/g, " ").trim());
  await page.keyboard.press("Escape");
  await sleep(200);
  return texts;
}

/**
 * A throwaway Agent for one case, deleted when the case ends (its
 * conversations first). The sample Agent stays as it is: the other cases see
 * its models and its tools.
 */
async function tempAgent(t, fields) {
  const { inst } = t;
  const made = await api(inst, "POST", "/api/manage/agents", {
    description: "e2e 走查建的，跑完删掉。", instructions: "简短回答。", model: "demo-model",
    status: "ready", color: "indigo", icon: "spark", category: "general", ...fields,
    name: `${fields.name} ${crypto.randomBytes(2).toString("hex")}`,
  });
  const id = (made.agent || made).id;
  const sessions = [];
  let removed = false;
  t.after(async () => {
    if (removed) return;
    for (const sid of sessions) await api(inst, "DELETE", `/api/sessions/${sid}`).catch(() => {});
    await lib.removeAgent(inst, id).catch(() => {});
  });
  return {
    id,
    markRemoved() { removed = true; },
    chat: (sid) => `${inst.app}/manage/agents/${id}/chat?c=${sid}`,
    async session() {
      const made = await api(inst, "POST", `/api/apps/${id}/sessions`, {});
      sessions.push(made.id || made.session_id);
      return made.id || made.session_id;
    },
  };
}

module.exports = {
  sleep, Check, L, composer, focusInComposer, scroller, visible, mainText, columnText, pageText, rgb,
  openChat, freshSession, topmost, send, idle, runState, watchText, seenText, watchGates, waitGate, api, contrast, gateMoreRows, tempAgent,
  eventsApart, pullEventsApart,
};
