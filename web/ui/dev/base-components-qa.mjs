// Drives the base components (dev/base-components.html) in a real browser:
// the things a string render cannot show — timing, focus, the keyboard, motion.
//
//   node dev/base-components-qa.mjs <page-url> [screenshot-folder] [theme]
//
//   <page-url>  http://127.0.0.1:5173/dev/base-components.html with the dev
//               server, or wherever the built page is served.
//   PLAYWRIGHT  path to playwright's index.mjs when it is not in
//               pogo/browser-runtime/node_modules (a worktree has none).
//
// Sample copy only; no server, model or session is involved.
import assert from "node:assert/strict";
import fs from "node:fs/promises";
import path from "node:path";

const { chromium } = await import(process.env.PLAYWRIGHT || "../../../browser-runtime/node_modules/playwright/index.mjs");
const pageUrl = process.argv[2];
const output = process.argv[3] ? path.resolve(process.argv[3]) : null;
const theme = process.argv[4] || "paper";
assert.ok(pageUrl, "usage: node dev/base-components-qa.mjs <page-url> [screenshot-folder] [theme]");
if (output) await fs.mkdir(output, { recursive: true });

const results = [];
const check = (name, value, detail = "") => {
  results.push({ name, passed: !!value });
  console.log(`${value ? "PASS" : "FAIL"} ${name}${detail ? `  (${detail})` : ""}`);
};
const browser = await chromium.launch({ headless: true });

async function open(reducedMotion = "no-preference") {
  const context = await browser.newContext({ viewport: { width: 1440, height: 900 }, locale: "zh-CN", reducedMotion });
  const page = await context.newPage();
  const errors = [];
  page.on("pageerror", (error) => errors.push(error.message));
  page.on("console", (message) => message.type() === "error" && errors.push(message.text()));
  await page.goto(`${pageUrl}?theme=${theme}`, { waitUntil: "load" });
  await page.waitForSelector("[data-section='buttons']");
  return { context, page, errors };
}
const shot = async (page, name, options = {}) => {
  if (output) await page.screenshot({ path: path.join(output, `${name}-${theme}.png`), ...options });
};
const tipState = (page) =>
  page.evaluate(() => {
    const tip = document.getElementById("pg-tip");
    return { open: !!tip?.classList.contains("is-open"), text: tip?.textContent ?? "" };
  });
const focused = (page) =>
  page.evaluate(() => {
    const element = document.activeElement;
    return { testid: element?.getAttribute("data-testid") ?? "", role: element?.getAttribute("role") ?? "", text: element?.textContent?.trim().replace(/\s+/g, " ") ?? "", label: element?.getAttribute("aria-label") ?? "" };
  });

// ── 1. everything, as drawn ────────────────────────────────────────────────
{
  const { context, page, errors } = await open();
  await shot(page, "gallery", { fullPage: true });
  check("the page loads without errors", errors.length === 0, errors.join(" | "));
  await context.close();
}

// ── 2. tooltips ────────────────────────────────────────────────────────────
{
  const { context, page } = await open();
  const copy = page.locator("[data-section='icon-buttons'] .pg-iconbtn").nth(0);
  const edit = page.locator("[data-section='icon-buttons'] .pg-iconbtn").nth(1);
  const retry = page.locator("[data-section='icon-buttons'] .pg-iconbtn").nth(2);
  check("an icon-only button is named for screen readers", (await copy.getAttribute("aria-label")) === "复制");
  const box = await copy.boundingBox();
  check("an icon-only button is at least 28 square", box.width >= 28 && box.height >= 28, `${box.width}×${box.height}`);

  await copy.hover();
  await page.waitForTimeout(350);
  check("no tip after 350ms of hovering", !(await tipState(page)).open);
  await page.waitForTimeout(300);
  let tip = await tipState(page);
  check("the tip is up after half a second", tip.open && tip.text === "复制", JSON.stringify(tip));
  await shot(page, "tooltip", { clip: { x: 150, y: 250, width: 700, height: 160 } });

  await edit.hover();
  await page.waitForTimeout(60);
  tip = await tipState(page);
  check("the neighbour's tip opens at once", tip.open && tip.text === "编辑后重发", JSON.stringify(tip));

  await retry.hover();
  await page.waitForTimeout(60);
  tip = await tipState(page);
  check("a shortcut is shown after the name", tip.open && tip.text === "重新回答⌘R", JSON.stringify(tip));
  check("the shortcut is a key cap", (await page.locator("#pg-tip kbd").count()) === 1);

  await page.keyboard.press("Escape");
  check("Escape closes the tip", !(await tipState(page)).open);

  await page.mouse.move(5, 5);
  await page.waitForTimeout(400);
  await copy.focus();
  await page.keyboard.press("Tab");
  await page.waitForTimeout(40);
  tip = await tipState(page);
  check("keyboard focus opens the tip with no wait", tip.open && tip.text === "编辑后重发", JSON.stringify(tip));

  const path_ = page.locator(".truncated");
  await path_.hover();
  await page.waitForTimeout(650);
  tip = await tipState(page);
  check("a truncated line shows all of itself", tip.open && tip.text.endsWith("PgIconButton.vue"));
  check("text that already has a name is not renamed by its tip", (await path_.getAttribute("aria-label")) === null);
  await context.close();
}

