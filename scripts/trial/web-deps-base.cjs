// Walks the base library of the dependency proxy and the review of an import on
// a trial instance whose proxy is a real one built from this checkout. The
// runner and the gateway are not there: their answers are given here, as the
// settings walk of e2e/account-mode.cjs gives them. web-deps-base.sh starts all
// of it and runs this.
// Usage: node web-deps-base.cjs <port-base> <trial workdir> <archives dir> <shots dir> <proxy's address for builds>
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

async function settings(page, inst) {
  await page.route("**/api/web-services/capabilities", (route) => route.fulfill(json({
    profiles: [{ profile: "java-web", version: "21", run: true, build: true, default_start: ["{{ARTIFACT}}"] }],
    features: ["build", "dependencies"], negotiated: true, build_limits: { cpus: 2, memory_mib: 2048, seconds: 600, disk_mib: 4096 }, build_concurrency: 2,
  })));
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
  await page.goto(`${inst.app}/manage/settings?tab=general&token=${inst.token}`, { waitUntil: "load" });
  await page.getByTestId("website-settings-open").click();
  await page.getByTestId("ws-admin-cache").waitFor({ timeout: 15000 });
}

const words = async (locator) => (await locator.innerText()).replace(/\s+/g, " ").trim();
const shot = async (page, name, locator) => {
  const file = path.join(shots, `${name}.png`);
  await page.waitForTimeout(500); // past the dialogs' fade
  if (locator) await locator.screenshot({ path: file }); else await page.screenshot({ path: file });
  console.log(`     shot ${file}`);
};

async function importFile(page, file) {
  await page.getByTestId("ws-admin-cache-import").click();
  const dialog = page.getByTestId("ws-admin-cache-import-dialog");
  await dialog.waitFor();
  await page.getByTestId("ws-admin-cache-import-file").setInputFiles(file);
  return dialog;
}
// Every import is checked first (ui-details 63): it waits, and says what it has and where it goes.
async function checked(page, file) {
  const dialog = await importFile(page, file);
  await dialog.getByTestId("ws-admin-cache-import-yes").click();
  await dialog.getByTestId("ws-admin-cache-review").waitFor({ timeout: 15000 });
  return dialog;
}

