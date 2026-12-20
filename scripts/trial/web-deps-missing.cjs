// Started by web-deps-missing.py with two accounts of the isolated acceptance product stack: bob, who
// may not change the platform's settings, and admin, who may. Each opens the versions of a service whose
// build missed dependencies, follows "看缺了哪些" to the build's page (ui-details 59), at a desktop's width
// and at a phone's; downloads the list of misses; puts what the Agent is to be asked into the input box;
// and the administrator follows "去补齐依赖" to the card of filling in. What is seen is saved as
// screenshots; what is checked is printed as PASS or FAIL lines.
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const { findPlaywright } = require("./lib.cjs");
const env = JSON.parse(fs.readFileSync(0, "utf8"));
const origin = new URL(env.origin);
assert.equal(origin.hostname, "127.0.0.1");
assert(!["19770", "19771"].includes(origin.port));
fs.mkdirSync(env.out, { recursive: true });

const DESKTOP = { width: 1440, height: 900 }, PHONE = { width: 390, height: 844 };
let failed = 0;
function check(what, ok, detail = "") {
  if (!ok) failed++;
  console.log(`${ok ? "PASS" : "FAIL"} ${what}${!ok && detail ? "：" + detail : ""}`);
}
const flat = (text) => text.replace(/\s+/g, " ").trim();

async function pageFor(browser, person, viewport) {
  const phone = viewport.width < 600;
  const context = await browser.newContext({ viewport, locale: "zh-CN", deviceScaleFactor: 2, isMobile: phone, hasTouch: phone, acceptDownloads: true });
  await context.grantPermissions(["clipboard-read", "clipboard-write"], { origin: origin.origin });
  await context.addInitScript((token) => sessionStorage.setItem("pogo-token", token), person.token);
  const page = await context.newPage();
  page.setDefaultTimeout(30000);
  await page.goto(new URL(`/a/${person.agent}?c=${person.session}`, origin).href);
  return page;
}

async function openPanel(page) {
  const opener = page.getByTestId("web-services-open");
  // At a phone's width the rail is behind the menu.
  await page.waitForLoadState("networkidle").catch(() => {});
  if (!(await opener.isVisible().catch(() => false))) {
    await page.getByRole("button", { name: /菜单/ }).first().click();
    await page.waitForTimeout(500);
  }
  await opener.waitFor();
  await opener.click();
}

/** The services panel, at the versions of one service: the build that missed dependencies stands above them. */
async function openVersions(page, person) {
  await openPanel(page);
  await page.getByTestId("web-service-row").filter({ hasText: person.name }).first().locator(".main").click();
  await page.getByTestId("web-service-tab-versions").click();
  const block = page.getByTestId("web-service-build").filter({ has: page.getByTestId("web-service-build-missing") });
  await block.waitFor();
  await page.waitForTimeout(400);
  return block;
}

/** Nothing on the page is wider than the screen, nor anything in the build's page but the lines it printed, which scroll on their own. */
async function fits(page, label) {
  const found = await page.evaluate(() => {
    const doc = document.scrollingElement || document.documentElement;
    const detail = document.querySelector('[data-testid="web-service-build-log"]');
    const edge = detail?.getBoundingClientRect().right ?? 0;
    const wide = [...(detail?.querySelectorAll("*") ?? [])]
      .filter((el) => !el.closest(".excerpt, .output") && el.getBoundingClientRect().width > 0 && el.getBoundingClientRect().right > edge + 1)
      .map((el) => `${el.tagName}.${el.className}`);
    const scrollers = [...(detail?.querySelectorAll("*") ?? [])].filter((el) => !el.closest(".excerpt, .output") && ["auto", "scroll"].includes(getComputedStyle(el).overflowX) && el.scrollWidth > el.clientWidth + 1).map((el) => el.className);
    return { page: doc.scrollWidth - window.innerWidth, wide: wide.slice(0, 5), scrollers: scrollers.slice(0, 5) };
  });
  check(`${label}：没有横向滚动`, found.page <= 0 && found.wide.length === 0 && found.scrollers.length === 0, JSON.stringify(found));
}

