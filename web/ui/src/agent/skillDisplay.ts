// How a skill is shown to people (ui-details 39).
//
// A skill's own name is an identifier — "agent-workflows", "office" — good for
// a path and for the model, not for a card. The built-in ones get a name to
// read and one line of description in every interface language
// (i18n/messages/skillCatalog.ts); a skill somebody uploaded shows the name
// and description it came with, because nobody translated those.
//
// Call these from a render or a computed, so they follow the language.
import { gt } from "@/i18n";
import { builtinSkillDescription } from "./builtinToolCopy";
import type { PlatformSkill } from "./platformTypes";

/** The built-in skills this app has a display name for. */
export const NAMED_SKILLS: readonly string[] = [
  "office", "browser-use", "skill-creator", "agent-workflows", "web-development", "web-drawing", "work-report",
];

type SkillLike = Pick<PlatformSkill, "name" | "description"> & { builtin?: boolean };
const named = (skill: SkillLike) => !!skill.builtin && NAMED_SKILLS.includes(skill.name);

/** The name on a card or a row. */
export function skillDisplayName(skill: SkillLike): string {
  return named(skill) ? gt(`skillCatalog.names.${skill.name}`) : skill.name;
}

/**
 * A skill a step knows only by its identifier — a tool's catalog entry, a
 * SKILL.md the step read: the built-in ones by the name the skill library
 * gives them ("办公文档", not "office"), any other by its own name. The
 * built-in identifiers are reserved, so an uploaded skill does not wear one.
 */
export function skillNameById(id: string): string {
  return NAMED_SKILLS.includes(id) ? gt(`skillCatalog.names.${id}`) : id;
}

/** One line under the name: what it is for, in a dozen words. */
export function skillSummary(skill: SkillLike): string {
  return named(skill) ? gt(`skillCatalog.summaries.${skill.name}`) : skill.description;
}

/** "What it can do": the fuller description. */
export function skillAbout(skill: SkillLike): string {
  return builtinSkillDescription(skill.name, skill.description, !!skill.builtin);
}

/** "When it is used", for the skills this app knows; empty for the rest. */
export function skillWhenUsed(skill: SkillLike): string {
  return named(skill) ? gt(`skillCatalog.whenUsed.${skill.name}`) : "";
}

/** Where a skill came from, for the corner of its card. */
export function skillOrigin(skill: { builtin?: boolean }): "builtin" | "uploaded" {
  return skill.builtin ? "builtin" : "uploaded";
}
