// Replaces title= on native elements with the v-tip directive, or reports
// what would change. The rule is src/components/base/tipRules.ts — the same
// one the guard test enforces.
//
//   node scripts/title-to-tip.mjs            what would change
//   node scripts/title-to-tip.mjs --write    change it
//   node scripts/title-to-tip.mjs --list     every finding, one per line
//
// Needs a Node that runs TypeScript directly (22.18 or later). No network.
import fs from "node:fs";
import path from "node:path";
import { TIP_EXEMPT, findNativeTitles, titlesToTips } from "../src/components/base/tipRules.ts";

const root = path.resolve(import.meta.dirname, "../src");
const write = process.argv.includes("--write");
const list = process.argv.includes("--list");

function* files(dir) {
  for (const entry of fs.readdirSync(dir, { withFileTypes: true })) {
    const full = path.join(dir, entry.name);
    if (entry.isDirectory()) yield* files(full);
    else if (entry.name.endsWith(".vue")) yield full;
  }
}

let total = 0;
let changed = 0;
for (const file of files(root)) {
  const relative = path.relative(root, file).split(path.sep).join("/");
  if (TIP_EXEMPT[relative]) continue;
  const source = fs.readFileSync(file, "utf8");
  const findings = findNativeTitles(source, relative);
  if (!findings.length) continue;
  total += findings.length;
  changed++;
  if (list) for (const finding of findings) console.log(`${relative}: <${finding.tag}> ${finding.found} -> ${finding.fix}`);
  if (write) fs.writeFileSync(file, titlesToTips(source, relative));
}
console.log(`${write ? "rewrote" : "would rewrite"} ${total} title attributes in ${changed} files`);
