// How a page looks to the checks that do not depend on its language: message
// keys showing instead of text (in the text and in the names given to
// assistive technology), text cut off or spilling out of its box, a page wider
// than the window. Used by the language cases (i18n.cjs) and the variants.
const fs = require("fs");
const path = require("path");

const I18N = path.resolve(__dirname, "../../../web/ui/src/i18n");

/** The first segment of every message key: the catalogs' top-level names. */
function namespaces() {
  const names = new Set();
  try { for (const key of Object.keys(JSON.parse(fs.readFileSync(path.join(I18N, "locales", "de.json"), "utf8")))) names.add(key); } catch { /* moved */ }
  try { for (const file of fs.readdirSync(path.join(I18N, "messages"))) if (/^[a-zA-Z]+\.ts$/.test(file) && !/\.test\./.test(file)) names.add(file.replace(/\.ts$/, "")); } catch { /* moved */ }
  return [...names];
}

/**
 * Looks at the page as it is: message keys in text and in the names given to
 * assistive technology, text cut off without an ellipsis or spilling out of
 * its box, and a page wider than the window. Each problem has a stable path,
 * so the same place can be compared across languages.
 */
function inspect(page, spaces) {
  return page.evaluate((spaces) => {
    const key = new RegExp(`(^|[^\\w./-])((?:${spaces.join("|")})\\.[A-Za-z0-9_]+(?:\\.[A-Za-z0-9_]+)*)(?![\\w/-])`);
    const shown = (el) => { const r = el.getBoundingClientRect(); const cs = getComputedStyle(el); return r.width > 0 && r.height > 0 && cs.visibility !== "hidden" && cs.display !== "none"; };
    const where = (el) => { const parts = []; for (let e = el; e && e !== document.body && parts.length < 6; e = e.parentElement) { const i = e.parentElement ? [...e.parentElement.children].indexOf(e) : 0; parts.unshift(`${e.tagName.toLowerCase()}:${i}`); } return parts.join(">"); };
    const keys = []; const overflow = [];
    const walker = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT);
    for (let node = walker.nextNode(); node; node = walker.nextNode()) {
      const el = node.parentElement;
      if (!el || !shown(el) || el.closest("script, style, pre, code, textarea")) continue;
      const m = key.exec(node.textContent);
      if (m) keys.push({ key: m[2], where: where(el) });
    }
    for (const el of document.querySelectorAll("[aria-label], [placeholder], [title], [data-tip]")) {
      for (const attr of ["aria-label", "placeholder", "title", "data-tip"]) {
        const m = key.exec(el.getAttribute(attr) || "");
        if (m) keys.push({ key: m[2], where: `${where(el)}@${attr}` });
      }
    }
    // Controls and labels whose own text does not fit.
    for (const el of document.querySelectorAll("button, a, label, th, td, h1, h2, h3, h4, [role=tab], [role=menuitem], [role=radio], [role=option], li, p, span, strong")) {
      if (!shown(el) || el.closest("pre, code, [contenteditable=true], [data-e2e-skip]")) continue;
      // Text for screen readers only is clipped to a pixel on purpose.
      const rect = el.getBoundingClientRect();
      if (rect.width <= 2 || rect.height <= 2) continue;
      const own = [...el.childNodes].some((n) => n.nodeType === 3 && n.textContent.trim());
      if (!own) continue;
      const cs = getComputedStyle(el);
      if (cs.display === "inline" || cs.textOverflow === "ellipsis" || /-webkit-box/.test(cs.display)) continue;
      if (el.scrollWidth <= el.clientWidth + 1) continue;
      const range = document.createRange(); range.selectNodeContents(el);
      const text = range.getBoundingClientRect(); const box = el.getBoundingClientRect();
      if (text.right <= box.right + 1 && text.left >= box.left - 1) continue;
      overflow.push({ where: where(el), text: (el.innerText || "").trim().replace(/\s+/g, " ").slice(0, 40), how: /hidden|clip/.test(cs.overflowX) ? "被切掉" : "溢出" });
    }
    return { keys, overflow, pageWider: document.documentElement.scrollWidth > innerWidth + 1 };
  }, spaces);
}

/** Problems on `now` that were not already there in Chinese, at the same place. */
function newOnes(now, before) {
  const seen = new Set(before.overflow.map((o) => o.where));
  return now.overflow.filter((o) => !seen.has(o.where));
}

module.exports = { namespaces, inspect, newOnes };
