// Walks the dependency settings as boards 62–64 have them, on a trial instance
// whose proxy is a real one built from this checkout: the three cards of a
// machine without a network and of one with repositories; an import in three
// steps (the file, a check before anything is taken, the result), files that
// differ chosen one by one with a comparison by lines; a refusal with what to do;
// filling in from a list of misses that says its machine, with why what was not
// got was not. What a real proxy does not show on its own (it never answered,
// it stopped answering, it is older, the runner is not connected, a cache that
// is nearly full, what the installation came with) is answered here. Desktop
// and phone width; at phone width nothing scrolls sideways. The runner and the
// gateway are not there: their answers are given here. web-deps-local.sh starts
// all of it and runs this.
// Usage: node web-deps-local.cjs <port-base> <trial workdir> <archives dir> <shots dir> <proxy's address for builds>
const fs = require("fs");
const path = require("path");
const lib = require("./lib.cjs");
const [base, work, archives, shots, proxyAddress] = process.argv.slice(2);

const results = [];
const check = (ok, what) => { results.push([ok ? "ok" : "FAIL", what]); console.log(`${ok ? "ok  " : "FAIL"} ${what}`); };
const json = (body, status = 200) => ({ status, contentType: "application/json", body: JSON.stringify(body) });
// How many versions of a service are kept is no setting any more (pogo/webunit/records.go): the server has
// no such route. A page that asks for it is answered as the server would and noted (e2e/web-dependencies-fake.cjs).
const versionAsks = [];
const DEPS = "/api/web-services/dependencies";

const capabilities = (features = ["build", "dependencies"]) => ({
  profiles: [
    { profile: "python-web", version: "3.11", run: true, build: true, default_start: ["python3", "app.py"], arch: "amd64" },
    { profile: "java-web", version: "21", run: true, build: true, default_start: ["{{ARTIFACT}}"], arch: "amd64" },
  ],
  features, negotiated: true, build_limits: { cpus: 2, memory_mib: 2048, seconds: 600, disk_mib: 4096 }, build_concurrency: 2,
});

async function routes(page, features) {
  await page.route("**/api/web-services/capabilities", (route) => route.fulfill(json(capabilities(features))));
  await page.route(/\/api\/web-services\/settings$/, (route) => route.fulfill(json({ state: {
    settings: { default_lease_seconds: 7200, max_per_session: 2, max_per_user: 4, max_total: 16, internal_port: 8080, cpus: 1, memory_mib: 512 },
    limits: { max_cpus: 2, max_memory_mib: 2048, max_pids_limit: 512, max_start_timeout_seconds: 300, max_services_per_user: 10, max_service_lease_seconds: 0, max_builds_per_user: 4 },
    build_limits: { cpus: 2, memory_mib: 2048, seconds: 600, disk_mib: 4096 }, usage: { total: 0, users: {}, sessions: {} }, profiles: [], restarting: [],
  } })));
  await page.route("**/api/web-services/network", (route) => route.fulfill(json({ services: [] })));
  await page.route("**/api/web-units/settings", (route) => {
    versionAsks.push(route.request().method());
    return route.fulfill({ status: 404, contentType: "text/plain", body: "404 page not found" });
  });
}

async function settings(page, inst, wait = "ws-admin-cache") {
  await page.goto(`${inst.app}/manage/settings?tab=general&token=${inst.token}`, { waitUntil: "load" });
  await page.getByTestId("website-settings-open").click();
  await page.getByTestId(wait).waitFor({ timeout: 15000 });
  await page.waitForTimeout(400);
}

const words = async (locator) => (await locator.innerText()).replace(/\s+/g, " ").trim();
// At phone width a card is taller than what shows under the settings' head:
// `screen` shoots what shows, with the card's top at the top. `pad` shoots a
// margin around the card too, where a ring around it is drawn.
const shot = async (page, name, locator, { screen = false, pad = 0 } = {}) => {
  const file = path.join(shots, `${name}.png`);
  // The page's head stays at the top while it scrolls, over the top of a card
  // that is shot: it stays in its place meanwhile.
  const unstuck = locator ? await page.addStyleTag({ content: ".save-line { position: static !important; }" }) : null;
  if (locator) await locator.evaluate((element, start) => element.scrollIntoView({ block: start ? "start" : "center" }), screen).catch(() => {});
  await page.waitForTimeout(450); // past the dialogs' fade
  const box = locator && pad ? await locator.boundingBox() : null;
  if (box) await page.screenshot({ path: file, clip: { x: Math.max(0, box.x - pad), y: Math.max(0, box.y - pad), width: box.width + 2 * pad, height: box.height + 2 * pad } });
  else if (locator && !screen) await locator.screenshot({ path: file }); else await page.screenshot({ path: file });
  if (unstuck) await unstuck.evaluate((element) => element.remove());
  console.log(`     shot ${file}`);
};
// Sideways scrolling, in pixels: of the page, of what scrolls in a dialog, and
// of anything in a dialog that sticks out of it. Under 600 wide a button's
// press area (.pg-btn::after, ui-details 13) reaches a little beyond it,
// unseen; it makes a box wider without anything to scroll, and is not counted.
const sideways = (page) => page.evaluate(() => {
  const dialogs = [...document.querySelectorAll(".el-dialog")].filter((dialog) => dialog.offsetParent !== null);
  let most = document.documentElement.scrollWidth - document.documentElement.clientWidth;
  for (const dialog of dialogs) {
    const edge = dialog.getBoundingClientRect().right;
    for (const element of dialog.querySelectorAll("*")) {
      most = Math.max(most, Math.round(element.getBoundingClientRect().right - edge));
      if (["auto", "scroll"].includes(getComputedStyle(element).overflowX)) most = Math.max(most, element.scrollWidth - element.clientWidth);
    }
  }
  return most;
});
const flat = async (page, what) => check((await sideways(page)) <= 0, `no sideways scrolling ${what} (${await sideways(page)})`);
// What a reader would see of a key that is not translated.
const raw = async (page) => page.evaluate(() => /webServiceSettings\.|\{\w+\}| \| /.test(document.body.innerText));

