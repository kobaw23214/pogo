// Keyboard and screen-reader facts about the conversation page, as numbers to compare over time.
// Usage: node a11y.cjs <port-base> <workdir> [--out file.json]
// Baseline on 2026-11-12: 51 Tab stops per cycle, the composer at stop 41, 6 stops on controls
// that cannot be seen, no headings on the conversation page.
const fs = require("fs");
const lib = require("./lib.cjs");

const args = lib.parseArgs(process.argv.slice(2), { flags: [] });
const [base, work] = args._;
if (!base || !work) { console.error("usage: node a11y.cjs <port-base> <workdir> [--out file.json]"); process.exit(1); }

(async () => {
  const inst = lib.instance(base, work);
  const { browser, page } = await lib.open(inst);
  try {
    await lib.openChat(page, inst);
    const structure = await page.evaluate(() => {
      const visible = (el) => { const r = el.getBoundingClientRect(); if (r.width < 1 || r.height < 1) return false; const cs = getComputedStyle(el); return cs.visibility !== "hidden" && cs.display !== "none"; };
      const text = (s) => (s || "").trim();
      const nameOf = (el) => {
        const field = /^(input|select|textarea)$/i.test(el.tagName);
        if (text(el.getAttribute("aria-label"))) return "aria-label";
        if (el.getAttribute("aria-labelledby")) return "labelledby";
        if (el.id && document.querySelector(`label[for="${CSS.escape(el.id)}"]`)) return "label";
        if (el.closest("label")) return "label";
        if (!field && text(el.innerText)) return "text";
        if (el.querySelector && el.querySelector("img[alt]")) return "alt";
        if (text(el.getAttribute("title"))) return "title";
        if (text(el.getAttribute("placeholder"))) return "placeholder";
        return "none";
      };
      const interactive = [...document.querySelectorAll('button, a[href], input:not([type=hidden]), select, textarea, [role=button], [role=tab], [role=menuitem], [role=switch], [role=checkbox], [role=radio], [role=option], [tabindex]:not([tabindex="-1"])')].filter(visible);
      const namedBy = {}; let under24 = 0;
      for (const el of interactive) {
        const via = nameOf(el); namedBy[via] = (namedBy[via] || 0) + 1;
        const r = el.getBoundingClientRect(); if (r.width < 24 || r.height < 24) under24 += 1;
      }
      const count = (selector) => [...document.querySelectorAll(selector)].filter(visible).length;
      return {
        lang: document.documentElement.lang,
        headings: count("h1,h2,h3,h4,h5,h6"),
        landmarks: { main: count("main,[role=main]"), nav: count("nav,[role=navigation]"), aside: count("aside,[role=complementary]") },
        liveRegions: document.querySelectorAll("[aria-live],[role=status],[role=alert],[role=log]").length,
        interactive: interactive.length, namedBy, withoutName: namedBy.none || 0, titleOnly: namedBy.title || 0, targetsUnder24px: under24,
        svgs: document.querySelectorAll("svg").length, svgsHidden: document.querySelectorAll('svg[aria-hidden="true"]').length,
      };
    });

    await page.mouse.click(4, 4);
    await page.evaluate(() => { if (document.activeElement && document.activeElement !== document.body) document.activeElement.blur(); });
    const stops = [];
    for (let i = 0; i < 160; i += 1) {
      await page.keyboard.press("Tab");
      await page.waitForTimeout(120);
      const stop = await page.evaluate(() => {
        const a = document.activeElement; if (!a || a === document.body) return null;
        const r = a.getBoundingClientRect();
        const top = document.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2);
        let opacity = 1; for (let p = a; p; p = p.parentElement) opacity *= parseFloat(getComputedStyle(p).opacity);
        return {
          name: (a.getAttribute("aria-label") || a.getAttribute("placeholder") || a.innerText || a.getAttribute("title") || "").trim().replace(/\s+/g, " ").slice(0, 24),
          seen: !!(top && (a === top || a.contains(top) || top.contains(a))) && opacity > 0.1,
          composer: !!a.closest(".input-card") && (a.tagName === "TEXTAREA" || a.isContentEditable),
        };
      });
      if (!stop) { if (stops.length) break; continue; }
      stops.push(stop);
    }
    const keyboard = {
      tabStopsPerCycle: stops.length,
      composerAtStop: stops.findIndex((s) => s.composer) + 1,
      stopsOnUnseenControls: stops.filter((s) => !s.seen).length,
      unseen: stops.filter((s) => !s.seen).map((s) => s.name),
    };
    const result = { at: new Date().toISOString(), structure, keyboard };
    if (args.out) fs.writeFileSync(args.out, JSON.stringify(result, null, 1));
    console.log(JSON.stringify(result, null, 1));
    console.log(`summary: ${keyboard.tabStopsPerCycle} Tab stops, composer at ${keyboard.composerAtStop}, ${keyboard.stopsOnUnseenControls} on unseen controls, ${structure.headings} headings, ${structure.withoutName} unnamed, ${structure.titleOnly} named by title only, ${structure.targetsUnder24px} targets under 24px`);
  } finally { await browser.close(); }
})().catch((error) => { console.error(String(error).split("\n")[0]); process.exit(1); });
