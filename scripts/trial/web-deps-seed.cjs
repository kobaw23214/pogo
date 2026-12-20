// Walks what an installation came with for the base library on a trial instance
// whose proxy is a real one built from this checkout and given a seed
// directory. The runner and the gateway are not there: their answers are given
// here, as web-deps-base.cjs gives them. web-deps-seed.sh starts all of it and
// runs this.
// Usage: node web-deps-seed.cjs <port-base> <trial workdir> <work dir> <shots dir>
const fs = require("fs");
const path = require("path");
const lib = require("./lib.cjs");
const [base, work, dir, shots] = process.argv.slice(2);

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
  await page.waitForTimeout(500);
  if (locator) await locator.screenshot({ path: file }); else await page.screenshot({ path: file });
  console.log(`     shot ${file}`);
};

(async () => {
  fs.mkdirSync(shots, { recursive: true });
  const inst = lib.instance(base, work);
  const { browser, page } = await lib.open(inst, { viewport: "1280x900" });
  try {
    await settings(page, inst);
    const card = page.getByTestId("ws-admin-cache");
    await card.scrollIntoViewIfNeeded();
    const seeds = card.getByTestId("ws-admin-cache-seeds");
    await seeds.locator('li[data-state="done"]').waitFor({ timeout: 20000 });
    // Worded as boards 62–64 have it (11-27): the list is headed "安装包带来的", a line is the file and what became of it.
    check((await words(seeds.locator(".seeds__title"))) === "安装包带来的", "the list says it came with the installation");
    const done = await words(seeds.locator('li[data-state="done"]'));
    check(/^base-library-20261127\.tar 已并入基础库 · .+ · 加了 \d+ 个$/.test(done), `the archive went into the base library: ${done}`);
    const failed = await words(seeds.locator('li[data-state="failed"]'));
    check(failed === "broken.tar 没并入：这个文件不是导出的依赖包，或者没有拷完整", `the one that is no export says why: ${failed}`);
    check((await words(card.getByTestId("ws-admin-cache-base"))).startsWith("基础库 "), "the card counts the base library");
    await shot(page, "01-card-seeds", card);

    // One that comes while the proxy runs waits for its next start.
    fs.copyFileSync(path.join(dir, "second.tar"), path.join(dir, "seed", "later.tar"));
    await page.reload({ waitUntil: "load" });
    await page.getByTestId("website-settings-open").click();
    await card.waitFor({ timeout: 15000 });
    await card.scrollIntoViewIfNeeded();
    const later = await words(seeds.locator('li[data-state="new"]'));
    check(later === "later.tar 后放进来的：依赖代理下次启动时并入基础库", `one that comes later waits: ${later}`);
    await shot(page, "02-card-later", card);

    await page.setViewportSize({ width: 390, height: 844 });
    await card.scrollIntoViewIfNeeded();
    await shot(page, "03-card-phone", card);
    const overflow = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
    check(overflow <= 0, `no sideways scrolling at phone width (${overflow})`);
  } finally {
    await browser.close();
  }
  check(!versionAsks.length, `the page did not ask how many versions are kept (${versionAsks.join(", ")})`);
  const failedChecks = results.filter(([state]) => state !== "ok");
  console.log(`\n${results.length - failedChecks.length} ok, ${failedChecks.length} failed`);
  process.exit(failedChecks.length ? 1 : 0);
})().catch((error) => { console.error(error); process.exit(2); });
