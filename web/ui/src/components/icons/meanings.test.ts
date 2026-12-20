import { readdirSync, readFileSync, statSync } from "node:fs";
import { describe, expect, it } from "vitest";
import { createSSRApp, h, type Component } from "vue";
import { renderToString } from "vue/server-renderer";
import WorkLogGlyph from "../WorkLogGlyph.vue";
import { Download, Plug, Skill, Sparkles, Tool, Upload } from "./lineIcons";

/**
 * One thing, one drawing, wherever it shows (docs/design/icons, board 04).
 *
 * These were drawn differently from place to place until 2026-12-03:
 *
 * - MCP was a chain in the Studio rail, a slanted plug in the slash menu and
 *   on a command token, and an upright plug in the work log. It is the
 *   upright plug everywhere: the slanted one read as an S at 16 pixels.
 * - A step an Agent runs, and a task handed to another Agent, were three
 *   different robots (the workflow canvas, the confirmation card, the work
 *   log). They are the sparkle that already marked the assistant. The work
 *   log's skill was a four-point star, a sparkle's twin beside it; it is the
 *   box the slash menu draws for a skill.
 * - A skill was a book in the Studio rail, a box with its lid marked in the
 *   slash menu and on a command token, and a second box without the mark on
 *   the tile of an uploaded skill. It is the marked box everywhere; the book
 *   is the information library's alone.
 * - A tool call with no mark of its own was a one-jawed wrench that read as a
 *   pen on the confirmation card, two linked squares in the work log, and a
 *   wrench in a content block. It is the wrench everywhere.
 * - Bookmarks came in on an arrow pointing down and went out on one pointing
 *   up, the reverse of every other place a file is brought in or saved out.
 */
