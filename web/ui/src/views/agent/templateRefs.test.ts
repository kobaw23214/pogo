import { readFileSync, readdirSync } from "node:fs";
import { describe, expect, it } from "vitest";

// The conversation page's template refs are written ref="scroller" against a name the part takes from the
// page (const { scroller } = useAgentPageContext()). If that name is not declared in the part's script, Vue
// quietly treats the ref as a plain string: the element never reaches the page's state, and neither the type
// check nor a mounted test notices — the composer loses its focus target, the transcript its scroller.
const parts = ["src/views/AgentView.vue", ...readdirSync("src/views/agent").filter(f => f.endsWith(".vue")).map(f => `src/views/agent/${f}`)];

describe("the conversation page's template refs", () => {
  it.each(parts)("%s declares every name its template binds with ref=", file => {
    const source = readFileSync(file, "utf8");
    const script = source.slice(0, source.indexOf("</script>"));
    const template = source.slice(source.indexOf("<template>"));
    const unbound = [...template.matchAll(/\sref="([A-Za-z_$][\w$]*)"/g)].map(m => m[1]).filter(name => !new RegExp(`[{,\\s]${name.replace(/\$/g, "\\$")}[,\\s}]`).test(script));
    expect(unbound).toEqual([]);
  });
});