// ── 3. the menu, by keyboard ───────────────────────────────────────────────
{
  const { context, page } = await open();
  const trigger = page.getByTestId("menu-ask");
  await trigger.focus();
  check("the trigger says it opens a menu", (await trigger.getAttribute("aria-haspopup")) === "menu" && (await trigger.getAttribute("aria-expanded")) === "false");
  await page.keyboard.press("ArrowDown");
  await page.waitForSelector(".pg-menu");
  await page.waitForTimeout(60);
  let at = await focused(page);
  check("it opens with focus on the current row", at.role === "menuitemradio" && at.text.startsWith("只问命令"), JSON.stringify(at));
  check("the trigger says the menu is open", (await trigger.getAttribute("aria-expanded")) === "true");
  await page.waitForTimeout(200);
  await shot(page, "menu-two-line", { clip: { x: 150, y: 420, width: 520, height: 320 } });
  await page.keyboard.press("ArrowDown");
  at = await focused(page);
  check("the down arrow moves to the next row", at.text.startsWith("不用问"), at.text);
  await page.keyboard.press("ArrowDown");
  at = await focused(page);
  check("and wraps to the first", at.text.startsWith("每步都问"), at.text);
  await page.keyboard.press("End");
  at = await focused(page);
  check("End jumps to the last row", at.text.startsWith("不用问"), at.text);
  await page.keyboard.press("Home");
  await page.keyboard.press("Enter");
  await page.waitForTimeout(250);
  check("Enter chooses and closes", (await page.locator(".pg-menu").count()) === 0 && (await trigger.textContent()).includes("每步都问"));
  at = await focused(page);
  check("focus is back on the trigger after choosing", at.testid === "menu-ask", JSON.stringify(at));

  await page.keyboard.press("ArrowUp");
  await page.waitForSelector(".pg-menu");
  await page.waitForTimeout(60);
  at = await focused(page);
  check("it reopens on the row just chosen", at.text.startsWith("每步都问"), at.text);
  await page.keyboard.press("Escape");
  await page.waitForTimeout(250);
  at = await focused(page);
  check("Escape closes and returns focus", (await page.locator(".pg-menu").count()) === 0 && at.testid === "menu-ask", JSON.stringify(at));

  const session = page.getByTestId("menu-session");
  await session.focus();
  await page.keyboard.press("Enter");
  await page.waitForSelector(".pg-menu");
  await page.waitForTimeout(60);
  at = await focused(page);
  check("a menu of actions opens on its first row", at.role === "menuitem" && at.text === "置顶", JSON.stringify(at));
  check("it is named", (await page.locator(".pg-menu").getAttribute("aria-label")) === "会话的更多操作");
  await page.keyboard.press("End");
  at = await focused(page);
  check("End lands on the last usable row, a destructive one in red", at.text === "删除");
  await page.keyboard.press("ArrowUp");
  at = await focused(page);
  check("the arrows step over a disabled row", at.text === "导出为 Markdown", at.text);
  // Playwright has no key named for a Chinese character; an IME commits one
  // as a keydown carrying it, which is what the menu listens for.
  await page.evaluate(() => document.activeElement.dispatchEvent(new KeyboardEvent("keydown", { key: "重", bubbles: true })));
  at = await focused(page);
  check("a letter jumps to the row that starts with it", at.text === "重命名", at.text);
  await page.waitForTimeout(200);
  await shot(page, "menu-actions", { clip: { x: 560, y: 420, width: 520, height: 300 } });
  await page.mouse.click(1300, 800);
  await page.waitForTimeout(250);
  check("a click elsewhere closes it", (await page.locator(".pg-menu").count()) === 0);

  await session.focus();
  await page.keyboard.press("Enter");
  await page.waitForSelector(".pg-menu");
  await page.keyboard.press("Tab");
  await page.waitForTimeout(250);
  check("Tab closes it", (await page.locator(".pg-menu").count()) === 0);
  await context.close();
}

