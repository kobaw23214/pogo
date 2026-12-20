// E (web-services-live-editing.md 4.5): the file panel's code editor, accepted
// in a real browser on a trial instance (up.sh). It writes sample files into
// the sample Agent's folder of the trial workspace, edits them through the
// page, and reads what was saved back from disk.
//
// usage: node pogo/scripts/trial/walks/code-editor.cjs <port base> <workdir> <out dir>
//
// Run it on a trial instance only: it overwrites e-editor/ and the Makefile
// and report.md in the sample Agent's folder.
const A = require("./board.cjs");
const { lib, fs, path } = A;
const [base, work, out] = process.argv.slice(2);
if (!base || !work || !out) { console.error("usage: code-editor.cjs <port base> <workdir> <out dir>"); process.exit(2); }
const inst = lib.instance(base, work);
const agent = inst.agentId;
const root = path.join(path.resolve(work), "workspace", "agents", agent);
const DIR = "e-editor";
const P = "section.panel ";
const row = (rel) => `[data-testid="file-row-agents/${agent}/${rel}"]`;
const { all, check } = A.checks();
fs.mkdirSync(out, { recursive: true });

const ACCENT = "rgb(189, 95, 60)";
const SAVE = "ControlOrMeta+s";
const disk = (rel) => fs.readFileSync(path.join(root, rel), "utf8");
const put = (rel, body) => { const abs = path.join(root, rel); fs.mkdirSync(path.dirname(abs), { recursive: true }); fs.writeFileSync(abs, body); };

function seed() {
  fs.rmSync(path.join(root, DIR), { recursive: true, force: true });
  put(`${DIR}/main.go`, "package main\n\nimport \"fmt\"\n\nfunc main() {\n\tfmt.Println(\"hi\")\n}\n");
  put(`${DIR}/App.java`, "package demo;\n\npublic class App {\n    public static void main(String[] args) {\n        System.out.println(\"Hello\");\n        System.out.println(\"Hello again\");\n    }\n}\n");
  put(`${DIR}/crlf.py`, "def main():\r\n    return 1\r\n");
  put(`${DIR}/notes.md`, "# notes\n\nfirst\n");
  // Read in full (under 256 KB and 5,000 lines) but above the code editor's 128 KB.
  put(`${DIR}/big.txt`, ("x".repeat(47) + "\n").repeat(3000));
  put(`${DIR}/min.js`, "var a=" + "1+".repeat(6000) + "1;\n");
  put(`${DIR}/mixed.txt`, "one\r\ntwo\nthree\n");
  // Above what the panel reads: shown truncated, never editable.
  put(`${DIR}/huge.txt`, ("y".repeat(99) + "\n").repeat(3000));
  // "只改文件" (mock_model.py) edits these two at the Agent's root.
  put("Makefile", "test:\n\tpython -m pytest\n");
  put("report.md", "# 工作区评估记录\n");
}

