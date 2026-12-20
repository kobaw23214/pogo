// Called with synthetic accounts by web-service-preview.py. Exercises the actual
// file panel, gateway, browser, preview runner and formal service together.
const assert = require("node:assert/strict");
const { randomUUID } = require("node:crypto");
const { readFileSync } = require("node:fs");
const { findPlaywright } = require("./lib.cjs");
const env = JSON.parse(readFileSync(0, "utf8"));
const origin = new URL(env.origin);
assert.equal(origin.hostname, "127.0.0.1");
assert(!["19770", "19771"].includes(origin.port));
const service = "/api/web-units/" + env.unit;
const { owner, editor } = env.people;
const delay = ms => new Promise(resolve => setTimeout(resolve, ms));
async function api(method, route, person, body) {
  const res = await fetch(new URL(route, origin), { method, headers: { Authorization: "Bearer " + person.token, "Content-Type": "application/json" },
    body: body === undefined ? undefined : JSON.stringify(body) });
  if (!res.ok) throw Error(method + " " + route.split("?")[0] + ": " + res.status);
  return res.status === 204 ? {} : res.json();
}
async function waitFor(label, check, timeout = 180000) {
  const deadline = Date.now() + timeout;
  do { const result = await check(); if (result) return result; await delay(300); } while (Date.now() < deadline);
  throw Error(label);
}
async function browserUser(browser, person) {
  const ctx = await browser.newContext({ viewport: { width: 1450, height: 960 }, locale: "zh-CN" });
  const grant = await ctx.request.get(new URL("/api/panels", origin).href, { headers: { Authorization: "Bearer " + person.token } });
  assert(grant.ok());
  return ctx;
}
async function heading(page, title) {
  for (const frame of page.frames()) {
    if (await frame.getByRole("heading", {name: title, exact: true}).count().catch(() => 0)) return frame;
  }
  return null;
}
// --via-editor: a person's way of changing the title. A page of its own opens
// the file in the files panel's code editor, replaces the text with find and
// replace, and saves with Cmd/Ctrl+S.
async function openInEditor(ctx, person, root, file) {
  const page = await ctx.newPage();
  page.setDefaultTimeout(20000);
  await page.goto(new URL("/a/" + person.agent + "?c=" + person.session, origin).href);
  await page.evaluate(token => sessionStorage.setItem("pogo-token", token), person.token);
  await page.reload();
  // The way a collaborator gets there: the service in the Web services panel
  // opens its working copy in the files panel.
  await page.getByTestId("web-services-open").click();
  const [opened] = await Promise.all([
    page.waitForResponse(res => new URL(res.url()).pathname === service + "/workspace/open" && res.request().method() === "POST"),
    page.getByTestId("web-service-shared-" + env.unit).click(),
  ]);
  assert(opened.ok(), "open the working copy");
  await page.getByTestId("web-service-workspace-bar").waitFor();
  // The copy's folder is open; each folder below it shows once its parent has loaded.
  const parts = file.split("/");
  for (let i = root.split("/").length + 1; i < parts.length; i++) {
    const folder = page.getByTestId("file-row-" + parts.slice(0, i).join("/"));
    await folder.waitFor();
    if ((await folder.getAttribute("aria-expanded")) === "false") await folder.click();
  }
  await page.getByTestId("file-row-" + file).click();
  await page.getByTestId("file-more").click();
  await page.getByRole("menuitem", {name: /^编辑/}).first().click();
  const editor = page.getByRole("textbox", {name: "编辑 " + parts[parts.length - 1], exact: true});
  await editor.waitFor();
  assert.equal(await page.getByTestId("code-editor").count(), 1, "the code editor, not the plain text box");
  return {page, editor};
}
async function replaceInEditor(ctx, person, root, file, from, to) {
  const {page, editor} = await openInEditor(ctx, person, root, file);
  await page.keyboard.press("ControlOrMeta+f");
  const panel = page.locator(".cm-search");
  await panel.getByRole("textbox", {name: "查找", exact: true}).fill(from);
  await panel.getByRole("textbox", {name: "替换", exact: true}).fill(to);
  await panel.getByRole("button", {name: "全部替换", exact: true}).click();
  await page.keyboard.press("Escape");
  const [saved] = await Promise.all([
    page.waitForResponse(res => res.request().method() === "PUT" && new URL(res.url()).pathname === "/api/files/content"),
    page.keyboard.press("ControlOrMeta+s"),
  ]);
  assert(saved.ok(), "save from the code editor: " + saved.status());
  assert.equal(saved.request().postDataJSON().path, file);
  const savedAt = Date.now();
  await editor.waitFor({state: "hidden"});
  await page.close();
  return savedAt;
}
// A keyword's colour in the open editor, once its language has loaded.
async function keywordColour(page, word) {
  for (let i = 0; i < 40; i++) {
    const colour = await page.evaluate(w => { const s = [...document.querySelectorAll(".cm-content span")].find(el => el.textContent === w); return s ? getComputedStyle(s).color : ""; }, word);
    if (colour) return colour;
    await delay(250);
  }
  return "";
}

