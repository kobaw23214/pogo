import { existsSync, readdirSync, readFileSync, statSync } from "node:fs";
import { readdir, readFile, rm, stat, writeFile } from "node:fs/promises";
import path from "node:path";
import { fileURLToPath, URL } from "node:url";
import { promisify } from "node:util";
import vm from "node:vm";
import { brotliCompress, constants, gzip } from "node:zlib";
import { defineConfig, type Plugin } from "vite";
import vue from "@vitejs/plugin-vue";

const gzipAsync = promisify(gzip);
const brotliAsync = promisify(brotliCompress);

// Two plugins below read source modules at build time: the message catalogs
// with the list of languages, and the file-icon rules. Those modules are plain
// data with no imports, so transpiling one and running it in an empty context
// is all "evaluate" has to mean. Cached per file and modification time.
let typescript: typeof import("typescript") | undefined;
async function loadTypescript(): Promise<void> { typescript ??= (await import("typescript")).default; }
const evaluated = new Map<string, { mtimeMs: number; value: unknown }>();
function evaluateDataModule(file: string): unknown {
  const { mtimeMs } = statSync(file);
  const hit = evaluated.get(file);
  if (hit && hit.mtimeMs === mtimeMs) return hit.value;
  const ts = typescript!;
  const code = ts.transpileModule(readFileSync(file, "utf8"), {
    compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2020 },
  }).outputText;
  const box = { exports: {} as Record<string, unknown> };
  vm.runInNewContext(code, box, { filename: file });
  evaluated.set(file, { mtimeMs, value: box.exports });
  return box.exports;
}

/**
 * Writes file.br and file.gz next to every text file of the build.
 *
 * The Go server embeds the whole output directory and answers with a sibling
 * when the browser accepts its coding (web/ui_static.go, which also explains
 * why this happens here and not at request time). The extensions below must
 * stay in step with uiContentTypes there: a sibling the server does not look
 * for is dead weight in the binary.
 *
 * Fonts and images are left alone — woff2, png and webp are compressed
 * already — and so is anything under a kilobyte, where the response headers
 * outweigh whatever a coding could save.
 *
 * POGO_UI_PRECOMPRESS=0 skips the step, for builds that are only looked at
 * through `vite preview`.
 */
function precompress(): Plugin {
  const extensions = new Set([".js", ".mjs", ".css", ".html", ".svg", ".json", ".map", ".txt", ".wasm"]);
  const minBytes = 1024;
  let started = 0;
  async function walk(dir: string): Promise<string[]> {
    const out: string[] = [];
    for (const entry of await readdir(dir, { withFileTypes: true })) {
      // Dot directories hold build metadata nobody downloads.
      if (entry.name.startsWith(".")) continue;
      const full = path.join(dir, entry.name);
      if (entry.isDirectory()) out.push(...await walk(full));
      else out.push(full);
    }
    return out;
  }
  return {
    name: "pogo:precompress",
    apply: "build",
    buildStart() { started = Date.now(); },
    writeBundle: {
      sequential: true,
      order: "post",
      async handler(options) {
        if (process.env.POGO_UI_PRECOMPRESS === "0" || !options.dir) return;
        const began = Date.now();
        const files = (await walk(options.dir)).filter(file => extensions.has(path.extname(file)));
        const totals = { files: 0, raw: 0, gzip: 0, brotli: 0 };
        let next = 0;
        const worker = async () => {
          while (next < files.length) {
            const file = files[next++]!;
            const source = (await stat(file)).size >= minBytes ? await readFile(file) : null;
            const variants: [string, Buffer | null][] = source ? [
              [".br", await brotliAsync(source, { params: {
                [constants.BROTLI_PARAM_QUALITY]: constants.BROTLI_MAX_QUALITY,
                [constants.BROTLI_PARAM_SIZE_HINT]: source.length,
              } })],
              [".gz", await gzipAsync(source, { level: constants.Z_BEST_COMPRESSION })],
            ] : [[".br", null], [".gz", null]];
            for (const [ext, packed] of variants) {
              // Never leave a sibling from an earlier build beside a file it no
              // longer matches: the server would send it in the file's place.
              if (source && packed && packed.length < source.length) await writeFile(file + ext, packed);
              else await rm(file + ext, { force: true });
            }
            if (!source) continue;
            totals.files += 1;
            totals.raw += source.length;
            totals.brotli += Math.min(variants[0]![1]!.length, source.length);
            totals.gzip += Math.min(variants[1]![1]!.length, source.length);
          }
        };
        // zlib's async calls run on libuv's pool; more workers than its four
        // threads would only queue.
        await Promise.all(Array.from({ length: 4 }, worker));
        const mb = (n: number) => (n / 1024 / 1024).toFixed(2) + " MB";
        this.info(`precompressed ${totals.files} files: ${mb(totals.raw)} → gzip ${mb(totals.gzip)}, brotli ${mb(totals.brotli)} ` +
          `(${((Date.now() - began) / 1000).toFixed(1)} s of ${((Date.now() - started) / 1000).toFixed(1)} s)`);
      },
    },
  };
}