async function backToTree(page) {
  for (let i = 0; i < 3; i++) {
    if (await page.locator(P + row(DIR)).isVisible().catch(() => false)) return;
    const back = page.locator(P + "[data-testid=file-back], " + P + ".bar button").first();
    if (!(await back.isVisible().catch(() => false))) break;
    await back.click();
    await page.waitForTimeout(500);
  }
}
async function openFile(page, rel) {
  await A.openFiles(page);
  await backToTree(page);
  const parent = rel.includes("/") ? rel.slice(0, rel.lastIndexOf("/")) : "";
  if (parent) {
    const folder = page.locator(P + row(parent));
    if ((await folder.getAttribute("aria-expanded")) !== "true") { await folder.click(); await page.waitForTimeout(400); }
  }
  await page.locator(P + row(rel)).click();
  await page.waitForTimeout(600);
}
async function startEditing(page, rel) {
  await openFile(page, rel);
  await page.getByTestId("file-more").click();
  const item = page.getByRole("menuitem", { name: /^编辑/ }).first();
  if (!(await item.isVisible().catch(() => false)) || await item.isDisabled()) { await page.keyboard.press("Escape"); return false; }
  await item.click();
  // The code editor is an async chunk: wait for it (or the plain box) before typing.
  await page.locator(P + "[data-testid=code-editor] .cm-content, " + P + "textarea.editor").first().waitFor({ timeout: 10000 });
  if (await page.getByTestId("code-editor").count()) await waitFor(() => focusedIsContent(page), 3000);
  return true;
}
const editorFor = (page, name) => page.getByRole("textbox", { name: `编辑 ${name}`, exact: true });
const saveResponse = (page) => page.waitForResponse((r) => r.request().method() === "PUT" && new URL(r.url()).pathname === "/api/files/content", { timeout: 15000 });
const focusedIsContent = (page) => page.evaluate(() => !!document.activeElement?.classList.contains("cm-content"));
const colourOf = (page, selector, text) => page.evaluate(([sel, word]) => {
  const span = [...document.querySelectorAll(sel)].find((el) => el.textContent === word);
  return span ? getComputedStyle(span).color : "";
}, [selector, text]);
async function waitFor(fn, ms = 10000) {
  const end = Date.now() + ms;
  while (Date.now() < end) { const value = await fn(); if (value) return value; await new Promise((r) => setTimeout(r, 200)); }
  return null;
}
function contrast(a, b) {
  const lum = (rgb) => { const [r, g, bl] = rgb.match(/\d+(\.\d+)?/g).slice(0, 3).map(Number).map((c) => { c /= 255; return c <= 0.03928 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4; }); return 0.2126 * r + 0.7152 * g + 0.0722 * bl; };
  const [x, y] = [lum(a), lum(b)].sort((p, q) => q - p);
  return (x + 0.05) / (y + 0.05);
}

async function goFile(page) {
  check("go: 打开编辑就进代码编辑器", await startEditing(page, `${DIR}/main.go`) && await editorFor(page, "main.go").isVisible());
  check("go: 光标落在编辑器里", await waitFor(() => focusedIsContent(page), 3000));
  check("go: 有行号", await page.locator(P + ".cm-lineNumbers").isVisible());
  const keyword = await waitFor(() => colourOf(page, P + ".cm-content span", "func"), 8000);
  const want = await page.evaluate(() => { const probe = document.createElement("span"); probe.style.color = "var(--pg-syn-keyword)"; document.body.append(probe); const c = getComputedStyle(probe).color; probe.remove(); return c; });
  check("go: 关键字按语法着色（Go 语言包按需加载）", keyword === want, `func=${keyword} 关键字色=${want}`);
  const scroller = await page.locator(P + ".cm-scroller").evaluate((el) => { const s = getComputedStyle(el); return `${s.outlineWidth} ${s.outlineStyle} ${s.outlineColor} ${s.outlineOffset}`; });
  check("go: 有焦点时内嵌 2px 强调色的环", scroller === `2px solid ${ACCENT} -2px`, scroller);
  const gutter = await page.locator(P + ".cm-gutters").evaluate((el) => { const s = getComputedStyle(el); return [s.color, s.backgroundColor]; });
  const ratio = contrast(gutter[0], gutter[1]);
  check("go: 行号对比度 ≥ 4.5:1", ratio >= 4.5, ratio.toFixed(2));
  // On the caret's line (`import "fmt"`): keyword and string against its fill.
  await page.keyboard.press("ControlOrMeta+Home");
  await page.keyboard.press("ArrowDown");
  await page.keyboard.press("ArrowDown");
  const onLine = await page.evaluate(() => {
    const line = document.querySelector(".cm-activeLine");
    const fill = getComputedStyle(line).backgroundColor;
    return [...line.querySelectorAll("span")].filter((s) => s.textContent.trim()).map((s) => [s.textContent, getComputedStyle(s).color, fill]);
  });
  const ratios = onLine.map(([text, colour, fill]) => [text, contrast(colour, fill)]);
  check("go: 光标所在行上着色的字对比度 ≥ 4.5:1", ratios.length >= 2 && ratios.every(([, r]) => r >= 4.5), ratios.map(([t, r]) => `${t} ${r.toFixed(2)}`).join("，"));
  await page.screenshot({ path: path.join(out, "go-editor.png") });
  // Indentation follows the file (tabs), braces close themselves, Enter indents.
  await page.keyboard.press("ControlOrMeta+End");
  await page.keyboard.type("\nfunc added() {");
  await page.keyboard.press("Enter");
  await page.keyboard.type("return");
  const saved = saveResponse(page);
  await page.keyboard.press(SAVE);
  const response = await saved.catch(() => null);
  check("go: Cmd/Ctrl+S 保存", response?.ok(), response ? String(response.status()) : "没有保存请求");
  const text = disk(`${DIR}/main.go`);
  check("go: 回车按文件的 tab 缩进，括号自动补上", text === "package main\n\nimport \"fmt\"\n\nfunc main() {\n\tfmt.Println(\"hi\")\n}\n\nfunc added() {\n\treturn\n}", JSON.stringify(text.slice(-40)));
  check("go: 存完回到阅读视图", await page.getByTestId("code-editor").isHidden({ timeout: 5000 }).catch(() => false));
}

