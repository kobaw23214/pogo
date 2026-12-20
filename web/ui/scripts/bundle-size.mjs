#!/usr/bin/env node
// What the browser has to download for the first screen and for entering a
// conversation, computed from a built front end. No dependencies, no network.
//
//   node scripts/bundle-size.mjs [dist-dir]             the table
//       --files                                         every file of each page
//       --json out.json                                 machine-readable result
//       --compare before.json                           before/after columns
//       --trace requests.json                           check the page model against a recorded page load
//       --budget                                        exit 1 when a page is over its budget
//       --locale ja                                     the language pack counted on the first screen (zh-CN)
//
// Build somewhere first (never into the committed dist):
//   npx vite build --outDir /tmp/ui-dist --emptyOutDir && node scripts/bundle-size.mjs /tmp/ui-dist
//
// How a page's files are found. Vite turns every `import()` into a call that
// first preloads a fixed list of files (the chunk, everything it imports
// statically, and their CSS); that list is written into the importing chunk.
// So a page is: what index.html references, plus the preload lists of the
// lazy views the page mounts. The lazy views per page are named in PAGES
// below — that part is knowledge about the app, not something the bundle
// says, which is why --trace exists: record a real page load (requests.json
// with {requests:[{phase, path}]}) and the script reports any file the model
// misses or over-counts.
//
// Sizes: raw bytes on disk; gzip and brotli are the precompressed siblings
// the build wrote (file.gz, file.br) when present — those are the bytes the
// server sends — and otherwise computed here at the same settings (gzip 9,
// brotli 11). Budgets are checked against gzip: a browser only offers brotli
// on HTTPS or localhost, so gzip is what a plain-HTTP deployment gets.
import fs from "node:fs";
import path from "node:path";
import zlib from "node:zlib";
import { parseArgs, promisify } from "node:util";

const { values: opt, positionals } = parseArgs({
  allowPositionals: true,
  options: {
    files: { type: "boolean", default: false },
    json: { type: "string" },
    compare: { type: "string" },
    trace: { type: "string" },
    budget: { type: "boolean", default: false },
    locale: { type: "string", default: "zh-CN" },
    help: { type: "boolean", short: "h", default: false },
  },
});

/** A language pack: one chunk per interface language, of which a page load fetches exactly one. */
const LANGUAGE_PACK = "virtual:pogo-locale/";

/** The lazy views each page mounts, by source module. Budgets in KB, transferred. */
const PAGES = [
  {
    id: "first",
    title: "First screen (/manage)",
    html: true,
    roots: [
      // The app mounts once the reader's language is in. Optional: a build
      // from before the packs were split has the strings in its entry chunk.
      { source: LANGUAGE_PACK + opt.locale, optional: true },
      "src/views/StudioShell.vue",
      // The Agent list. ManageView's other modules, and its editor dialog,
      // mount when they are first opened and are not part of this page.
      "src/views/ManageView.vue",
      "src/components/assistant/AssistantAttention.vue",
    ],
    budgetKB: 600,
  },
  {
    id: "session",
    title: "Entering a conversation (added)",
    after: "first",
    roots: ["src/views/AgentView.vue"],
    budgetKB: 800,
  },
];

/**
 * Libraries that load only when their feature is used. Neither page may
 * contain them. Matched against npm package names, so it needs the build's
 * .vite/bundle-stats.json; without it the check is skipped and says so.
 */
const ON_DEMAND = {
  mermaid: /^(mermaid|@mermaid-js\/.*|cytoscape.*|dagre.*|d3(-.*)?|khroma|langium|chevrotain.*|roughjs)$/,
  echarts: /^(echarts|zrender)$/,
  katex: /^katex$/,
  xterm: /^@xterm\//,
  codemirror: /^(@codemirror\/.*|@lezer\/.*)$/,
  "vue-office": /^@vue-office\//,
  "vue-flow": /^@vue-flow\//,
  gsap: /^gsap$/,
};
/** On the first screen only: the composer's editor belongs to the conversation page. */
const NOT_ON_FIRST_SCREEN = { prosemirror: /^prosemirror-/ };

