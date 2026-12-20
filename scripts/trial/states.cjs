// Which controls answer the pointer, the press and the keyboard. On a set of
// pages and panels of a trial instance, every visible control is put through
// :hover, :hover:active and :focus-visible (forced through the browser's
// protocol, so nothing is really clicked) and its paint is compared with its
// resting one. A control whose paint does not change in a state has no such
// state: it looks the same under the pointer, or pressed, or focused.
//
// Usage: node states.cjs <port-base> <workdir> [--out file.json]
//
// It reads pages, it makes nothing: the conversation it opens is the newest
// one of the sample Agent (send something first, or run motion.cjs, so there
// is one with an answer). Prints one line per kind of control (tag and
// classes), the ones missing a state first, then the totals. Exit code 0
// whatever it finds: a survey to read, not a gate.
//
// What "changes" means: background, colour, border colour, shadow, transform,
// scale, translate, opacity, outline, underline or filter — of the control,
// its ::before and ::after, or its first three children. A row whose hover is
// drawn on its parent, or a list that moves a highlight with the pointer
// instead of :hover (the command palette), reads as "no hover" here; look
// before calling it a gap.
const fs = require("fs");
const lib = require("./lib.cjs");

const args = lib.parseArgs(process.argv.slice(2), {});
const [base, work] = args._;
if (!base || !work) { console.error("usage: node states.cjs <port-base> <workdir> [--out file.json]"); process.exit(1); }
const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));

const PROPS = ["backgroundColor", "color", "borderTopColor", "boxShadow", "transform", "scale", "translate", "opacity", "outlineStyle", "outlineColor", "outlineWidth", "textDecorationLine", "filter"];
const CONTROLS = "button, a[href], [role=button], [role=tab], [role=menuitem], [role=menuitemradio], [role=option], [role=switch], [role=checkbox], [role=radio], summary, [tabindex]:not([tabindex='-1'])";

async function census(page, label, scope = "body") {
  const client = await page.context().newCDPSession(page);
  await client.send("DOM.enable");
  await client.send("CSS.enable");
  // States are compared at rest: no transition is half way.
  await page.addStyleTag({ content: "*,*::before,*::after{transition:none!important;animation:none!important}" }).catch(() => {});
  const count = await page.evaluate(([scope, selector]) => {
    let n = 0;
    const root = document.querySelector(scope) || document.body;
    for (const el of root.querySelectorAll(selector)) {
      const r = el.getBoundingClientRect();
      if (r.width < 4 || r.height < 4 || r.bottom < 0 || r.top > innerHeight || r.right < 0 || r.left > innerWidth) continue;
      if (el.closest("[inert]") || el.disabled || el.getAttribute("aria-disabled") === "true") continue;
      let hidden = false;
      for (let e = el; e; e = e.parentElement) { const cs = getComputedStyle(e); if (cs.visibility === "hidden" || cs.display === "none") { hidden = true; break; } }
      if (!hidden) el.setAttribute("data-state-probe", String(n++));
    }
    return n;
  }, [scope, CONTROLS]);
  const { root } = await client.send("DOM.getDocument", { depth: 0 });
  const paint = (id) => page.evaluate(([id, PROPS]) => {
    const el = document.querySelector(`[data-state-probe="${id}"]`);
    if (!el) return "";
    const pick = (node, pseudo) => { const cs = getComputedStyle(node, pseudo); return PROPS.map((p) => cs[p]).join("|"); };
    return [pick(el), pick(el, "::before"), pick(el, "::after"), ...[...el.children].slice(0, 3).map((child) => pick(child))].join("\n");
  }, [id, PROPS]);
  const rows = [];
  for (let id = 0; id < count; id += 1) {
    const { nodeId } = await client.send("DOM.querySelector", { nodeId: root.nodeId, selector: `[data-state-probe="${id}"]` }).catch(() => ({ nodeId: 0 }));
    if (!nodeId) continue;
    const force = (states) => client.send("CSS.forcePseudoState", { nodeId, forcedPseudoClasses: states });
    const rest = await paint(id);
    await force(["hover"]); const hover = await paint(id);
    await force(["hover", "active"]); const press = await paint(id);
    await force(["focus", "focus-visible"]); const focus = await paint(id);
    await force([]);
    const info = await page.evaluate((id) => {
      const el = document.querySelector(`[data-state-probe="${id}"]`);
      const r = el.getBoundingClientRect();
      const cls = (typeof el.className === "string" ? el.className : "").trim().split(/\s+/).filter((c) => c && !/^(is-|on$|open$|active$|current$)/.test(c)).slice(0, 2).join(".");
      return { kind: `${el.tagName.toLowerCase()}${cls ? `.${cls}` : ""}${el.getAttribute("role") ? `[${el.getAttribute("role")}]` : ""}`, name: (el.getAttribute("aria-label") || el.textContent || "").trim().replace(/\s+/g, " ").slice(0, 16), size: `${Math.round(r.width)}×${Math.round(r.height)}` };
    }, id);
    rows.push({ page: label, ...info, hover: hover !== rest, press: press !== hover, focus: focus !== rest });
  }
  await page.evaluate(() => { for (const el of document.querySelectorAll("[data-state-probe]")) el.removeAttribute("data-state-probe"); });
  await client.detach();
  return rows;
}