async function javaSearch(page) {
  await startEditing(page, `${DIR}/App.java`);
  const editor = editorFor(page, "App.java");
  check("java: 进代码编辑器", await editor.isVisible());
  const keyword = await waitFor(() => colourOf(page, P + ".cm-content span", "class"), 8000);
  check("java: 关键字着色（Java 语言包按需加载）", !!keyword && keyword !== "rgb(0, 0, 0)", keyword || "");
  // Tab indents with the file's four spaces; Shift+Tab takes it back.
  await page.keyboard.press("ControlOrMeta+Home");
  await page.keyboard.press("Tab");
  check("java: Tab 缩进，焦点留在编辑器", await focusedIsContent(page));
  await page.keyboard.press("Shift+Tab");
  // Escape, then Tab, leaves the editor (no keyboard trap); Shift+Tab comes back.
  await page.keyboard.press("Escape");
  await page.keyboard.press("Tab");
  const left = await page.evaluate(() => ({ content: !!document.activeElement?.classList.contains("cm-content"), text: document.activeElement?.textContent?.trim() || "" }));
  check("java: 先 Esc 再 Tab 能离开编辑器", !left.content, `焦点到了「${left.text}」`);
  await page.keyboard.press("Shift+Tab");
  check("java: Shift+Tab 回到编辑器", await focusedIsContent(page));
  // Find and replace.
  await page.keyboard.press("ControlOrMeta+f");
  const find = page.getByRole("textbox", { name: "查找", exact: true });
  check("java: Cmd/Ctrl+F 打开查找，焦点在查找框", await find.isVisible({ timeout: 3000 }).catch(() => false) && await find.evaluate((el) => el === document.activeElement));
  const panel = page.locator(P + ".cm-search");
  const names = {};
  for (const name of ["下一个", "上一个", "全部", "替换", "全部替换", "关闭"]) names[name] = await panel.getByRole("button", { name, exact: true }).count();
  for (const name of ["区分大小写", "正则", "全词匹配"]) names[name] = await panel.getByRole("checkbox", { name, exact: true }).count();
  names["查找框"] = await panel.getByRole("textbox", { name: "查找", exact: true }).count();
  names["替换框"] = await panel.getByRole("textbox", { name: "替换", exact: true }).count();
  check("java: 查找面板每个控件都有中文名字", Object.values(names).every((n) => n === 1), JSON.stringify(names));
  const small = await page.locator(P + ".cm-search button, " + P + ".cm-search label, " + P + ".cm-search .cm-textfield").evaluateAll((els) => els.map((el) => Math.round(el.getBoundingClientRect().height)).filter((h) => h < 24));
  check("java: 查找面板的控件都至少 24px 高", small.length === 0, small.join(","));
  await find.fill("Hello");
  await page.getByRole("textbox", { name: "替换", exact: true }).fill("Howdy");
  await page.getByRole("button", { name: "全部替换", exact: true }).click();
  await page.screenshot({ path: path.join(out, "java-search.png") });
  const shown = await page.locator(P + ".cm-content").innerText();
  check("java: 全部替换", !shown.includes("Hello") && (shown.match(/Howdy/g) || []).length === 2);
  await page.getByRole("button", { name: "全部替换", exact: true }).focus();
  await page.keyboard.press("Tab");
  const ring = await page.evaluate(() => { const s = getComputedStyle(document.activeElement); return `${s.outlineWidth} ${s.outlineStyle} ${s.outlineColor}`; });
  check("java: 查找面板里键盘走到的控件有 2px 强调色的环", ring === `2px solid ${ACCENT}`, ring);
  await find.focus();
  await page.keyboard.press("Escape");
  check("java: Esc 关掉查找并回到编辑器", await page.locator(P + ".cm-search").count() === 0 && await focusedIsContent(page));
  const saved = saveResponse(page);
  await page.keyboard.press(SAVE);
  check("java: 保存", (await saved.catch(() => null))?.ok());
  const text = disk(`${DIR}/App.java`);
  check("java: 存下的是替换后的", !text.includes("Hello") && text.includes("Howdy again"));
}