/**
 * virtual:pogo-file-icons — the file-type icons the app can show, cut out of
 * the vscode-icons collection.
 *
 * The collection is one 3.7 MB JSON file with 1,574 icons. Importing it puts
 * all of it into the bundle, because which icon a file gets is decided at run
 * time from its name. But the rules that decide are a closed list
 * (src/components/fileIconTables.ts): this plugin asks that module which icons
 * its rules can resolve to and emits only those. A name the collection does
 * not have fails the build, so a typo in the tables cannot ship as a missing
 * icon.
 */
function fileTypeIcons(): Plugin {
  const id = "virtual:pogo-file-icons";
  const tables = fileURLToPath(new URL("./src/components/fileIconTables.ts", import.meta.url));
  const collection = fileURLToPath(new URL("./node_modules/@iconify-json/vscode-icons/icons.json", import.meta.url));
  type Icon = { body: string; width?: number; height?: number };
  return {
    name: "pogo:file-type-icons",
    async buildStart() { await loadTypescript(); },
    resolveId(source) {
      if (source === id) return "\0" + id;
    },
    async load(resolved) {
      if (resolved !== "\0" + id) return;
      this.addWatchFile(tables);
      const names = (evaluateDataModule(tables) as { bundledIconNames(): string[] }).bundledIconNames();
      const set = JSON.parse(await readFile(collection, "utf8")) as { icons: Record<string, Icon>; width?: number; height?: number };
      const icons: Record<string, Icon> = {};
      for (const name of names) {
        const icon = set.icons[name];
        if (!icon) this.error(`src/components/fileIconTables.ts names the icon ${JSON.stringify(name)}, which the vscode-icons set does not have`);
        icons[name] = icon;
      }
      return `export default ${JSON.stringify({ width: set.width ?? 32, height: set.height ?? 32, icons })};\n`;
    },
  };
}

/**
 * Writes .vite/bundle-stats.json: for every chunk, the source module it stands
 * for and how many bytes of each npm package went into it (counted before
 * minifying). scripts/bundle-size.mjs reads it to find a view's chunk without
 * guessing from file names, to say what a page's bytes are made of, and to
 * check that the heavy libraries stayed in chunks no page loads up front.
 */