async function shot(page, name, locator) {
  await page.screenshot({ path: path.join(env.out, `${name}.png`) });
  if (locator) await locator.screenshot({ path: path.join(env.out, `${name}-part.png`) });
}

async function composerText(page) {
  return page.locator('[data-testid="composer-input"]').first().inputValue().catch(() => "");
}

async function main() {
  const browser = await findPlaywright().chromium.launch();
  try {
    for (const [who, person] of Object.entries(env.people)) {
      const java = who === "bob";
      const pkg = java ? "commons-lang3" : "fastapi", wanted = java ? "3.17.0" : "0.115.0", have = java ? "3.14.0" : "0.165.0";
      for (const [size, viewport] of [["desktop", DESKTOP], ["phone", PHONE]]) {
        const page = await pageFor(browser, person, viewport);

        // The versions: how many it missed, the first of them, and the way to the build's page.
        const block = await openVersions(page, person);
        const said = flat(await block.innerText());
        check(`${who} ${size}：版本页顶上写缺几个依赖、列出缺的包`, /没构建成功：缺 1 个依赖/.test(said) && said.includes(pkg) && said.includes(wanted) && /看缺了哪些/.test(said), said);
        await shot(page, `${who}-${size}-versions`, block);

        // The build's page: the step it stopped at is open, with what it missed and the two ways on.
        await block.getByTestId("web-service-build-output").click();
        const detail = page.getByTestId("web-service-build-log");
        const missing = detail.getByTestId("web-service-build-missing");
        await missing.waitFor();
        await page.waitForTimeout(500);
        const head = flat(await detail.locator(".summary").innerText());
        check(`${who} ${size}：构建详情最上面写没构建成功、停在哪一步、谁什么时候、旧版照常`, /版没构建成功/.test(head) && /停在“构建”/.test(head) && /提交 · /.test(head) && /用了/.test(head), head);
        const open = detail.locator('.toggle[aria-expanded="true"]');
        check(`${who} ${size}：没过的那一步自动展开`, (await open.count()) === 1 && /构建/.test(await open.innerText()), String(await open.count()));
        check(`${who} ${size}：没做的步骤写“没做”`, (await detail.locator(".note", { hasText: "没做" }).count()) >= 1, "");
        const text = flat(await missing.innerText());
        check(`${who} ${size}：列出缺的包、要的版本、可用的版本和它在哪`, text.includes(pkg) && text.includes(`要 ${wanted}`) && text.includes(`${have} · 基础库`), text);
        check(`${who} ${size}：谁都能下载缺失清单`, (await missing.getByTestId("web-service-build-missing-download").count()) === 1, text);
        if (java) check(`${who} ${size}：普通账号的第二条路是“请管理员补齐”，按钮是“复制清单”`, /请管理员补齐/.test(text) && (await missing.getByTestId("web-service-build-missing-copy").count()) === 1 && (await missing.getByTestId("web-service-build-missing-go-fill").count()) === 0, text);
        else check(`${who} ${size}：管理员的第二条路是“补齐”，按钮是“去补齐依赖”`, /一定要原来的版本：补齐/.test(text) && (await missing.getByTestId("web-service-build-missing-go-fill").count()) === 1, text);
        check(`${who} ${size}：主按钮“让 Agent 改用…”`, (await missing.getByTestId("web-service-build-missing-ask").count()) === 1, text);
        await fits(page, `${who} ${size}`);
        await detail.locator(".scroll").evaluate((el) => { el.scrollTop = 0; });
        await shot(page, `${who}-${size}-build`, detail);
        await missing.locator(".next").scrollIntoViewIfNeeded();
        await page.waitForTimeout(300);
        await shot(page, `${who}-${size}-build-next`);
        if (size === "phone") {
          const tall = await missing.locator(".path-acts button").evaluateAll((els) => els.map((el) => Math.round(el.getBoundingClientRect().height)));
          check(`${who} phone：两条路的按钮都是 44 高`, tall.length > 0 && tall.every((h) => h >= 44), JSON.stringify(tall));
        }

        if (size === "desktop") {
          // The list of misses, as the fill reads it, with this machine's CPU and, of Python, which one.
          const [download] = await Promise.all([page.waitForEvent("download"), missing.getByTestId("web-service-build-missing-download").click()]);
          const saved = path.join(env.out, `${who}-${download.suggestedFilename()}`);
          await download.saveAs(saved);
          const list = fs.readFileSync(saved, "utf8");
          const line = java ? /\nmaven\t\/maven\/org\/apache\/commons\/commons-lang3\/3\.17\.0\/commons-lang3-3\.17\.0\.(pom|jar)\tabsent\n/ : /\npypi\tfastapi==0\.115\.0\tno-match\n/;
          check(`${who}：下载的缺失清单是“补齐…”认的格式，带这台的 CPU${java ? "" : " 和 Python"}`, list.startsWith("# pogo-web-deps missing list: what build ") && /\n# platform: linux\/(amd64|arm64)\n/.test(list) && (java ? !list.includes("# python:") : /\n# python: 3\.\d+\n/.test(list)) && line.test(list), list.slice(0, 600));

          // What the Agent is asked goes into the input box, after what is there, unsent.
          await missing.getByTestId("web-service-build-missing-take").first().click();
          await page.waitForTimeout(300);
          const one = await composerText(page);
          check(`${who}：点一个可用的版本，把“改用 ${have}”放进输入框`, one.includes(`改用 ${have}`), one);
          await missing.getByTestId("web-service-build-missing-ask").click();
          await page.waitForTimeout(300);
          const all = await composerText(page);
          check(`${who}：“让 Agent 改用…”把话写好放进输入框，没有发出去`, all.startsWith(one) && all.includes(`版缺依赖没构建成功。把 ${pkg} 改用 ${have}，改完再提交。`) && (await page.locator('[data-testid="composer-input"]').count()) > 0, all);
          await shot(page, `${who}-desktop-draft`);
        }
        if (java && size === "desktop") {
          await missing.getByTestId("web-service-build-missing-copy").click();
          const toast = page.getByText("已复制 1 个依赖，可以发给管理员");
          await toast.waitFor({ timeout: 5000 }).catch(() => {});
          check("bob：复制清单以后，轻提示说清复制了几个、发给谁", await toast.isVisible().catch(() => false), "");
          await page.waitForTimeout(400); // the toast comes in
          await shot(page, "bob-desktop-copied");
        }
        if (java && size === "phone") {
          // On a phone the panel covers the conversation: it steps aside so that the input box shows.
          await missing.getByTestId("web-service-build-missing-ask").click();
          await page.waitForTimeout(700);
          const all = await composerText(page);
          check("bob phone：“让 Agent 改用…”以后面板让开，输入框里是写好的话", await page.locator('[data-testid="composer-input"]').first().isVisible() && all.includes(`改用 ${have}`), all);
          await shot(page, "bob-phone-draft");
        }
        if (!java && size === "desktop") {
          await missing.getByTestId("web-service-build-missing-go-fill").click();
          await page.waitForURL((url) => url.pathname === "/manage/settings");
          const card = page.getByTestId("ws-admin-fill");
          await card.waitFor();
          await page.waitForFunction(() => document.activeElement?.closest('[data-testid="ws-admin-fill"]'));
          await page.waitForTimeout(700); // the scroll, and the ring in full
          check("去补齐依赖：到设置页，焦点在“补齐依赖”卡片上", await card.evaluate((el) => el.getBoundingClientRect().top < window.innerHeight), "");
          await shot(page, "admin-desktop-fill-card");
        }
        await page.context().close();
      }
    }
  } finally {
    await browser.close();
  }
  process.exit(failed ? 1 : 0);
}

main().catch((error) => { console.error(error); process.exit(1); });