(async () => {
  fs.mkdirSync(shots, { recursive: true });
  const inst = lib.instance(base, work);
  const { browser, page } = await lib.open(inst, { viewport: "1280x900" });
  try {
    await settings(page, inst);
    const card = page.getByTestId("ws-admin-cache");
    await card.scrollIntoViewIfNeeded();
    check(!(await card.getByTestId("ws-admin-cache-base").count()), "an empty cache has no line about the base library");

    // 1. The first machine's export, into the base library: where a machine has
    // no repository, that is where it goes to begin with.
    let dialog = await checked(page, path.join(archives, "first.tar"));
    check(await dialog.locator('[data-place="base"] input').isChecked(), "into the base library, to begin with");
    await shot(page, "01-import-check", dialog);
    await dialog.getByTestId("ws-admin-cache-review-yes").click();
    await dialog.getByTestId("ws-admin-cache-import-result").waitFor({ timeout: 15000 });
    const first = await words(dialog.getByTestId("ws-admin-cache-import-result"));
    check(/^已导入，并入了基础库 加了 9 个/.test(first) && /基础库多了/.test(first), `first import: ${first}`);
    await shot(page, "02-import-result", dialog);
    await dialog.getByTestId("ws-admin-cache-import-close").click();
    await page.waitForTimeout(600);
    const baseLine = await words(card.getByTestId("ws-admin-cache-base"));
    check(/^基础库 9 个/.test(baseLine), `the card: ${baseLine}`);
    check((await words(card.getByTestId("ws-admin-cache-used"))).startsWith("0 "), `nothing of it counts against the limit: ${await words(card.getByTestId("ws-admin-cache-used"))}`);
    await shot(page, "03-card-with-base", card);

    // 2. The second machine's export: two files differ, chosen one by one.
    dialog = await checked(page, path.join(archives, "second.tar"));
    const tiles = await words(dialog.getByTestId("ws-admin-cache-review-tiles"));
    check(tiles === "5 新的 1 一样的 2 不一样的 2 版本列表，两边合并", `what it has: ${tiles}`);
    await dialog.getByTestId("ws-admin-cache-review-all").getByRole("radio", { name: "逐个定" }).click();
    await dialog.getByTestId("ws-admin-cache-review-each").waitFor();
    const pom = dialog.locator('[role="option"][data-key="maven/org/example/lib/1.0/lib-1.0.pom"]');
    await pom.click();
    await dialog.getByTestId("ws-admin-cache-review-lines").waitFor({ timeout: 10000 });
    const lines = await words(dialog.getByTestId("ws-admin-cache-review-lines"));
    check(lines.includes("rebuilt on the second machine"), `the pom's difference: ${lines.slice(0, 160)}`);
    await shot(page, "04-review-each", page.locator(".el-dialog.deps-dialog").last());
    await dialog.getByTestId("ws-admin-cache-review-files").press("ArrowRight");
    check((await words(dialog.getByTestId("ws-admin-cache-review-yes"))) === "导入（换掉 1 个）", "the button says how many are replaced");
    // Left, it waits; the card says so.
    await dialog.getByTestId("ws-admin-cache-review-later").click();
    await page.waitForTimeout(800);
    const waiting = await words(card.getByTestId("ws-admin-cache-waiting"));
    check(waiting.startsWith("导入的依赖包在等你确认：2 个文件这边也有、内容不一样"), `the card: ${waiting}`);
    await shot(page, "05-card-waiting", card);
    // Another import is refused meanwhile, and leads to the one that waits.
    dialog = await importFile(page, path.join(archives, "first.tar"));
    await dialog.getByTestId("ws-admin-cache-import-yes").click();
    await dialog.getByTestId("ws-admin-cache-import-problem").waitFor({ timeout: 10000 });
    check((await words(dialog.getByTestId("ws-admin-cache-import-problem"))) === "有一次导入在等你确认，先做完或者放弃它。缓存没有变。 去确认…", `refused meanwhile: ${await words(dialog.getByTestId("ws-admin-cache-import-problem"))}`);
    await dialog.getByTestId("ws-admin-cache-import-act-review").click();
    await dialog.getByTestId("ws-admin-cache-review").waitFor({ timeout: 10000 });
    // What was chosen before was not sent: choose again, and import.
    await dialog.getByTestId("ws-admin-cache-review-all").getByRole("radio", { name: "逐个定" }).click();
    await dialog.locator('[role="option"][data-key="maven/org/example/lib/1.0/lib-1.0.pom"]').click();
    await dialog.getByTestId("ws-admin-cache-review-files").press("ArrowRight");
    await dialog.getByTestId("ws-admin-cache-review-yes").click();
    await dialog.getByTestId("ws-admin-cache-import-result").waitFor({ timeout: 15000 });
    const done = await words(dialog.getByTestId("ws-admin-cache-import-result"));
    check(/加了 \d+ 个/.test(done) && /2 个不一样的：换成导入的 1 个，留这边的 1 个/.test(done) && /个版本列表合并了两边的版本/.test(done), `committed: ${done}`);
    await shot(page, "06-review-result", dialog);
    await dialog.getByTestId("ws-admin-cache-import-close").click();
    await page.waitForTimeout(800);
    check(!(await card.getByTestId("ws-admin-cache-waiting").count()), "nothing waits any more");

    // What the proxy gives builds now: the merged list, and the pom that was taken.
    const list = await (await fetch(`${proxyAddress}/go/example.com/mod/@v/list`)).text();
    check(list.split("\n").filter(Boolean).sort().join(" ") === "v1.1.0 v1.2.0", `Go's list as builds get it (present files only): ${JSON.stringify(list)}`);
    const pomText = await (await fetch(`${proxyAddress}/maven/org/example/lib/1.0/lib-1.0.pom`)).text();
    check(pomText.includes("rebuilt on the second machine"), "the pom that was taken is the one builds get");
    const npmDoc = await (await fetch(`${proxyAddress}/npm/left-pad`)).json();
    check(Object.keys(npmDoc.versions).sort().join(" ") === "1.3.0 1.3.1", `npm's versions as builds get them: ${Object.keys(npmDoc.versions)}`);

    // 3. Export: the base library alone.
    await card.getByTestId("ws-admin-cache-export").click();
    const exporting = page.getByTestId("ws-admin-cache-export-dialog");
    await exporting.waitFor();
    await exporting.locator('[data-scope="base"]').click();
    await shot(page, "07-export-scope", exporting);
    await exporting.getByRole("button", { name: "取消" }).click();

    // 4. Clean: the base library only when asked.
    await card.getByTestId("ws-admin-cache-clean").click();
    const cleaning = page.getByTestId("ws-admin-cache-clean-dialog");
    await cleaning.waitFor();
    check((await words(cleaning)).includes("没有可清理的"), "the cache beside the base library is empty: nothing to clear there");
    await cleaning.locator('[data-scope="base"]').click();
    await page.waitForTimeout(300);
    check(await cleaning.getByTestId("ws-admin-cache-clean-base-warn").isVisible() && (await words(cleaning.getByTestId("ws-admin-cache-clean-yes"))) === "清理基础库", "clearing the base library says what that means");
    await shot(page, "08-clean-base", cleaning);
    await cleaning.getByRole("button", { name: "取消" }).click();

    // 5. What builds did not get, as a list that says its machine.
    for (let i = 0; i < 3; i++) await fetch(`${proxyAddress}/maven/org/example/missing/2.0/missing-2.0.jar`).catch(() => {});
    await fetch(`${proxyAddress}/npm/not-here`).catch(() => {});
    const fillCard = page.getByTestId("ws-admin-fill");
    await settings(page, inst);
    const download = page.waitForEvent("download");
    await fillCard.getByTestId("ws-admin-fill-missing-download").click();
    const file = await download;
    const saved = path.join(shots, "missing.tsv");
    await file.saveAs(saved);
    const missing = fs.readFileSync(saved, "utf8");
    check(/^# platform: linux\/(amd64|arm64)$/m.test(missing) && /^maven\t\/maven\/org\/example\/missing\/2\.0\/missing-2\.0\.jar\tnot-configured\t3\t/m.test(missing) && /^npm\t\/npm\/not-here\t/m.test(missing), `the missing list (${file.suggestedFilename()}):\n${missing}`);

    // 6. At phone width.
    await page.setViewportSize({ width: 390, height: 844 });
    dialog = await importFile(page, path.join(archives, "second.tar"));
    await shot(page, "09-import-phone");
    await dialog.getByTestId("ws-admin-cache-import-yes").click();
    await dialog.getByTestId("ws-admin-cache-review").waitFor({ timeout: 15000 });
    await shot(page, "10-review-phone");
    const overflow = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
    check(overflow <= 0, `no sideways scrolling at phone width (${overflow})`);
    await dialog.getByTestId("ws-admin-cache-review-discard").click();
    await page.waitForTimeout(800);
    check(!(await card.getByTestId("ws-admin-cache-waiting").count()), "discarded, nothing waits");
  } finally {
    await browser.close();
  }
  check(!versionAsks.length, `the page did not ask how many versions are kept (${versionAsks.join(", ")})`);
  const failed = results.filter(([state]) => state !== "ok");
  console.log(`\n${results.length - failed.length} ok, ${failed.length} failed`);
  process.exit(failed.length ? 1 : 0);
})().catch((error) => { console.error(error); process.exit(2); });
