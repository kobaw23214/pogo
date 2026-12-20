// Filling in dependencies across two installations, as web-deps-fill.sh sets
// them up: what builds of the one without a network missed is listed there and
// downloaded; the other one is given that list and a project's files, fills,
// and gives a package; the first one imports it into its base library, and
// what was missing is there. Screenshots of each step go to the shots folder.
// Usage: node web-deps-fill.cjs <offline base> <offline work> <online base> <online work> <project dir> <handoff dir> <shots dir>
//          <offline proxy's address for builds> <the fake repositories, as the online proxy reaches them>
const fs = require("fs");
const path = require("path");
const lib = require("./lib.cjs");
const [offBase, offWork, onBase, onWork, project, handoff, shots, offBuilds, upstream] = process.argv.slice(2);

const results = [];
const check = (ok, what) => { results.push(ok); console.log(`${ok ? "ok  " : "FAIL"} ${what}`); };
const json = (body, status = 200) => ({ status, contentType: "application/json", body: JSON.stringify(body) });
// How many versions of a service are kept is no setting any more (pogo/webunit/records.go): the server has
// no such route. A page that asks for it is answered as the server would and noted (e2e/web-dependencies-fake.cjs).
const versionAsks = [];
const words = async (locator) => (await locator.innerText()).replace(/\s+/g, " ").trim();
const shot = async (page, name, locator) => {
  await page.waitForTimeout(450); // past the dialogs' fade
  const file = path.join(shots, `${name}.png`);
  if (locator) await locator.screenshot({ path: file }); else await page.screenshot({ path: file });
  console.log(`     shot ${file}`);
};