function summary(rows) {
  const kinds = new Map();
  for (const row of rows) {
    const kind = kinds.get(row.kind) || { n: 0, hover: 0, press: 0, focus: 0, name: row.name, sizes: new Set(), pages: new Set() };
    kind.n += 1; kind.sizes.add(row.size); kind.pages.add(row.page);
    for (const state of ["hover", "press", "focus"]) if (row[state]) kind[state] += 1;
    kinds.set(row.kind, kind);
  }
  return kinds;
}

(async () => {
  const inst = lib.instance(base, work);
  const all = [];
  const visit = async (label, prepare, scope) => {
    const { browser, page } = await lib.open(inst);
    try {
      await prepare(page);
      const rows = await census(page, label, scope);
      all.push(...rows);
      console.log(`${label}: ${rows.length} 个控件`);
    } catch (error) { console.log(`${label}: 没走成（${String(error).split("\n")[0]}）`); }
    finally { await browser.close(); }
  };
  const studio = (route) => async (page) => { await page.goto(`${inst.app}/manage${route}`, { waitUntil: "load" }); await sleep(1500); };
  const chat = async (page) => {
    await lib.openChat(page, inst);
    await sleep(800);
    // The newest conversation: its row is the first in the sidebar.
    await page.locator("aside li button.srow-open").first().click().catch(() => {});
    await sleep(1500);
  };
  for (const [label, route] of [["Studio 首页", ""], ["Studio 模型", "/models"], ["Studio MCP", "/mcp"], ["Studio 技能", "/skills"], ["Studio 记忆与偏好", "/memory"], ["Studio 信息库", "/information"]]) await visit(label, studio(route));
  await visit("新建 Agent 对话框", async (page) => {
    await studio("")(page);
    await page.locator("button").filter({ hasText: /(创建|新建) Agent/ }).first().click();
    await sleep(1000);
  }, "dialog[open], .el-overlay:not([style*='display: none']) .el-dialog");
  await visit("会话页", chat);
  for (const name of ["工作区文件", "浏览器与终端", "快捷方式", "后台任务", "工作流", "技能与工具"]) {
    await visit(`右侧面板：${name}`, async (page) => { await chat(page); await page.getByRole("button", { name, exact: true }).last().click(); await sleep(1500); }, "aside.dock");
  }
  await visit("命令面板", async (page) => { await chat(page); await page.keyboard.press(process.platform === "darwin" ? "Meta+k" : "Control+k"); await sleep(600); }, '[data-testid="command-palette"]');
  await visit("助理模式", async (page) => { await page.goto(inst.chat, { waitUntil: "load" }); await sleep(2500); });

  const kinds = summary(all);
  const mark = (kind, state) => (kind[state] === kind.n ? "有" : kind[state] ? "部分" : "无");
  const lines = [...kinds].map(([name, kind]) => ({ missing: (kind.focus < kind.n ? 4 : 0) + (kind.hover < kind.n ? 2 : 0) + (kind.press < kind.n ? 1 : 0), text: `悬停 ${mark(kind, "hover").padEnd(2)} 按下 ${mark(kind, "press").padEnd(2)} 焦点 ${mark(kind, "focus").padEnd(2)}  ${name} ×${kind.n} [${[...kind.sizes].slice(0, 2).join(", ")}] “${kind.name}” @${[...kind.pages].slice(0, 2).join("、")}` }));
  console.log("");
  for (const line of lines.sort((a, b) => b.missing - a.missing)) console.log(line.text);
  const list = [...kinds.values()];
  const has = (state) => all.filter((row) => row[state]).length;
  console.log(`\n==== ${all.length} 个控件，${list.length} 种`);
  console.log(`有悬停变化的 ${has("hover")} 个（${list.filter((k) => k.hover).length} 种），有按下变化的 ${has("press")} 个（${list.filter((k) => k.press).length} 种），有焦点变化的 ${has("focus")} 个（${list.filter((k) => k.focus).length} 种）`);
  if (args.out) fs.writeFileSync(args.out, JSON.stringify(all, null, 0));
})().catch((error) => { console.error(String(error).split("\n").slice(0, 4).join("\n")); process.exit(1); });