if (opt.help) {
  console.log(fs.readFileSync(new URL(import.meta.url), "utf8").split("\n").filter(l => l.startsWith("//")).map(l => l.slice(3)).join("\n"));
  process.exit(0);
}
const dist = path.resolve(positionals[0] ?? "dist");
if (!fs.existsSync(path.join(dist, "index.html"))) {
  console.error(`no index.html in ${dist} — build first: npx vite build --outDir <dir> --emptyOutDir`);
  process.exit(2);
}

// ── The files ───────────────────────────────────────────────────────────────
function walk(dir, prefix = "") {
  const out = [];
  for (const entry of fs.readdirSync(dir, { withFileTypes: true })) {
    const rel = prefix + entry.name;
    if (entry.isDirectory()) out.push(...walk(path.join(dir, entry.name), rel + "/"));
    else out.push(rel);
  }
  return out;
}
const onDisk = walk(dist);
const isVariant = name => /\.(br|gz)$/.test(name) && onDisk.includes(name.replace(/\.(br|gz)$/, ""));
const files = onDisk.filter(name => !isVariant(name) && !name.startsWith(".vite/"));
const read = name => fs.readFileSync(path.join(dist, name));
const size = name => fs.statSync(path.join(dist, name)).size;
const compressible = name => /\.(js|css|html|svg|json|txt|map|wasm|ttf|otf|ico)$/.test(name);

const gzip = promisify(zlib.gzip), brotli = promisify(zlib.brotliCompress);
const sizes = new Map();
async function measure(name) {
  if (sizes.has(name)) return sizes.get(name);
  const raw = size(name);
  let gz = raw, br = raw;
  if (compressible(name)) {
    const disk = ext => (onDisk.includes(name + ext) ? size(name + ext) : null);
    const body = disk(".gz") === null || disk(".br") === null ? read(name) : null;
    gz = disk(".gz") ?? (await gzip(body, { level: 9 })).length;
    br = disk(".br") ?? (await brotli(body, { params: { [zlib.constants.BROTLI_PARAM_QUALITY]: 11, [zlib.constants.BROTLI_PARAM_SIZE_HINT]: body.length } })).length;
    // A coding that does not help is not used: the server sends the file as it is.
    gz = Math.min(gz, raw);
    br = Math.min(br, raw);
  }
  const result = { raw, gz, br };
  sizes.set(name, result);
  return result;
}
async function total(names) {
  const sum = { n: 0, raw: 0, gz: 0, br: 0 };
  // In chunks, so a few hundred files do not queue up a few hundred buffers.
  const list = [...names];
  for (let i = 0; i < list.length; i += 16) {
    for (const s of await Promise.all(list.slice(i, i + 16).map(measure))) {
      sum.n += 1; sum.raw += s.raw; sum.gz += s.gz; sum.br += s.br;
    }
  }
  return sum;
}