async function crlf(page) {
  await startEditing(page, `${DIR}/crlf.py`);
  check("crlf: 进代码编辑器", await editorFor(page, "crlf.py").isVisible());
  await page.keyboard.press("ControlOrMeta+End");
  await page.keyboard.type("print(2)");
  await page.keyboard.press("Enter");
  const saved = saveResponse(page);
  await page.keyboard.press(SAVE);
  check("crlf: 保存", (await saved.catch(() => null))?.ok());
  const text = disk(`${DIR}/crlf.py`);
  check("crlf: 存回去仍然全是 CRLF", text === "def main():\r\n    return 1\r\nprint(2)\r\n", JSON.stringify(text));
}

async function plainBox(page, name, note) {
  check(`${name}: 能编辑`, await startEditing(page, `${DIR}/${name}`));
  const box = page.locator(P + "textarea.editor");
  check(`${name}: 用简单编辑框`, await box.isVisible() && await page.getByTestId("code-editor").count() === 0);
  check(`${name}: 简单编辑框也有名字`, await editorFor(page, name).count() === 1);
  const status = page.getByRole("status").filter({ hasText: note });
  check(`${name}: 写明为什么（状态消息）`, await status.count() === 1, note);
  return box;
}
async function fallbacks(page) {
  const big = await plainBox(page, "big.txt", "文件较大，用简单编辑框打开。");
  // A native text box has no Cmd+End on a Mac: put the caret at the end directly.
  await big.evaluate((el) => { el.focus(); el.setSelectionRange(el.value.length, el.value.length); });
  await page.keyboard.type("END");
  const saved = saveResponse(page);
  await page.keyboard.press(SAVE);
  check("big.txt: 简单编辑框里 Cmd/Ctrl+S 也保存", (await saved.catch(() => null))?.ok());
  check("big.txt: 保存后内容完整", disk(`${DIR}/big.txt`) === ("x".repeat(47) + "\n").repeat(3000) + "END");
  await page.screenshot({ path: path.join(out, "plain-large.png") });
  await plainBox(page, "min.js", "文件里有很长的行，用简单编辑框打开。");
  await page.getByRole("button", { name: "取消", exact: true }).click();
  await plainBox(page, "mixed.txt", "这个文件混用了几种换行方式，用简单编辑框打开；保存后统一换成 LF。");
  await page.getByRole("button", { name: "取消", exact: true }).click();
  check("huge.txt: 读到一半的文件没有“编辑”", !(await startEditing(page, `${DIR}/huge.txt`)));
}

