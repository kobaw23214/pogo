#!/usr/bin/env node
// Does src/elementPlus.ts still style the app the way Element Plus's full
// stylesheet would?
//
//   node scripts/element-plus-styles.mjs          (from pogo/web/ui)
//
// The app imports the stylesheets of the components it uses instead of
// dist/index.css. This compares the two rule by rule and reports what a unit
// test cannot judge on its own — run it after upgrading element-plus or after
// adding a component:
//
//   1. rules in the imported sheets that the full sheet does not have
//      (there should be none: the parts are cut from the same source);
//   2. rules whose order differs from the full sheet's. Two rules of equal
//      weight are decided by order, so the import list follows the full
//      sheet's order; what remains are the rules several sheets repeat;
//   3. rules the import list leaves out although every class in their
//      selector is one the imported sheets style. Those would still apply to
//      what the app renders. Each needs a look: it is either the styling of a
//      component the app does not use (an input-tag is not an input), or a
//      rule to carry over in src/elementPlus.css;
//   4. animations and custom properties the imported sheets rely on but only
//      a sheet that is not imported defines.
//
// Exits 1 when 1 or 4 finds something, or when 3 lists a rule that is neither
// carried over nor on the list of known-unrelated blocks below.
import fs from "node:fs";

const lib = "node_modules/element-plus/";
const source = fs.readFileSync("src/elementPlus.ts", "utf8");
const sheets = [...source.matchAll(/^import "(element-plus\/theme-chalk\/[^"]+)";$/gm)].map(m => m[1]);
const carried = fs.readFileSync("src/elementPlus.css", "utf8");
const full = fs.readFileSync(lib + "dist/index.css", "utf8");
const read = sheet => fs.readFileSync("node_modules/" + sheet, "utf8");

/**
 * Blocks that share a prefix with a component the app uses, or are mentioned
 * inside one of its sheets, but belong to components the app does not render:
 * the tag input and the one-time-code input, and the virtual list behind the
 * second-generation select, table and tree.
 */
const UNRELATED = ["el-input-tag", "el-input-otp", "el-vl"];

// Top-level blocks of a minified sheet, nested braces kept whole.
function blocks(css) {
  const out = [];
  let depth = 0, start = 0;
  css = css.replace(/\/\*[\s\S]*?\*\//g, "");
  for (let i = 0; i < css.length; i++) {
    if (css[i] === "{") depth++;
    else if (css[i] === "}" && --depth === 0) { out.push(css.slice(start, i + 1).trim()); start = i + 1; }
  }
  return out.filter(Boolean);
}
// Spelling does not matter: "a { b: c; }" and "a{b:c}" are the same rule.
const tidy = text => text.replace(/\s+/g, " ").replace(/\s*([{};:,])\s*/g, "$1").replace(/;}/g, "}").trim();
// One entry per selector, so ".a,.b{x}" in one sheet matches ".a{x}" and ".b{x}" in another.
function rules(css) {
  const out = [];
  for (const block of blocks(css)) {
    const brace = block.indexOf("{");
    const prelude = block.slice(0, brace).trim(), body = tidy(block.slice(brace));
    if (prelude.startsWith("@")) out.push(tidy(block));
    else for (const selector of prelude.split(/,(?![^(]*\))/)) out.push(tidy(selector) + body);
  }
  return out;
}
const lastOnly = list => { const last = new Map(list.map((rule, i) => [rule, i])); return list.filter((rule, i) => last.get(rule) === i); };
const classes = text => [...text.matchAll(/\.(el-[a-z0-9]+(?:-[a-z0-9]+)*(?:(?:__|--)[a-z0-9-]+)*)/g)].map(m => m[1]);
const block = name => name.replace(/(__|--).*$/, "");

const fullRules = lastOnly(rules(full));
const mineRules = lastOnly(sheets.flatMap(sheet => rules(read(sheet))));
const inFull = new Set(fullRules), inMine = new Set(mineRules);
let failed = false;
const show = (list, limit = 12) => { for (const rule of list.slice(0, limit)) console.log("     " + rule.slice(0, 150)); if (list.length > limit) console.log(`     … and ${list.length - limit} more`); };

console.log(`full stylesheet: ${fullRules.length} rules; the ${sheets.length} imported sheets: ${mineRules.length} rules\n`);

// 1
const foreign = mineRules.filter(rule => !inFull.has(rule));
console.log(`1. imported rules the full sheet does not have: ${foreign.length}`);
if (foreign.length) { failed = true; show(foreign); }

// 2
const place = new Map(fullRules.map((rule, i) => [rule, i]));
let previous = -1;
const early = [];
for (const rule of mineRules) {
  const at = place.get(rule);
  if (at === undefined) continue;
  if (at < previous) early.push(rule); else previous = at;
}
console.log(`2. imported rules that come later than in the full sheet: ${early.length}` + (early.length ? " (expected: rules that several sheets repeat)" : ""));
show(early, 8);

// 3
const styled = new Set(classes(sheets.map(read).join("\n")).map(block));
const applicable = fullRules.filter(rule => {
  if (inMine.has(rule) || rule.startsWith("@")) return false;
  const used = classes(rule.slice(0, rule.indexOf("{")));
  return used.length > 0 && used.every(name => styled.has(block(name)));
});
const carriedRules = new Set(rules(carried));
const unexplained = applicable.filter(rule => {
  if (carriedRules.has(rule)) return false;
  return !classes(rule.slice(0, rule.indexOf("{"))).some(name => UNRELATED.includes(block(name)));
});
console.log(`3. left out although they apply to classes the imported sheets style: ${applicable.length}` +
  ` — carried over in src/elementPlus.css: ${applicable.filter(rule => carriedRules.has(rule)).length},` +
  ` of components the app does not render (${UNRELATED.join(", ")}): ${applicable.length - unexplained.length - applicable.filter(rule => carriedRules.has(rule)).length},` +
  ` unexplained: ${unexplained.length}`);
if (unexplained.length) { failed = true; show(unexplained); }

// 4
const keyframes = css => new Set([...css.matchAll(/@keyframes\s+([\w-]+)/g)].map(m => m[1]));
const mine = sheets.map(read).join("\n");
const defined = keyframes(mine), known = keyframes(full);
const animations = new Set();
for (const m of mine.matchAll(/animation(?:-name)?:([^;}]+)/g)) for (const word of m[1].split(/[\s,]+/)) if (known.has(word)) animations.add(word);
const missingAnimations = [...animations].filter(name => !defined.has(name));
const defs = css => new Set([...css.matchAll(/(--el-[\w-]+)\s*:/g)].map(m => m[1]));
const mineDefs = defs(mine + read("element-plus/theme-chalk/dark/css-vars.css")), fullDefs = defs(full);
// A reference with a fallback — var(--x, 32px) — does not depend on the definition.
const bare = new Set([...mine.matchAll(/var\(\s*(--el-[\w-]+)\s*\)/g)].map(m => m[1]));
const missingProperties = [...bare].filter(name => !mineDefs.has(name) && fullDefs.has(name));
console.log(`4. animations used but not defined: ${missingAnimations.join(", ") || "none"}; custom properties used without a fallback but defined only elsewhere: ${missingProperties.join(", ") || "none"}`);
if (missingAnimations.length || missingProperties.length) failed = true;

console.log(failed ? "\nsomething needs a look" : "\nthe imported sheets style the app as the full stylesheet did");
process.exit(failed ? 1 : 0);
