// Board 21 in the trial instance: the + at the left end of the tool row and
// its menu by keyboard, files through the picker (ready, being prepared,
// refused), the dashed frame while files hover, a message whose files are
// going up, a failed upload coming back to the input, and what the sent
// bubble looks like. Two skins, two widths.
// usage: node pogo/scripts/trial/walks/attach.cjs <port base> <workdir> <out dir> [paper|graphite] [1440x900|390x844]
const fs = require("fs"), path = require("path"), zlib = require("zlib");
const [base, work, out, theme = "paper", viewport = "1440x900"] = process.argv.slice(2);
const lib = require(path.join(__dirname, "..", "lib.cjs"));
const inst = lib.instance(base, work);
fs.mkdirSync(out, { recursive: true });
const tag = `${theme}-${viewport}`;
const wide = Number(viewport.split("x")[0]) >= 768;
const results = [];
const check = (name, ok, detail = "") => { results.push({ name, ok, detail }); console.log(`${ok ? "ok  " : "FAIL"} ${name}${detail ? ` — ${detail}` : ""}`); };
const shot = (page, name) => page.screenshot({ path: path.join(out, `${name}-${tag}.png`) });
const active = (page) => page.evaluate(() => { const a = document.activeElement; return a ? `${a.tagName}|${a.getAttribute("data-testid") || a.className}|${(a.getAttribute("aria-label") || a.textContent || "").replace(/\s+/g, " ").trim().slice(0, 40)}` : ""; });

// A real PNG, big enough in pixels to be worth looking at: 64×64 of one colour.
function png(w = 64, h = 64) {
  const crc = (buf) => { let c, n, k, t = []; for (n = 0; n < 256; n++) { c = n; for (k = 0; k < 8; k++) c = c & 1 ? 0xedb88320 ^ (c >>> 1) : c >>> 1; t[n] = c >>> 0; } c = 0xffffffff; for (const b of buf) c = t[(c ^ b) & 0xff] ^ (c >>> 8); return (c ^ 0xffffffff) >>> 0; };
  const chunk = (type, data) => { const len = Buffer.alloc(4); len.writeUInt32BE(data.length); const body = Buffer.concat([Buffer.from(type), data]); const sum = Buffer.alloc(4); sum.writeUInt32BE(crc(body)); return Buffer.concat([len, body, sum]); };
  const head = Buffer.alloc(13); head.writeUInt32BE(w, 0); head.writeUInt32BE(h, 4); head[8] = 8; head[9] = 2;
  const row = Buffer.concat([Buffer.from([0]), Buffer.alloc(w * 3, 0xb4)]);
  const raw = Buffer.concat(Array.from({ length: h }, () => row));
  return Buffer.concat([Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]), chunk("IHDR", head), chunk("IDAT", zlib.deflateSync(raw)), chunk("IEND", Buffer.alloc(0))]);
}
const FILES = {
  report: { name: "report.pdf", mimeType: "application/pdf", buffer: Buffer.from("%PDF-1.4\n1 0 obj<</Type/Catalog>>endobj\ntrailer<</Root 1 0 R>>\n%%EOF\n") },
  shot: { name: "截图.png", mimeType: "image/png", buffer: png() },
  movie: { name: "录屏.xyz", mimeType: "application/octet-stream", buffer: Buffer.from("a kind of file the server does not take") },
};
const chips = (page) => page.locator("[data-testid=attach-chips] [data-testid=attach-chip]");
const chipTexts = (page) => chips(page).evaluateAll((els) => els.map((el) => `${el.getAttribute("data-status")}:${[...el.querySelectorAll(".name, .count, .state")].map((n) => n.textContent.trim()).join(" ")}`));