async function main() {
  const browser = await findPlaywright().chromium.launch();
  try {
    const roster = await api("GET", service + "/editors", owner);
    const bob = roster.available.find(account => account.username === editor.account);
    assert(bob);
    const granted = await api("PUT", service + "/editors", owner, {revision: roster.revision, editors: [bob.id]});
    const editorCtx = await browserUser(browser, editor);
    const ownerCtx = await browserUser(browser, owner);
    const thirdCtx = await browserUser(browser, { token: env.third });
    const editorPage = await editorCtx.newPage();
    await editorPage.goto(new URL("/a/" + editor.agent + "?c=" + editor.session, origin).href);
    await editorPage.evaluate(token => sessionStorage.setItem("pogo-token", token), editor.token);
    await editorPage.reload();
    await editorPage.getByTestId("web-services-open").click();
    const [opened] = await Promise.all([
      editorPage.waitForResponse(res => new URL(res.url()).pathname === service + "/workspace/open" && res.request().method() === "POST"),
      editorPage.getByTestId("web-service-shared-" + env.unit).click(),
    ]);
    assert(opened.ok()); const copy = await opened.json(); assert.equal(copy.can_preview, true);
    const statusPath = service + "/workspace/preview?" + new URLSearchParams({session_id: editor.session, project_root: copy.project_root});
    const state = () => api("GET", statusPath, editor);
    await editorPage.getByTestId("workspace-preview-open").click();
    const first = await waitFor("preview did not become ready", async () => {
      const s = await state();
      if (s.state === "failed") throw Error("preview failed: " + s.error.code + " " + s.error.message);
      return s.ready && s;
    });
    const url = new URL(first.preview_url, origin);
    assert.equal(url.origin, origin.origin);
    const visible = await waitFor("workspace preview did not show the running project's heading", () => heading(editorPage, env.heading));
    assert(visible.parentFrame(), "the project must render inside the preview frame");
    const viewer = await ownerCtx.newPage();
    await viewer.goto(url.href);
    await waitFor("owner should see editor's preview", () => heading(viewer, env.heading));
    const denied = await thirdCtx.request.get(url.href);
    assert([401, 403, 404].includes(denied.status()), "forwarding the link cannot grant access");
    const anon = await browser.newContext();
    assert([401, 403, 404].includes((await anon.request.get(url.href)).status()));
    await anon.close();

    const file = copy.panel_path + "/" + env.source;
    const read = path => api("GET", "/api/files/content?" + new URLSearchParams({path}), editor);
    async function write(path, transform) {
      const doc = await read(path);
      const text = transform(doc.text); assert.notEqual(text, doc.text);
      await api("PUT", "/api/files/content", editor, {path, text, base_mtime_ms: doc.mtime_ms});
    }
    const live = new URL(env.live);
    assert.equal(live.hostname, "127.0.0.1"); assert(!["19770","19771"].includes(live.port));
    const dataPath = new URL("api/notes", live.href.endsWith("/") ? live.href : live.href + "/");
    const note = "private-preview-" + randomUUID();
    await visible.locator("#add [name=text]").fill(note);
    await visible.locator("#add button").click();
    await waitFor("preview app failed to write and read its note", () => visible.getByText(note, {exact:true}).count());
    const liveNotes = await (await fetch(dataPath)).json();
    assert(!liveNotes.notes.some(row => row.text === note), "formal data included a preview write");
    const mid = "intermediate-" + randomUUID().slice(0,8);
    const tag = "preview-" + randomUUID().slice(0,8);
    let started;
    if (env.viaEditor) {
      if (env.javaSource) {
        const {page} = await openInEditor(editorCtx, editor, copy.panel_path, copy.panel_path + "/" + env.javaSource);
        const keyword = await keywordColour(page, "class");
        const want = await page.evaluate(() => { const p = document.createElement("span"); p.style.color = "var(--pg-syn-keyword)"; document.body.append(p); const c = getComputedStyle(p).color; p.remove(); return c; });
        assert.equal(keyword, want, "a Java source of the working copy is highlighted");
        await page.close();
        console.log("PASS java source of the working copy opens highlighted in the code editor");
      }
      started = await replaceInEditor(editorCtx, editor, copy.panel_path, file, env.heading, tag);
    } else {
      await write(file, text => text.replaceAll(env.heading, mid));
      started = Date.now();
      await write(file, text => text.replaceAll(mid, tag));
    }
    await waitFor("same open page did not update after saving", () => heading(viewer, tag));
    const elapsed = Date.now() - started;
    const updated = await state();
    assert.equal(updated.preview_url, first.preview_url); assert(updated.generation > first.generation);
    const formal = await (await fetch(live)).text();
    assert(formal.includes(env.heading) && !formal.includes(tag));
    assert.equal((await api("GET", service, owner)).latest_version, 1);
    console.log("PASS", env.language, env.viaEditor ? "saved in the code editor;" : "saved through the files API;", "save_to_visible_ms", elapsed, "stable URL; previous formal version still runs");

    if (env.language === "go") {
      const clean = (await read(file)).text;
      await write(file, text => text + "\nconst previewBuildIsBroken =\n");
      const failed = await waitFor("the failed compiler run must retain the healthy preview", async () => {
        const s = await state();
        return s.state === "failed" && s.ready && s.generation === updated.generation && s;
      });
      assert.match(failed.error?.details?.excerpt || "", /main\.go:\d+/);
      await editorPage.bringToFront();
      const details = editorPage.getByRole("dialog").locator("details").filter({hasText:/main\.go:\d+/});
      await details.locator("summary").click();
      assert.match(await details.locator("pre").innerText(), /main\.go:\d+/);
      assert(await heading(viewer,tag));
      await write(file, () => clean);
      await waitFor("fixed project must leave failed state", async () => (await state()).state === "ready");
      console.log("PASS compiler diagnostics from the actual failed build; healthy preview remains available");
    }
    if (env.language === "python") {
      const manifest = copy.panel_path + "/pogo-web.json";
      const saved = (await read(manifest)).text;
      await write(manifest, () => "{");
      await waitFor("invalid manifest must leave a failed preview status", async () => {
        const s = await state(); return s.state === "failed" && s.ready && s.error && s.generation === updated.generation;
      });
      assert(await heading(viewer, tag));
      await write(manifest, () => saved);
      const agentTag = tag + "-agent";
      const path = copy.project_root + "/" + env.source;
      const steps = [{tool:"read", args:{path}}, {tool:"edit", args:{path, edits:[{oldText:"<h1>" + tag + "</h1>", newText:"<h1>" + agentTag + "</h1>"}]}}];
      await api("POST","/api/sessions/" + editor.session + "/messages",editor,{prompt:"修改工作副本标题 ACCEPT-ID " + randomUUID() + " ACCEPT-SCRIPT " + JSON.stringify(steps)});
      await waitFor("Agent edit must reach the open preview",() => heading(viewer,agentTag));
      assert((await read(file)).text.includes("<h1>" + agentTag + "</h1>"));
      const query = {session_id: editor.session, project_root: copy.project_root, operation_id: randomUUID()};
      await api("DELETE", service + "/workspace/preview", editor, query);
      assert.equal((await state()).state, "inactive");
      assert([401,403,404,410].includes((await ownerCtx.request.get(url.href)).status()));
      await api("POST", service + "/workspace/preview", editor, {...query, operation_id: randomUUID()});
      const reopened = await waitFor("restart after stop", async () => {const s=await state(); return s.ready && s;});
      await viewer.goto(new URL(reopened.preview_url,origin).href); await waitFor("reopened",() => heading(viewer,agentTag));
      console.log("PASS invalid source keeps healthy preview; scripted Agent update; manual stop and restart");
    }
    const sharedPage = await editorCtx.newPage();
    await sharedPage.goto(viewer.url());
    const lastTitle = env.language === "python" ? tag + "-agent" : tag;
    await waitFor("editor can view before revoke", () => heading(sharedPage, lastTitle));
    await api("PUT", service + "/editors", owner, { revision: granted.revision, editors: [] });
    await waitFor("revoked browser still sees the project", async () => !(await heading(sharedPage, lastTitle)), 18000);
    const lastFrame = await editorCtx.request.get(viewer.url());
    assert([401,403,404,410].includes(lastFrame.status()));
    console.log("PASS", env.language, "revocation closes the open preview");
  } finally { await browser.close(); }
}
main().catch(err => { console.error(err.message); process.exitCode = 1; });