/** The settings page of an instance, with the runner's and the gateway's answers given here. */
async function settings(page, inst) {
  await page.route("**/api/web-services/capabilities", (route) => route.fulfill(json({
    profiles: [{ profile: "java-web", version: "21", run: true, build: true, default_start: ["{{ARTIFACT}}"] }, { profile: "python-web", version: "3.11", run: true, build: true, default_start: ["python3", "app.py"] }],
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
  await page.getByTestId("ws-admin-fill").waitFor({ timeout: 20000 });
  return page.getByTestId("ws-admin-fill");
}

(async () => {
  fs.mkdirSync(shots, { recursive: true });
  const offline = lib.instance(offBase, offWork);
  const online = lib.instance(onBase, onWork);

  // The second one reaches the fake repositories: on the internal network, by its settings.
  for (const [kind, at] of [["maven", "/maven2"], ["npm", "/npm"], ["pypi", "/pypi/simple"], ["go", "/go"]]) {
    await lib.call(online, "PUT", `/api/web-services/dependencies/repositories/${kind}`, { url: upstream + at, allow_private: true });
  }
  // Builds of the first one miss what it has not got.
  for (const missedPath of ["/maven/org/acme/lib-a/1.0/lib-a-1.0.jar", "/maven/org/acme/lib-a/1.0/lib-a-1.0.jar", "/npm/left-pad/-/left-pad-1.3.0.tgz", "/go/github.com/acme/util/@v/v1.2.0.zip", "/pypi/simple/six/"]) {
    const answer = await fetch(offBuilds + missedPath);
    check(answer.status >= 400, `the build misses ${missedPath} (${answer.status})`);
  }

  const { browser, context, page } = await lib.open(offline, { viewport: "1280x900" });
  try {
    // 1. Where it is missing: what, and the list.
    let card = await settings(page, offline);
    await card.scrollIntoViewIfNeeded();
    const missing = await words(card.getByTestId("ws-admin-fill-missing"));
    check(missing === "构建最近没拿到 4 个：Maven 1 个、Go 模块 1 个、PyPI 1 个、npm 1 个", `missing here: ${missing}`);
    const table = await words(card.getByTestId("ws-admin-fill-missing-list"));
    check(/org\/acme\/lib-a\/1\.0\/lib-a-1\.0\.jar 这一台没填这类仓库 2 次/.test(table), `the table says what, why and how often: ${table}`);
    await shot(page, "01-offline-missing", card);
    const listDownload = page.waitForEvent("download");
    await card.getByTestId("ws-admin-fill-missing-download").click();
    const list = path.join(handoff, (await listDownload).suggestedFilename());
    await (await listDownload).saveAs(list);
    check(/^pogo-web-deps-missing-.*\.tsv$/.test(path.basename(list)), `the list is downloaded: ${path.basename(list)}`);

    // 2. Where the repositories are: the list and the project's files.
    const other = await context.newPage();
    await other.goto(`${online.app}/manage?token=${online.token}`, { waitUntil: "load" });
    const onCard = await settings(other, online);
    await onCard.scrollIntoViewIfNeeded();
    check((await words(onCard.getByTestId("ws-admin-fill-missing"))) === "最近的构建没有缺依赖。", "nothing is missing on the other one");
    await onCard.getByTestId("ws-admin-fill-open").click();
    const dialog = other.getByTestId("ws-admin-fill-dialog");
    await dialog.waitFor();
    await other.getByTestId("ws-admin-fill-file").setInputFiles([list, ...["pom.xml", "package-lock.json", "requirements.txt", "go.sum"].map((name) => path.join(project, name))]);
    await other.waitForFunction(() => !document.querySelector('[data-testid="ws-admin-fill-files"]')?.textContent?.includes("正在看…"), null, { timeout: 15000 });
    const files = await words(dialog.getByTestId("ws-admin-fill-files"));
    for (const said of ["缺失清单 · 要拿 5 个", "Maven 工程 org.acme:shop:1.0 · 顺着父 pom、依赖和插件找下去", "npm 锁文件 · 要拿 8 个", "Python 依赖 · 要拿 2 个", "Go 的 go.sum · 要拿 4 个"]) {
      check(files.includes(said), `the files are said back: ${said}`);
    }
    check(await dialog.getByTestId("ws-admin-fill-python").isVisible(), "Python is asked for");
    await dialog.getByRole("button", { name: /跳过 1 个/ }).last().click();
    check((await words(dialog.getByTestId("ws-admin-fill-files"))).includes("没有写死版本 1 个 requests>=2.0"), "what is skipped is said, by why, with an example");
    await shot(other, "02-online-choose", dialog);
    await dialog.getByTestId("ws-admin-fill-start").click();
    await dialog.getByTestId("ws-admin-fill-progress").waitFor({ timeout: 5000 }).catch(() => {});
    if (await dialog.getByTestId("ws-admin-fill-progress").isVisible().catch(() => false)) await shot(other, "03-online-running", dialog);
    await dialog.getByTestId("ws-admin-fill-result").waitFor({ timeout: 60000 });
    const result = await words(dialog.getByTestId("ws-admin-fill-result"));
    check(/^补齐完了 拿到 \d+ 个，共 .+ 2 个没拿到：/.test(result), `the fill: ${result}`);
    await dialog.getByTestId("ws-admin-fill-failures-show").click();
    const failures = await words(dialog.getByTestId("ws-admin-fill-failures"));
    check(failures.includes("仓库里没有 · ") && failures.includes("org/acme/ghost/9.9/ghost-9.9.pom"), `why, and what to do: ${failures}`);
    await shot(other, "04-online-done", dialog);
    const packageDownload = other.waitForEvent("download");
    await dialog.getByTestId("ws-admin-fill-download").click();
    const filled = path.join(handoff, (await packageDownload).suggestedFilename());
    await (await packageDownload).saveAs(filled);
    check(/^pogo-web-deps-fill-.*\.tar$/.test(path.basename(filled)) && fs.statSync(filled).size > 10000, `the package: ${path.basename(filled)}, ${fs.statSync(filled).size} bytes`);
    await dialog.getByRole("button", { name: "关闭" }).click();
    await other.waitForTimeout(600);
    const last = await words(onCard.getByTestId("ws-admin-fill-last"));
    check(/^上次补齐（.+）：拿到 \d+ 个，.+；2 个没拿到$/.test(last), `the card: ${last}`);
    await shot(other, "05-online-card", onCard);
    // At a phone's width.
    await other.setViewportSize({ width: 390, height: 844 });
    await onCard.getByTestId("ws-admin-fill-view").click();
    await shot(other, "06-online-done-phone");
    const overflow = await other.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
    check(overflow <= 0, `no sideways scrolling at phone width (${overflow})`);
    await other.close();

    // 3. Back where it was missing: into the base library, and it is there.
    await page.bringToFront();
    await page.getByTestId("ws-admin-cache-import").click();
    const importing = page.getByTestId("ws-admin-cache-import-dialog");
    await importing.waitFor();
    await page.getByTestId("ws-admin-cache-import-file").setInputFiles(filled);
    await importing.getByTestId("ws-admin-cache-import-yes").click();
    // Checked first; a machine without repositories puts it into the base library.
    await importing.getByTestId("ws-admin-cache-review").waitFor({ timeout: 30000 });
    check(await importing.locator('[data-place="base"] input').isChecked(), "into the base library, to begin with");
    await importing.getByTestId("ws-admin-cache-review-yes").click();
    await importing.getByTestId("ws-admin-cache-import-result").waitFor({ timeout: 30000 });
    const imported = await words(importing.getByTestId("ws-admin-cache-import-result"));
    check(/^已导入，并入了基础库/.test(imported), `imported: ${imported}`);
    await importing.getByRole("button", { name: "关闭" }).click();
    card = page.getByTestId("ws-admin-fill");
    await page.waitForFunction(() => document.querySelector('[data-testid="ws-admin-fill-missing"]')?.textContent?.includes("最近的构建没有缺依赖"), null, { timeout: 15000 })
      .then(() => check(true, "nothing is missing any more"), () => check(false, "nothing is missing any more"));
    await shot(page, "07-offline-after", page.getByTestId("ws-admin-cache"));
    for (const got of ["/maven/org/acme/lib-a/1.0/lib-a-1.0.jar", "/npm/left-pad/-/left-pad-1.3.0.tgz", "/go/github.com/acme/util/@v/v1.2.0.zip", "/maven/org/acme/lib-c/1.1/lib-c-1.1.jar", "/maven/org/apache/maven/plugins/maven-compiler-plugin/3.15.0/maven-compiler-plugin-3.15.0.jar"]) {
      const answer = await fetch(offBuilds + got);
      check(answer.status === 200, `builds get ${got} now (${answer.status})`);
    }
    const six = await (await fetch(offBuilds + "/pypi/simple/six/", { headers: { Accept: "application/vnd.pypi.simple.v1+json" } })).json();
    check(six.files.length === 2, `PyPI's page has the files that are there: ${six.files.map((f) => f.filename)}`);
    const fastmath = await (await fetch(offBuilds + "/pypi/simple/fastmath/", { headers: { Accept: "application/vnd.pypi.simple.v1+json" } })).json();
    check(fastmath.files.map((f) => f.filename).sort().join(" ") === "fastmath-2.0.0-cp311-cp311-manylinux_2_17_x86_64.whl fastmath-2.0.0.tar.gz", `the wheels for the server: ${fastmath.files.map((f) => f.filename)}`);
    const esbuild = await fetch(offBuilds + "/npm/@esbuild%2fdarwin-arm64");
    check(esbuild.status >= 400, `npm's packages for another platform were not taken (${esbuild.status})`);
  } finally {
    await browser.close();
  }
  check(!versionAsks.length, `the page did not ask how many versions are kept (${versionAsks.join(", ")})`);
  const failed = results.filter((ok) => !ok).length;
  console.log(`\n${results.length - failed} ok, ${failed} failed`);
  process.exit(failed ? 1 : 0);
})().catch((error) => { console.error(error); process.exit(2); });