// ── 4. segmented and tabs, by keyboard ─────────────────────────────────────
{
  const { context, page } = await open();
  const group = page.locator("[role='radiogroup']").first();
  await group.locator("[role='radio']").first().focus();
  await page.keyboard.press("ArrowRight");
  check("the right arrow moves the choice", (await group.locator("[aria-checked='true']").textContent()).trim() === "已发布");
  await page.keyboard.press("ArrowLeft");
  await page.keyboard.press("ArrowLeft");
  check("and wraps", (await group.locator("[aria-checked='true']").textContent()).trim() === "草稿");
  check("only the chosen segment is in the tab order", (await group.locator("[tabindex='0']").count()) === 1);
  await page.keyboard.press("Tab");
  let at = await focused(page);
  check("Tab leaves the group in one step", at.role === "radio" && at.label === "卡片视图", JSON.stringify(at));

  const tabs = page.locator("[role='tablist']");
  await tabs.locator("[role='tab']").first().focus();
  await page.keyboard.press("ArrowRight");
  check("the right arrow shows the next tab", (await tabs.locator("[aria-selected='true']").textContent()).trim().startsWith("模型"));
  check("the panel belongs to the selected tab", (await page.locator("[role='tabpanel']").getAttribute("aria-labelledby")) === "demo-tab-models");
  await page.keyboard.press("End");
  check("End jumps to the last tab", (await tabs.locator("[aria-selected='true']").textContent()).trim() === "配置文件");
  const before = await tabs.locator("[role='tab']").nth(2).boundingBox();
  await page.keyboard.press("Home");
  const after = await tabs.locator("[role='tab']").nth(2).boundingBox();
  check("choosing a tab does not shift the others", Math.abs(before.x - after.x) < 0.5, `${before.x} → ${after.x}`);
  await context.close();
}

// ── 5. toast ───────────────────────────────────────────────────────────────
{
  const { context, page } = await open();
  await page.getByTestId("toast-plain").click();
  await page.waitForSelector(".pg-toast");
  await page.waitForTimeout(260);
  const box = await page.locator(".pg-toast").boundingBox();
  check("a toast sits at the bottom centre", Math.abs(box.x + box.width / 2 - 720) < 2 && box.y > 800, `${Math.round(box.x + box.width / 2)}, ${Math.round(box.y)}`);
  check("it is 36 high", Math.round(box.height) === 36, String(box.height));
  await page.getByTestId("toast-action").click();
  await page.waitForTimeout(260);
  check("the next one replaces it", (await page.locator(".pg-toast").count()) === 1 && (await page.locator(".pg-toast").textContent()).includes("会话已删除"));
  await shot(page, "toast", { clip: { x: 420, y: 780, width: 600, height: 120 } });
  await page.locator(".pg-toast").hover();
  await page.waitForTimeout(4600);
  check("it stays while the pointer is on it", (await page.locator(".pg-toast").count()) === 1);
  await page.mouse.move(10, 10);
  await page.waitForTimeout(4400);
  check("and goes four seconds after the pointer leaves", (await page.locator(".pg-toast").count()) === 0);
  await page.getByTestId("toast-action").click();
  await page.locator(".pg-toast__action").click();
  await page.waitForTimeout(260);
  check("its action runs and closes it", (await page.locator(".pg-toast").textContent()).includes("已恢复"));
  await page.getByTestId("toast-error").click();
  await page.waitForTimeout(100);
  check("an error is announced at once", (await page.locator(".pg-toast-host").getAttribute("role")) === "alert");
  await context.close();
}

// ── 6. a loading button keeps focus ────────────────────────────────────────
{
  const { context, page } = await open();
  const save = page.getByTestId("save");
  await save.focus();
  await page.keyboard.press("Enter");
  await page.waitForTimeout(120);
  check("a loading button says it is busy", (await save.getAttribute("aria-busy")) === "true" && (await save.textContent()).includes("正在保存"));
  check("and keeps keyboard focus", (await focused(page)).testid === "save");
  await page.keyboard.press("Enter");
  await page.waitForTimeout(1900);
  check("a second press while loading does nothing", (await page.locator(".pg-toast").count()) === 1 && (await save.getAttribute("aria-busy")) === null);
  await context.close();
}