// ── The graph, read back out of the built files ─────────────────────────────
const assetOf = (from, spec) => path.posix.normalize(path.posix.join(path.posix.dirname(from), spec));
const known = new Set(files);
const graph = new Map(); // js file → { imports: Set, dynamic: Map<target, Set<preload>> }
for (const name of files.filter(f => f.endsWith(".js"))) {
  const code = read(name).toString("utf8");
  const node = { imports: new Set(), dynamic: new Map() };
  for (const m of code.matchAll(/(?:\bfrom|\bimport)\s*["'](\.{1,2}\/[^"'\n]+?\.js)["']/g)) {
    const target = assetOf(name, m[1]);
    if (known.has(target)) node.imports.add(target);
  }
  // __vite__mapDeps: one table of preloadable files per chunk, indexed at each import().
  const table = /\bm\.f\s*=\s*(\[[^\]]*\])/.exec(code);
  const deps = table ? JSON.parse(table[1]) : [];
  // import(`./x.js`),__vite__mapDeps([…]) — or, when the target is one export
  // of a shared chunk, import(`./x.js`).then(e=>e.n),__vite__mapDeps([…]).
  for (const m of code.matchAll(/\bimport\(\s*[`"'](\.{1,2}\/[^`"'\n]+?)[`"']\s*\)(?:\.then\([^()]*\))?(?:\s*,\s*__vite__mapDeps\(\[([\d,\s]*)\]\))?/g)) {
    const target = assetOf(name, m[1]);
    if (!known.has(target)) continue;
    const preload = node.dynamic.get(target) ?? new Set();
    for (const index of (m[2] ?? "").split(",").map(s => s.trim()).filter(Boolean)) {
      const dep = deps[Number(index)];
      if (dep && known.has(dep)) preload.add(dep);
    }
    node.dynamic.set(target, preload);
  }
  graph.set(name, node);
}
function staticClosure(roots) {
  const seen = new Set();
  const stack = [...roots];
  while (stack.length) {
    const name = stack.pop();
    if (seen.has(name)) continue;
    seen.add(name);
    for (const next of graph.get(name)?.imports ?? []) stack.push(next);
  }
  return seen;
}
/** Everything a lazy chunk brings: itself, its static imports, and every preload list that names it. */
function lazyClosure(target) {
  const out = new Set([target]);
  for (const node of graph.values()) for (const dep of node.dynamic.get(target) ?? []) out.add(dep);
  return staticClosure(out);
}

const html = read("index.html").toString("utf8");
const htmlRefs = new Set(["index.html"]);
for (const m of html.matchAll(/<(?:script|link)\b[^>]*?\b(?:src|href)="\/?([^"]+)"[^>]*>/g)) {
  if (/rel="(?:icon|alternate icon|apple-touch-icon)"/.test(m[0])) continue; // not part of rendering the page
  if (known.has(m[1])) htmlRefs.add(m[1]);
}

// ── What the build knows that the files do not say ──────────────────────────
const statsFile = path.join(dist, ".vite/bundle-stats.json");
const stats = fs.existsSync(statsFile) ? JSON.parse(fs.readFileSync(statsFile, "utf8")) : null;
/** src/views/AgentView.vue → its chunk. From the stats when there are any, else from the chunk's name. */
function chunkOf(source, optional = false) {
  if (stats) {
    const hit = Object.entries(stats.chunks).find(([, c]) => c.facade === source);
    if (hit) return hit[0];
  }
  const base = path.basename(source).replace(/\.[^.]+$/, "");
  // name-XXXXXXXX.js, the hash being eight characters of [A-Za-z0-9_-].
  const hits = files.filter(f => f.startsWith("assets/") && f.endsWith(".js") && f.slice("assets/".length, -(".js".length + 9)) === base);
  if (hits.length === 1) return hits[0];
  if (optional) return null;
  throw new Error(`cannot find the chunk of ${source} (${hits.length} candidates) — a renamed view? Update PAGES in ${path.basename(new URL(import.meta.url).pathname)}`);
}

const pageFiles = new Map();
for (const page of PAGES) {
  const set = new Set(page.html ? staticClosure(htmlRefs) : []);
  for (const root of page.roots) {
    const chunk = typeof root === "string" ? chunkOf(root) : chunkOf(root.source, root.optional);
    if (chunk) for (const f of lazyClosure(chunk)) set.add(f);
  }
  if (page.after) for (const f of pageFiles.get(page.after)) set.delete(f);
  pageFiles.set(page.id, set);
}

// ── Report ──────────────────────────────────────────────────────────────────
const kb = n => (n / 1024).toFixed(n < 10240 ? 1 : 0) + " KB";
const mb = n => (n >= 1024 * 1024 ? (n / 1024 / 1024).toFixed(2) + " MB" : kb(n));
function table(rows) {
  const widths = rows[0].map((_, i) => Math.max(...rows.map(r => String(r[i]).length)));
  return rows.map((r, n) => {
    const line = "| " + r.map((c, i) => (i === 0 ? String(c).padEnd(widths[i]) : String(c).padStart(widths[i]))).join(" | ") + " |";
    return n === 0 ? line + "\n| " + widths.map((w, i) => (i === 0 ? "-".repeat(w) : "-".repeat(w - 1) + ":")).join(" | ") + " |" : line;
  }).join("\n");
}

const result = { dist, precompressed: onDisk.some(isVariant), stats: !!stats, pages: {}, all: null, onDemand: {} };
for (const page of PAGES) {
  const names = [...pageFiles.get(page.id)];
  const sum = await total(names);
  const kinds = {};
  for (const kind of ["js", "css", "html"]) kinds[kind] = await total(names.filter(f => f.endsWith("." + kind)));
  result.pages[page.id] = {
    title: page.title, budgetKB: page.budgetKB, ...sum, kinds,
    files: (await Promise.all(names.map(async f => ({ file: f, ...(await measure(f)) })))).sort((a, b) => b.gz - a.gz),
  };
}
result.all = await total(files);

// Packages per page, and the libraries that must stay on demand.
if (stats) {
  const packagesOf = name => stats.chunks[name]?.packages ?? {};
  for (const page of PAGES) {
    const share = {};
    for (const f of pageFiles.get(page.id)) {
      const pk = packagesOf(f);
      const rendered = Object.values(pk).reduce((a, b) => a + b, 0);
      if (!rendered) continue;
      // The stats count bytes before minifying; scale each package to its chunk's real size.
      const s = await measure(f);
      for (const [name, bytes] of Object.entries(pk)) {
        share[name] ??= { raw: 0, gz: 0 };
        share[name].raw += s.raw * bytes / rendered;
        share[name].gz += s.gz * bytes / rendered;
      }
    }
    result.pages[page.id].packages = Object.entries(share).map(([name, s]) => ({ name, raw: Math.round(s.raw), gz: Math.round(s.gz) })).sort((a, b) => b.gz - a.gz);
  }
  const rules = [...Object.entries(ON_DEMAND).map(([lib, re]) => [lib, re, PAGES.map(p => p.id)]), ...Object.entries(NOT_ON_FIRST_SCREEN).map(([lib, re]) => [lib, re, ["first"]])];
  for (const [lib, re, pages] of rules) {
    const holders = Object.entries(stats.chunks).filter(([, c]) => Object.keys(c.packages ?? {}).some(p => re.test(p))).map(([f]) => f);
    const loadedOn = pages.filter(id => holders.some(f => pageFiles.get(id).has(f)));
    result.onDemand[lib] = { chunks: holders.length, raw: (await total(holders.filter(f => known.has(f)))).raw, checked: pages, loadedOn };
  }
  // The other languages: every pack but the one counted above.
  const packs = Object.entries(stats.chunks).filter(([, c]) => c.facade?.startsWith(LANGUAGE_PACK));
  const others = packs.filter(([, c]) => c.facade !== LANGUAGE_PACK + opt.locale).map(([f]) => f);
  if (packs.length) {
    result.onDemand["other languages"] = { chunks: others.length, raw: (await total(others)).raw, checked: PAGES.map(p => p.id), loadedOn: PAGES.map(p => p.id).filter(id => others.some(f => pageFiles.get(id).has(f))) };
    result.languagePacks = Object.fromEntries(await Promise.all(packs.map(async ([f, c]) => [c.facade.slice(LANGUAGE_PACK.length), await measure(f)])));
  }
}

const mode = result.precompressed ? "precompressed files from the build" : "computed here (gzip 9, brotli 11)";
console.log(`${dist}\ngzip / brotli: ${mode}\n`);
const before = opt.compare ? JSON.parse(fs.readFileSync(opt.compare, "utf8")) : null;
const rows = [before
  ? ["page", "files", "raw", "gzip", "brotli", "gzip before", "change", "budget"]
  : ["page", "files", "raw", "gzip", "brotli", "budget"]];
let over = false;
function row(label, now, was, budgetKB) {
  const verdict = budgetKB ? `${budgetKB} KB ${now.gz <= budgetKB * 1024 ? "ok" : "OVER"}` : "";
  if (budgetKB && now.gz > budgetKB * 1024) over = true;
  if (!before) return [label, now.n, mb(now.raw), mb(now.gz), mb(now.br), verdict];
  const change = was ? `${now.gz <= was.gz ? "−" : "+"}${(Math.abs(now.gz - was.gz) / was.gz * 100).toFixed(0)}%` : "";
  return [label, was ? `${was.n} → ${now.n}` : now.n, was ? `${mb(was.raw)} → ${mb(now.raw)}` : mb(now.raw), mb(now.gz), mb(now.br), was ? mb(was.gz) : "", change, verdict];
}
for (const page of PAGES) rows.push(row(page.title, result.pages[page.id], before?.pages?.[page.id], page.budgetKB));
rows.push(row("Whole build (on-demand chunks included)", result.all, before?.all));
console.log(table(rows));

for (const page of PAGES) {
  const p = result.pages[page.id];
  console.log(`\n${page.title}: ${p.n} files — js ${p.kinds.js.n} (${mb(p.kinds.js.gz)} gzip), css ${p.kinds.css.n} (${mb(p.kinds.css.gz)} gzip)`);
  const list = opt.files ? p.files : p.files.slice(0, 10);
  console.log(table([["file", "raw", "gzip", "brotli"], ...list.map(f => [f.file, mb(f.raw), mb(f.gz), mb(f.br)])]));
  if (!opt.files && p.files.length > list.length) console.log(`… and ${p.files.length - list.length} smaller files (--files lists them all)`);
  if (p.packages) {
    console.log(`by package (approximate, gzip): ` + p.packages.slice(0, 8).map(k => `${k.name} ${kb(k.gz)}`).join(", "));
  }
}

if (stats) {
  console.log("\nLoaded on demand only:");
  for (const [lib, r] of Object.entries(result.onDemand)) {
    const where = r.loadedOn.map(id => PAGES.find(p => p.id === id).title).join(" and ");
    const verdict = r.chunks === 0 ? "not in the build" : r.loadedOn.length ? `LOADED on ${where}` : "ok";
    if (r.loadedOn.length) over = true;
      console.log(`  ${lib.padEnd(15)} ${String(r.chunks).padStart(3)} chunk${r.chunks === 1 ? " " : "s"} ${mb(r.raw).padStart(9)}  ${verdict}`);
  }
  if (result.languagePacks) {
    console.log(`\nLanguage packs (the first screen above counts ${opt.locale}; gzip): ` +
      Object.entries(result.languagePacks).sort((a, b) => a[1].gz - b[1].gz).map(([locale, s]) => `${locale} ${kb(s.gz)}`).join(", "));
  }
} else {
  console.log("\n(no .vite/bundle-stats.json in this build: the on-demand library check and the per-package split are skipped)");
}

if (opt.trace) {
  const trace = JSON.parse(fs.readFileSync(opt.trace, "utf8"));
  const phases = { first: ["first"], session: ["chat", "open"] };
  console.log(`\nAgainst the recorded page load (${opt.trace}):`);
  for (const page of PAGES) {
    const seen = new Set(trace.requests.filter(r => phases[page.id].includes(r.phase) && /\.(js|css)$|^\/$|^\/manage$/.test(r.path.replace(/\?.*$/, "")))
      .map(r => (/^\/(manage)?$/.test(r.path.replace(/\?.*$/, "")) ? "index.html" : r.path.replace(/\?.*$/, "").slice(1))));
    const model = pageFiles.get(page.id);
    const missed = [...seen].filter(f => !model.has(f) && known.has(f));
    const extra = [...model].filter(f => !seen.has(f));
    const missedSum = await total(missed), extraSum = await total(extra);
    console.log(`  ${page.title}: the page loaded ${seen.size} files, the model has ${model.size}; ` +
      `${missed.length} loaded but not in the model (${mb(missedSum.gz)} gzip), ${extra.length} in the model but not loaded (${mb(extraSum.gz)} gzip)`);
    for (const f of missed.slice(0, 12)) console.log(`      + ${f}`);
    for (const f of extra.slice(0, 12)) console.log(`      − ${f}`);
  }
}

if (opt.json) {
  fs.writeFileSync(opt.json, JSON.stringify(result, null, 2) + "\n");
  console.log(`\nwrote ${opt.json}`);
}
if (opt.budget && over) {
  console.error("\nover budget");
  process.exit(1);
}
