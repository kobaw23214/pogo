// What moves, and for how long. Walks the conversation page of a trial
// instance and records every transition and animation each interaction
// starts — the property, the duration, the curve, the element — plus layout
// shifts and the longest frame. A picture cannot show that a menu arrived in
// one frame or that a panel took the wrong step; this can.
//
// Usage: node motion.cjs <port-base> <workdir> [--reduced-motion] [--out file.json]
//
// It makes its own conversations (a greeting, then "帮我评估一下这个工作区",
// which stops at a confirmation). After each interaction it prints what
// started, and at the end what is off the tokens (styles/_tokens.scss: 120,
// 180 and 240 ms on one curve; the breathing dot's 1.6 s is the one loop) and
// which interactions started nothing at all. With --reduced-motion nothing
// should move: only fades of 120 ms are left.
//
// Exit code 0 whatever it finds: this is a survey for a person to read, not a
// gate. Durations a browser reports for an interrupted transition (a hover
// that ends early) are shorter than their token; those show up as odd
// numbers under 120 and are not listed as off the tokens.
const fs = require("fs");
const lib = require("./lib.cjs");

const args = lib.parseArgs(process.argv.slice(2), { flags: ["reduced-motion"] });
const [base, work] = args._;
if (!base || !work) { console.error("usage: node motion.cjs <port-base> <workdir> [--reduced-motion] [--out file.json]"); process.exit(1); }
const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));

// Runs in the page: every animation that appears between start() and stop().
const RECORDER = `(() => {
  if (window.__motion) return;
  const known = new WeakSet();
  const name = (el) => {
    if (!el || !el.tagName) return "(none)";
    const cls = (typeof el.className === "string" ? el.className : (el.className && el.className.baseVal) || "").trim().split(/\\s+/).filter(Boolean).slice(0, 2).join(".");
    return el.tagName.toLowerCase() + (cls ? "." + cls : "");
  };
  let seen = [], shifts = [], frames = [], running = false, t0 = 0, observer = null;
  const tick = () => {
    if (!running) return;
    frames.push(performance.now());
    for (const a of document.getAnimations()) {
      if (known.has(a)) continue;
      known.add(a);
      const effect = a.effect, timing = effect && effect.getTiming ? effect.getTiming() : {};
      let kind = "script", what = "", ease = timing.easing;
      if (typeof CSSTransition !== "undefined" && a instanceof CSSTransition) { kind = "transition"; what = a.transitionProperty; }
      else if (typeof CSSAnimation !== "undefined" && a instanceof CSSAnimation) { kind = "animation"; what = a.animationName.replace(/-[0-9a-f]{8}$/, ""); try { ease = effect.getKeyframes()[0].easing; } catch {} }
      else { try { what = [...new Set(effect.getKeyframes().flatMap((k) => Object.keys(k)))].filter((k) => !["offset", "easing", "composite", "computedOffset"].includes(k)).join("+"); } catch { what = "?"; } }
      seen.push({ kind, what, on: name(effect && effect.target) + ((effect && effect.pseudoElement) || ""), ms: Math.round(Number(timing.duration) || 0), delay: Math.round(timing.delay || 0), ease, loops: timing.iterations === Infinity });
    }
    requestAnimationFrame(tick);
  };
  window.__motion = {
    start() {
      seen = []; shifts = []; frames = []; running = true; t0 = performance.now();
      for (const a of document.getAnimations()) known.add(a);
      try { observer = new PerformanceObserver((list) => { for (const e of list.getEntries()) if (!e.hadRecentInput) shifts.push(Number(e.value.toFixed(4))); }); observer.observe({ type: "layout-shift" }); } catch {}
      requestAnimationFrame(tick);
    },
    stop() {
      running = false; if (observer) observer.disconnect();
      let worst = 0; for (let i = 1; i < frames.length; i++) worst = Math.max(worst, frames[i] - frames[i - 1]);
      return { seen, shift: Number(shifts.reduce((a, b) => a + b, 0).toFixed(4)), worstFrame: Math.round(worst) };
    },
  };
})();`;

// The three steps, and the four of what travels the width of the window (immersive in and out, the floating
// conversation in and out: styles/_tokens.scss, --pg-dur-stage-* and --pg-dur-float-*).
const TOKEN_MS = new Set([120, 180, 240, 220, 260, 340, 420]);
const TOKEN_EASE = "cubic-bezier(0.2, 0, 0.38, 0.9)";
// What moves something, as against what only fades or recolours it.
const MOVES = /^(transform|scale|translate|rotate|width|height|top|left|right|bottom|margin|padding|max-height|grid-template-rows)/;