// ── 7. every stop has the one ring ─────────────────────────────────────────
{
  const { context, page } = await open();
  await page.locator("body").click({ position: { x: 5, y: 5 } });
  const seen = [];
  const bad = [];
  for (let step = 0; step < 80; step++) {
    await page.keyboard.press("Tab");
    const stop = await page.evaluate(() => {
      const element = document.activeElement;
      if (!element || element === document.body) return null;
      const style = getComputedStyle(element);
      // Element draws a control's ring on the visible sibling of its hidden input.
      const proxy = element.matches(".el-switch__input") ? element.parentElement.querySelector(".el-switch__core")
        : element.matches(".el-checkbox__original, .el-radio__original") ? element.nextElementSibling
        : element.matches(".el-radio-button__original-radio") ? element.nextElementSibling
        : element.matches(".el-input__inner") ? element.closest(".el-input__wrapper")
        : element.matches(".el-select__input") ? element.closest(".el-select__wrapper")
        : element;
      const drawn = getComputedStyle(proxy);
      const rect = proxy.getBoundingClientRect();
      // What has to be visible is what carries the ring; the native input
      // under an Element control is transparent by design.
      const seenStyle = proxy === element ? style : drawn;
      const field = element.matches("input:not([type='checkbox'], [type='radio']), textarea, select");
      return {
        name: (element.getAttribute("aria-label") || element.textContent || element.getAttribute("placeholder") || element.tagName).trim().replace(/\s+/g, " ").slice(0, 24),
        outline: `${drawn.outlineStyle} ${drawn.outlineWidth} ${drawn.outlineColor}`,
        ring: drawn.outlineStyle !== "none" && parseFloat(drawn.outlineWidth) >= 2,
        glow: drawn.boxShadow !== "none",
        field,
        visible: rect.width > 0 && rect.height > 0 && seenStyle.visibility !== "hidden" && Number(seenStyle.opacity) > 0,
        key: `${element.tagName}:${element.id}:${rect.x}:${rect.y}`,
      };
    });
    if (!stop) continue;
    if (seen.includes(stop.key)) break;
    seen.push(stop.key);
    if (!stop.visible) bad.push(`${stop.name}: focus on something invisible`);
    else if (!(stop.ring || (stop.field && stop.glow))) bad.push(`${stop.name}: ${stop.outline}`);
  }
  check(`all ${seen.length} tab stops show the focus ring`, seen.length > 30 && bad.length === 0, bad.join(" | "));
  const accent = await page.evaluate(() => getComputedStyle(document.documentElement).getPropertyValue("--el-color-primary").trim());
  await page.getByTestId("menu-ask").focus();
  await page.keyboard.press("Shift+Tab");
  await page.keyboard.press("Tab");
  const ring = await page.evaluate(() => {
    const style = getComputedStyle(document.activeElement);
    return { width: style.outlineWidth, offset: style.outlineOffset, color: style.outlineColor };
  });
  const rgb = (hex) => `rgb(${parseInt(hex.slice(1, 3), 16)}, ${parseInt(hex.slice(3, 5), 16)}, ${parseInt(hex.slice(5, 7), 16)})`;
  check("the ring is 2px of the accent, 2px off", ring.width === "2px" && ring.offset === "2px" && ring.color === rgb(accent), JSON.stringify(ring));
  await shot(page, "focus-ring", { clip: { x: 150, y: 420, width: 700, height: 120 } });
  await page.getByTestId("menu-ask").click();
  const clicked = await page.evaluate(() => getComputedStyle(document.querySelector("[data-testid='menu-ask']")).outlineStyle);
  check("a mouse click leaves no ring behind", clicked === "none", clicked);
  await context.close();
}