function bundleStats(): Plugin {
  let root = "";
  const posix = (file: string) => file.split(path.sep).join("/");
  const packageOf = (id: string): string => {
    const at = id.lastIndexOf("/node_modules/");
    if (at < 0) return "(app)";
    const [scope, name] = id.slice(at + "/node_modules/".length).split("/");
    return scope!.startsWith("@") ? `${scope}/${name}` : scope!;
  };
  return {
    name: "pogo:bundle-stats",
    apply: "build",
    configResolved(config) { root = config.root; },
    generateBundle(_options, bundle) {
      const chunks: Record<string, { facade?: string; entry?: true; dynamicEntry?: true; packages: Record<string, number> }> = {};
      for (const [fileName, item] of Object.entries(bundle)) {
        if (item.type !== "chunk") continue;
        const packages: Record<string, number> = {};
        for (const [id, mod] of Object.entries(item.modules)) {
          // A stylesheet import leaves an empty module behind; its bytes are in
          // the CSS file, and the package is not part of this chunk.
          if (!mod.renderedLength) continue;
          const name = packageOf(posix(id));
          packages[name] = (packages[name] ?? 0) + mod.renderedLength;
        }
        const facade = item.facadeModuleId?.replace(/\?.*$/, "");
        chunks[fileName] = {
          // A virtual module (a language pack) goes by its id; a file by its path from the root.
          ...(facade ? { facade: facade.startsWith("\0") ? facade.slice(1) : posix(path.relative(root, facade)) } : {}),
          ...(item.isEntry ? { entry: true as const } : {}),
          ...(item.isDynamicEntry ? { dynamicEntry: true as const } : {}),
          packages,
        };
      }
      this.emitFile({ type: "asset", fileName: ".vite/bundle-stats.json", source: JSON.stringify({ version: 1, chunks }) });
    },
  };
}

/**
 * One module per interface language, so a browser downloads the language it
 * shows and no other.
 *
 * The strings live in src/i18n/messages/*.ts (one file per namespace, Chinese
 * and English side by side, a few with every language) and in
 * src/i18n/locales/*.json (the other languages, whole). Importing those files
 * as they are puts all eight languages into whatever chunk imports them. This
 * plugin evaluates them at build time instead and serves two kinds of virtual
 * module:
 *
 *   virtual:pogo-locale/<locale>   that language's merged catalog, as data
 *   virtual:pogo-locales           { loaders, preloaded } over all of them
 *
 * In a build and in the dev server every loader is an import() — a chunk per
 * language. Under vitest the catalogs are imported statically and handed over
 * in `preloaded`: several hundred tests switch language synchronously, some
 * after resetting the module registry, and they are about the strings, not
 * about how the strings arrive. src/i18n/index.ts is the same code either way.
 *
 * A build also gets a few lines of script at the top of index.html that start
 * fetching the reader's language while the entry script is still on its way.
 * Without them the language would be a second round trip: the app cannot
 * mount before its strings are in, and it only learns which chunk to ask for
 * once its own code runs. The script picks the language with the very
 * functions the app uses (src/i18n/locales.ts), not a copy of them.
 */
