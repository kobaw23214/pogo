// Called by web-service-usage.py. The live usage curves of a standing service
// and of a conversation's website, both on their 资源 tab, as a person
// sees and uses them: readings arriving, pointing, the keyboard, the table,
// the time range, the dark skin and a phone's width.
const assert = require("node:assert/strict");
const { readFileSync } = require("node:fs");
const path = require("node:path");
const { findPlaywright } = require("./lib.cjs");
const env = JSON.parse(readFileSync(0, "utf8"));
const origin = new URL(env.origin);
assert.equal(origin.hostname, "127.0.0.1");
assert(!["19770", "19771"].includes(origin.port));
const delay = ms => new Promise(resolve => setTimeout(resolve, ms));
const shot = (page, name) => page.screenshot({ path: path.join(env.shots, name + ".png") });
const checks = [];
const pass = (what, ok, detail = "") => { checks.push({ what, ok: !!ok, detail }); console.log((ok ? "PASS " : "FAIL ") + what + (detail ? " — " + detail : "")); };

async function charts(page, where) {
  const monitor = page.getByTestId("web-service-usage");
  await monitor.waitFor();
  await page.getByTestId("web-service-usage-cpu").waitFor({ timeout: 90000 });
  const heads = await monitor.locator(".chart .head").allInnerTexts();
  pass(`${where}: three charts with a reading in each head`, heads.length === 3 && heads.every(text => /\d/.test(text)), heads.join(" | "));
  return monitor;
}

async function main() {
  const browser = await findPlaywright().chromium.launch();
  try {
    const ctx = await browser.newContext({ viewport: { width: 1450, height: 960 }, locale: "zh-CN" });
    assert((await ctx.request.get(new URL("/api/panels", origin).href, { headers: { Authorization: "Bearer " + env.token } })).ok());
    const page = await ctx.newPage();
    page.setDefaultTimeout(30000);
    const errors = [];
    page.on("console", message => { if (message.type() === "error") errors.push(message.text()); });
    page.on("pageerror", error => errors.push(String(error)));
    await page.goto(new URL("/a/" + env.agent + "?c=" + env.session, origin).href);
    await page.evaluate(token => sessionStorage.setItem("pogo-token", token), env.token);
    await page.reload();
    await page.getByTestId("web-services-open").click();

    // A standing service: its 资源 tab, between 文件 and 配置.
    await page.locator(`[data-testid="web-service-row"][data-key="unit:${env.unit}"] button.main`).click();
    await page.getByRole("tab", { name: "资源" }).click();
    const monitor = await charts(page, "standing service");
    pass("standing service: the window says the last 15 minutes", (await monitor.locator(".caption").innerText()).includes("最近 15 分钟"));
    // Readings keep coming while it is shown: a few requests to the service in between.
    const before = await monitor.locator(".chart").first().locator("path.line").getAttribute("d");
    for (let i = 0; i < 16; i++) { await fetch(env.unitAddress.replace(/\/$/, "") + "/").catch(() => {}); await delay(1000); }
    const after = await monitor.locator(".chart").first().locator("path.line").getAttribute("d");
    pass("standing service: the curve grows while it is shown", (after || "").length > (before || "").length, `${(before || "").length} → ${(after || "").length} path characters`);
    await shot(page, "unit-resources");

    // Pointing at a moment shows that reading in all three heads.
    const plot = page.getByTestId("web-service-usage-memory").locator(".plot");
    const box = await plot.boundingBox();
    await page.mouse.move(box.x + box.width * 0.5, box.y + box.height * 0.4);
    await delay(200);
    pass("pointing: the caption names the moment", (await monitor.locator(".caption").innerText()).includes("的读数"), await monitor.locator(".caption").innerText());
    pass("pointing: a hairline and a ringed dot in every chart", (await monitor.locator("line.cross").count()) === 3 && (await monitor.locator("circle.dot").count()) === 3);
    await shot(page, "unit-pointing");
    await page.mouse.move(5, 5);
    await delay(200);
    pass("pointing away: back to now", (await monitor.locator(".caption").innerText()).includes("最近"));

    // The keyboard: a chart takes focus, arrows step through the readings and are read out.
    await page.getByTestId("web-service-usage-cpu").locator(".plot").focus();
    await page.keyboard.press("ArrowLeft");
    await page.keyboard.press("ArrowLeft");
    const said = await monitor.locator("[aria-live]").innerText();
    pass("keyboard: arrows step back and the reading is announced", /CPU .*内存 .*线程数 /.test(said), said);
    const ring = await page.getByTestId("web-service-usage-cpu").locator(".plot").evaluate(node => getComputedStyle(node).outlineStyle);
    pass("keyboard: the focused chart shows a ring", ring === "solid", ring);
    await shot(page, "unit-keyboard");
    await page.keyboard.press("Escape");
    pass("keyboard: Esc goes back to now", (await monitor.locator(".caption").innerText()).includes("最近"));

    // The same readings as a table, and another window.
    await page.getByTestId("web-service-usage-table-toggle").click();
    const rows = await page.getByTestId("web-service-usage-table").locator("tbody tr").count();
    pass("table: the readings are there without the chart", rows >= 3, `${rows} rows`);
    await shot(page, "unit-table");
    await page.getByTestId("web-service-usage-table-toggle").click();
    await page.getByRole("button", { name: "5 分钟", exact: true }).click();
    pass("range: 5 minutes is chosen", (await page.getByRole("button", { name: "5 分钟", exact: true }).getAttribute("aria-pressed")) === "true" && (await monitor.locator(".caption").innerText()).includes("5 分钟"));
    await page.getByRole("button", { name: "15 分钟", exact: true }).click();

    // A conversation's website: its 资源 tab.
    await page.getByTestId("web-service-back").click();
    await page.locator(`[data-testid="web-service-row"][data-key="site:${env.site}"] button.main`).click();
    await page.getByRole("tab", { name: "资源" }).click();
    const site = await charts(page, "conversation's website");
    await delay(6000);
    pass("conversation's website: the settings are still under the curves", await page.getByText("启动等待").isVisible());
    await shot(page, "site-resources");
    await page.emulateMedia({ colorScheme: "dark" });
    await delay(300);
    await shot(page, "site-dark");
    await page.emulateMedia({ colorScheme: "light" });
    await page.setViewportSize({ width: 390, height: 844 });
    await delay(500);
    const wide = await site.evaluate(node => ({ width: node.scrollWidth, room: node.clientWidth, page: document.documentElement.scrollWidth }));
    pass("phone width: nothing wider than the panel", wide.width <= wide.room + 1 && wide.page <= 391, JSON.stringify(wide));
    await shot(page, "site-phone");
    pass("no errors in the console", errors.length === 0, errors.slice(0, 3).join(" | "));
  } finally {
    await browser.close();
  }
  const failed = checks.filter(check => !check.ok);
  console.log(`${checks.length} checks, ${failed.length} failed`);
  process.exitCode = failed.length ? 1 : 0;
}
main().catch(error => { console.error(error.stack || error.message); process.exitCode = 1; });
