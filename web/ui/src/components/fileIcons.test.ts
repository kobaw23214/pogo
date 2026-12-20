import { describe, expect, it } from "vitest";
import bundled from "virtual:pogo-file-icons";
import { baseName, fileIcon, folderIcon, folderOpenIcon, languageIcon } from "./fileIcons";
import { DIRECT_EXTENSIONS, EXT_ALIAS, EXT_GROUPS, NAME_CONTAINS, SPECIAL_NAMES, bundledIconNames } from "./fileIconTables";

// Distinct bodies prove a real type icon was resolved; equal-to-default
// proves a fallback. This catches silent regressions in the lookup order.

const body = (name: string) => fileIcon(name).body;
const DEFAULT = fileIcon("no-such-ext.zzzqqq").body;

describe("fileIcon", () => {
  it("maps common extensions to distinct, non-default icons", () => {
    const names = ["main.go", "app.ts", "x.py", "a.rs", "b.java", "c.vue", "d.rb", "e.php"];
    const bodies = new Set(names.map(body));
    expect(bodies.size).toBe(names.length);
    for (const b of bodies) expect(b).not.toBe(DEFAULT);
  });

  it("aliases extensions whose icon name differs", () => {
    expect(body("a.ts")).not.toBe(body("a.tsx")); // typescript vs reactts
    expect(body("a.yml")).toBe(body("a.yaml"));
    expect(body("a.mjs")).toBe(body("b.js"));
    expect(body("a.pdf")).not.toBe(DEFAULT);
    expect(body("a.dart")).not.toBe(DEFAULT);
    expect(body("a.ipynb")).not.toBe(DEFAULT);
  });

  it("maps office documents to distinct flat type icons", () => {
    for (const n of ["a.xls", "a.xlsx", "a.xlsm", "a.xlsb", "a.doc", "a.docx", "a.rtf", "a.ppt", "a.pptx"]) {
      expect(body(n), n).not.toBe(DEFAULT);
    }
    // Every spreadsheet shares one Excel mark, csv included.
    expect(body("a.xlsx")).toBe(body("b.csv"));
    expect(body("a.xls")).toBe(body("b.xlsx"));
    expect(body("a.docx")).toBe(body("b.doc"));
    expect(body("a.pptx")).toBe(body("b.ppt"));
    // Word / Excel / PowerPoint are three different marks.
    expect(body("a.docx")).not.toBe(body("a.xlsx"));
    expect(body("a.docx")).not.toBe(body("a.pptx"));
    expect(body("a.xlsx")).not.toBe(body("a.pptx"));
  });

  it("recognizes special filenames", () => {
    for (const n of ["Dockerfile", "go.mod", "go.sum", ".gitignore", ".env.local", "LICENSE", "package-lock.json"]) {
      expect(body(n), n).not.toBe(DEFAULT);
    }
    expect(body("tsconfig.json")).not.toBe(body("plain.json"));
    expect(body("vite.config.ts")).not.toBe(body("app.ts"));
    expect(body("go.mod")).not.toBe(body("go.md"));
  });

  it("groups media/archive/font/binary extensions", () => {
    expect(body("a.png")).toBe(body("b.jpeg"));
    expect(body("a.mp3")).toBe(body("b.flac"));
    expect(body("a.tar")).toBe(body("b.7z"));
    expect(body("a.ttf")).toBe(body("b.woff2"));
    expect(body("a.dylib")).toBe(body("b.exe"));
    expect(body("a.png")).not.toBe(DEFAULT);
  });

  it("falls back to default-file for unknown extensions and dotfiles", () => {
    expect(DEFAULT.length).toBeGreaterThan(0);
    expect(body(".DS_Store")).toBe(DEFAULT);
    expect(body("Makefile")).toBe(DEFAULT);
  });

  it("folders are the yellow flat icons", () => {
    expect(folderIcon.body).toContain("#FFCA28");
    expect(folderOpenIcon.body).toContain("#FFCA28");
    expect(folderIcon.body).not.toBe(folderOpenIcon.body);
  });

  it("baseName strips directories", () => {
    expect(baseName("a/b/c.go")).toBe("c.go");
    expect(baseName("c.go")).toBe("c.go");
    expect(baseName("dir/")).toBe("");
  });
});

// The vscode-icons set is 3.7 MB; the build bundles only the icons the rules
// in fileIconTables.ts can resolve to. These hold the two ends together.
describe("the bundled icon set", () => {
  const names = Object.keys(bundled.icons);

  it("holds exactly the icons the rules name", () => {
    expect([...names].sort()).toEqual([...bundledIconNames()].sort());
    for (const name of names) expect(bundled.icons[name]!.body.length, name).toBeGreaterThan(0);
  });

  it("stays a small fraction of the collection", () => {
    // 124 icons and 155 KB when this was written. The collection has 1,574;
    // a jump here means a rule pulled in something heavy — see the note on
    // sizes at the top of fileIconTables.ts.
    expect(names.length).toBeLessThan(160);
    expect(JSON.stringify(bundled).length).toBeLessThan(200 * 1024);
    for (const name of names) expect(JSON.stringify(bundled.icons[name]).length, name).toBeLessThan(10 * 1024);
  });

  it("gives every rule an icon of its own, never the generic one by accident", () => {
    const rules: [string, string][] = [
      ...Object.keys(SPECIAL_NAMES).map((name): [string, string] => [name, "special name"]),
      ...NAME_CONTAINS.map(([part]): [string, string] => [`${part}.config.zzzqqq`, "name part"]),
      ...Object.keys(EXT_ALIAS).map((ext): [string, string] => [`x.${ext}`, "alias"]),
      ...EXT_GROUPS.flatMap(([, exts]) => exts.map((ext): [string, string] => [`x.${ext}`, "group"])),
      ...DIRECT_EXTENSIONS.map((ext): [string, string] => [`x.${ext}`, "direct"]),
    ];
    for (const [name, kind] of rules) expect(body(name), `${kind}: ${name}`).not.toBe(DEFAULT);
  });

  it("shows the generic file icon for a type the set has an icon for but the app does not bundle", () => {
    // Real icons of the collection, left out on purpose.
    for (const name of ["a.groovy", "a.pug", "a.haml", "a.vim", "a.patch", "a.http", "a.composer"]) {
      expect(body(name), name).toBe(DEFAULT);
    }
    // Rules dropped for the weight of their icons fall back to the extension.
    expect(body("postcss.config.js")).toBe(body("app.js"));
    expect(body("babel.config.js")).toBe(body("app.js"));
    expect(body("server.pem")).toBe(DEFAULT);
    // A licence is a text document.
    expect(body("LICENSE")).toBe(body("notes.txt"));
  });

  it("resolves the languages of fenced code the same way", () => {
    for (const lang of ["bash", "python", "typescript", "tsx", "go", "rust", "json", "yaml", "sql", "html", "css", "dockerfile", "diff", "toml", "nginx", "mermaid", "text"]) {
      expect(languageIcon(lang).body, lang).not.toBe(DEFAULT);
    }
    expect(languageIcon("no-such-language").body).toBe(DEFAULT);
    expect(languageIcon(undefined).body).toBe(DEFAULT);
  });
});
