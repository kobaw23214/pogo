import type { ComposerSuggestion } from "./composerSuggestions";

// What the "/" menu shows beside each row (ui-details 23).

/** The built-in Skills that have a one-line description written for people. */
const SKILL_BLURBS = new Set(["office", "browser-use", "skill-creator", "agent-workflows", "web-development", "web-drawing", "work-report"]);

type Translate = (key: string) => string;

/**
 * The sentence after a row's name. A built-in Skill's own description is
 * written for the model and runs long; the menu says in a few words what it
 * does instead. A Skill or MCP method someone else wrote keeps its own words.
 */
export function slashMenuDescription(item: ComposerSuggestion, t: Translate): string {
  if (item.kind === "skill" && item.origin === "builtin" && SKILL_BLURBS.has(item.label)) return t(`agentView.commands.skillBlurbs.${item.label}`);
  return item.description;
}

export interface HighlightPart { text: string; match: boolean }

/**
 * Splits `text` around the first place `query` appears in it, ignoring case,
 * so the part that was typed can be set in bold. No query, or no match, gives
 * the text back whole.
 */
export function highlightParts(text: string, query: string): HighlightPart[] {
  const needle = query.trim().toLowerCase();
  const at = needle ? text.toLowerCase().indexOf(needle) : -1;
  if (at < 0) return [{ text, match: false }];
  return [
    { text: text.slice(0, at), match: false },
    { text: text.slice(at, at + needle.length), match: true },
    { text: text.slice(at + needle.length), match: false },
  ].filter(part => part.text);
}
