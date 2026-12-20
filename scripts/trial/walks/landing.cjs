// Who the page is, before anything else (ui-details 43; e2e's landing-401).
// A page asks the server who is signed in — GET /api/auth/status, which anyone
// may ask — before it asks for anything behind the gate, and what the app's
// root asks for on its own (the icon library, what waits on the user) waits
// until the server has taken the sign-in. This walks the ways a page can
// arrive and counts what was asked for and what the server refused:
//
//   a visitor, on /manage and on a chat link   the landing page / the gate; nothing asked, nothing refused
//   a link with a key the server does not take the sign-in, saying which key; nothing asked, nothing refused
//   a wrong key typed, then the right one      one refusal (the check of the typed key), then the workspace
//   a link with the right key                  the workspace; the key leaves the address; the root asks now
//   a reload after that                        the frame paints before the server has answered
//   a sign-in that has lapsed                  back to the sign-in; the tab stops vouching; the root stops asking
//   a first visit while the answer is slow     neither page, and nothing asked meanwhile
//   signing out                                the landing page again, nothing refused after it
//
// usage: node pogo/scripts/trial/walks/landing.cjs <port base> <workdir> <out dir> [account]
// With an account (an instance started with --accounts), the same walk as that account's key.
const fs = require("fs"), path = require("path");
const [base, work, out, account] = process.argv.slice(2);
if (!base || !work || !out) { console.error("usage: landing.cjs <port base> <workdir> <out dir> [account]"); process.exit(2); }
const lib = require(path.join(__dirname, "..", "lib.cjs"));
const inst = lib.instance(base, work, account);
fs.mkdirSync(out, { recursive: true });
const results = [];
const check = (name, ok, detail = "") => { results.push({ name, ok: !!ok, detail }); console.log(`${ok ? "ok  " : "FAIL"} ${name}${detail ? ` — ${detail}` : ""}`); };
const note = (text) => console.log(`     ${text}`);
// Behind the gate: every /api/ path but the three that speak for themselves and public shares.
const gatedPath = (pathname) => pathname.startsWith("/api/") && !/^\/api\/(auth\/status|login|logout|share\/)/.test(pathname);
const list = (paths) => [...new Set(paths)].join(" ") || "(none)";

