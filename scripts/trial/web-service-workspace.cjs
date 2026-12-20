// Started by web-service-workspace.py with two accounts from the isolated
// acceptance stack. The browser, workspace, scripted Agent, runner and
// service all use the ordinary application endpoints.
const assert = require("node:assert/strict");
const fs = require("node:fs");
const { randomUUID } = require("node:crypto");
const { findPlaywright } = require("./lib.cjs");
const env = JSON.parse(fs.readFileSync(0, "utf8"));
const origin = new URL(env.origin);
assert.equal(origin.hostname, "127.0.0.1");
assert(!["19770", "19771"].includes(origin.port));
const { owner, editor } = env.people;
const service = `/api/web-units/${env.unit}`;
const pause = (ms) => new Promise((resolve) => setTimeout(resolve, ms));

async function api(person, route, method = "GET", body, wanted = [200, 201, 202, 204]) {
  const response = await fetch(new URL(route, origin), { method, headers: { Authorization: "Bearer " + person.token, "Content-Type": "application/json" },
    body: body === undefined ? undefined : JSON.stringify(body) });
  assert(wanted.includes(response.status), `${method} ${route}: ${response.status}`);
  return response.status === 204 ? {} : response.json();
}
async function until(label, predicate, ms = 45000) {
  const end = Date.now() + ms;
  while (Date.now() < end) {
    if (await predicate()) return;
    await pause(300);
  }
  throw Error(label);
}
async function pageFor(browser, person) {
  const context = await browser.newContext({ viewport: { width: 1560, height: 980 }, locale: "zh-CN" });
  await context.addInitScript((token) => sessionStorage.setItem("pogo-token", token), person.token);
  const page = await context.newPage();
  page.setDefaultTimeout(20000);
  await page.goto(new URL(`/a/${person.agent}?c=${person.session}`, origin).href);
  await page.getByTestId("web-services-open").click();
  return page;
}
async function openCopy(page, button) {
  const [response] = await Promise.all([
    page.waitForResponse((r) => r.request().method() === "POST" && new URL(r.url()).pathname === service + "/workspace/open"),
    button.click(),
  ]);
  assert(response.ok(), "open working copy");
  const result = await response.json();
  await page.getByTestId("web-service-workspace-bar").waitFor();
  return result;
}
async function editReadme(page, panelPath, marker) {
  const path = panelPath + "/README.md";
  const row = page.getByTestId("file-row-" + path);
  if (await row.isVisible()) await row.click();
  await page.getByTestId("file-more").click();
  await page.getByRole("menuitem", { name: /编辑|Edit/i }).first().click();
  // The code editor (or, for a file it does not take, the plain text box) is
  // named after the file. The marker goes after what the file holds.
  const field = page.getByRole("textbox", { name: "编辑 README.md", exact: true });
  await field.waitFor();
  await field.click();
  await page.keyboard.press("ControlOrMeta+End");
  await page.keyboard.type("\n" + marker + "\n");
  const [response] = await Promise.all([page.waitForResponse((r) => r.request().method() === "PUT" && new URL(r.url()).pathname === "/api/files/content"),
    page.locator("button.act.primary").click()]);
  assert(response.ok(), "保存工作副本文件");
  assert.equal(response.request().postDataJSON().path, path);
  await field.waitFor({ state: "hidden" });
}
async function barRequest(page, button, path) {
  const [response] = await Promise.all([
    page.waitForResponse((r) => r.request().method() === "POST" && new URL(r.url()).pathname === service + "/workspace/" + path),
    page.getByTestId(button).click(),
  ]);
  assert(response.ok(), `${button}: ${response.status()}`);
  return response.json();
}
async function waitRunning(version) {
  await until(`v${version} 应健康运行`, async () => {
    const view = await api(owner, service);
    assert(!view.last_error, `运行失败：${view.last_error?.code}`);
    return view.current_version === version && view.state === "ready" && !view.activation;
  }, 120000);
}

