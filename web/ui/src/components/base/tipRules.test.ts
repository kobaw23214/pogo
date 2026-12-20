import { describe, expect, it } from "vitest";
import { TIP_EXEMPT, findNativeTitles, titlesToTips } from "./tipRules";

const sfc = (template: string, script = 'import { ref } from "vue";\nconst name = ref("a");') =>
  `<script setup lang="ts">\n${script}\n</script>\n\n<template>\n${template}\n</template>\n`;

describe("finding title= on native elements", () => {
  it("finds a bound title and a static one", () => {
    const found = findNativeTitles(sfc('  <button :title="name">x</button>\n  <span title="Full path">y</span>'));
    expect(found.map((finding) => [finding.tag, finding.found, finding.fix])).toEqual([
      ["button", ':title="name"', 'v-tip="name"'],
      ["span", 'title="Full path"', "v-tip=\"'Full path'\""],
    ]);
  });

  it("finds the long form, and escapes a quote in static text", () => {
    expect(findNativeTitles(sfc('<p v-bind:title="name">x</p>'))[0].fix).toBe('v-tip="name"');
    expect(findNativeTitles(sfc("<p title=\"It's here\">x</p>"))[0].fix).toBe("v-tip=\"'It\\'s here'\"");
  });

  it("leaves a component's title prop alone", () => {
    expect(findNativeTitles(sfc('<el-dialog title="Delete?" /><StudioPageHead :title="name" /><ElDialog :title="name" />'))).toEqual([]);
  });

  it("leaves an iframe's title alone: there it is the frame's name", () => {
    expect(findNativeTitles(sfc('<iframe :title="name" src="about:blank" />'))).toEqual([]);
  });

  it("looks inside v-if, v-for and slots", () => {
    const found = findNativeTitles(
      sfc('<div v-if="name"><template v-for="n in 2" :key="n"><b :title="name">x</b></template></div><i v-else :title="name">y</i><el-popover><template #reference><u :title="name">z</u></template></el-popover>'),
    );
    expect(found.map((finding) => finding.tag)).toEqual(["b", "i", "u"]);
  });

  it("says a form field's name itself, since a tip may not name a field", () => {
    expect(findNativeTitles(sfc('<input :title="name" />'))[0].fix).toBe('v-tip="name" :aria-label="name"');
    expect(findNativeTitles(sfc('<input :title="name" aria-label="URL" />'))[0].fix).toBe('v-tip="name"');
    expect(findNativeTitles(sfc('<select :title="name" :aria-labelledby="name"></select>'))[0].fix).toBe('v-tip="name"');
  });

  it("does not look at a script or a style", () => {
    expect(findNativeTitles('<script setup lang="ts">\nconst html = `<b title="x">`;\n</script>\n<template><b>x</b></template>\n<style>/* title="x" */</style>')).toEqual([]);
  });
});

describe("rewriting a component", () => {
  it("replaces every title and imports the directive once", () => {
    const out = titlesToTips(sfc('  <button :title="name">x</button>\n  <span title="Full path">y</span>'));
    expect(out).toContain('<button v-tip="name">x</button>');
    expect(out).toContain("<span v-tip=\"'Full path'\">y</span>");
    expect(out.match(/import \{ vTip \} from "@\/components\/base\/tip";/g)).toHaveLength(1);
    expect(out.indexOf("import { vTip }")).toBeLessThan(out.indexOf("</script>"));
    expect(findNativeTitles(out)).toEqual([]);
  });

  it("does not import the directive twice", () => {
    const out = titlesToTips(sfc('<button :title="name">x</button>', 'import { vTip } from "@/components/base";\nconst name = "a";'));
    expect(out.match(/vTip/g)).toHaveLength(1);
  });

  it("returns a component with nothing to change exactly as it was", () => {
    const source = sfc('<el-dialog title="x" />');
    expect(titlesToTips(source)).toBe(source);
  });

  it("refuses a component it cannot import the directive into", () => {
    expect(() => titlesToTips('<template><b title="x">y</b></template>')).toThrow(/script setup/);
  });
});

// ── The guard ───────────────────────────────────────────────────────────────

const sources = import.meta.glob<string>("../../**/*.vue", { eager: true, query: "?raw", import: "default" });
// The glob's keys are relative to this file; the lists are relative to src/.
const fromSrc = (path: string) => new URL(path, "file:///src/components/base/").pathname.replace(/^\/src\//, "");
const components = Object.fromEntries(Object.entries(sources).map(([path, source]) => [fromSrc(path), source]));

describe("tips in the app are v-tip, not title=", () => {
  it("finds the components", () => {
    expect(Object.keys(components).length).toBeGreaterThan(200);
    expect(components["views/ManageView.vue"]).toContain("<template>");
  });

  it("has no title= on a native element outside the components still to be moved", () => {
    const left = Object.entries(components)
      .filter(([path]) => !TIP_EXEMPT[path])
      .flatMap(([path, source]) => findNativeTitles(source, path).map((finding) => `${path}: <${finding.tag}> ${finding.found}`));
    // To fix a line this prints: write v-tip in place of title (the directive
    // is `import { vTip } from "@/components/base/tip"`), or run
    // `node scripts/title-to-tip.mjs --write`.
    expect(left).toEqual([]);
  });

  it("lists only components that exist and still need the exemption", () => {
    for (const path of Object.keys(TIP_EXEMPT)) {
      expect(components[path], `${path} is exempt but is not a component under src/`).toBeDefined();
      expect(findNativeTitles(components[path], path).length, `${path} has no title= left: remove it from TIP_EXEMPT`).toBeGreaterThan(0);
    }
  });

  it("imports the directive wherever it is used", () => {
    const missing = Object.entries(components)
      .filter(([, source]) => /\sv-tip[.=\s>]/.test(source.slice(source.indexOf("<template"))))
      .filter(([, source]) => !/\bvTip\b/.test(source))
      .map(([path]) => path);
    expect(missing).toEqual([]);
  });
});