async function outsideChange(page) {
  for (const choice of ["覆盖保存", "放弃修改"]) {
    put(`${DIR}/notes.md`, "# notes\n\nfirst\n");
    await startEditing(page, `${DIR}/notes.md`);
    await editorFor(page, "notes.md").waitFor({ timeout: 10000 });
    await page.keyboard.press("ControlOrMeta+End");
    await page.keyboard.type("mine");
    put(`${DIR}/notes.md`, "theirs\n");
    const saved = saveResponse(page);
    await page.keyboard.press(SAVE);
    const response = await saved.catch(() => null);
    check(`冲突（${choice}）: 文件在外面被改过，保存返回 409`, response?.status() === 409, String(response?.status()));
    const banner = page.locator(P + ".conflict");
    check(`冲突（${choice}）: 出现冲突条`, await banner.isVisible({ timeout: 5000 }).catch(() => false));
    if (choice === "覆盖保存") await page.screenshot({ path: path.join(out, "conflict.png") });
    await banner.getByRole("button", { name: choice }).click();
    await page.waitForTimeout(1200);
    const text = disk(`${DIR}/notes.md`);
    if (choice === "覆盖保存") check("冲突: 选覆盖，存的是我的", text === "# notes\n\nfirst\nmine", JSON.stringify(text));
    else {
      check("冲突: 选放弃，文件还是别人的", text === "theirs\n", JSON.stringify(text));
      check("冲突: 选放弃，编辑器关掉、读回别人的", await page.getByTestId("code-editor").count() === 0 && await page.locator(P).getByText("theirs").first().isVisible().catch(() => false));
    }
  }
}

async function agentChange(page) {
  // A conversation that exists already: one still waiting for its first
  // message becomes another one when it is sent, and the panel goes with it.
  await lib.newSession(page);
  await lib.send(page, "你好");
  await waitFor(() => page.evaluate(() => /你好/.test(document.body.innerText) && !document.querySelector(".input-card [data-running=true]")), 20000);
  await page.waitForTimeout(1500);
  await startEditing(page, "Makefile");
  await editorFor(page, "Makefile").waitFor({ timeout: 10000 });
  await page.keyboard.press("ControlOrMeta+End");
  await page.keyboard.type("# mine");
  await lib.send(page, "只改文件");
  const changed = await waitFor(async () => { await lib.allowOnce(page); return disk("Makefile").includes("test:  # 全部测试"); }, 60000);
  check("Agent: 编辑时 Agent 改了同一个文件", !!changed, JSON.stringify(disk("Makefile")));
  const banner = page.locator(P + ".conflict");
  check("Agent: 草稿还在，出现冲突条", await banner.isVisible({ timeout: 15000 }).catch(() => false) && await page.getByTestId("code-editor").count() === 1);
  await banner.getByRole("button", { name: "放弃修改" }).click();
  await page.waitForTimeout(1200);
  check("Agent: 放弃后读回 Agent 改的", await page.locator(P).getByText("# 全部测试").first().isVisible().catch(() => false));
}

async function composing(page) {
  put(`${DIR}/notes.md`, "# notes\n");
  await startEditing(page, `${DIR}/notes.md`);
  await editorFor(page, "notes.md").waitFor({ timeout: 10000 });
  await page.keyboard.press("ControlOrMeta+End");
  const cdp = await page.context().newCDPSession(page);
  let puts = 0;
  const count = (r) => { if (r.method() === "PUT" && new URL(r.url()).pathname === "/api/files/content") puts++; };
  page.on("request", count);
  await cdp.send("Input.imeSetComposition", { text: "zhong", selectionStart: 5, selectionEnd: 5 });
  const composingNow = await page.evaluate(() => document.querySelector(".cm-content")?.closest(".cm-editor") && document.activeElement?.classList.contains("cm-content"));
  await page.keyboard.press(SAVE);
  await page.waitForTimeout(1500);
  check("输入法: 组字时按 Cmd/Ctrl+S 不保存", composingNow && puts === 0, `组字中=${composingNow} 保存请求=${puts}`);
  await cdp.send("Input.insertText", { text: "中" });
  const saved = saveResponse(page);
  await page.keyboard.press(SAVE);
  check("输入法: 上屏以后再存", (await saved.catch(() => null))?.ok());
  page.off("request", count);
  const text = disk(`${DIR}/notes.md`);
  check("输入法: 存下的是上屏的字", text === "# notes\n中", JSON.stringify(text));
}

