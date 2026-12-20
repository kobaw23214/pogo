import { readFileSync, readdirSync, statSync } from "node:fs";
import { join } from "node:path";
import { describe, expect, it } from "vitest";

// Pogo is installed where the server and its users have no internet (a
// company's own network). Everything a page draws has to come from Pogo
// itself: a font, an icon or a script fetched from a public address shows as
// a blank square there, or holds the page until the request times out.
// (docs/design/offline-readiness.md; the walk that checks the running pages is
// scripts/trial/offline-audit.cjs.)

function files(dir: string, out: string[] = []): string[] {
  for (const name of readdirSync(dir)) {
    const path = join(dir, name);
    if (statSync(path).isDirectory()) files(path, out);
    else if (/\.(vue|ts|scss|css|html|json|js)$/.test(name) && !/\.test\.ts$/.test(name)) out.push(path);
  }
  return out;
}
const sources = [...files("src"), ...files("public"), "index.html"].map(file => ({ file, text: readFileSync(file, "utf8") }));

describe("what the pages load", () => {
  it("takes icons from the offline build of Iconify, which never asks the network", () => {
    // The ordinary build fetches any icon given by name ("lucide:x") from
    // api.iconify.design and two public mirrors.
    const online = sources.filter(({ text }) => /from\s+["']@iconify\/vue["']/.test(text)).map(({ file }) => file);
    expect(online).toEqual([]);
  });

  it("gives Iconify's component icon data, not a name it would have to look up", () => {
    // A name in the offline build draws nothing. ShortcutEditorIcon, which
    // some files import as "Icon", draws its own named outlines and is fine.
    const named = sources
      .filter(({ text }) => /from\s+["']@iconify\/vue\/offline["']/.test(text))
      .flatMap(({ file, text }) => [...text.matchAll(/<Icon\b[^>]*\sicon="([\w-]+:[\w-]+)"/g)].map(m => `${file}: ${m[1]}`));
    expect(named).toEqual([]);
  });

  it("names no public font service, CDN or icon service", () => {
    const outside = /\b(fonts\.googleapis\.com|fonts\.gstatic\.com|fonts\.loli\.net|cdn\.jsdelivr\.net|unpkg\.com|cdnjs\.cloudflare\.com|esm\.sh|cdn\.skypack\.dev|api\.iconify\.design|api\.simplesvg\.com|api\.unisvg\.com|cdn\.bootcdn\.net|lib\.baomitu\.com)\b/;
    const found = sources.filter(({ text }) => outside.test(text)).map(({ file, text }) => `${file}: ${text.match(outside)![0]}`);
    expect(found).toEqual([]);
  });

  it("loads no stylesheet or script from another machine in index.html", () => {
    const html = readFileSync("index.html", "utf8");
    const remote = [...html.matchAll(/<(?:link|script)\b[^>]*(?:href|src)="((?:https?:)?\/\/[^"]+)"/g)].map(m => m[1]);
    expect(remote).toEqual([]);
  });
});