async function main() {
  const browser = await findPlaywright().chromium.launch();
  try {
    const own = await pageFor(browser, owner);
    await own.getByTestId("web-service-row").filter({ hasText: "工作区验收" }).locator(".main").click();
    const roster = own.getByTestId("web-service-editors");
    await roster.getByRole("button").first().click();
    await own.getByLabel(editor.account, { exact: true }).check();
    const [granted] = await Promise.all([own.waitForResponse((r) => r.request().method() === "PUT" && new URL(r.url()).pathname === service + "/editors"),
      own.getByTestId("web-service-editors-save").click()]);
    assert(granted.ok());
    assert((await granted.json()).editors.some((member) => member.username === editor.account));
    console.log("PASS 主人在服务面板授权协作者");

    const page = await pageFor(browser, editor);
    const cp = await openCopy(page, page.getByTestId("web-service-shared-" + env.unit));
    assert.equal(cp.can_activate, false);
    const other = await api(editor, service + "/workspace/open", "POST", { session_id: env.otherSession, operation_id: randomUUID() });
    assert.equal(other.panel_path, cp.panel_path);
    const path = cp.project_root + "/README.md";
    const human = "workspace-browser-" + randomUUID(), agent = "workspace-agent-" + randomUUID();
    await editReadme(page, cp.panel_path, human);
    const steps = [{ tool: "read", args: { path } }, { tool: "edit", args: { path, edits: [{ oldText: human, newText: agent }] } }];
    await api(editor, `/api/sessions/${env.otherSession}/messages`, "POST",
      { prompt: "读取并编辑工作副本 ACCEPT-ID " + randomUUID() + " ACCEPT-SCRIPT " + JSON.stringify(steps) });
    await until("另一个对话要实际读到人的保存并改写同一文件", async () => {
      const { snapshot } = await api(editor, `/api/sessions/${env.otherSession}/transcript`);
      const calls = snapshot.messages.filter((m) => m.role === "assistant").flatMap((m) => m.content ?? [])
        .filter((b) => b.type === "tool_use" && b.input?.path === path);
      const receipts = ["read", "edit"].map((name) => snapshot.results?.[calls.find((c) => c.name === name)?.id]);
      for (const result of receipts) assert(!result?.is_error, `Agent ${result?.name} 失败`);
      return receipts[0]?.text.includes(human) && receipts[1]?.text.includes("Successfully replaced");
    });
    await until("打开的文件应显示 Agent 的修改", async () => {
      const visible = await page.locator(".preview:visible").innerText();
      return visible.includes(agent) && !visible.includes(human);
    });
    console.log("PASS 同一工作区两对话复用目录，人和 Agent 双向看到修改");
    for (const kind of ["build", "test"]) {
      const job = await barRequest(page, "workspace-" + kind, "builds");
      const id = job.build_id;
      assert(id);
      await until(kind, async () => {
        const run = await api(editor, service + "/builds/" + id);
        assert.equal(run.purpose, kind === "test" ? "test" : "artifact");
        assert(!["failed", "timed-out", "cancelled"].includes(run.state), `${kind}: ${run.state} ${run.error?.code || ""}`);
        return run.state === "succeeded";
      }, 120000);
      console.log(`PASS 协作者${kind === "build" ? "构建" : "测试"}成功`);
    }
    const candidate = await barRequest(page, "workspace-save", "versions");
    assert.equal(candidate.version, 2);
    assert.equal((await api(owner, service)).current_version, 1);
    assert.equal(await page.getByTestId("workspace-save-activate").count(), 0);
    await api(editor, service + "/versions/2/activate", "POST", {}, [403, 404]);
    const saved = await api(owner, service + "/versions/2/files?path=README.md");
    assert(saved.content.includes(agent) && !saved.content.includes(human));
    await waitRunning(1);
    console.log("PASS 协作者构建、测试、存候选 v2，正式仍 v1");

    await own.getByTestId("web-service-tab-versions").click();
    const v2 = own.locator('[data-testid="web-service-version"][data-version="2"]');
    await v2.hover();
    await v2.getByTestId("web-service-version-activate").click();
    const [accepted] = await Promise.all([
      own.waitForResponse((r) => r.request().method() === "POST" && new URL(r.url()).pathname === service + "/versions/2/activate"),
      own.locator(".pg-confirm .el-button--primary").click(),
    ]);
    assert(accepted.ok(), "主人换上协作者的候选版本");
    await waitRunning(2);
    console.log("PASS 主人确认后，协作者的候选 v2 健康运行");

    await own.getByTestId("web-service-tab-files").click();
    const ownCopy = await openCopy(own, own.getByTestId("web-service-workspace-open").first());
    await editReadme(own, ownCopy.panel_path, "owner approved " + randomUUID());
    const activated = await barRequest(own, "workspace-save-activate", "versions");
    assert.equal(activated.version, 3);
    await waitRunning(3);
    console.log("PASS 主人在自己的工作区保存并换上 v3");
  } finally {
    await browser.close();
  }
}
main().catch((error) => { console.error(error.message); process.exitCode = 1; });
