// The app registers the Element Plus components it uses by name instead of
// installing the whole library (see elementPlus.ts). A template tag that is
// not registered renders nothing, so the list and the templates are held
// together here.
import { existsSync, readFileSync } from "node:fs";
import { describe, expect, it } from "vitest";
import { createApp } from "vue";
import { installElementPlus } from "./elementPlus";
import source from "./elementPlus.ts?raw";

const templates = import.meta.glob<string>(["./**/*.vue"], { eager: true, query: "?raw", import: "default" });
const used = new Map<string, string>();
for (const [file, text] of Object.entries(templates)) {
  for (const match of text.matchAll(/<(el-[a-z]+(?:-[a-z]+)*)[\s>/]/g)) if (!used.has(match[1]!)) used.set(match[1]!, file);
}
const pascal = (tag: string) => tag.replace(/(^|-)([a-z])/g, (_, _dash, letter: string) => letter.toUpperCase());

const imported = [...source.matchAll(/^import "(element-plus\/theme-chalk\/[^"]+)";$/gm)].map(match => match[1]!);

const app = createApp({});
installElementPlus(app);
const registered = Object.keys(app._context.components);

describe("the Element Plus components the app registers", () => {
  it("found the templates", () => {
    expect(Object.keys(templates).length).toBeGreaterThan(100);
    expect(used.size).toBeGreaterThan(10);
  });

  it("covers every Element tag a template uses", () => {
    const missing = [...used].filter(([tag]) => !registered.includes(pascal(tag))).map(([tag, file]) => `<${tag}> in ${file}`);
    expect(missing, "add the component and its style import to src/elementPlus.ts").toEqual([]);
  });

  it("registers nothing the templates do not use", () => {
    const tags = new Set([...used.keys()].map(pascal));
    // Parts that come with their parent whether or not a template uses them.
    // "undefined" is the popover's directive: the library registers it as a
    // component without a name, in a full install as well.
    const withParent = ["ElButtonGroup", "ElCheckboxButton", "ElOptionGroup", "undefined"];
    const unused = registered.filter(name => !tags.has(name) && !withParent.includes(name));
    expect(unused, "remove the component and its style import from src/elementPlus.ts").toEqual([]);
  });

  it("imports every stylesheet those components need, each after the ones it builds on", () => {
    // The library's own account of it: a component's style entry imports the
    // entries of its parts, then its stylesheet.
    const needed: string[] = [];
    const visited = new Set<string>();
    const visit = (component: string) => {
      if (visited.has(component)) return;
      visited.add(component);
      const entry = readFileSync(`node_modules/element-plus/es/components/${component}/style/css.mjs`, "utf8");
      for (const [, target] of entry.matchAll(/import "([^"]+)"/g)) {
        const part = /^\.\.\/\.\.\/([a-z-]+)\/style\/css\.mjs$/.exec(target!);
        if (part) visit(part[1]!);
        else if (!needed.includes(target!)) needed.push(target!);
      }
    };
    for (const tag of used.keys()) visit(tag.slice("el-".length));
    for (const service of ["message", "message-box", "image-viewer"]) visit(service);

    expect(needed.filter(sheet => !imported.includes(sheet)), "stylesheets missing from src/elementPlus.ts").toEqual([]);
    expect(imported.filter(sheet => !needed.includes(sheet)), "stylesheets nothing needs any more").toEqual([]);
    for (const sheet of imported) expect(existsSync(`node_modules/${sheet}`), sheet).toBe(true);
  });

  it("imports them in the order the library's one stylesheet has them", () => {
    // Where a sheet's rules sit in dist/index.css, by the first rule that is
    // its own. Two rules of the same weight are decided by which comes later;
    // the app was built against that order, so the list keeps it. A sheet
    // with no rule of its own — a few are empty, and an option's rules are
    // all in the select's sheet too — has no place and may stand anywhere.
    const full = readFileSync("node_modules/element-plus/dist/index.css", "utf8");
    const sheets = imported.map(sheet => ({ sheet, css: readFileSync(`node_modules/${sheet}`, "utf8") }));
    const places = sheets.map(({ sheet, css }) => {
      const own = [...css.matchAll(/[^{}]+\{[^{}]*\}/g)].map(match => match[0])
        .find(rule => full.includes(rule) && sheets.every(other => other.sheet === sheet || !other.css.includes(rule)));
      return { sheet, at: own ? full.indexOf(own) : -1 };
    }).filter(place => place.at >= 0);
    expect(places.length).toBeGreaterThan(20);
    expect(places.map(place => place.sheet)).toEqual([...places].sort((a, b) => a.at - b.at).map(place => place.sheet));
    expect(imported[0]).toBe("element-plus/theme-chalk/base.css");
    expect(imported[imported.length - 1]).toBe("element-plus/theme-chalk/el-popper.css");
  });

  it("keeps the one rule the per-component sheets drop", () => {
    // `.el-popper { outline: none }` reaches every popper through the menu
    // component's sheet in a full install; the app carries it itself.
    expect(source).toContain('import "./elementPlus.css";');
    expect(readFileSync("src/elementPlus.css", "utf8")).toMatch(/\.el-popper\s*\{\s*outline:\s*none;?\s*\}/);
  });

  it("makes messages and message boxes part of the app, so their content finds its translations", () => {
    expect(app.config.globalProperties.$message).toBeTypeOf("function");
    expect(app.config.globalProperties.$msgbox).toBeTypeOf("function");
  });
});

describe("an icon", () => {
  it("is hidden from a screen reader unless it says otherwise", async () => {
    const { createSSRApp, h } = await import("vue");
    const { renderToString } = await import("vue/server-renderer");
    const render = async (attrs: Record<string, string>) => {
      const ssr = createSSRApp({ render: () => h(ssr._context.components.ElIcon, attrs, () => "x") });
      installElementPlus(ssr);
      return renderToString(ssr);
    };
    expect(await render({})).toContain('aria-hidden="true"');
    const standing = await render({ "aria-hidden": "false", "aria-label": "出错" });
    expect(standing).toContain('aria-hidden="false"');
    expect(standing).toContain('aria-label="出错"');
  });
});