(async () => {
  const inst = lib.instance(base, work);
  const { browser, page } = await lib.open(inst, { reducedMotion: args["reduced-motion"] });
  const results = [];
  const record = async (label, act, ms = 700, expectMotion = true) => {
    await page.evaluate(RECORDER);
    await page.evaluate(() => window.__motion.start());
    let failed = "";
    try { await act(); } catch (error) { failed = String(error).split("\n")[0]; }
    await sleep(ms);
    const r = await page.evaluate(() => window.__motion.stop());
    // Hover fills and focus rings of whatever the pointer crossed are not this interaction's.
    const own = r.seen.filter((s) => !/^background-position/.test(s.what));
    const groups = new Map();
    for (const s of own) {
      const key = `${s.kind} ${s.what} ${s.ms}ms${s.delay ? `+${s.delay}` : ""}${s.loops ? " loop" : ""}`;
      groups.set(key, [...(groups.get(key) || []), s.on]);
    }
    console.log(`\n■ ${label}${failed ? `  (没做成：${failed})` : ""}  — ${own.length} 个动画，最长一帧 ${r.worstFrame}ms${r.shift ? `，布局位移 ${r.shift}` : ""}`);
    for (const [key, on] of groups) console.log(`   ${key}  ← ${[...new Set(on)].slice(0, 3).join(", ")}`);
    results.push({ label, failed, expectMotion, ...r, seen: own });
  };
  const escape = () => page.keyboard.press("Escape");
  const main = page.locator("main");
  try {
    await lib.openChat(page, inst);
    await lib.newSession(page);
    await lib.send(page, "你好");
    await lib.waitForText(page, /想从哪里开始/, 20000);
    await sleep(800);

    await record("侧栏一行的“更多”菜单 打开", () => page.locator("aside li").first().getByRole("button", { name: "更多" }).click());
    await record("菜单 关闭", escape, 500);
    await record("模型菜单 打开", () => page.locator('[data-testid="model-picker"]').first().click());
    await record("模型菜单 关闭", escape, 500);
    await record("“添加”菜单 打开", () => page.locator('[data-testid="attach-add"]').locator("visible=true").first().click());
    await record("“添加”菜单 关闭", escape, 500);
    await record("命令面板 打开", () => page.keyboard.press(process.platform === "darwin" ? "Meta+k" : "Control+k"));
    await record("命令面板 关闭", escape, 500);
    await lib.composer(page).click();
    await record("斜杠菜单 打开", () => page.keyboard.type("/"), 500);
    await record("斜杠菜单 关闭", () => page.keyboard.press("Backspace"), 500);
    await record("主题菜单 打开", () => page.getByRole("button", { name: /主题外观/ }).first().click());
    await record("主题菜单 关闭", escape, 500);
    await record("语言菜单 打开", () => page.getByRole("button", { name: /语言: / }).first().click());
    await record("语言菜单 关闭", escape, 500);
    const files = page.getByRole("button", { name: "工作区文件", exact: true }).last();
    await record("右侧面板 打开", () => files.click(), 900);
    await record("右侧面板 关闭", () => files.click(), 900);
    await record("侧栏 收起", () => page.getByRole("button", { name: "收起侧边栏" }).click(), 900);
    await record("侧栏 展开", () => page.getByRole("button", { name: "展开侧边栏" }).first().click(), 900);

    await lib.newSession(page);
    await lib.composer(page).click();
    await page.keyboard.type("帮我评估一下这个工作区", { delay: 5 });
    await record("发送，到第一张确认卡", async () => { await page.keyboard.press("Enter"); await page.getByRole("region", { name: "等你确认" }).waitFor({ timeout: 40000 }); }, 1200);
    const todo = main.locator(".todo-bar button.head").first();
    await record("任务清单 展开", () => todo.click(), 800);
    await record("任务清单 收起", () => todo.click(), 800);
    await record("允许，跑到结束", async () => {
      for (const end = Date.now() + 60000; Date.now() < end;) {
        await lib.allowOnce(page);
        if (!(await page.getByRole("button", { name: /^停止$/ }).first().isVisible().catch(() => false))) break;
        await sleep(400);
      }
    }, 3000);
    const work = main.locator("button[aria-expanded][aria-controls]").filter({ hasText: /已工作/ }).last();
    await work.scrollIntoViewIfNeeded().catch(() => {});
    await record("工作过程 展开", () => work.click(), 900);
    await record("工作过程 收起", () => work.click(), 900);

    // ── What stands out ──
    const reduced = !!args["reduced-motion"];
    const off = new Map(), still = [], moving = new Map();
    for (const r of results) {
      if (r.expectMotion && !r.failed && !r.seen.length) still.push(r.label);
      for (const s of r.seen) {
        if (s.loops) { if (s.what !== "pg-breathe" && s.what !== "pg-spin" && s.what !== "pg-skeleton") off.set(`循环 ${s.what} ${s.ms}ms`, s.on); continue; }
        if (reduced && (s.kind === "script" || MOVES.test(s.what)) && s.ms > 1) moving.set(`${s.kind} ${s.what} ${s.ms}ms`, s.on);
        // An interrupted transition reports what was left of it (228 of 240):
        // only round numbers, the ones a stylesheet writes, are judged.
        if (s.ms >= 120 && s.ms % 10 === 0 && !TOKEN_MS.has(s.ms)) off.set(`${s.kind} ${s.what} ${s.ms}ms`, s.on);
        if (s.kind === "transition" && s.ms >= 120 && s.ease !== TOKEN_EASE && s.ease !== "linear") off.set(`${s.kind} ${s.what} 曲线 ${s.ease}`, s.on);
      }
    }
    console.log(`\n==== ${results.length} 个交互${reduced ? "（减少动态效果）" : ""}`);
    // With less motion asked for, a fold is not drawn at all: that is the rule, not a gap.
    console.log(`${reduced ? "什么都没画的（这个模式下折叠本来就不画）" : "一帧到位、什么都没画的"}：${still.length ? still.join("；") : "没有"}`);
    console.log(`不在令牌上的（120 / 180 / 240 毫秒，一条曲线）：${off.size ? "" : "没有"}`);
    for (const [key, on] of off) console.log(`   ${key}  ← ${on}`);
    if (reduced) {
      console.log(`开着“减少动态效果”仍在位移或缩放的：${moving.size ? "" : "没有"}`);
      for (const [key, on] of moving) console.log(`   ${key}  ← ${on}`);
    }
    if (args.out) fs.writeFileSync(args.out, JSON.stringify(results, null, 1));
  } finally { await browser.close(); }
})().catch((error) => { console.error(String(error).split("\n").slice(0, 4).join("\n")); process.exit(1); });