const root = new URL("../../", import.meta.url);
const source = (path: string) => readFileSync(new URL(path, root), "utf8");
const draw = (component: Component, props: Record<string, unknown> = {}) => renderToString(createSSRApp({ render: () => h(component, props) }));
/** What is drawn: the shapes in order, without a scope id or a class. */
const shapes = (markup: string) => (markup.match(/<(?:g|path|rect|circle)\b[^>]*>/g) ?? []).map((shape) => shape.replace(/\sdata-v-[\w-]+(?:="")?/g, "").replace(/\sclass="[^"]*"/g, ""));
const line = (path: string, holding: string) => source(path).split("\n").find((text) => text.includes(holding)) ?? "";

function vueFiles(dir = ""): string[] {
  return readdirSync(new URL(dir, root)).flatMap((name) => {
    const path = dir + name;
    if (statSync(new URL(path, root)).isDirectory()) return name === "node_modules" ? [] : vueFiles(`${path}/`);
    return name.endsWith(".vue") ? [path] : [];
  });
}

describe("one thing, one drawing", () => {
  it("draws the work log's MCP, skill, handed-off task and plain tool call as the family does", async () => {
    for (const [kind, icon] of [["mcp", Plug], ["skill", Skill], ["subagent", Sparkles], ["tool", Tool]] as const) {
      const drawn = shapes(await draw(WorkLogGlyph, { kind }));
      expect(drawn.length, kind).toBeGreaterThan(0);
      expect(drawn, kind).toEqual(shapes(await draw(icon)));
    }
    // The rest of the work log's glyphs are its own: a command is still its terminal window.
    expect(await draw(WorkLogGlyph, { kind: "command" })).toContain('d="m7.5 9.5 2.5 2.5-2.5 2.5"');
    // Every kind draws something: none falls through to an empty picture.
    const kinds = ["thinking", "explore", "command", "change", "read", "list", "browser", "office", "mcp", "skill", "subagent", "todo", "shortcut", "background", "tool", "service", "build", "test", "propose", "failed"];
    for (const kind of kinds) expect(shapes(await draw(WorkLogGlyph, { kind })).length, kind).toBeGreaterThan(0);
  });

  it("marks a tool call with no mark of its own with the wrench: the card, the work log, a content block", async () => {
    const wrench = "M14.5 6.5a4 4 0 0 0-5.3 5.3L4 17l3 3 5.2-5.2a4 4 0 0 0 5.3-5.3L15 12l-3-3z";
    expect(await draw(Tool)).toContain(`d="${wrench}"`);
    expect(source("components/blocks/blockGlyphs.ts")).toContain(`tool: '<path d="${wrench}"/>'`);
    expect(line("components/GateCard.vue", "<Tool v-else")).toContain("<Tool ");
    for (const old of ["M14.5 6.5a4 4 0 0 0 5 5L10 21l-4 1 1-4z", "m14 6 4-4 4 4-4 4M10 18l-4 4-4-4 4-4M8 16l8-8"]) expect(vueFiles().filter((path) => source(path).includes(old))).toEqual([]);
  });

  it("marks MCP with the upright plug: the Studio rail, the slash menu, a command token", async () => {
    const plug = await draw(Plug);
    expect(plug).toContain('d="M9 3v5M15 3v5M6 8h12v3a6 6 0 0 1-12 0ZM12 17v5"');
    expect(plug).not.toContain("a4.24 4.24");
    expect(line("components/studio/StudioSidebar.vue", "  mcp:")).toContain("mcp: Plug,");
    expect(line("components/SlashCommandMenu.vue", "item.kind === 'mcp'")).toContain("<Plug ");
    expect(line("components/CommandTokenIcon.vue", "kind === 'mcp'")).toContain("<Plug ");
  });

  it("marks a skill with the box: the Studio rail, the slash menu, a command token, a skill's own tile", () => {
    expect(line("components/studio/StudioSidebar.vue", "  skills:")).toContain("skills: Skill,");
    expect(source("components/SlashCommandMenu.vue")).toContain("Skill as SkillIcon");
    expect(line("components/CommandTokenIcon.vue", "<Skill v-else")).toContain("<Skill ");
    expect(source("components/studio/SkillIcon.vue")).toContain("|| Skill);");
    expect(line("components/studio/SkillUploadDialog.vue", 'class="file-icon"')).toContain("<Skill />");
    // The book is the information library's root, and nothing else's.
    const books = vueFiles().filter((path) => /<Book\b|:\s*Book\b/.test(source(path)));
    expect(books.sort()).toEqual(["components/studio/InformationLibrary.vue", "components/studio/InformationMoveTargetTree.vue"]);
  });

  it("marks a step an Agent runs, and a task handed to another Agent, with the sparkle", () => {
    expect(line("components/GateCard.vue", "summary.icon === 'delegate'")).toContain("<Sparkles ");
    expect(line("components/agent-workflow/AgentWorkflowCanvasNode.vue", "data.kind === 'agent'")).toContain("<Sparkles ");
    expect(line("components/WorkLogGlyph.vue", "props.kind === 'subagent'")).toContain("<Sparkles ");
  });

  // The three robots that were drawn for it: a head with an antenna, with and without a face.
  it("draws no robot in a component", () => {
    const robots = ["M12 2v4M8 11h.01", "M12 3v4M9 15h6", "M12 3v4M9 16h6"];
    const drawn = vueFiles().filter((path) => robots.some((robot) => source(path).includes(robot)));
    expect(drawn).toEqual([]);
  });

  // Skills, opening suggestions, workflow templates and Web service packages already did it this way.
  it("brings bookmarks in on the arrow pointing up and saves them out on the one pointing down", async () => {
    const buttons = source("components/BrowserBookmarkTransfer.vue").split("<button").slice(1);
    const bringIn = buttons.find((button) => button.includes("emit('import')")) ?? "";
    const saveOut = buttons.find((button) => button.includes("emit('export')")) ?? "";
    expect(bringIn).toContain("<Upload ");
    expect(saveOut).toContain("<Download ");
    expect(source("components/BrowserBookmarkTransfer.vue")).not.toContain("<svg");
    // Up from the line, down to the line: the two halves of one pair.
    expect(await draw(Upload)).toContain('d="M12 15V4M7 9l5-5 5 5M5 20h14"');
    expect(await draw(Download)).toContain('d="M12 4v11M7 10l5 5 5-5M5 20h14"');
  });
});
