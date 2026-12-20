// The settings page of Web services: where dependencies come from and the cache
// of them (board 55), and what has to be stopped before going back to an older
// version. A trial instance has none of it, so all of /api/web-services is
// answered by web-dependencies-fake.cjs: what is looked at is what the page
// sends, what it says about what comes back, and where focus is left. The cases
// belong to the account-mode group: only an administrator has the settings.
const { sleep, visible } = require("./page.cjs");
const { install } = require("./web-dependencies-fake.cjs");
const lib = require("../lib.cjs");

module.exports = (test, people) => {
  /** The page of an administrator, with the fake behind it, and how it is opened. */
  async function administrator(t) {
    const { where } = people(t);
    const operator = lib.instance(where.base, where.work);
    const page = await t.newPage({ token: operator.token, app: operator.app });
    const fake = await install(page);
    const open = async () => {
      await page.goto(`${operator.app}/manage/settings?tab=general`, { waitUntil: "load" });
      await t.until("工作区的小节打开", () => visible(page.getByTestId("website-settings-open")), 15000);
      await page.getByTestId("website-settings-open").click();
      await t.until("页面出现", () => visible(page.getByTestId("ws-admin-types")), 10000);
    };
    const words = async (id) => (await page.getByTestId(id).innerText().catch(() => "")).replace(/\s+/g, " ").trim();
    const focused = () => page.evaluate(() => document.activeElement?.getAttribute("data-testid") || document.activeElement?.textContent?.trim() || "");
    /** A check that may take a moment to come true; says what was there instead. */
    const soon = async (message, now, want, ms = 6000) => {
      const is = async () => { const value = await now(); return want instanceof RegExp ? want.test(value) : value === want; };
      await t.until(message, is, ms).catch(() => {});
      t.check(await is(), `${message}${(await is()) ? "" : `（实际：${await now()}）`}`);
    };
    return { page, fake, open, words, focused, soon };
  }

  test("settings-dependencies", "设置里的依赖仓库：打开各测一次；缺文件主机就给“允许”；换地址账号要重新填；和页面一起保存；存不进去的说清楚；代理不答时说清楚", async (t) => {
    const { page, fake, open, words, focused, soon } = await administrator(t);
    const status = (kind) => words(`ws-admin-repo-${kind}-status`);
    const becomes = (kind, text) => soon(`${kind} 写“${text}”`, () => status(kind), text);
    const act = (kind) => page.getByTestId(`ws-admin-repo-${kind}-act`);
    const form = (kind) => page.getByTestId(`ws-admin-repo-${kind}-form`);
    const unsaved = page.getByText(/处修改还没保存/);

    t.step("打开：填了地址的各测一次");
    await open();
    const cards = await page.getByTestId("ws-admin").locator("h3, h4, .care__title").allInnerTexts();
    t.check(cards.join("、") === "能用哪些类型、依赖、依赖仓库、依赖缓存、补齐依赖、一次构建最多用多少、一个服务最多用多少、维护", `各节的次序（${cards.join("、")}）`);
    await becomes("maven", "连接正常 · 账号已保存");
    await becomes("go", "连接正常");
    await becomes("pypi", "只用已有的缓存");
    await becomes("npm", "连不上：10 秒没有回应");
    t.check(fake.of("test").map((call) => `${call[1]}${call[2] ? "*" : ""}`).sort().join(",") === "go,maven,npm", `测的是已保存的三处（${JSON.stringify(fake.of("test"))}）`);
    t.check((await Promise.all(["maven", "pypi", "npm"].map((kind) => act(kind).innerText()))).join("、") === "测试连接、填写、重试", "按钮是“测试连接”“填写”“重试”");
    t.check(/依赖从哪里来/.test(await words("ws-admin-head")) && !(await visible(unsaved)), "页头的说明带着“依赖从哪里来”，没有改动");

    t.step("填一个地址：缺文件主机就给“允许”");
    await act("pypi").click();
    await soon("表单打开，焦点在地址", focused, "ws-admin-repo-url", 4000);
    await page.keyboard.type("pypi.org/simple");
    await act("pypi").click();
    t.check(/要以 https:\/\/ 开头/.test(await words("ws-admin-repo-pypi-form")) && fake.of("test").length === 3, "没写 https://：在地址下面说，不去测");
    await form("pypi").getByTestId("ws-admin-repo-url").fill("https://pypi.org/simple");
    await becomes("pypi", "改了还没保存");
    await act("pypi").click();
    await becomes("pypi", "文件在别的主机上，还没允许 · 还没保存");
    await page.getByRole("button", { name: "允许 files.pythonhosted.org" }).click();
    await becomes("pypi", "连接正常 · 还没保存");
    t.check((await focused()) === "ws-admin-repo-pypi-act", `按了“允许”以后焦点还在这一行（${await focused()}）`);
    t.check(/files\.pythonhosted\.org/.test(await words("ws-admin-repo-pypi-form")) && /2 处修改还没保存/.test(await unsaved.innerText()), "允许的主机列在下面，页头数着 2 处");

    t.step("换地址：账号要重新填，或者去掉");
    await page.getByTestId("ws-admin-repo-maven-open").click();
    t.check(/用户名和密码已保存/.test(await words("ws-admin-repo-maven-form")) && !(await form("maven").locator("input[type=password]").count()), "已保存的账号只写“已保存”");
    await form("maven").getByTestId("ws-admin-repo-url").fill("https://nexus.example.com/repository/maven");
    t.check(/换了地址，原来的账号不会发到新地址/.test(await words("ws-admin-repo-maven-form")), "账号那一栏变成要重新填");
    await page.getByTestId("settings-save").click();
    await soon("页头说还不能保存", () => words("ws-admin-head"), /还不能保存。Maven · 账号：要重新填，或者去掉/);
    t.check(!fake.of("save").length, "什么都没存，别的仓库也没有");
    await soon("焦点在“重新填”上", focused, "ws-admin-repo-account-again", 3000);
    await page.keyboard.press("Enter");
    await soon("按了以后焦点到用户名", focused, "ws-admin-repo-username", 3000);
    await page.keyboard.type("ci");
    await page.keyboard.press("Tab");
    await page.keyboard.type("not-a-real-password");
    await page.getByTestId("settings-save").click();
    await t.until("都存好了", async () => !(await visible(unsaved)), 8000);
    const sent = JSON.stringify(fake.of("save").map((call) => call.slice(1)));
    t.check(sent === JSON.stringify([
      ["maven", { url: "https://nexus.example.com/repository/maven", file_hosts: [], allow_private: false, account: { type: "basic", username: "ci", secret: "not-a-real-password" } }],
      ["pypi", { url: "https://pypi.org/simple", file_hosts: ["files.pythonhosted.org"], allow_private: false }],
    ]), `两处各存一次，内容对（${sent}）`);
    await becomes("maven", "连接正常 · 账号已保存");
    await becomes("pypi", "连接正常");
    t.check(!(await page.content()).includes("not-a-real-password"), "存完以后页面里没有密码");

    t.step("存不进去的：说是哪一处、哪一栏，改动留着");
    fake.refuse.go = "url";
    await page.getByTestId("ws-admin-repo-go-open").click();
    await form("go").getByTestId("ws-admin-repo-url").fill("https://goproxy.io");
    await page.getByTestId("settings-save").click();
    await soon("页头说没保存成", () => words("ws-admin-head"), /Go 模块 没保存成。地址：依赖代理不收/);
    t.check(await visible(unsaved), "改动还在");
    await page.getByTestId("settings-discard").click();
    await becomes("go", "连接正常");
    t.check(!(await visible(unsaved)), "放弃以后没有改动");

    t.step("去掉一个仓库、runner 没接上、代理不答");
    await page.getByTestId("ws-admin-repo-npm-open").click();
    await form("npm").getByTestId("ws-admin-repo-clear").click();
    await becomes("npm", "只用已有的缓存 · 还没保存");
    await page.getByTestId("settings-discard").click();
    fake.features = ["build"];
    await open();
    await soon("runner 没接上时说构建用不到", () => words("ws-admin-repos-unconnected"), /runner 还没接上依赖代理/);
    fake.down = true;
    await open();
    await soon("代理不答时说清楚", () => words("ws-admin-deps-down"), /依赖代理没有回应.*现在看不到、也改不了依赖仓库、依赖缓存和补齐依赖/);
    t.check(!(await visible(page.getByTestId("ws-admin-cache"))) && (await visible(page.getByTestId("ws-admin-limits"))), "缓存那一节不出现，别的照常");
    fake.down = false;
    // The proxy never answered on this opening: one block stands for the three cards, with its own “重试”.
    await page.getByTestId("ws-admin-deps-retry").click();
    await becomes("maven", "连接正常 · 账号已保存");

    t.step("390 宽");
    await t.until("模式切换动效结束", () => page.evaluate(() => !document.documentElement.dataset.modeSlide), 5000);
    await page.setViewportSize({ width: 390, height: 844 });
    await page.getByTestId("ws-admin-repo-maven-open").click();
    const wide = await page.locator(".settings-pane:visible").evaluate((el) => ({ total: el.scrollWidth, width: el.clientWidth }));
    t.check(wide.total <= wide.width, `手机宽度下不横向滚动（${wide.total}/${wide.width}）`);
  }, { timeout: 120000 });

  test("settings-cache", "设置里的依赖缓存：写着用了多少；导出由浏览器下载选中的几类；导入说加了几个、哪些没动，放不下时说上限；清理默认只清 30 天没用过的", async (t) => {
    const { page, fake, open, words, focused, soon } = await administrator(t);
    const tar = { name: "cache.tar", mimeType: "application/x-tar", buffer: Buffer.alloc(4096) };
    await open();
    t.check(/已用 3\.2 GB \/ 10 GB/.test(await words("ws-admin-cache")), `写着用了多少、上限多少（${await words("ws-admin-cache")}）`);
    t.check(/上限在部署参数里改/.test(await words("ws-admin-cache")), "写着上限在哪里改");

    t.step("导出");
    await page.getByTestId("ws-admin-cache-export").click();
    await t.until("导出的对话框", () => visible(page.getByTestId("ws-admin-cache-export-dialog")), 4000);
    t.check(/Maven 2 GB Go 模块 1 GB PyPI 没有 npm 205 MB/.test(await words("ws-admin-cache-export-dialog")), `列着每一类多大（${await words("ws-admin-cache-export-dialog")}）`);
    await page.locator("[data-testid=ws-admin-cache-export-dialog] [data-kind=go]").click();
    // The browser makes the download itself; here nothing answers it.
    await page.evaluate(() => { window.__links = []; HTMLAnchorElement.prototype.click = function click() { window.__links.push(this.getAttribute("href")); }; });
    await page.getByTestId("ws-admin-cache-export-yes").click();
    await t.until("对话框关了", async () => !(await visible(page.getByTestId("ws-admin-cache-export-dialog"))), 4000);
    const links = (await page.evaluate(() => window.__links)).map((href) => href.replace(/[?&]token=[^&]+/, ""));
    t.check(links.join() === "/api/web-services/dependencies/cache/export?kind=maven&kind=npm", `由浏览器下载选中的几类（${links.join()}）`);

    t.step("导入");
    await page.getByTestId("ws-admin-cache-import").click();
    await page.getByTestId("ws-admin-cache-import-file").setInputFiles(tar);
    await page.getByTestId("ws-admin-cache-import-yes").click();
    await soon("说加了几个、多了多少、哪些没动", () => words("ws-admin-cache-import-result"), "已导入，放进了缓存 加了 812 个 40 个已经有 3 个不一样的，留的是这边的 缓存多了 1.1 GB 构建现在就能用这些；在“依赖缓存”里能看到缓存多了多少。");
    t.check(fake.of("import")[0]?.[1] === "application/x-tar", "原样发那个文件");
    await page.getByRole("button", { name: "关闭", exact: true }).click();
    await soon("关了以后焦点回到“导入…”", focused, "ws-admin-cache-import", 4000);
    fake.importing = { code: "CACHE_LIMIT" };
    await page.getByTestId("ws-admin-cache-import").click();
    await page.getByTestId("ws-admin-cache-import-file").setInputFiles(tar);
    await page.getByTestId("ws-admin-cache-import-yes").click();
    await soon("放不下时说上限是多少、怎么办", () => words("ws-admin-cache-import-dialog"), /放不下：导入以后会超过缓存的上限 10 GB。先清理，或者在部署参数里把上限调大/);
    await page.getByTestId("ws-admin-cache-import-dialog").getByRole("button", { name: "取消", exact: true }).click();

    t.step("清理");
    await t.until("对话框关了", async () => !(await visible(page.getByTestId("ws-admin-cache-import-dialog"))), 4000);
    await page.getByTestId("ws-admin-cache-clean").click();
    await soon("焦点在“取消”", focused, "取消", 4000);
    await page.getByTestId("ws-admin-cache-clean-yes").click();
    await t.until("清理了", async () => fake.of("clean").length === 1, 4000);
    t.check(JSON.stringify(fake.of("clean")[0][1]) === JSON.stringify({ kinds: ["maven", "go", "npm"], unused_seconds: 2592000 }), `默认只清 30 天没用过的（${JSON.stringify(fake.of("clean")[0][1])}）`);
    await soon("说清掉了几个、腾出多少", () => page.locator(".pg-toast").allInnerTexts().then((texts) => texts.join(" ")), /清掉了 823 个，腾出 205 MB/);
  }, { timeout: 60000 });

  test("settings-versions", "设置里“每个服务的版本”是只读的一行：在用的和上一版留文件、其余只留记录，没有可选的，页面也不去问", async (t) => {
    const { page, fake, open, words, soon } = await administrator(t);
    await open();
    await soon("上限那一节写着每个服务的版本", () => words("ws-admin-limits"), /每个服务的版本 在用的和上一版留着文件，能退回；其余只留记录/);
    t.check(!(await page.getByTestId("ws-admin-versions").count()), "没有选版本数的下拉框");
    t.check(!fake.of("versions").length, `页面没有问版本数（${JSON.stringify(fake.of("versions"))}）`);
  }, { timeout: 60000 });

  test("settings-maintenance", "设置里的“维护”：默认收起；列出用新网络的服务和是谁的，先确认再停；没停掉的说是哪个、为什么；没有时只有一句话", async (t) => {
    const { page, fake, open, words, focused, soon } = await administrator(t);
    fake.stuck = ["工作台"];
    const care = page.getByTestId("ws-admin-maintenance");
    const toggle = page.getByTestId("ws-admin-maintenance-open");
    await open();
    await t.until("“维护”出现", () => visible(care), 6000);
    t.check((await toggle.getAttribute("aria-expanded")) === "false" && !/停掉用新网络的服务/.test(await words("ws-admin-maintenance")), "默认收起");
    t.check(await care.evaluate((el) => el === el.parentElement.lastElementChild), "在这一页最下面");
    await toggle.focus();
    await page.keyboard.press("Enter");
    await soon("写着几个、是谁的", () => words("ws-admin-maintenance"), /现在有 2 个在用新网络 报表导出 · alice、工作台 · bob/);
    const inView = (locator) => locator.evaluate((el) => { const box = el.getBoundingClientRect(); return box.height > 0 && box.bottom <= window.innerHeight; });
    await soon("打开的内容在屏幕里", () => inView(page.getByTestId("ws-admin-network-stop")), true, 3000);

    t.step("先确认");
    await page.getByTestId("ws-admin-network-stop").click();
    await soon("确认框列出会停哪些", () => words("ws-admin-network-dialog"), /停掉这 2 个服务？.*报表导出 常驻 · alice 工作台 只在会话里 · bob/);
    await soon("焦点在“取消”", focused, "取消", 3000);
    await page.keyboard.press("Enter");
    await sleep(400);
    t.check(!fake.of("stop").length, "取消了就什么都没停");

    t.step("停");
    await page.getByTestId("ws-admin-network-stop").click();
    await page.getByTestId("ws-admin-network-yes").click();
    await soon("停掉了几个、没停掉的是哪个、为什么", () => words("ws-admin-network-outcome"), /^停掉了 1 个；1 个没停掉 工作台 bob \S+/);
    t.check(!/did not confirm/.test(await words("ws-admin-network-outcome")), "原因用这一页的话说");
    await soon("结果在屏幕里", () => inView(page.getByTestId("ws-admin-network-outcome")), true, 3000);
    t.check(/停掉这 1 个…/.test(await words("ws-admin-network-stop")), "剩下的还能再停");
    fake.stuck = [];
    await page.getByTestId("ws-admin-network-stop").click();
    await page.getByTestId("ws-admin-network-yes").click();
    await soon("都停了", () => words("ws-admin-network-outcome"), "停掉了 1 个");
    t.check(!(await visible(page.getByTestId("ws-admin-network-stop"))), "没有剩下的，按钮也没有了");

    t.step("没有的时候");
    await open();
    await t.until("“维护”出现", () => visible(care), 6000);
    await toggle.click();
    await soon("只写一句“没有用新网络的服务。”", () => words("ws-admin-network-none"), "没有用新网络的服务。");
    t.check(!/退回旧的网关/.test(await words("ws-admin-maintenance")), "别的什么都不写");
  }, { timeout: 60000 });
};
