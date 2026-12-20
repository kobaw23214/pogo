import { describe, expect, it } from "vitest";
import type { ComposerSuggestion } from "./composerSuggestions";
import { highlightParts, slashMenuDescription } from "./slashMenu";

const t = (key: string) => `<${key}>`;
const skill = (label: string, origin: "builtin" | "external", description = "long text for the model"): ComposerSuggestion =>
  ({ id: `skill-${label}`, kind: "skill", label, description, value: `/skill:${label} `, origin });

describe("the / menu's words", () => {
  it("says a built-in Skill in a few words written for people, and leaves other Skills their own", () => {
    expect(slashMenuDescription(skill("office", "builtin"), t)).toBe("<agentView.commands.skillBlurbs.office>");
    expect(slashMenuDescription(skill("web-development", "builtin"), t)).toBe("<agentView.commands.skillBlurbs.web-development>");
    expect(slashMenuDescription(skill("office", "external", "a team's office skill"), t)).toBe("a team's office skill");
    expect(slashMenuDescription(skill("made-up", "builtin", "its own"), t)).toBe("its own");
  });

  it("finds what was typed anywhere in a name, ignoring case", () => {
    expect(highlightParts("web-drawing", "we")).toEqual([{ text: "we", match: true }, { text: "b-drawing", match: false }]);
    expect(highlightParts("/compact", "PACT")).toEqual([{ text: "/com", match: false }, { text: "pact", match: true }]);
    expect(highlightParts("压缩对话", "对话")).toEqual([{ text: "压缩", match: false }, { text: "对话", match: true }]);
    expect(highlightParts("office", "")).toEqual([{ text: "office", match: false }]);
    expect(highlightParts("office", "zz")).toEqual([{ text: "office", match: false }]);
  });
});