// Another context of the same browser: a language or a width of its own.
async function pageIn(browser, { locale, width, height, language }) {
  const context = await browser.newContext({ viewport: { width, height }, deviceScaleFactor: 1, locale });
  await context.addInitScript((lang) => { try { localStorage.setItem("pogo:theme", "paper"); if (lang) localStorage.setItem("pogo-locale", lang); } catch { /* private mode */ } }, language || "");
  const page = await context.newPage();
  page.setDefaultTimeout(15000);
  await page.goto(`${inst.app}/manage?token=${inst.token}`, { waitUntil: "load" });
  await page.waitForTimeout(1000);
  await page.goto(inst.chat, { waitUntil: "load" });
  await page.waitForTimeout(1500);
  return { context, page };
}
async function editIn(page, filesButton, editItem, rel) {
  await A.openRail(page, page.getByRole("button", { name: filesButton, exact: true }).first());
  const folder = page.locator(P + row(DIR));
  if ((await folder.getAttribute("aria-expanded")) !== "true") { await folder.click(); await page.waitForTimeout(400); }
  await page.locator(P + row(rel)).click();
  await page.getByTestId("file-more").click();
  await page.getByRole("menuitem", { name: editItem }).first().click();
  await page.locator(P + "[data-testid=code-editor] .cm-content").waitFor({ timeout: 10000 });
}

async function english(browser) {
  const { context, page } = await pageIn(browser, { locale: "en-US", width: 1440, height: 900, language: "en" });
  try {
    await editIn(page, "Workspace files", /^Edit/, `${DIR}/main.go`);
    check("english: 编辑器的名字跟着界面语言", await page.getByRole("textbox", { name: "Edit main.go", exact: true }).count() === 1);
    await page.keyboard.press("ControlOrMeta+f");
    const panel = page.locator(P + ".cm-search");
    const names = [await panel.getByRole("textbox", { name: "Find", exact: true }).count(), await panel.getByRole("button", { name: "Replace all", exact: true }).count(), await panel.getByRole("checkbox", { name: "Match case", exact: true }).count()];
    check("english: 查找面板跟着界面语言", names.every((n) => n === 1), JSON.stringify(names));
  } finally { await context.close(); }
}

async function narrow(browser) {
  const { context, page } = await pageIn(browser, { locale: "zh-CN", width: 390, height: 844 });
  try {
    await editIn(page, "工作区文件", /^编辑/, `${DIR}/App.java`);
    await page.keyboard.press("ControlOrMeta+f");
    await page.locator(P + ".cm-search").waitFor();
    await waitFor(() => colourOf(page, P + ".cm-content span", "class"), 8000);
    await page.screenshot({ path: path.join(out, "narrow-390.png") });
    const sizes = await page.evaluate(() => {
      const panel = document.querySelector(".cm-search"), editor = document.querySelector(".cm-editor");
      return { page: document.documentElement.scrollWidth, view: window.innerWidth, panel: panel.scrollWidth - panel.clientWidth, editorRight: Math.round(editor.getBoundingClientRect().right) };
    });
    check("390 宽：页面不横向滚动，查找面板放得下", sizes.page <= sizes.view && sizes.panel <= 1 && sizes.editorRight <= sizes.view, JSON.stringify(sizes));
  } finally { await context.close(); }
}

(async () => {
  seed();
  const s = await A.openAt(inst, {});
  const { page, browser } = s;
  page.setDefaultTimeout(15000);
  try {
    await lib.openChat(page, inst);
    for (const step of [goFile, javaSearch, crlf, fallbacks, outsideChange, agentChange, composing, () => english(browser), () => narrow(browser)]) {
      try { await step(page); } catch (error) { check(`${step.name} 跑完`, false, String(error.message || error).split("\n")[0]); await page.screenshot({ path: path.join(out, `failed-${step.name}.png`) }).catch(() => {}); await page.keyboard.press("Escape").catch(() => {}); }
    }
  } finally {
    await browser.close();
  }
  fs.writeFileSync(path.join(out, "code-editor.json"), JSON.stringify(all, null, 2));
  const failed = all.filter((c) => !c.ok);
  console.log(`\n${all.length - failed.length}/${all.length} passed`);
  process.exit(failed.length ? 1 : 0);
})();
