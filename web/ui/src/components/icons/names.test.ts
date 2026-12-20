import { readdirSync, readFileSync, statSync } from "node:fs";
import { describe, expect, it } from "vitest";
import * as family from "./lineIcons";

/**
 * One family, one file, and names that say what an icon means here
 * (docs/design/icons, boards 03 and 04).
 *
 * Until 2026-12-03 the icons had Element Plus's names — MagicStick,
 * CopyDocument, ScaleToOriginal: what is drawn, not what it means — and three
 * other files drew second copies under names of their own. The old names are
 * still exported, so that a branch written before the change builds when it
 * is merged; nothing in this tree may use them, or the two vocabularies would
 * live side by side for good.
 */
const root = new URL("../../", import.meta.url);
const RETIRED = [
  "House", "HomeFilled", "Operation", "MoreFilled", "ScaleToOriginal", "ArrowLeft", "ArrowRight", "ArrowDown", "ArrowUp", "Top", "TopRight",
  "EditPen", "CopyDocument", "RefreshLeft", "SwitchButton", "Collection", "Cpu", "ChatLineRound", "ChatDotRound", "ChatLineSquare", "InfoFilled", "MagicStick",
  // Second drawings of something the family already had: an unmarked box for a skill, an arrow down to a line.
  "Box", "Export",
];
// The files that keep an old vocabulary alive on purpose: the family's own alias block, and the three files the other copies were in.
const KEEPERS = ["components/icons/lineIcons.ts", "components/conversationIcons.ts", "components/web-services/icons.ts", "components/settings/icons.ts"];

function sources(dir = ""): string[] {
  return readdirSync(new URL(dir, root)).flatMap((name) => {
    const path = dir + name;
    if (statSync(new URL(path, root)).isDirectory()) return name === "node_modules" ? [] : sources(`${path}/`);
    return /\.(vue|ts)$/.test(name) ? [path] : [];
  });
}
const imports = (source: string) => [...source.matchAll(/import\s+(?:type\s+)?\{([^}]*)\}\s*from\s*"([^"]+)"/g)].map(([, names, from]) => ({ from, names: names.split(",").map((name) => name.trim().split(/\s+as\s+/)[0]).filter(Boolean) }));

describe("the names of the family's icons", () => {
  it("are still exported under the old ones, for a branch written before the change", () => {
    const exported = family as Record<string, unknown>;
    for (const name of RETIRED) expect(exported[name], name).toBeDefined();
    // The same drawing under both names, not a second one.
    expect(exported.CopyDocument).toBe(exported.Copy);
    expect(exported.MagicStick).toBe(exported.Wand);
    expect(exported.ArrowDown).toBe(exported.ChevronDown);
    expect(exported.House).toBe(exported.Home);
    expect(exported.HomeFilled).toBe(exported.Home);
    expect(exported.Box).toBe(exported.Skill);
    expect(exported.Export).toBe(exported.Download);
  });

  it("are the only ones this tree uses: no file imports a retired name", () => {
    const users: string[] = [];
    for (const path of sources()) {
      if (KEEPERS.includes(path) || path.endsWith("icons/names.test.ts")) continue;
      for (const { from, names } of imports(readFileSync(new URL(path, root), "utf8"))) {
        if (!/icons\/lineIcons$|\/lineIcons$/.test(from)) continue;
        for (const name of names) if (RETIRED.includes(name)) users.push(`${path}: ${name}`);
      }
    }
    expect(users).toEqual([]);
  });

  // The conversation page, the Web services panel: their own files are only
  // the old names now. The configuration pages keep theirs, which take a size.
  it("come from the family's file: nothing imports the two files that only keep old names", () => {
    const users: string[] = [];
    for (const path of sources()) {
      if (KEEPERS.includes(path)) continue;
      for (const { from } of imports(readFileSync(new URL(path, root), "utf8"))) {
        if (/conversationIcons$/.test(from) || /web-services\/icons$/.test(from) || (from === "./icons" && path.startsWith("components/web-services/"))) users.push(`${path}: ${from}`);
      }
    }
    expect(users).toEqual([]);
  });

  // "Edit" is the pencil; the square with a pencil is a new conversation and nothing else.
  it("keep Compose for starting a conversation", () => {
    const users = sources().filter((path) => !KEEPERS.includes(path) && !path.endsWith(".test.ts") && imports(readFileSync(new URL(path, root), "utf8")).some(({ from, names }) => /lineIcons$/.test(from) && names.includes("Compose")));
    expect(users.sort()).toEqual(["views/AgentView.vue", "views/agent/AgentSidebar.vue"]);
  });
});
