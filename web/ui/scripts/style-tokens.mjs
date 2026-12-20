// Rewrites stylesheet literals to the design tokens, or reports what would
// change. The rules themselves are src/styles/styleRules.ts — the same ones
// the guard test enforces — so this script and that test cannot disagree.
//
//   node scripts/style-tokens.mjs            what would change, per rule
//   node scripts/style-tokens.mjs --write    change it
//   node scripts/style-tokens.mjs --list     every finding, one per line
//
// Needs a Node that runs TypeScript directly (22.18 or later). No network.
import fs from "node:fs";
import path from "node:path";
import { applyFixes, findFileDrift } from "../src/styles/styleRules.ts";
import { STYLE_EXEMPT } from "../src/styles/styleExemptions.ts";

const root = path.resolve(import.meta.dirname, "../src");
const write = process.argv.includes("--write");
const list = process.argv.includes("--list");

function* files(dir) {
  for (const entry of fs.readdirSync(dir, { withFileTypes: true })) {
    const full = path.join(dir, entry.name);
    if (entry.isDirectory()) yield* files(full);
    else if (/\.(vue|scss|css)$/.test(entry.name)) yield full;
  }
}

/**
 * 10px sits exactly between two steps, so what the element is decides: a
 * chip that is all corner becomes the pill; a control — something small, or
 * named for what it is (…-btn, …-input, …-tabs) — takes 8; and anything that
 * holds other things, a card, a panel, a notice, a popover, takes 12.
 */
function tenPx(source, index) {
  const open = source.lastIndexOf("{", index);
  const close = source.indexOf("}", index);
  const body = source.slice(open + 1, close === -1 ? undefined : close);
  const selector = source.slice(source.lastIndexOf("}", open) + 1, open).trim();
  const height = /(?<![\w-])(?:min-)?height\s*:\s*(\d+)px/.exec(body);
  const flatPadding = /(?<![\w-])padding\s*:\s*0\s+\d+px\s*(?:;|$)/.test(body);
  if ((height && Number(height[1]) <= 22) || flatPadding) return "var(--pg-radius-full)";
  if (height && Number(height[1]) <= 40) return "var(--pg-radius-control)";
  // The last word of the last class: .rc-btn is a button, .user-input-result is a result.
  const word = (/[\w-]+(?=[^\w-]*$)/.exec(selector)?.[0] ?? "").split(/[-_]/).pop() ?? "";
  if (/^(btn|button|input|tabs|tab|chip|toggle|select|field)$/i.test(word)) return "var(--pg-radius-control)";
  return "var(--pg-radius-card)";
}

const totals = { type: 0, unit: 0, radius: 0, colour: 0 };
let changedFiles = 0;
for (const file of files(root)) {
  const relative = path.relative(root, file).split(path.sep).join("/");
  if (STYLE_EXEMPT[relative]) continue;
  const source = fs.readFileSync(file, "utf8");
  const findings = findFileDrift(relative, source).map((finding) => (finding.fix === null ? { ...finding, fix: tenPx(source, finding.index) } : finding));
  if (!findings.length) continue;
  changedFiles++;
  for (const finding of findings) {
    totals[finding.rule]++;
    if (list) console.log(`${relative}: ${finding.rule}: ${finding.found} -> ${finding.fix}`);
  }
  if (write) fs.writeFileSync(file, applyFixes(source, findings));
}
console.log(`${write ? "rewrote" : "would rewrite"} ${totals.type} font sizes onto the scale, ${totals.unit} pixel text sizes and line heights into rem, ${totals.radius} radii and ${totals.colour} semantic text colours in ${changedFiles} files`);