// ── 8. Element Plus moves the same way ─────────────────────────────────────
{
  const { context, page } = await open();
  const durations = await page.evaluate(() => {
    const style = getComputedStyle(document.documentElement);
    const probe = document.createElement("div");
    probe.style.transition = "opacity var(--el-transition-duration), color var(--el-transition-duration-fast)";
    document.body.appendChild(probe);
    const resolved = getComputedStyle(probe).transitionDuration;
    probe.remove();
    return { resolved, ease: style.getPropertyValue("--pg-ease").trim() };
  });
  check("Element's durations are 180ms and 120ms, not 300 and 200", durations.resolved === "0.18s, 0.12s", durations.resolved);
  await page.getByTestId("el-dropdown").click();
  await page.waitForSelector(".el-dropdown__popper[aria-hidden='false'], .el-dropdown-menu");
  await page.waitForTimeout(300);
  const dropdown = await page.evaluate(() => {
    const popper = document.querySelector(".el-dropdown__popper");
    const item = popper.querySelector(".el-dropdown-menu__item");
    const arrow = popper.querySelector(".el-popper__arrow");
    return { origin: getComputedStyle(popper).transformOrigin, radius: getComputedStyle(popper).borderRadius, row: item.getBoundingClientRect().height, arrow: arrow ? getComputedStyle(arrow).display : "none" };
  });
  check("an Element dropdown is drawn as a menu: radius 12, rows of 36, no arrow", dropdown.radius === "12px" && dropdown.row === 36 && dropdown.arrow === "none", JSON.stringify(dropdown));
  await shot(page, "el-dropdown", { clip: { x: 500, y: 0, width: 600, height: 900 } });
  await page.keyboard.press("Escape");
  await page.getByTestId("el-dialog").click();
  await page.waitForSelector(".el-dialog");
  const during = await page.evaluate(() => {
    const wrapper = document.querySelector(".el-overlay-dialog");
    const style = getComputedStyle(wrapper);
    return { name: style.animationName, duration: style.animationDuration };
  });
  check("a dialog arrives by growing in place over 180ms", during.name === "pg-dialog-in" && during.duration === "0.18s", JSON.stringify(during));
  await page.waitForTimeout(300);
  const radius = await page.evaluate(() => getComputedStyle(document.querySelector(".el-dialog")).borderRadius);
  check("a dialog has the bubble radius", radius === "16px", radius);
  await shot(page, "el-dialog");
  await context.close();
}

// ── 9. reduced motion ──────────────────────────────────────────────────────
{
  const { context, page } = await open("reduce");
  const still = await page.evaluate(() => {
    const dot = document.querySelector(".pg-dot");
    const style = getComputedStyle(dot);
    const probe = document.createElement("div");
    probe.style.transition = "opacity var(--pg-dur-fast), color var(--pg-dur-mid), fill var(--pg-dur-slow)";
    document.body.appendChild(probe);
    const durations = getComputedStyle(probe).transitionDuration;
    probe.remove();
    return {
      duration: style.animationDuration,
      count: style.animationIterationCount,
      opacity: style.opacity,
      running: dot.getAnimations().filter((animation) => animation.playState === "running").length,
      durations,
    };
  });
  await page.waitForTimeout(100);
  const settled = await page.evaluate(() => {
    const dot = document.querySelector(".pg-dot");
    return { opacity: getComputedStyle(dot).opacity, transform: getComputedStyle(dot).transform, running: dot.getAnimations().filter((animation) => animation.playState === "running").length };
  });
  check("with reduced motion the breathing dot is a still, solid dot", settled.opacity === "1" && settled.running === 0 && (settled.transform === "none" || settled.transform === "matrix(1, 0, 0, 1, 0, 0)"), JSON.stringify({ still, settled }));
  check("and the three durations are one", still.durations === "0.12s, 0.12s, 0.12s", still.durations);
  await page.getByTestId("menu-ask").click();
  await page.waitForSelector(".pg-menu");
  const moving = await page.evaluate(() => getComputedStyle(document.querySelector(".pg-menu")).transitionProperty);
  check("a menu fades but does not scale", moving.includes("opacity") && !moving.includes("transform") && !moving.includes("all"), moving);
  await page.keyboard.press("Escape");
  await page.getByTestId("toast-plain").click();
  await page.waitForSelector(".pg-toast");
  const toastMoves = await page.evaluate(() => getComputedStyle(document.querySelector(".pg-toast")).transitionProperty);
  check("a toast fades but does not rise", !toastMoves.includes("transform") && !toastMoves.includes("all"), toastMoves);
  await page.getByTestId("el-dialog").click();
  await page.waitForSelector(".el-dialog");
  const dialog = await page.evaluate(() => {
    const style = getComputedStyle(document.querySelector(".el-overlay-dialog"));
    return { name: style.animationName, duration: style.animationDuration };
  });
  check("a dialog still fades, without growing", dialog.name === "pg-fade-in" && dialog.duration === "0.12s", JSON.stringify(dialog));
  await page.waitForTimeout(300);
  await shot(page, "reduced-motion", { fullPage: true });
  await context.close();
}

await browser.close();
const failed = results.filter((result) => !result.passed);
console.log(`\n${results.length - failed.length} of ${results.length} checks passed`);
process.exit(failed.length ? 1 : 0);