(async () => {
  const { chromium } = lib.findPlaywright();
  const browser = await chromium.launch();
  try {
    /** A fresh browser: no key, no note that it was ever signed in. */
    async function fresh() {
      const context = await browser.newContext({ viewport: { width: 1440, height: 900 }, locale: "zh-CN" });
      const page = await context.newPage();
      const seen = { refused: [], gated: [], errors: [], failed: [] };
      page.on("response", (res) => {
        if (res.status() === 401) seen.refused.push(new URL(res.url()).pathname);
        // Anything else the server turned down, by status and path: what a console error was about.
        if (res.status() >= 400) seen.failed.push(`${res.status()} ${new URL(res.url()).pathname.replace(/\/(sessions|apps)\/[^/]+/, "/$1/…")}`);
      });
      page.on("request", (req) => { const p = new URL(req.url()).pathname; if (gatedPath(p)) seen.gated.push(p); });
      page.on("console", (msg) => { if (msg.type() === "error") seen.errors.push(msg.text().slice(0, 140)); });
      page.on("pageerror", (error) => seen.errors.push(String(error).slice(0, 140)));
      return { context, page, seen };
    }
    const reset = (seen) => { seen.refused.length = 0; seen.gated.length = 0; seen.errors.length = 0; seen.failed.length = 0; };
    const visible = (locator) => locator.isVisible().catch(() => false);
    const until = async (fn, ms = 10000) => { const end = Date.now() + ms; while (Date.now() < end) { if (await fn().catch(() => false)) return true; await new Promise((r) => setTimeout(r, 100)); } return false; };
    const text = async (page) => (await page.locator("body").innerText().catch(() => "")).replace(/\s+/g, " ");
    const address = (page) => page.url().replace(/^https?:\/\/[^/]+/, "");
    const landing = (page) => page.getByRole("button", { name: /^进入工作空间/ }).first();
    // The rail's first entry: every account has it (a normal account has no "模型").
    const workspace = (page) => page.getByRole("button", { name: /^我的 Agent/ }).first();
    const keyField = (page) => page.getByLabel("访问密钥", { exact: true }).first();
    const tabNote = (page) => page.evaluate(() => sessionStorage.getItem("pogo:signed-in"));
    /** Holds the answer to "who is signed in" until released. */
    async function holdStatus(page) {
      let release;
      const held = new Promise((r) => { release = r; });
      await page.route("**/api/auth/status", async (route) => { await held; await route.continue().catch(() => {}); });
      return async () => { release(); await page.unrouteAll({ behavior: "ignoreErrors" }).catch(() => {}); };
    }
    /** Long enough for a timer to fire (the chat page polls every four seconds), with the window coming back into view. */
    async function linger(page) {
      await page.waitForTimeout(4500);
      await page.evaluate(() => { window.dispatchEvent(new Event("focus")); document.dispatchEvent(new Event("visibilitychange")); });
      await page.waitForTimeout(4500);
    }
    const quiet = (seen, what) => {
      check(`${what}: nothing behind the gate was asked for`, seen.gated.length === 0, seen.gated.length ? list(seen.gated) : "");
      check(`${what}: nothing was refused and the console is clean`, seen.refused.length === 0 && seen.errors.length === 0,
        seen.refused.length || seen.errors.length ? JSON.stringify({ refused: [...new Set(seen.refused)], errors: seen.errors.slice(0, 3) }) : "");
    };

    // ── a visitor ────────────────────────────────────────────────────────────
    {
      const { context, page, seen } = await fresh();
      await page.goto(`${inst.app}/manage`, { waitUntil: "load" });
      check("a visitor sees the landing page", await until(() => visible(landing(page))));
      // Coming back to the window used to ask for the icon library again.
      await linger(page);
      quiet(seen, "a visitor");
      check("a visitor: the workspace was never on the page", !(await visible(workspace(page))));
      await page.screenshot({ path: path.join(out, "landing-visitor.png") });
      await context.close();
    }

    // ── a visitor on a chat link ─────────────────────────────────────────────
    {
      const { context, page, seen } = await fresh();
      await page.goto(inst.chat, { waitUntil: "load" });
      check("a visitor on a chat link stops at the gate", await until(() => visible(keyField(page))));
      await linger(page);
      quiet(seen, "a visitor on a chat link");
      check("a visitor on a chat link: the gate does not claim a key was refused", !/失效|不对|已过期/.test(await text(page)));
      await page.screenshot({ path: path.join(out, "landing-chat-visitor.png") });
      await context.close();
    }

    // ── a link with a key the server does not take ───────────────────────────
    {
      const { context, page, seen } = await fresh();
      await page.goto(`${inst.app}/manage?token=not-a-key-${Date.now()}`, { waitUntil: "load" });
      const said = await until(async () => (await visible(keyField(page))) && /链接/.test(await text(page)));
      check("a wrong key in the link stops at the sign-in and says it was the link's key", said, (await text(page)).match(/[^。]*链接[^。]*。/)?.[0] ?? "");
      await page.waitForTimeout(1200);
      quiet(seen, "a wrong key in the link");
      await page.screenshot({ path: path.join(out, "landing-wrong-link-key.png") });
      await context.close();
    }
    {
      const { context, page, seen } = await fresh();
      await page.goto(`${inst.chat}?token=not-a-key-${Date.now()}`, { waitUntil: "load" });
      const said = await until(async () => (await visible(keyField(page))) && /链接/.test(await text(page)));
      check("a wrong key in a chat link stops at the gate and says it was the link's key", said, (await text(page)).match(/[^。]*链接[^。]*。/)?.[0] ?? "");
      await linger(page);
      quiet(seen, "a wrong key in a chat link");
      await context.close();
    }

    // ── a wrong key typed, then the right one ────────────────────────────────
    {
      const { context, page, seen } = await fresh();
      await page.goto(`${inst.app}/manage`, { waitUntil: "load" });
      // Someone with a link came to sign in: the card is open from the start,
      // the introduction behind it; closed, the page is there, and its button
      // opens the card again.
      const heading = page.getByRole("heading", { name: /回到你的\s*工作空间/ });
      check("a visitor lands on the sign-in card, not on the introduction", await until(() => visible(heading)));
      await page.keyboard.press("Escape");
      check("Esc closes the card and leaves the introduction", await until(async () => !(await visible(heading)) && (await visible(landing(page)))));
      await landing(page).click();
      check("“进入工作空间” opens the card again", await until(() => visible(heading)));
      const byKey = page.getByRole("button", { name: "访问密钥", exact: true });
      if (await visible(byKey)) await byKey.click();
      const dialog = page.getByRole("dialog").filter({ has: heading });
      const door = (await visible(dialog)) ? dialog : page.locator("body");
      const enter = door.getByRole("button", { name: "进入工作空间", exact: true }).last();
      const field = door.getByLabel("访问密钥", { exact: true });
      await field.fill("typed-wrong-key");
      await enter.click();
      check("a wrong key typed: the form says why", await until(async () => /这个密钥不对/.test(await text(page))));
      check("a wrong key typed: one refusal, the check of that key", seen.refused.length === 1 && seen.refused[0] === "/api/models", list(seen.refused));
      check("a wrong key typed: nothing else behind the gate was asked for", seen.gated.every((p) => p === "/api/models"), list(seen.gated));
      reset(seen);
      await field.fill(inst.token);
      await enter.click();
      check("the right key typed opens the workspace", await until(() => visible(workspace(page)), 15000));
      await page.waitForTimeout(1500);
      check("the right key typed: nothing was refused and the console is clean", seen.refused.length === 0 && seen.errors.length === 0, JSON.stringify({ refused: [...new Set(seen.refused)], errors: seen.errors.slice(0, 3) }));
      check("the right key typed: now the root asks for the icon library and what waits on the user",
        seen.gated.includes("/api/ui-icons") && seen.gated.includes("/api/assistant/attention"), list(seen.gated.filter((p) => /ui-icons|attention/.test(p))));
      await context.close();
    }

    // ── a link with the right key, a reload, a lapse, signing out ────────────
    {
      const { context, page, seen } = await fresh();
      await page.goto(`${inst.app}/manage?token=${inst.token}`, { waitUntil: "load" });
      check("the right key in the link opens the workspace", await until(() => visible(workspace(page)), 15000));
      await page.waitForTimeout(1500);
      check("the right key in the link: nothing was refused and the console is clean", seen.refused.length === 0 && seen.errors.length === 0, JSON.stringify({ refused: [...new Set(seen.refused)], errors: seen.errors.slice(0, 3) }));
      check("the key has left the address bar", !/token=/.test(page.url()), address(page));
      check("the tab notes that its sign-in was taken", (await tabNote(page)) === "1");
      check("the root asks for the icon library and what waits on the user once signed in",
        seen.gated.includes("/api/ui-icons") && seen.gated.includes("/api/assistant/attention"), list(seen.gated.filter((p) => /ui-icons|attention/.test(p))));
      const iconsOnce = seen.gated.filter((p) => p === "/api/ui-icons").length;
      check("the icon library was asked for once, not twice", iconsOnce === 1, `${iconsOnce} time(s)`);
      await page.screenshot({ path: path.join(out, "landing-signed-in.png") });

      // A reload: the frame is on the page before the server has said who this is.
      reset(seen);
      let release = await holdStatus(page);
      await page.reload({ waitUntil: "domcontentloaded" });
      check("a reload paints the frame without waiting for the answer", await until(() => visible(workspace(page)), 4000));
      await release();
      await page.waitForTimeout(1500);
      check("a reload stays signed in, nothing refused", (await visible(workspace(page))) && seen.refused.length === 0 && seen.errors.length === 0, JSON.stringify({ refused: [...new Set(seen.refused)], errors: seen.errors.slice(0, 3) }));

      // The sign-in lapses while the tab is away: the key it holds stops being taken.
      reset(seen);
      await page.evaluate(() => sessionStorage.setItem("pogo-token", "a-key-that-stopped-working"));
      await page.reload({ waitUntil: "load" });
      check("a lapsed sign-in comes back to the sign-in", await until(() => visible(keyField(page)), 10000));
      await page.waitForTimeout(1500);
      check("a lapsed sign-in: the tab no longer vouches for itself", (await tabNote(page)) === null);
      note(`(the tab had vouched for itself, so this load was refused ${seen.refused.length} time(s) before the answer came: ${list(seen.refused)})`);
      reset(seen);
      await page.evaluate(() => window.dispatchEvent(new Event("focus")));
      await page.waitForTimeout(2500);
      check("a lapsed sign-in: after the answer, nothing more is asked for or refused", seen.gated.length === 0 && seen.refused.length === 0, list(seen.gated));
      await page.screenshot({ path: path.join(out, "landing-lapsed.png") });

      // The next load of that tab asks first: no frame, nothing refused.
      reset(seen);
      await page.reload({ waitUntil: "load" });
      await until(() => visible(keyField(page)), 10000);
      await page.waitForTimeout(1200);
      quiet(seen, "a reload after the lapse");
      await context.close();
    }

    // ── a first visit while the answer is slow ───────────────────────────────
    {
      const { context, page, seen } = await fresh();
      const release = await holdStatus(page);
      await page.goto(`${inst.app}/manage?token=${inst.token}`, { waitUntil: "domcontentloaded" });
      await page.waitForTimeout(1500);
      check("until the server has answered, a first visit shows neither page", !(await visible(workspace(page))) && !(await visible(landing(page))));
      check("a first visit: nothing behind the gate is asked for meanwhile", seen.gated.length === 0, list(seen.gated));
      await release();
      check("a first visit: then the workspace", await until(() => visible(workspace(page)), 15000));
      await page.waitForTimeout(800);
      check("a first visit: nothing was refused", seen.refused.length === 0, list(seen.refused));

      // Signing out: the landing page again, and the tab forgets it was signed in.
      reset(seen);
      await page.locator('[data-testid="account-menu"]').click();
      await page.getByRole("menuitem", { name: "退出登录" }).click();
      check("signing out comes back to the landing page", await until(() => visible(landing(page)), 10000));
      await page.waitForTimeout(1500);
      await page.evaluate(() => window.dispatchEvent(new Event("focus")));
      await page.waitForTimeout(800);
      check("signing out: the tab forgets it was signed in", (await tabNote(page)) === null);
      check("signing out: nothing was refused and the console is clean", seen.refused.length === 0 && seen.errors.length === 0, JSON.stringify({ refused: [...new Set(seen.refused)], errors: seen.errors.slice(0, 3) }));
      await page.screenshot({ path: path.join(out, "landing-signed-out.png") });
      await context.close();
    }

    // ── with accounts: a name and a password, signed in in place ─────────────
    // The account form does not reload the page, so the app's root learns of
    // the sign-in from the first call the server takes, not from a fresh load.
    if (account) {
      const crypto = require("crypto");
      // A throwaway account of this walk's own; its password never leaves this process.
      const name = `walk-${crypto.randomBytes(3).toString("hex")}`;
      const password = crypto.randomBytes(12).toString("hex");
      await lib.call(inst, "POST", "/api/accounts", { username: name, access_key: crypto.randomBytes(16).toString("hex"), password }, inst.operator);
      try {
        const { context, page, seen } = await fresh();
        await page.goto(`${inst.app}/manage`, { waitUntil: "load" });
        await until(() => visible(landing(page)));
        await page.evaluate(() => { window.__sameLoad = true; });
        // A visitor lands on the sign-in card (walkthrough #13); the introduction's
        // button is only for after the card was closed.
        const heading = page.getByRole("heading", { name: /回到你的\s*工作空间/ });
        if (!(await until(() => visible(heading), 3000))) await landing(page).click();
        await until(() => visible(heading));
        const dialog = page.getByRole("dialog").filter({ has: heading });
        const door = (await visible(dialog)) ? dialog : page.locator("body");
        const byAccount = door.getByRole("button", { name: "账号密码", exact: true });
        if (await visible(byAccount)) await byAccount.click();
        await door.getByLabel("账号", { exact: true }).fill(name);
        await door.getByLabel("密码", { exact: true }).fill("not-the-password");
        const enter = door.getByRole("button", { name: "进入工作空间", exact: true }).last();
        await enter.click();
        check("a wrong password: the form says why", await until(async () => /账号或密码不对|密码不对/.test(await text(page))), (await text(page)).match(/[^。]*密码不对[^。]*。/)?.[0] ?? "");
        check("a wrong password: one refusal, the sign-in itself", seen.refused.length === 1 && seen.refused[0] === "/api/login" && seen.gated.length === 0, `${list(seen.refused)}; behind the gate: ${list(seen.gated)}`);
        reset(seen);
        await door.getByLabel("密码", { exact: true }).fill(password);
        await enter.click();
        check("a name and its password open the workspace", await until(() => visible(workspace(page)), 15000));
        await page.waitForTimeout(1500);
        check("signed in in place: the page was not reloaded", (await page.evaluate(() => window.__sameLoad === true)));
        check("signed in in place: nothing was refused and the console is clean", seen.refused.length === 0 && seen.errors.length === 0, JSON.stringify({ refused: [...new Set(seen.refused)], errors: seen.errors.slice(0, 3) }));
        check("signed in in place: the root asks for the icon library and what waits on the user",
          seen.gated.includes("/api/ui-icons") && seen.gated.includes("/api/assistant/attention"), list(seen.gated.filter((p) => /ui-icons|attention/.test(p))));
        check("signed in in place: the tab notes that its sign-in was taken", (await tabNote(page)) === "1");
        await page.screenshot({ path: path.join(out, "landing-account-signed-in.png") });
        await context.close();
      } finally {
        await lib.call(inst, "DELETE", `/api/accounts/${encodeURIComponent(name)}`, undefined, inst.operator).catch(() => {});
      }
    }

    // ── signed in, in a conversation: what the page asks on its own still runs ─
    // The same guards that keep a page quiet at its gate must not quieten a
    // page that was let in.
    {
      const { context, page, seen } = await fresh();
      await page.goto(`${inst.app}/manage?token=${inst.token}`, { waitUntil: "load" });
      await until(() => visible(workspace(page)), 15000);
      await lib.openChat(page, inst);
      await lib.newSession(page);
      reset(seen);
      await lib.send(page, "你好");
      check("a conversation: a message is sent and answered", await lib.waitForText(page, /可以帮你读代码/, 30000));
      await page.waitForTimeout(9000);
      const polls = seen.gated.filter((p) => p === "/api/sessions/activity").length;
      check("a conversation: the activity poll runs", polls >= 1, `${polls} time(s) in about ten seconds`);
      const before = seen.gated.length;
      await page.evaluate(() => window.dispatchEvent(new Event("focus")));
      await page.waitForTimeout(1500);
      check("a conversation: coming back to the window refreshes what the composer offers", seen.gated.length > before, list(seen.gated.slice(before)));
      const body = await text(page);
      check("a conversation: no bar about a lost connection, a retry or an error", !/连接已断开|正在重连|重试|出错了|无法连接/.test(body), body.match(/[^。]*(连接已断开|正在重连|重试|出错了|无法连接)[^。]*/)?.[0] ?? "");
      // The trial has no runner for managed websites: that one request answers 503 by design.
      const turnedDown = [...new Set(seen.failed)].filter((line) => !/^(503|404) .*\/(web-services|web-units)$/.test(line));
      check("a conversation: nothing was refused and the console is clean", seen.refused.length === 0 && seen.errors.filter((e) => !/503|404/.test(e)).length === 0, turnedDown.length ? `turned down: ${turnedDown.join(", ")}` : "");
      await page.screenshot({ path: path.join(out, "landing-conversation.png") });
      await context.close();
    }

    fs.writeFileSync(path.join(out, "landing.json"), JSON.stringify(results, null, 1));
    const failed = results.filter((r) => !r.ok).length;
    console.log(`${results.length - failed}/${results.length} passed`);
    if (failed) process.exitCode = 1;
  } finally {
    await browser.close();
  }
})().catch((error) => { console.error(error); process.exit(1); });