(async () => {
  const { browser, context, page } = await lib.open(inst, { theme, viewport });
  // Preparing a picture is held for a while when the script asks, to look at that state.
  await context.addInitScript(() => {
    const real = window.createImageBitmap.bind(window);
    window.createImageBitmap = async (...args) => { if (window.__slowPictures) await new Promise((r) => setTimeout(r, window.__slowPictures)); return real(...args); };
  });
  await lib.openChat(page, inst);
  if (wide) await lib.newSession(page);
  else {
    // The sidebar is a rail at this width; the shortcut starts a new conversation.
    await lib.composer(page).click().catch(() => {});
    await page.keyboard.press("Meta+Shift+O");
  }
  await page.waitForTimeout(900);
  const bar = page.locator(".input-bar").first();
  const add = page.locator("[data-testid=attach-add]");

  // ── the entry ──────────────────────────────────────────────────────────────
  check("the + is in the tool row", await add.isVisible());
  const order = await bar.evaluate((row) => [...row.querySelectorAll("button")].filter((b) => b.offsetParent).map((b) => b.getAttribute("data-testid") || b.className.split(" ")[0]).slice(0, 3));
  check("it is the row's first control", order[0] === "attach-add", order.join(", "));
  const boxes = await bar.evaluate((row) => { const r = row.getBoundingClientRect(); const a = row.querySelector("[data-testid=attach-add]").getBoundingClientRect(); return { rowLeft: r.left, rowH: r.height, addLeft: a.left, addW: a.width, addH: a.height, scrollW: row.scrollWidth, clientW: row.clientWidth }; });
  check("it is 32 square, at the row's left edge", boxes.addW === 32 && boxes.addH === 32 && Math.abs(boxes.addLeft - boxes.rowLeft) < 1, JSON.stringify(boxes));
  check("the row is one line and nothing sticks out of it", boxes.rowH <= 40 && boxes.scrollW <= boxes.clientW + 1, JSON.stringify(boxes));
  await shot(page, "rest");

  // Keyboard: from the input, Tab reaches the row at its first control; Enter opens the menu.
  await lib.composer(page).focus();
  let at = "";
  for (let i = 0; i < 6 && !at.includes("attach-add"); i++) { await page.keyboard.press("Tab"); at = await active(page); }
  check("Tab from the input reaches the + first", at.includes("attach-add"), at);
  const ring = await page.evaluate(() => getComputedStyle(document.activeElement).outlineStyle);
  check("the + shows its focus ring", ring === "solid", ring);
  await page.keyboard.press("Enter");
  await page.waitForTimeout(350);
  const first = await active(page);
  check("Enter opens the menu on its first row", /选择文件/.test(first), first);
  const menu = page.locator(".pg-menu[role=menu]");
  const menuText = (await menu.innerText().catch(() => "")).replace(/\s+/g, " ");
  check("the menu asks which, and says dropping and pasting work too", /选择文件 图片、PDF、Office、文本，可以多选 选择文件夹 整个文件夹，保留目录结构 也可以直接拖进输入框，或者粘贴/.test(menuText), menuText);
  await shot(page, "menu");
  await page.keyboard.press("ArrowDown");
  check("↓ moves to the folder row", /选择文件夹/.test(await active(page)), await active(page));
  await page.keyboard.press("Escape");
  await page.waitForTimeout(250);
  check("Esc closes it and focus is back on the +", (await active(page)).includes("attach-add") && !(await menu.isVisible().catch(() => false)), await active(page));

  // ── files through the picker ───────────────────────────────────────────────
  const input = page.locator(".input-bar input[type=file]").first();
  await page.evaluate(() => { window.__slowPictures = 2500; });
  await input.setInputFiles([FILES.report, FILES.shot, FILES.movie]);
  await page.waitForTimeout(500);
  let texts = await chipTexts(page);
  check("a file is ready at once, a picture is being prepared, a refused one says why", texts[0] === "ready:report.pdf" && texts[1] === "uploading:截图.png 处理中" && /^error:录屏\.xyz 不支持 \.xyz$/.test(texts[2] || ""), JSON.stringify(texts));
  const waiting = page.locator("[data-testid=attach-wait]");
  const send = page.locator(".input-bar .send-btn");
  check("the row says why send is waiting, and send is off", (await waiting.isVisible().catch(() => false)) && /还有 1 个文件在处理，好了就可以发送/.test(await waiting.innerText().catch(() => "")) && (await send.isDisabled()), await waiting.innerText().catch(() => ""));
  await lib.composer(page).click();
  await page.keyboard.type("对照截图看看报告里漏了什么", { delay: 5 });
  await shot(page, "preparing");
  await page.keyboard.press("Enter");
  await page.waitForTimeout(300);
  check("Enter waits like the button does", (await chips(page).count()) === 3 && !(await page.locator(".ask").last().innerText().catch(() => "")).includes("对照截图"));
  await page.waitForTimeout(3000);
  texts = await chipTexts(page);
  check("when the picture is ready the note goes and send is on", texts[1] === "ready:截图.png" && !(await waiting.isVisible().catch(() => false)) && !(await send.isDisabled()), JSON.stringify(texts));
  const dims = await chips(page).evaluateAll((els) => els.map((el) => { const r = el.getBoundingClientRect(); const s = getComputedStyle(el); return `${Math.round(r.height)}/${s.borderTopLeftRadius}/${s.borderTopColor}`; }));
  check("each card is 28 high with radius 8", dims.every((d) => d.startsWith("28/8px")), dims.join("  "));
  check("the refused card has a red edge", new Set(dims.map((d) => d.split("/")[2])).size === 2, dims.join("  "));
  await shot(page, "chips");
  // The refused one's whole reason is its tip; its cross takes it away, by keyboard.
  const cross = chips(page).nth(2).locator("button.x");
  check("the cross says what it removes", (await cross.getAttribute("aria-label")) === "移除 录屏.xyz");
  await cross.focus();
  await page.keyboard.press("Enter");
  await page.waitForTimeout(250);
  check("Enter on the cross removes the card", (await chips(page).count()) === 2);

  // ── files held over the input ──────────────────────────────────────────────
  const drag = (type, n) => page.evaluate(([type, n]) => {
    const dt = new DataTransfer();
    for (let i = 0; i < n; i++) dt.items.add(new File([`%PDF-1.4 ${i}`], `drop-${i}.pdf`, { type: "application/pdf" }));
    const card = document.querySelector(".input-card");
    const target = type === "dragenter" || type === "drop" ? card.querySelector("textarea, [contenteditable=true]") || card : card;
    target.dispatchEvent(new DragEvent(type, { dataTransfer: dt, bubbles: true, cancelable: true }));
  }, [type, n]);
  await drag("dragenter", 3);
  await drag("dragover", 3);
  await page.waitForTimeout(200);
  const veil = page.locator("[data-testid=attach-drop]");
  check("held files turn the input into a dashed frame that says what letting go does", (await veil.isVisible().catch(() => false)) && (await veil.innerText()).trim() === "松开，添加 3 个文件", await veil.innerText().catch(() => ""));
  const frame = await page.evaluate(() => { const card = document.querySelector(".input-card"); const v = document.querySelector("[data-testid=attach-drop]"); const c = card.getBoundingClientRect(), r = v.getBoundingClientRect(); return { style: getComputedStyle(card).borderTopStyle, inside: r.left >= c.left - 1 && r.right <= c.right + 1 && r.top >= c.top - 1 && r.bottom <= c.bottom + 1 }; });
  check("only the input changes: the frame is the card's own edge, dashed", frame.style === "dashed" && frame.inside, JSON.stringify(frame));
  await shot(page, "drop");
  await drag("dragleave", 3);
  await page.waitForTimeout(150);
  check("the frame goes when the files leave", !(await veil.isVisible().catch(() => false)));
  await drag("dragenter", 2);
  await drag("drop", 2);
  await page.waitForTimeout(500);
  texts = await chipTexts(page);
  check("letting go adds them as cards, and the frame is gone", texts.length === 4 && texts[2] === "ready:drop-0.pdf" && texts[3] === "ready:drop-1.pdf" && !(await veil.isVisible().catch(() => false)), JSON.stringify(texts));
  for (const index of [3, 2]) await chips(page).nth(index).locator("button.x").click();
  await page.waitForTimeout(200);

  // ── a failed upload comes back to the input ────────────────────────────────
  let mode = "fail";
  await page.route("**/api/sessions/*/attachments", async (route) => {
    const body = route.request().postDataBuffer();
    if (mode === "fail" && body && body.includes(Buffer.from("截图.png"))) return route.fulfill({ status: 507, contentType: "application/json", body: JSON.stringify({ error: "磁盘满了，没有存下来" }) });
    if (mode === "slow") await new Promise((r) => setTimeout(r, 2500));
    return route.continue();
  });
  await send.click();
  await page.waitForTimeout(2500);
  texts = await chipTexts(page);
  check("a file that could not go up comes back to the input saying so", texts.some((t) => /^error:截图\.png 没传上去$/.test(t)) && texts.some((t) => /^ready:report(-\d+)?\.pdf$/.test(t)), JSON.stringify(texts));
  check("the words come back with it", /对照截图看看报告里漏了什么/.test(await lib.composer(page).inputValue().catch(async () => lib.composer(page).innerText())));
  await shot(page, "failed");
  // Take the picture out and attach it again; this time the uploads are slow, to see the bubble.
  await chips(page).filter({ hasText: "截图.png" }).locator("button.x").click();
  await page.evaluate(() => { window.__slowPictures = 0; });
  await input.setInputFiles([FILES.shot]);
  await page.waitForTimeout(900);
  mode = "slow";
  await send.click();
  await page.waitForTimeout(900);
  const uploading = page.locator("[data-testid=ask-upload]").last();
  const upText = (await uploading.innerText().catch(() => "")).replace(/\s+/g, " ").trim();
  // report.pdf went up on the first try and kept its place; only the picture is still going.
  check("the bubble shows what is still going up as its card, with how far", /^截图\.png \d+%$/.test(upText), upText);
  check("what already went up is a card beside it", /^report(-\d+)?\.pdf$/.test((await page.locator(".ask").last().locator(".ask-file").innerText().catch(() => "")).trim()));
  const upAbove = await page.locator(".ask").last().evaluate((el) => { const up = el.querySelector("[data-testid=ask-upload]"), words = el.querySelector("[data-testid=ordered-message-content]"); return up && words ? up.getBoundingClientRect().bottom <= words.getBoundingClientRect().top + 1 : null; });
  check("the cards are above the words", upAbove === true, String(upAbove));
  check("the input is free again at once", (await chips(page).count()) === 0);
  await shot(page, "sending");
  mode = "pass";
  const bubble = page.locator(".ask").last();
  await bubble.locator("[data-testid=ask-upload]").waitFor({ state: "detached", timeout: 20000 }).catch(() => {});
  await bubble.locator(".ask-image").first().waitFor({ timeout: 20000 }).catch(() => {});
  await page.waitForTimeout(1200);
  const sent = await bubble.evaluate((el) => {
    const img = el.querySelector(".ask-image"), file = el.querySelector(".ask-file"), bubble = el.querySelector(".ask-bubble"), words = el.querySelector("[data-testid=ordered-message-content]");
    const bottom = (node) => node ? node.getBoundingClientRect().bottom : 0;
    return { image: !!img, imageRadius: img ? getComputedStyle(img).borderTopLeftRadius : "", imageSize: img ? `${img.offsetWidth}x${img.offsetHeight}` : "", file: file ? file.textContent.trim() : "", fileBg: file ? getComputedStyle(file).backgroundColor : "", fileH: file ? file.offsetHeight : 0, bubbleBg: getComputedStyle(bubble).backgroundColor, words: words ? words.textContent.trim() : "", above: words ? Math.max(bottom(img), bottom(file)) <= words.getBoundingClientRect().top + 1 : null, uploadGone: !el.querySelector("[data-testid=ask-upload]") };
  });
  check("sent: the picture is a rounded thumbnail (the scale's 12)", sent.image && sent.imageRadius === "12px", JSON.stringify(sent));
  check("sent: the file is a small card on the page's white, 28 high", /^report(-\d+)?\.pdf$/.test(sent.file) && sent.fileBg !== sent.bubbleBg && sent.fileH === 28, JSON.stringify(sent));
  check("sent: both sit above the words, and the words no longer repeat their names", sent.above === true && sent.words === "对照截图看看报告里漏了什么", JSON.stringify(sent));
  check("sent: the upload cards are gone", sent.uploadGone);
  await bubble.scrollIntoViewIfNeeded();
  await shot(page, "sent");

  fs.writeFileSync(path.join(out, `attach-${tag}.json`), JSON.stringify(results, null, 1));
  console.log(`${results.filter((r) => r.ok).length}/${results.length} passed`);
  await browser.close();
})().catch((error) => { console.error(error); process.exit(1); });
