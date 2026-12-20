// A write that replaces a whole file, watched as the page draws it (11-28: the
// IOC conversation's Agent, with no edit tool, rewrote a 397-line app.py three
// times to change three places, and the page scrolled every line past as new).
// Usage: node rewrite-shots.cjs <port-base> <workdir> [--out dir]
// Sends "演示改写整个文件" and "演示改写写坏了" to the scripted model of an
// instance started with up.sh, and saves what the step looks like while the
// write arrives and once it is written, with what the page said at each.
const fs = require("fs");
const path = require("path");
const lib = require("./lib.cjs");

const args = lib.parseArgs(process.argv.slice(2), {});
const [base, work] = args._;
if (!base || !work) { console.error("usage: node rewrite-shots.cjs <port-base> <workdir> [--out dir]"); process.exit(1); }
const out = path.resolve(args.out || path.join(work, "shots", "rewrite"));
fs.mkdirSync(out, { recursive: true });

const box = "main [data-testid=live-file-diff][data-rewrite]";

async function state(page) {
  return page.evaluate((selector) => {
    const all = [...document.querySelectorAll(selector)];
    const el = all[all.length - 1];
    if (!el) return null;
    const rows = [...el.querySelectorAll(".rows .row")];
    return {
      note: el.querySelector("[data-testid=live-file-note]")?.textContent?.trim() || "",
      stat: el.querySelector(".stat")?.textContent?.replace(/\s+/g, " ").trim() || "",
      progress: el.querySelector(".progress-fill")?.getAttribute("style") || "",
      rows: rows.length,
      kinds: rows.map((row) => row.className.replace("row", "").trim()).join(","),
      first: rows[0]?.textContent || "",
      empty: el.querySelector("[data-testid=live-file-empty]")?.textContent || "",
    };
  }, box);
}

// How many row elements the box makes or drops in a second while it arrives: a
// box that redraws every row each frame is what "一直在刷" looked like.
async function churn(page) {
  return page.evaluate((selector) => new Promise((resolve) => {
    const all = [...document.querySelectorAll(selector)];
    const rows = all[all.length - 1]?.querySelector(".rows");
    if (!rows) return resolve(-1);
    let n = 0;
    const seen = new MutationObserver((list) => { for (const m of list) n += m.addedNodes.length + m.removedNodes.length + (m.type === "characterData" ? 1 : 0); });
    seen.observe(rows, { childList: true, subtree: true, characterData: true });
    setTimeout(() => { seen.disconnect(); resolve(n); }, 1000);
  }), box);
}

// The answers on the page so far: a scenario is over when there is one more.
const answers = (page) => page.evaluate(() => (document.querySelector("main")?.innerText.match(/改好了/g) || []).length);

async function scenario(page, inst, phrase, name) {
  await lib.openChat(page, inst);
  await lib.newSession(page);
  // The new conversation, empty, before anything is sent: no answer on the page yet.
  for (const end = Date.now() + 8000; Date.now() < end && (await answers(page)) > 0;) await page.waitForTimeout(200);
  const before = await answers(page);
  await lib.send(page, phrase);
  const report = { phrase };
  const end = Date.now() + 90000;
  // While it arrives: the rewrite of the 302-line file the first step put there, some way in.
  const far = phrase.includes("写坏了") ? 300 : 150;
  while (Date.now() < end) {
    const now = await state(page).catch(() => null);
    const reached = Number(((now?.note || "").match(/第 (\d+) 行/) || [])[1] || 0);
    if (now && (/原文件共 302 行/.test(now.note) && reached >= far || /差别很大/.test(now.note))) break;
    await page.waitForTimeout(100);
  }
  report.arriving = await state(page);
  report.churnPerSecond = await churn(page);
  await page.locator(box).last().scrollIntoViewIfNeeded().catch(() => {});
  await page.screenshot({ path: path.join(out, `${name}-arriving.png`) });
  const done = Date.now() + 60000;
  while (Date.now() < done && (await answers(page)) <= before) await page.waitForTimeout(200);
  await page.waitForTimeout(800);
  // The finished work folds away; open it to see the step as it was left.
  await page.locator("main button[aria-expanded=false]").filter({ hasText: /已工作|已完成/ }).last().click().catch(() => {});
  await page.waitForTimeout(600);
  report.written = await state(page);
  await page.locator(box).last().scrollIntoViewIfNeeded().catch(() => {});
  await page.screenshot({ path: path.join(out, `${name}-written.png`) });
  return report;
}

(async () => {
  const inst = lib.instance(base, work);
  const { browser, page } = await lib.open(inst, { viewport: "1280x900" });
  try {
    const reports = [];
    reports.push(await scenario(page, inst, "演示改写整个文件", "three-places"));
    reports.push(await scenario(page, inst, "演示改写写坏了", "garbled"));
    fs.writeFileSync(path.join(out, "report.json"), JSON.stringify(reports, null, 2));
    console.log(JSON.stringify(reports, null, 2));
  } finally {
    await browser.close();
  }
})().catch((err) => { console.error(err); process.exit(1); });
