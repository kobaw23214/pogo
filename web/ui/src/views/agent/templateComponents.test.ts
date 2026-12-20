import { readFileSync, readdirSync } from "node:fs";
import { describe, expect, it } from "vitest";

// A component used in a template but not imported in the file's script does
// not fail the type check: Vue treats the unknown tag as a global component,
// warns at run time and draws nothing — an icon quietly missing from a
// button. The conversation page's parts are edited by several hands and by
// scripts, so every PascalCase tag must be something the script names.
const parts = ["src/views/AgentView.vue", ...readdirSync("src/views/agent").filter(f => f.endsWith(".vue")).map(f => `src/views/agent/${f}`)];
const BUILT_IN = new Set(["Teleport", "Transition", "TransitionGroup", "KeepAlive", "Suspense", "RouterView", "RouterLink"]);

describe("the conversation page's templates", () => {
  it.each(parts)("%s imports every component its template uses", file => {
    const source = readFileSync(file, "utf8");
    const script = source.slice(0, source.indexOf("</script>"));
    // The outermost template: from the first <template> to the last </template>.
    const template = source.slice(source.indexOf("<template>"), source.lastIndexOf("</template>"));
    const tags = new Set([...template.matchAll(/<([A-Z][A-Za-z0-9]*)[\s/>]/g)].map(m => m[1]));
    const missing = [...tags].filter(tag => !BUILT_IN.has(tag) && !new RegExp(`\\b${tag}\\b`).test(script));
    expect(missing).toEqual([]);
  });
});
