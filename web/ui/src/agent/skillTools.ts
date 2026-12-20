// A skill's tools as people read them (ui-details 39): one line saying what
// each does, and whether it only reads, changes something, or runs commands.
// The parameters stay available for whoever asks to see them.
//
// The tools of a skill come from three places in the catalogs:
//   - the tools its tools.json declares (GET /api/tools: `tools`, by `skill`),
//     with a title and the read-only hint;
//   - the app's own tools a skill switches on (`builtin`, by `skill_binding`),
//     like the browser for browser-use;
//   - the runnable tools of an uploaded package (GET /api/manage/skills:
//     `tools`, by package digest), which run the package's own code.
import { builtinToolDescription } from "./builtinToolCopy";
import type { BuiltinToolEntry, ToolCatalogEntry } from "@/api/types";
import type { PlatformAgent, PlatformSkill, RuntimeTool } from "./platformTypes";

export type SkillToolKind = "readOnly" | "changes" | "runsCode";

export interface SkillToolParam {
  name: string;
  type: string;
  required: boolean;
  description: string;
}

export interface SkillToolLine {
  /** The tool's own name, as the model calls it. */
  name: string;
  /** What it does, in one line. */
  does: string;
  kind: SkillToolKind;
  params: SkillToolParam[];
}

export interface ToolCatalogs {
  tools?: readonly ToolCatalogEntry[];
  builtin?: readonly BuiltinToolEntry[];
  /** The package tools from the skill library. */
  runtime?: readonly RuntimeTool[];
}

/** The text up to the end of its first sentence, for a one-line summary. */
export function firstSentence(text: string): string {
  const trimmed = text.trim();
  const match = /^(.+?[。！？；]|.+?[.!?;](?=\s|$))/su.exec(trimmed);
  return (match ? match[1]! : trimmed).replace(/[。；;.]$/u, "").trim();
}

function paramsOf(tool: ToolCatalogEntry): SkillToolParam[] {
  const schema = tool.input_schema ?? { type: "object" };
  const required = new Set(schema.required ?? []);
  return Object.entries(schema.properties ?? {}).map(([name, prop]) => ({
    name,
    type: prop.enum?.length ? prop.enum.join(" | ") : Array.isArray(prop.type) ? prop.type.join(" | ") : prop.type ?? "",
    required: required.has(name),
    description: prop.description ?? "",
  }));
}

/** The tools a skill brings, in catalog order: declared, then switched on, then packaged. */
export function skillToolLines(skill: Pick<PlatformSkill, "name"> & { native_tools?: string[]; package?: PlatformSkill["package"] }, catalogs: ToolCatalogs): SkillToolLine[] {
  const lines: SkillToolLine[] = [];
  for (const tool of catalogs.tools ?? []) {
    if (tool.skill !== skill.name || tool.server) continue;
    lines.push({
      name: tool.name,
      does: tool.title?.trim() || firstSentence(tool.description),
      kind: tool.read_only ? "readOnly" : "changes",
      params: paramsOf(tool),
    });
  }
  const bound = new Set(skill.native_tools ?? []);
  for (const tool of catalogs.builtin ?? []) {
    if (tool.skill_binding !== skill.name && !bound.has(tool.name)) continue;
    lines.push({
      name: tool.name,
      does: firstSentence(builtinToolDescription(tool.name, tool.description)),
      kind: tool.read_only ? "readOnly" : tool.name === "bash" ? "runsCode" : "changes",
      params: [],
    });
  }
  const digest = skill.package?.packageDigest;
  if (digest) {
    for (const tool of catalogs.runtime ?? []) {
      if (tool.package.packageDigest !== digest) continue;
      lines.push({ name: tool.provider_id, does: firstSentence(tool.description) || tool.provider_id, kind: "runsCode", params: [] });
    }
  }
  return lines;
}

/** How many tools a skill brings, from the library catalog alone. */
export function skillToolCount(skill: Pick<PlatformSkill, "tool_count"> & { native_tools?: string[] }): number {
  return skill.tool_count + (skill.native_tools?.length ?? 0);
}

/**
 * The Agents that use a skill: those that chose it, those that never chose
 * (an Agent saved before skills were chosen takes them all), and every Agent
 * for a skill that is part of each one.
 */
export function agentsUsingSkill(skill: Pick<PlatformSkill, "id"> & { builtin_required?: boolean }, agents: readonly PlatformAgent[]): PlatformAgent[] {
  return agents.filter(agent => skill.builtin_required || agent.skills === undefined || agent.skills.includes(skill.id));
}