const asked = async (address) => (await fetch(`${proxyAddress}${address}`)).status;
const api = async (inst, method, route, body) => {
  const res = await fetch(`${inst.app}${route}`, { method, headers: { Authorization: `Bearer ${inst.token}`, "Content-Type": "application/json" }, body: body === undefined ? undefined : JSON.stringify(body) });
  return { status: res.status, text: await res.text(), headers: res.headers };
};

async function openImport(page, file) {
  await page.getByTestId("ws-admin-cache-import").click();
  const dialog = page.getByTestId("ws-admin-cache-import-dialog");
  await dialog.waitFor();
  if (file) await page.getByTestId("ws-admin-cache-import-file").setInputFiles(file);
  return dialog;
}
async function sendForCheck(page, dialog) {
  await dialog.getByTestId("ws-admin-cache-import-yes").click();
  await dialog.getByTestId("ws-admin-cache-review").waitFor({ timeout: 20000 });
  await page.waitForTimeout(300);
}
const stepOf = async (dialog) => dialog.getByTestId("ws-admin-steps").getAttribute("aria-label");

(async () => {
  fs.mkdirSync(shots, { recursive: true });
  const inst = lib.instance(base, work);
  const { browser, page } = await lib.open(inst, { viewport: "1280x900" });
  const errors = [];
  page.on("console", (message) => { if (message.type() === "warning" && /Not found '|key/.test(message.text())) errors.push(message.text()); });
  try {
    await routes(page);
    // Builds missed things: a jar that an import brings later, and one that no one has.
    for (const address of ["/maven/org/example/lib/1.0/lib-1.0.jar", "/maven/org/acme/billing-core/2.3.1/billing-core-2.3.1.jar", "/maven/org/acme/billing-core/2.3.1/billing-core-2.3.1.jar", "/npm/left-pad/-/left-pad-1.3.0.tgz"]) await asked(address);
    await settings(page, inst);

    // ── 62: a machine without a network ─────────────────────────────────────
    const repos = page.getByTestId("ws-admin-repos");
    const card = page.getByTestId("ws-admin-cache");
    const fillCard = page.getByTestId("ws-admin-fill");
    check((await words(page.getByTestId("ws-admin-deps"))) === "依赖 构建从哪里拿、拿过的留在哪里、缺了怎么补齐", "the three cards are under a heading of their own");
    check((await words(repos.getByTestId("ws-admin-repos-none"))) === "四处都没填：构建只用依赖缓存里已有的。没网的机器就该是这样。缺了什么，在“补齐依赖”里看。", "a machine with no repository is told plainly that that is how it should be");
    check((await words(card.getByTestId("ws-admin-cache-rest"))).startsWith("已用 0 KB / 64 MB"), `the cache: ${await words(card.getByTestId("ws-admin-cache-rest"))}`);
    check(await card.getByTestId("ws-admin-cache-export").isDisabled() && await card.getByTestId("ws-admin-cache-clean").isDisabled(), "an empty cache has nothing to export or clean");
    check((await words(fillCard.getByTestId("ws-admin-fill-route"))).includes("1 下载缺失清单") && (await fillCard.locator('[aria-current="step"]').innerText()).includes("下载缺失清单"), "this machine's step is the first");
    check((await words(fillCard.getByTestId("ws-admin-fill-missing"))) === "构建最近没拿到 3 个：Maven 2 个、npm 1 个", `what builds missed: ${await words(fillCard.getByTestId("ws-admin-fill-missing"))}`);
    check((await words(fillCard)).includes("清单里写着这一台是 x86-64、Python 3.11，那台补齐时会照着选。"), "the list says what machine this is");
    check((await words(fillCard.getByTestId("ws-admin-fill-offline"))) === "这一台没填任何仓库，补齐不了：要在能上网的那台 Pogo 上做。", "no filling in for elsewhere without a repository");
    await shot(page, "01-repos-offline", repos);
    await shot(page, "02-cache-empty", card);

    // ── 63: an import in three steps ─────────────────────────────────────────
    let dialog = await openImport(page);
    check((await stepOf(dialog)) === "第 1 步，共 3 步：选文件", "the first step is the file");
    check(await dialog.getByTestId("ws-admin-cache-import-yes").isDisabled(), "nothing to send without a file");
    await dialog.getByTestId("ws-admin-cache-import-how").click();
    await page.getByTestId("ws-admin-cache-import-file").setInputFiles(path.join(archives, "m2.tar.gz"));
    await shot(page, "03-import-pick", dialog);
    await sendForCheck(page, dialog);
    check((await stepOf(dialog)) === "第 2 步，共 3 步：核对", "a local repository is checked first");
    const found = await words(dialog.getByTestId("ws-admin-cache-review-local"));
    check(/Maven 本地仓库 在包里的 home\/me\/\.m2\/repository 7 个文件 · [\d.]+ KB/.test(found), `what was found: ${found}`);
    check(/跳过 9 个文件/.test(found) && /认不出的文件 ?比如 home\/me\/\.m2\/notes\/README\.md 1 个/.test(found), `what is left out: ${found}`);
    check((await words(dialog.getByTestId("ws-admin-cache-review-tiles"))) === "7 新的 0 一样的 0 不一样的", "the numbers, as blocks");
    // A machine without repositories keeps what it is given in the base library.
    check(await dialog.locator('[data-place="base"] input').isChecked(), "into the base library, to begin with");
    check((await words(dialog.getByTestId("ws-admin-cache-review-place"))).includes("两边都放得下。"), "where it fits");
    check((await words(dialog.getByTestId("ws-admin-cache-review-none"))) === "没有内容不一样的文件，导入时直接加进来。", "no files that differ");
    await shot(page, "04-import-check-local", dialog);
    await dialog.getByTestId("ws-admin-cache-review-yes").click();
    await dialog.getByTestId("ws-admin-cache-import-result").waitFor({ timeout: 15000 });
    check((await stepOf(dialog)) === "第 3 步，共 3 步：结果", "the third step is the result");
    const done = await words(dialog.getByTestId("ws-admin-cache-import-result"));
    check(/^已导入，并入了基础库 加了 7 个/.test(done) && /基础库多了/.test(done) && /没拿：SNAPSHOT 版本 2 个、认不出的 1 个/.test(done) && done.endsWith("构建现在就能用这些；在“依赖缓存”里能看到基础库多了多少。"), `the result: ${done}`);
    await shot(page, "05-import-result", dialog);
    await dialog.getByTestId("ws-admin-cache-import-close").click();
    await page.waitForTimeout(800);
    check(/^基础库 7 个 · [\d.]+ KB 不算在上限里，缓存满了也不删$/.test(await words(card.getByTestId("ws-admin-cache-base"))), `the base library: ${await words(card.getByTestId("ws-admin-cache-base"))}`);
    // What was missed and is there now is struck through, until the next build.
    await page.waitForTimeout(600);
    const table = fillCard.getByTestId("ws-admin-fill-missing-list");
    check((await table.locator("s").allInnerTexts()).join() === "org/example/lib/1.0/lib-1.0.jar" && (await words(table)).includes("已经补上"), `filled in since: ${await words(table)}`);
    check((await words(fillCard.getByTestId("ws-admin-fill-missing"))) === "构建最近没拿到 2 个：Maven 1 个、npm 1 个", "what was filled in is not missing");
    await shot(page, "06-fill-card-offline", fillCard);

    // Files that differ, one by one.
    dialog = await openImport(page, path.join(archives, "m2-changed.tar.gz"));
    await sendForCheck(page, dialog);
    check((await words(dialog.getByTestId("ws-admin-cache-review-tiles"))) === "2 新的 1 一样的 2 不一样的", `two differ: ${await words(dialog.getByTestId("ws-admin-cache-review-tiles"))}`);
    await dialog.getByTestId("ws-admin-cache-review-all").getByRole("radio", { name: "逐个定" }).click();
    await dialog.getByTestId("ws-admin-cache-review-each").waitFor({ timeout: 10000 });
    const rows = (await dialog.getByTestId("ws-admin-cache-review-files").getByRole("option").allInnerTexts()).map((row) => row.replace(/\s+/g, " ").trim());
    check(/^Maven lib-1\.0\.jar org\/example\/lib\/1\.0\/ 这边的 导入的 [\d.]+ KB → [\d.]+ KB \| Maven lib-1\.0\.pom org\/example\/lib\/1\.0\/ 这边的 导入的 [\d.]+ KB → [\d.]+ KB$/.test(rows.join(" | ")), `the files, by the names a person reads: ${rows.join(" | ")}`);
    // The pom is text: what differs, with two lines around it.
    await dialog.getByTestId("ws-admin-cache-review-files").getByRole("option").nth(1).click();
    await dialog.getByTestId("ws-admin-cache-review-lines").waitFor({ timeout: 10000 });
    await page.waitForTimeout(300);
    const lines = await dialog.getByTestId("ws-admin-cache-review-lines").locator("li").evaluateAll((all) => all.map((li) => li.getAttribute("aria-label")));
    check(lines.includes("第 10 行，删去：      <version>2.0.13</version>") && lines.includes("第 10 行，加上：      <version>2.0.16</version>") && lines.some((line) => /^中间省略 \d+ 行$/.test(line)), `by lines: ${lines.join(" / ")}`);
    check((await words(dialog.getByTestId("ws-admin-cache-review-compare"))).includes("2 处不一样"), "how many places differ");
    await dialog.getByTestId("ws-admin-cache-review-files").press("ArrowRight");
    check((await words(dialog.getByTestId("ws-admin-cache-review-yes"))) === "导入（换掉 1 个）", "the button says how many are replaced");
    await page.setViewportSize({ width: 1280, height: 1100 });
    await shot(page, "07-each-text", page.locator(".el-dialog.deps-dialog").last());
    await dialog.getByTestId("ws-admin-cache-review-files").press("ArrowUp");
    await dialog.getByTestId("ws-admin-cache-review-table").waitFor();
    check(/大小 [\d.]+ KB [\d.]+ KB/.test(await words(dialog.getByTestId("ws-admin-cache-review-table"))) && (await words(dialog)).includes("不是文本，只能比大小、拿到的时间和校验值。"), "a jar by its size, time and checksum");
    await shot(page, "08-each-binary", page.locator(".el-dialog.deps-dialog").last());
    await page.setViewportSize({ width: 1280, height: 900 });
    // Left for later: the card says until when, the tab has a dot.
    await dialog.getByTestId("ws-admin-cache-review-later").click();
    await page.waitForTimeout(800);
    check(/^导入的本地仓库在等你确认：2 个文件这边也有、内容不一样 .+ 以前不定，就自动放弃 去确认…$/.test(await words(card.getByTestId("ws-admin-cache-waiting"))), `the card: ${await words(card.getByTestId("ws-admin-cache-waiting"))}`);
    check((await page.getByTestId("website-settings-waiting").count()) === 1, "the tab of Web services has a dot");
    await shot(page, "09-cache-waiting", card);
    await card.getByTestId("ws-admin-cache-waiting-open").click();
    dialog = page.getByTestId("ws-admin-cache-import-dialog");
    await dialog.getByTestId("ws-admin-cache-review").waitFor({ timeout: 10000 });
    check((await stepOf(dialog)) === "第 2 步，共 3 步：核对", "it opens at the check");
    await dialog.getByTestId("ws-admin-cache-review-all").getByRole("radio", { name: "全部用导入的" }).click();
    check((await words(dialog.getByTestId("ws-admin-cache-review-yes"))) === "导入（换掉 2 个）", "all of them replaced");
    await dialog.getByTestId("ws-admin-cache-review-yes").click();
    await dialog.getByTestId("ws-admin-cache-import-result").waitFor({ timeout: 15000 });
    check((await words(dialog.getByTestId("ws-admin-cache-import-result"))).includes("2 个不一样的，换成了导入的"), "the result says what became of them");
    const changed = await fetch(`${proxyAddress}/maven/org/example/lib/1.0/lib-1.0.jar`);
    check((await changed.text()).includes("built again"), "builds get the jar that was taken");
    await dialog.getByTestId("ws-admin-cache-import-close").click();
    await page.waitForTimeout(600);
    check((await page.getByTestId("website-settings-waiting").count()) === 0, "the dot goes with it");

    // A refusal says what to do: npm's cache leads to filling in.
    dialog = await openImport(page, path.join(archives, "npm-cache.tar"));
    await dialog.getByTestId("ws-admin-cache-import-yes").click();
    await dialog.getByTestId("ws-admin-cache-import-problem").waitFor({ timeout: 10000 });
    check((await words(dialog.getByTestId("ws-admin-cache-import-problem"))) === "这是 npm 的缓存，不能直接导入：npm 的依赖用“补齐依赖”读 package-lock.json。缓存没有变。 去补齐依赖", "npm's cache, and where to go");
    await shot(page, "10-refused-npm", dialog);
    await dialog.getByTestId("ws-admin-cache-import-act-fill").click();
    await page.waitForTimeout(900);
    check(await page.evaluate(() => document.activeElement?.getAttribute("data-testid")) === "ws-admin-fill-missing-download", "it goes to the card of filling in, onto its first button");

    // An export of this proxy comes back as all the same: checked as well.
    const exported = await fetch(`${inst.app}${DEPS}/cache/export`, { headers: { Authorization: `Bearer ${inst.token}` } });
    const exportFile = path.join(work, "pogo-web-deps-export.tar");
    fs.writeFileSync(exportFile, Buffer.from(await exported.arrayBuffer()));
    dialog = await openImport(page, exportFile);
    await sendForCheck(page, dialog);
    check((await words(dialog.getByTestId("ws-admin-cache-review-file"))).startsWith("pogo-web-deps-export.tar 另一台 Pogo 导出的依赖包"), "an export is checked first too");
    check(/^0 新的 \d+ 一样的 0 不一样的$/.test(await words(dialog.getByTestId("ws-admin-cache-review-tiles"))), `all of it here already: ${await words(dialog.getByTestId("ws-admin-cache-review-tiles"))}`);
    await shot(page, "11-import-check-export", dialog);
    await dialog.getByTestId("ws-admin-cache-review-discard").click();
    await page.waitForTimeout(700);
    check((await page.getByTestId("ws-admin-cache-waiting").count()) === 0, "a discarded import leaves nothing waiting");

    // ── 64: filling in ──────────────────────────────────────────────────────
    const list = await api(inst, "GET", `${DEPS}/problems/missing`);
    check(/^# platform: linux\/(amd64|arm64)$/m.test(list.text), `the list says its machine: ${list.text.split("\n").filter((line) => line.startsWith("# p")).join(" / ")}`);
    const listFile = path.join(work, /filename="([^"]+)"/.exec(list.headers.get("content-disposition"))[1]);
    fs.writeFileSync(listFile, list.text);
    // This machine gets a repository, one that cannot be reached: it is the one that fills in now.
    check((await api(inst, "PUT", `${DEPS}/repositories/maven`, { url: "http://127.0.0.1:9/maven/", allow_private: true })).status === 200, "a repository is saved");
    await settings(page, inst);
    check((await fillCard.locator('[aria-current="step"]').innerText()).includes("在能上网的 Pogo 上补齐"), "this machine's step is the second now");
    check((await words(fillCard.getByTestId("ws-admin-fill-for"))).includes("把那台的缺失清单，或者代码里的 package-lock.json"), "filling in is offered");
    await fillCard.getByTestId("ws-admin-fill-open").click();
    const fill = page.getByTestId("ws-admin-fill-dialog");
    await fill.waitFor();
    check((await stepOf(fill)) === "第 1 步，共 4 步：交文件", "the first step is the files");
    await page.getByTestId("ws-admin-fill-file").setInputFiles([listFile, path.join(archives, "package-lock.json")]);
    await fill.getByTestId("ws-admin-fill-files").getByText("缺失清单").waitFor({ timeout: 10000 });
    await page.waitForTimeout(500);
    const read = await words(fill.getByTestId("ws-admin-fill-files"));
    check(/缺失清单 · 要拿 \d+ 个 · 那台是 (x86-64|ARM64)/.test(read), `the list and its machine: ${read}`);
    // The list's machine decides which of npm's packages are for another platform (this one may be either).
    check(/跳过 \d 个：不是从仓库装的 1 个、给别的平台用的 \d 个/.test(read), `what is skipped, by reasons, the other platform last: ${read}`);
    check(/已按缺失清单选好：那台是 (x86-64|ARM64)/.test(await words(fill.getByTestId("ws-admin-fill-target-hint"))), "the target is as the list says");
    check((await words(fill.getByTestId("ws-admin-fill-unreachable"))).includes("这一台没填 npm 的仓库地址"), "npm cannot be got here");
    await fill.getByRole("button", { name: /^跳过 \d 个/ }).click();
    await shot(page, "12-fill-read", fill);
    await fill.getByTestId("ws-admin-fill-start").click();
    await fill.getByTestId("ws-admin-fill-result").waitFor({ timeout: 30000 });
    check((await stepOf(fill)) === "第 4 步，共 4 步：结果", "the last step is the result");
    const outcome = await words(fill.getByTestId("ws-admin-fill-result"));
    check(/没拿到：/.test(outcome) && /这一台没填这类仓库 \d+ 个/.test(outcome), `why things were not got: ${outcome}`);
    await fill.getByTestId("ws-admin-fill-failures-show").click();
    const why = await words(fill.getByTestId("ws-admin-fill-failures"));
    check(why.includes("填好“依赖仓库”里那一处再补齐"), `what to do about each reason: ${why}`);
    await shot(page, "13-fill-result", fill);
    await fill.getByRole("button", { name: "关闭" }).click();
    await page.waitForTimeout(600);
    await shot(page, "14-fill-card-online", fillCard);
    // While a fill goes on (answered here: a real one ends at once without a network).
    const running = { id: "f2", state: "running", started: new Date().toISOString(), target: { os: "linux", arch: "amd64", python: "3.11" }, found: 247, done: 120, fetched: 96, present: 22, failed: 2, bytes: 10276044, entries: 96, current: ["npm/@rollup/rollup-linux-x64-gnu@4.30.1", "maven/org/springframework/spring-core/6.2.8/spring-core-6.2.8.jar", "go/github.com/gin-gonic/gin@v1.12.0"] };
    await page.route(`**${DEPS}/fill`, (route) => (route.request().method() === "GET" ? route.fulfill(json(running)) : route.continue()));
    await settings(page, inst);
    await fillCard.getByTestId("ws-admin-fill-running").waitFor();
    check((await words(fillCard.getByTestId("ws-admin-fill-running"))) === "正在补齐：做完 120 个，已找到 247 个", "the card says how far it is");
    await fillCard.getByTestId("ws-admin-fill-view").click();
    await fill.getByTestId("ws-admin-fill-progress").waitFor();
    check((await words(fill)).includes("96 拿到 22 本来就有 2 没拿到 9.8 MB 已拿到的大小"), "four numbers while it goes on");
    await shot(page, "15-fill-running", fill);
    await fill.getByRole("button", { name: "关掉" }).click();
    await page.unroute(`**${DEPS}/fill`);

    // A fill that asked once more for what broke off (Fill.retried, answered here too): the card and the result say so.
    const retriedFill = {
      ...running, id: "f3", state: "done", finished: new Date(Date.now() - 4 * 60 * 1000).toISOString(), done: 247, fetched: 230, present: 15, failed: 2, retried: 5, bytes: 52428800, entries: 230, current: [],
      kinds: [{ kind: "maven", count: 180 }, { kind: "npm", count: 38 }, { kind: "go", count: 12 }], export_name: "pogo-web-deps-fill-20261127-2140.tar",
      failures: [{ kind: "maven", path: "org/acme/billing-core/2.3.1/billing-core-2.3.1.jar", code: "timeout", message: "" }, { kind: "npm", path: "@rollup/rollup-linux-x64-gnu/-/rollup-linux-x64-gnu-4.30.1.tgz", code: "unreachable", message: "" }],
    };
    const showRetried = async () => {
      await page.route(`**${DEPS}/fill`, (route) => (route.request().method() === "GET" ? route.fulfill(json(retriedFill)) : route.continue()));
      await settings(page, inst);
      await fillCard.getByTestId("ws-admin-fill-last").waitFor();
    };
    await showRetried();
    const lastLine = await words(fillCard.getByTestId("ws-admin-fill-last"));
    check(/^上次补齐（.+）：拿到 245 个，50 MB；5 个第一次没取成，又取了一次；2 个没拿到$/.test(lastLine), `the card says what was asked for once more: ${lastLine}`);
    await shot(page, "28-fill-card-retried", fillCard);
    await fillCard.getByTestId("ws-admin-fill-view").click();
    await fill.getByTestId("ws-admin-fill-result").waitFor();
    check((await words(fill.getByTestId("ws-admin-fill-retried"))) === "5 个第一次没取成（中途断了、超时或连不上），结束前又取了一次", "and so does the result, before what was not got");
    await shot(page, "29-fill-result-retried", fill);
    await fill.getByRole("button", { name: "关闭" }).click();
    await page.waitForTimeout(600);
    await page.unroute(`**${DEPS}/fill`);

    // From a build's "fill in dependencies" (ui-details 64): the card's ring for two seconds, and the focus on the missing list.
    // The ring's times are taken in the page, as its class comes and goes.
    await page.addInitScript(() => {
      window.__ring = {};
      const watch = new MutationObserver(() => {
        const sought = document.querySelector('[data-testid="ws-admin-fill"]')?.classList.contains("is-sought");
        if (sought && window.__ring.on === undefined) window.__ring.on = performance.now();
        if (!sought && window.__ring.on !== undefined) { window.__ring.off = performance.now(); watch.disconnect(); }
      });
      watch.observe(document, { subtree: true, childList: true, attributes: true, attributeFilter: ["class"] });
    });
    const fromBuild = async (name, options) => {
      await page.evaluate(() => sessionStorage.setItem("pogo:web-deps-fill", "1"));
      await page.goto(`${inst.app}/manage/settings?tab=general&token=${inst.token}`, { waitUntil: "load" });
      await page.waitForFunction(() => window.__ring?.on !== undefined, null, { timeout: 15000 });
      // The card shows before the list of what this machine missed is read: the focus waits for that.
      const active = await page.evaluate(() => document.activeElement?.getAttribute("data-testid") || document.activeElement?.textContent?.trim() || document.activeElement?.tagName);
      check(active === "ws-admin-fill-missing-download", `from a build, the focus is on downloading the missing list (${name}: ${active})`);
      await shot(page, name, fillCard, options);
      await page.waitForFunction(() => window.__ring?.off !== undefined, null, { timeout: 6000 });
      const ring = await page.evaluate(() => Math.round(window.__ring.off - window.__ring.on));
      check(ring >= 1950 && ring <= 2300, `the ring goes after two seconds (${ring} ms)`);
    };
    await fromBuild("30-from-build", { pad: 12 }); // the ring is outside the card's box

    // ── 62: what a real proxy does not show on its own ───────────────────────
    const state = JSON.parse((await api(inst, "GET", DEPS)).text);
    const seeds = [
      { name: "base-library-core-amd64.tar", bytes: 1, state: "done", at: "2026-11-20T08:00:00Z", result: { added: 1732, present: 0, kept: 0, bytes: 1 } },
      { name: "base-library-full-amd64.tar", bytes: 1, state: "importing" },
      { name: "base-library-java21.tar", bytes: 1, state: "pending" },
      { name: "copy-of-base.tar", bytes: 1, state: "failed", code: "INVALID_ARCHIVE" },
    ];
    const tested = (kind, check) => ({ ...state.repositories.find((row) => row.kind === kind), ...check });
    const online = {
      ...state,
      repositories: [
        tested("maven", { url: "http://nexus.corp.internal:8081/repository/maven-public/", allow_private: true, account: { saved: true, type: "basic" }, check: { at: new Date().toISOString(), ok: true, code: "ok", message: "", milliseconds: 20 } }),
        tested("go", { url: "https://goproxy.cn", sumdb: "https://sum.golang.org", check: { at: new Date().toISOString(), ok: true, code: "ok", message: "", milliseconds: 20 } }),
        tested("pypi", { url: "https://pypi.org/simple", check: { at: new Date().toISOString(), ok: false, code: "file-host", message: "", milliseconds: 20, host: "files.pythonhosted.org", missing_hosts: ["files.pythonhosted.org"] } }),
        tested("npm", { url: "", check: undefined }),
      ],
      cache: { ...state.cache, bytes: 9.4 * 1024 ** 3 + (state.cache.base_bytes ?? 0), limit_bytes: 10 * 1024 ** 3, entries: state.cache.entries + 1 },
      seeds,
    };
    await page.route(new RegExp(`${DEPS}$`), (route) => route.fulfill(json(online)));
    await page.route(`**${DEPS}/repositories/*/test`, (route) => route.fulfill(json(online.repositories.find((row) => route.request().url().includes(`/${row.kind}/`))?.check ?? { at: new Date().toISOString(), ok: true, code: "not-configured", message: "", milliseconds: 1 })));
    await settings(page, inst);
    check((await repos.locator('[data-tag]').allInnerTexts()).join(" ") === "在内网 账号 校验库", "what an address has, after it");
    check((await words(repos.getByTestId("ws-admin-repo-pypi-more"))) === "测试时文件在 files.pythonhosted.org 上。允许以后，构建也能从那里下载。", "what a state means, while the row is closed");
    await shot(page, "16-repos-online", repos);
    check((await card.locator(".amount.is-full").count()) === 1 && (await words(card)).includes("要多放，在部署参数里调大上限；或者用“清理…”清掉很久没用的。"), "a cache that is nearly full says the two ways out");
    check((await words(card.getByTestId("ws-admin-cache-seeds"))).includes("copy-of-base.tar 没并入：这个文件不是导出的依赖包，或者没有拷完整"), "what the installation came with, a line of each");
    await shot(page, "17-cache-states", card);
    // At phone width.
    await page.setViewportSize({ width: 390, height: 844 });
    await page.waitForTimeout(500);
    await shot(page, "18-repos-phone", repos, { screen: true });
    await flat(page, "on the cards at phone width");
    check((await repos.getByTestId("ws-admin-repo-maven-act").innerText()).trim() === "测试", "the button's word is short at phone width");
    await shot(page, "19-cache-phone", card, { screen: true });
    await page.setViewportSize({ width: 1280, height: 900 });
    await page.unroute(new RegExp(`${DEPS}$`));
    await page.unroute(`**${DEPS}/repositories/*/test`);

    // It never answered; it is older, and the runner is not connected; it stopped answering.
    await page.route(new RegExp(`${DEPS}$`), (route) => route.fulfill(json({ error: "the dependency proxy does not answer", code: "DEPENDENCIES_UNAVAILABLE" }, 503)));
    await settings(page, inst, "ws-admin-deps-down");
    check((await words(page.getByTestId("ws-admin-deps-down"))).includes("docker logs --tail 100 pogo-web-deps") && (await page.getByTestId("ws-admin-repos").count()) === 0, "one block in place of the three cards");
    await shot(page, "20-deps-down", page.getByTestId("ws-admin-deps-down"));
    await page.unroute(new RegExp(`${DEPS}$`));
    await page.unroute("**/api/web-services/capabilities");
    await routes(page, ["build"]);
    let calls = 0;
    await page.route(new RegExp(`${DEPS}$`), (route) => (++calls > 1 ? route.fulfill(json({ error: "x", code: "DEPENDENCIES_UNAVAILABLE" }, 503)) : route.fulfill(json({ ...state, features: ["base-library"] }))));
    await settings(page, inst);
    await page.getByRole("button", { name: "存储" }).first().click().catch(() => {});
    await page.getByTestId("website-settings-open").click();
    await page.getByTestId("ws-admin-deps-stale").waitFor({ timeout: 10000 });
    check(/^依赖代理刚才没有回应，下面是上次读到的（.+）。现在测试不了、也改不了，按钮先灰着。 重试$/.test(await words(page.getByTestId("ws-admin-deps-stale"))), "it stopped answering: what was read, and nothing changes");
    check(await card.getByTestId("ws-admin-cache-import").isDisabled(), "nothing can be changed meanwhile");
    check((await words(page.getByTestId("ws-admin-deps-old"))) === "依赖代理是旧版本，做不了：逐个对比、导入本地仓库、补齐。升级依赖代理以后，这些会自己出现；仓库和缓存照常能用。", "what an older proxy cannot do");
    check((await page.getByTestId("ws-admin-repos-unconnected").count()) === 1, "the runner is not connected");
    // The heading of the group and what is said under it.
    await page.getByTestId("ws-admin-deps").evaluate((element) => element.scrollIntoView({ block: "center" }));
    await page.waitForTimeout(300);
    const top = await page.getByTestId("ws-admin-deps").boundingBox();
    const under = await page.getByTestId("ws-admin-repos-unconnected").boundingBox();
    await page.screenshot({ path: path.join(shots, "21-notices.png"), clip: { x: top.x - 8, y: top.y - 8, width: top.width + 16, height: under.y + under.height - top.y + 16 } });
    console.log(`     shot ${path.join(shots, "21-notices.png")}`);
    await page.unroute(new RegExp(`${DEPS}$`));
    await page.unroute("**/api/web-services/capabilities");
    await routes(page);

    // ── at phone width: an import and filling in ────────────────────────────
    await page.setViewportSize({ width: 390, height: 844 });
    await settings(page, inst);
    dialog = await openImport(page);
    await dialog.getByTestId("ws-admin-cache-import-how").click();
    await shot(page, "22-import-phone");
    await flat(page, "in the import dialog at phone width");
    // The first Maven repository again: its pom and jar differ from those taken since.
    await page.getByTestId("ws-admin-cache-import-file").setInputFiles(path.join(archives, "m2.tar.gz"));
    await sendForCheck(page, dialog);
    await shot(page, "23-check-phone");
    await flat(page, "in the check at phone width");
    await dialog.getByTestId("ws-admin-cache-review-all").getByRole("radio", { name: "逐个定" }).click();
    await dialog.getByTestId("ws-admin-cache-review-files").waitFor();
    await shot(page, "24-each-list-phone");
    await flat(page, "in the list of files at phone width");
    await dialog.getByTestId("ws-admin-cache-review-files").getByRole("option").first().click();
    await dialog.getByTestId("ws-admin-cache-review-compare").waitFor();
    check(await dialog.getByTestId("ws-admin-cache-review-files").isHidden(), "the comparison is a layer over the list");
    await shot(page, "25-each-compare-phone");
    await flat(page, "in the comparison at phone width");
    await dialog.getByTestId("ws-admin-cache-review-discard").click();
    await page.waitForTimeout(700);
    await fillCard.scrollIntoViewIfNeeded();
    await shot(page, "26-fill-card-phone", fillCard, { screen: true });
    await flat(page, "on the card of filling in at phone width");
    await fillCard.getByTestId("ws-admin-fill-open").click();
    await page.getByTestId("ws-admin-fill-file").setInputFiles([listFile, path.join(archives, "package-lock.json")]);
    await fill.getByTestId("ws-admin-fill-files").getByText("缺失清单").waitFor({ timeout: 10000 });
    await page.waitForTimeout(500);
    await shot(page, "27-fill-dialog-phone");
    await flat(page, "in the fill dialog at phone width");
    check(!(await raw(page)), "no key or placeholder shows");
    // What was asked for once more, and a build's link, at phone width too.
    await showRetried();
    await fillCard.getByTestId("ws-admin-fill-view").click();
    await fill.getByTestId("ws-admin-fill-retried").waitFor();
    await shot(page, "31-fill-result-retried-phone");
    await flat(page, "in the result of a fill at phone width");
    await page.unroute(`**${DEPS}/fill`);
    await fromBuild("32-from-build-phone", { screen: true });
    await flat(page, "on the card a build led to at phone width");
  } finally {
    await browser.close();
  }
  check(!errors.length, `no missing words: ${errors.slice(0, 3).join(" / ")}`);
  check(!versionAsks.length, `the page did not ask how many versions are kept (${versionAsks.join(", ")})`);
  const failed = results.filter(([state]) => state !== "ok");
  console.log(`\n${results.length - failed.length} ok, ${failed.length} failed`);
  process.exit(failed.length ? 1 : 0);
})().catch((error) => { console.error(error); process.exit(2); });