function localeCatalogs(): Plugin {
  const dir = fileURLToPath(new URL("./src/i18n", import.meta.url));
  const index = "virtual:pogo-locales";
  const prefix = "virtual:pogo-locale/";
  type MessageModule = { namespace?: string; messages?: Record<string, unknown> };
  const evaluate = evaluateDataModule;
  let eager = false;
  let base = "/";
  const messageFiles = () => readdirSync(path.join(dir, "messages"))
    .filter(name => name.endsWith(".ts") && !name.endsWith(".test.ts")).sort()
    .map(name => path.join(dir, "messages", name));
  const supported = () => (evaluate(path.join(dir, "locales.ts")) as { SUPPORTED_LOCALES: readonly string[] }).SUPPORTED_LOCALES;
  const isSource = (file: string) => {
    const rel = path.relative(dir, file).split(path.sep).join("/");
    return /^messages\/[^/]+\.ts$/.test(rel) || /^locales\/[^/]+\.json$/.test(rel);
  };
  // The same choice src/i18n/index.ts makes at startup, as a script that only
  // adds a <link rel="modulepreload">. If it guesses differently from the app
  // nothing breaks: one chunk was fetched early for nothing.
  function preloadScript(chunks: Record<string, string>): string {
    const lib = evaluate(path.join(dir, "locales.ts")) as Record<string, unknown>;
    return `(()=>{try{${String(lib.resolveLocale)}\n${String(lib.preferredLocale)}\n` +
      `const chunks=${JSON.stringify(chunks)};let saved=null;try{saved=localStorage.getItem(${JSON.stringify(lib.LOCALE_STORAGE_KEY)})}catch{}` +
      `const languages=navigator.languages&&navigator.languages.length?navigator.languages:[navigator.language];` +
      `const href=chunks[preferredLocale(saved,languages)];if(!href)return;` +
      `const link=document.createElement("link");link.rel="modulepreload";link.crossOrigin="";link.href=href;document.head.appendChild(link)}catch{}})()`;
  }
  // Run the script once against a stand-in page: if locales.ts ever grows a
  // dependency the two functions cannot carry along, the build says so
  // instead of shipping a preload that silently does nothing.
  function checkPreloadScript(script: string, chunks: Record<string, string>): string | null {
    for (const [saved, languages, want] of [["ja", ["en-US"], "ja"], [null, ["zh-HK", "en"], "zh-TW"], [null, ["it-IT"], "en"]] as const) {
      const links: { href?: string }[] = [];
      vm.runInNewContext(script, {
        localStorage: { getItem: () => saved },
        navigator: { languages, language: languages[0] },
        document: { createElement: () => ({}), head: { appendChild: (link: { href?: string }) => links.push(link) } },
      });
      if (links.length !== 1 || links[0]!.href !== chunks[want]) return `saved ${saved}, browser ${languages.join(",")}: preloaded ${links[0]?.href ?? "nothing"}, expected ${chunks[want]}`;
    }
    return null;
  }
  return {
    name: "pogo:locale-catalogs",
    configResolved(config) {
      eager = config.mode === "test" || !!process.env.VITEST;
      base = config.base;
    },
    async buildStart() { await loadTypescript(); },
    resolveId(id) {
      if (id === index || id.startsWith(prefix)) return "\0" + id;
    },
    load(id) {
      if (id === "\0" + index) {
        const locales = supported();
        this.addWatchFile(path.join(dir, "locales.ts"));
        const name = (locale: string) => JSON.stringify(locale);
        if (eager) {
          return locales.map((locale, i) => `import catalog${i} from ${JSON.stringify(prefix + locale)};`).join("\n") +
            `\nexport const preloaded = {${locales.map((locale, i) => `${name(locale)}: catalog${i}`).join(", ")}};` +
            `\nexport const loaders = {${locales.map((locale, i) => `${name(locale)}: () => Promise.resolve(catalog${i})`).join(", ")}};\n`;
        }
        return `export const preloaded = {};\nexport const loaders = {\n` +
          locales.map(locale => `  ${name(locale)}: () => import(${JSON.stringify(prefix + locale)}).then(module => module.default),`).join("\n") +
          `\n};\n`;
      }
      if (!id.startsWith("\0" + prefix)) return;
      const locale = id.slice(prefix.length + 1);
      if (!supported().includes(locale)) this.error(`unknown interface language ${JSON.stringify(locale)}`);
      const catalog: Record<string, unknown> = {};
      for (const file of messageFiles()) {
        this.addWatchFile(file);
        const mod = (evaluate(file) as { default?: MessageModule }).default;
        if (!mod?.namespace || !mod.messages) this.error(`${file}: expected a default export of { namespace, messages }`);
        if (mod.namespace in catalog) this.error(`${file}: namespace ${JSON.stringify(mod.namespace)} is defined twice`);
        const table = mod.messages[locale];
        if (table) catalog[mod.namespace] = table;
      }
      // A language pack states whole namespaces and wins over a message file
      // that also carries the language.
      // Chinese and English have none: they live in the message files. Only a
      // pack that exists is watched — the dev server treats a watched file as
      // an import of this module and fails the whole module when it cannot
      // find it, which left `vite dev` without strings in those two languages.
      const pack = path.join(dir, "locales", `${locale}.json`);
      if (existsSync(pack)) {
        this.addWatchFile(pack);
        Object.assign(catalog, JSON.parse(readFileSync(pack, "utf8")));
      }
      // Element Plus's own strings (the buttons of a message box, "no data")
      // travel in the same chunk: the pack hands them to the app as it loads,
      // so they are there before the page first shows this language.
      const element = `element-plus/es/locale/lang/${locale.toLowerCase()}`;
      if (!existsSync(fileURLToPath(new URL(`./node_modules/${element}.mjs`, import.meta.url)))) {
        this.error(`Element Plus has no locale file for ${JSON.stringify(locale)} (looked for ${element}.mjs)`);
      }
      // JSON is a subset of JavaScript; as an object literal the minifier
      // drops the key quotes, which a JSON.parse string would keep.
      return `import element from ${JSON.stringify(element)};\n` +
        `import { registerElementLocale } from ${JSON.stringify(path.join(dir, "elementLocale.ts"))};\n` +
        `registerElementLocale(${JSON.stringify(locale)}, element);\n` +
        `export default ${JSON.stringify(catalog)};\n`;
    },
    transformIndexHtml: {
      order: "post",
      handler(html, ctx) {
        if (!ctx.bundle) return; // the dev server has no chunks to point at
        const chunks: Record<string, string> = {};
        for (const item of Object.values(ctx.bundle)) {
          if (item.type === "chunk" && item.facadeModuleId?.startsWith("\0" + prefix)) chunks[item.facadeModuleId.slice(prefix.length + 1)] = base + item.fileName;
        }
        const missing = supported().filter(locale => !chunks[locale]);
        if (missing.length) throw new Error(`no chunk for the language pack(s) ${missing.join(", ")}: are they still imported lazily?`);
        const script = preloadScript(chunks);
        const problem = checkPreloadScript(script, chunks);
        if (problem) throw new Error(`the language preload script in index.html is broken (${problem})`);
        // First in the head so it is the first request queued, but after the
        // charset declaration, which has to sit in the first kilobyte.
        const tag = `<script>${script}</script>`;
        const charset = /<meta\s+charset=[^>]*>/i;
        return charset.test(html) ? html.replace(charset, meta => `${meta}\n    ${tag}`) : html.replace(/<head[^>]*>/i, head => `${head}\n    ${tag}`);
      },
    },
    // Editing a watched file reloads through the module graph. A file that
    // appears or disappears is in nobody's graph yet, so say it by hand.
    configureServer(server) {
      server.watcher.on("all", (event, file) => {
        if ((event !== "add" && event !== "unlink") || !isSource(file)) return;
        for (const locale of supported()) {
          const mod = server.moduleGraph.getModuleById("\0" + prefix + locale);
          if (mod) server.moduleGraph.invalidateModule(mod);
        }
        server.ws.send({ type: "full-reload" });
      });
    },
  };
}

