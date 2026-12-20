// The base tools of an Agent, grouped by what they let it do (ui-details 37).
//
// The catalog lists two dozen tool names; choosing them one by one asks the
// person creating an Agent to know what `shortcut_merge` is. The switches
// say the same thing in their terms: it can always read and search, and it
// may or may not change files, run commands, serve websites.
//
// The grouping lives here, in the page: an Agent is still saved with the list
// of tool names it always had, so the server does not know groups exist.
//
// Which tool is in which group (checked against the catalog of 2026-11-13,
// 25 tools):
//
//   read    always on — every tool the catalog marks protected: read, ls,
//           find, grep, and the plumbing no Agent works without (tool_result,
//           shortcut_query, skill_search, skill_read, todo, subagent,
//           analyze_image)
//   write   write, edit, and the three that reorganise the user's saved
//           shortcuts (shortcut_manage, shortcut_delete, shortcut_merge): an
//           Agent that may not change files may not delete those either
//   run     bash
//   web     web_service
//   computer    computer (when configured, strictly opt-in)
//
// Tools that come with a skill (the workflow tools, browser,
// skill_save) are not base tools: they follow their skill's switch.
//
// A tool this file has not heard of — a newer server — lands in no group. It
// stays in the list behind "see all tools", where it can still be ticked, and
// keeps whatever the Agent's saved list says about it.
import type { BuiltinToolInfo } from "./platformTypes";

export type ToolGroupId = "read" | "write" | "run" | "web" | "computer";
export const TOOL_GROUP_IDS: readonly ToolGroupId[] = ["read", "write", "run", "web", "computer"];

const MEMBERS: Record<Exclude<ToolGroupId, "read">, readonly string[]> = {
  write: ["write", "edit", "shortcut_manage", "shortcut_delete", "shortcut_merge"],
  run: ["bash"],
  web: ["web_service"],
  computer: ["computer"],
};

export interface ToolGroup {
  id: ToolGroupId;
  /** The catalog's tools in this group, in catalog order. */
  tools: string[];
  /** The read group: part of every Agent, not a choice. */
  alwaysOn: boolean;
}

export interface GroupedTools {
  groups: ToolGroup[];
  /** Base tools that belong to no group. */
  other: string[];
}

/** Sorts the base tools (the catalog's, minus those a skill brings) into their groups. */
export function groupBaseTools(tools: readonly Pick<BuiltinToolInfo, "name" | "protected">[], comesWithSkill: (name: string) => boolean): GroupedTools {
  const by: Record<ToolGroupId, string[]> = { read: [], write: [], run: [], web: [], computer: [] };
  const other: string[] = [];
  for (const tool of tools) {
    if (comesWithSkill(tool.name)) continue;
    if (tool.protected) { by.read.push(tool.name); continue; }
    const group = (Object.keys(MEMBERS) as (keyof typeof MEMBERS)[]).find(id => MEMBERS[id].includes(tool.name));
    if (group) by[group].push(tool.name);
    else other.push(tool.name);
  }
  return { groups: TOOL_GROUP_IDS.map(id => ({ id, tools: by[id], alwaysOn: id === "read" })).filter(group => group.tools.length > 0), other };
}

export type ToolGroupState = "on" | "off" | "partial";

/** Whether an Agent's saved tool list has all, none or some of a group. */
export function toolGroupState(group: ToolGroup, selected: readonly string[]): ToolGroupState {
  if (group.alwaysOn) return "on";
  const on = group.tools.filter(name => selected.includes(name)).length;
  return on === 0 ? "off" : on === group.tools.length ? "on" : "partial";
}

/** The saved tool list with a whole group switched on or off; the rest of the list is untouched. */
export function setToolGroup(group: ToolGroup, selected: readonly string[], on: boolean): string[] {
  if (group.alwaysOn) return [...selected];
  const rest = selected.filter(name => !group.tools.includes(name));
  return on ? [...rest, ...group.tools] : rest;
}