// The build output is embedded into the Go binary, so it has to be
// self-contained and served from the root path.
//
// For development, run `pogo -web -web-dev http://localhost:5173`: the browser
// talks to the Go server, which reverse-proxies everything that is not /api to
// vite. Keeping a single origin is what makes the token in the URL and the
// same-origin check work without opening CORS.
export default defineConfig({
  plugins: [vue(), localeCatalogs(), fileTypeIcons(), bundleStats(), precompress()],
  resolve: {
    alias: { "@": fileURLToPath(new URL("./src", import.meta.url)) },
  },
  server: {
    port: 5173,
    strictPort: true,
  },
  build: {
    outDir: "dist",
    emptyOutDir: true,
    target: "es2020",
    chunkSizeWarningLimit: 1500,
    rolldownOptions: {
      output: {
        codeSplitting: {
          groups: [
            // The editor behind the message box. Left to itself the bundler
            // folds it into a chunk with whatever app code shares its
            // importers and names the chunk after one of those modules (it
            // was "StarterIconPicker": 220 KB, of which the icon picker is
            // 10). On its own it carries its own name in the size report, and
            // a release that only changes app code no longer makes every
            // browser fetch the editor again.
            { name: "prosemirror", test: /[\\/]node_modules[\\/](?:prosemirror-[^\\/]+|rope-sequence|orderedmap|w3c-keyname)[\\/]/ },
          ],
        },
      },
    },
  },
});
